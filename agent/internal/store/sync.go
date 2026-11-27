package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

// ---- sync cursor and flags ----

func (s *Store) State(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM sync_state WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func (s *Store) SetState(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_state(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ---- events ----

// SyncSession is the part of a chat a receiving machine needs to recreate it.
type SyncSession struct {
	ID             string    `json:"id"`
	SourceIDE      string    `json:"sourceIde"`
	ProjectID      string    `json:"projectId"`
	ProjectName    string    `json:"projectName"`
	ProjectRepo    string    `json:"projectRepo"`
	ProjectSource  string    `json:"projectSource"`
	Workspace      string    `json:"workspace"`
	Title          string    `json:"title"`
	OriginDeviceID string    `json:"originDeviceId"`
	StartedAt      time.Time `json:"startedAt"`
}

// SyncEvent is one event as it travels between machines.
type SyncEvent struct {
	EventID     string    `json:"eventId"`
	DeviceID    string    `json:"deviceId"`
	Sequence    int       `json:"sequence"`
	OccurredAt  time.Time `json:"occurredAt"`
	Actor       string    `json:"actor"`
	Kind        string    `json:"kind"`
	Text        string    `json:"text"`
	Metadata    string    `json:"metadata"`
	PayloadHash string    `json:"payloadHash"`
}

// EventBatch is a group of one chat's events.
type EventBatch struct {
	Session SyncSession `json:"session"`
	Events  []SyncEvent `json:"events"`
}

// ID is stable for the same set of events, so re-sending a batch is a no-op on the server.
func (b EventBatch) ID() string {
	h := sha256.New()
	h.Write([]byte(b.Session.ID))
	for _, e := range b.Events {
		h.Write([]byte{0})
		h.Write([]byte(e.EventID))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// PendingEventBatches returns up to max not-yet-uploaded, upload-eligible events, grouped by chat.
func (s *Store) PendingEventBatches(ctx context.Context, max int) ([]EventBatch, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT e.event_id, e.session_id, e.device_id, e.sequence, e.occurred_at, e.actor, e.kind, e.text, e.metadata_json, e.payload_hash,
  s.source_ide, s.project_id, COALESCE(p.name,''), COALESCE(p.repo,''), COALESCE(p.source,''), s.workspace, s.title, s.origin_device_id, COALESCE(s.started_at,'')
FROM events e
JOIN sessions s ON s.session_id = e.session_id
LEFT JOIN projects p ON p.project_id = s.project_id
WHERE e.upload_state = ? AND e.uploaded_at IS NULL
ORDER BY e.session_id, e.occurred_at, e.device_id, e.sequence LIMIT ?`, model.UploadEligible, max)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventBatch
	for rows.Next() {
		var ev SyncEvent
		var ss SyncSession
		var occurred, started string
		if err := rows.Scan(&ev.EventID, &ss.ID, &ev.DeviceID, &ev.Sequence, &occurred, &ev.Actor, &ev.Kind, &ev.Text, &ev.Metadata, &ev.PayloadHash,
			&ss.SourceIDE, &ss.ProjectID, &ss.ProjectName, &ss.ProjectRepo, &ss.ProjectSource, &ss.Workspace, &ss.Title, &ss.OriginDeviceID, &started); err != nil {
			return nil, err
		}
		ev.OccurredAt = parseTime(occurred)
		ss.StartedAt = parseTime(started)
		if n := len(out); n > 0 && out[n-1].Session.ID == ss.ID {
			out[n-1].Events = append(out[n-1].Events, ev)
			continue
		}
		out = append(out, EventBatch{Session: ss, Events: []SyncEvent{ev}})
	}
	return out, rows.Err()
}

// MarkEventsUploaded records that the server has these events.
func (s *Store) MarkEventsUploaded(ctx context.Context, eventIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, id := range eventIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE events SET uploaded_at = ? WHERE event_id = ?`, now, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PendingEventCount is how many eligible events still wait for upload.
func (s *Store) PendingEventCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE upload_state = ? AND uploaded_at IS NULL`, model.UploadEligible).Scan(&n)
	return n, err
}

// ImportRemote adds events that came from another machine. They keep their origin device and
// sequence, count as already uploaded, and are skipped if this machine already has them.
func (s *Store) ImportRemote(ctx context.Context, b EventBatch) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	ss := b.Session
	if ss.ProjectID != "" {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO projects(project_id, name, repo, source, first_seen_at) VALUES(?, ?, ?, ?, ?)`,
			ss.ProjectID, ss.ProjectName, ss.ProjectRepo, ss.ProjectSource, now); err != nil {
			return 0, err
		}
	}
	// The chat is shown as idle here: its lifecycle belongs to the machine where it happens.
	if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO sessions(session_id, source_ide, project_id, origin_device_id, title, workspace, status, started_at, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ss.ID, ss.SourceIDE, ss.ProjectID, ss.OriginDeviceID, ss.Title, ss.Workspace, model.StatusIdle, formatTime(ss.StartedAt), now, now); err != nil {
		return 0, err
	}
	added := 0
	var last time.Time
	for _, e := range b.Events {
		var dup int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM events WHERE session_id = ? AND payload_hash = ?`, ss.ID, e.PayloadHash).Scan(&dup)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO events(event_id, session_id, device_id, sequence, occurred_at, actor, kind, text, metadata_json, payload_hash, upload_state, scan_json, spool_id, uploaded_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', 'remote', ?)`,
			e.EventID, ss.ID, e.DeviceID, e.Sequence, e.OccurredAt.UTC().Format(time.RFC3339Nano), e.Actor, e.Kind, e.Text, e.Metadata, e.PayloadHash, model.UploadEligible, now)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		added++
		if strings.TrimSpace(e.Text) != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO events_fts(event_id, session_id, text) VALUES(?, ?, ?)`, e.EventID, ss.ID, e.Text); err != nil {
				return 0, err
			}
		}
		if e.OccurredAt.After(last) {
			last = e.OccurredAt
		}
	}
	if added > 0 {
		if _, err := tx.ExecContext(ctx, `
UPDATE sessions SET last_event_at = ?, updated_at = ?, title = CASE WHEN title = '' THEN ? ELSE title END
WHERE session_id = ? AND (last_event_at IS NULL OR last_event_at < ?)`,
			last.UTC().Format(time.RFC3339Nano), now, ss.Title, ss.ID, last.UTC().Format(time.RFC3339Nano)); err != nil {
			return 0, err
		}
	}
	return added, tx.Commit()
}

// ---- artifacts ----

// PendingArtifacts lists upload-eligible chats whose current content has not been uploaded.
func (s *Store) PendingArtifacts(ctx context.Context) ([]ArtifactRow, error) {
	rows, err := s.Artifacts(ctx, 100000)
	if err != nil {
		return nil, err
	}
	uploaded, err := s.db.QueryContext(ctx, `SELECT editor, native_id, uploaded_checksum FROM artifacts`)
	if err != nil {
		return nil, err
	}
	defer uploaded.Close()
	done := map[string]string{}
	for uploaded.Next() {
		var e, n, c string
		if err := uploaded.Scan(&e, &n, &c); err != nil {
			return nil, err
		}
		done[e+"/"+n] = c
	}
	var out []ArtifactRow
	for _, r := range rows {
		if r.UploadState == model.UploadEligible && done[r.Editor+"/"+r.NativeID] != r.Checksum {
			out = append(out, r)
		}
	}
	return out, uploaded.Err()
}

func (s *Store) MarkArtifactUploaded(ctx context.Context, editor, nativeID, checksum string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE artifacts SET uploaded_checksum = ? WHERE editor = ? AND native_id = ?`, checksum, editor, nativeID)
	return err
}

// RemoteArtifact is a chat another machine uploaded. Its payload is fetched on demand.
type RemoteArtifact struct {
	ChatKey       string
	UploadID      string
	Chunks        int
	Size          int64
	DeviceID      string
	UpdatedAt     time.Time
	Editor        string
	NativeID      string
	FormatVersion string
	Title         string
	Workspace     string
	ProjectID     string
	ProjectName   string
	Checksum      string
	OriginLabel   string
	// Conversation, Version and Author place this copy among the other machines' copies. Copies
	// uploaded before versions existed read as their own conversation at version 1.
	Conversation string
	Version      int
	Author       string
	History      []string
	// ActivityAt is when the chat last changed in its editor, as opposed to UpdatedAt, the upload.
	ActivityAt time.Time
}

// ChatVersion returns the copy's version, filling in the defaults for an old upload.
func (r RemoteArtifact) ChatVersion() ChatVersion {
	v := ChatVersion{Conversation: r.Conversation, Version: r.Version, Author: r.Author}
	if v.Conversation == "" {
		v.Conversation = OwnConversation(r.Editor, r.NativeID)
	}
	if v.Version == 0 {
		v.Version = 1
	}
	if v.Author == "" {
		v.Author = r.DeviceID
	}
	v.History = r.History
	if len(v.History) == 0 {
		v.History = []string{v.ID()}
	}
	return v
}

func (s *Store) PutRemoteArtifact(ctx context.Context, r RemoteArtifact) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO remote_artifacts(chat_key, upload_id, chunks, size, device_id, updated_at, editor, native_id, format_version, title, workspace, project_id, project_name, checksum, origin_label, conversation, version, author, activity_at, history)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(chat_key) DO UPDATE SET upload_id = excluded.upload_id, chunks = excluded.chunks, size = excluded.size, device_id = excluded.device_id,
  updated_at = excluded.updated_at, editor = excluded.editor, native_id = excluded.native_id, format_version = excluded.format_version, title = excluded.title,
  workspace = excluded.workspace, project_id = excluded.project_id, project_name = excluded.project_name, checksum = excluded.checksum, origin_label = excluded.origin_label,
  conversation = excluded.conversation, version = excluded.version, author = excluded.author, activity_at = excluded.activity_at,
  history = excluded.history`,
		r.ChatKey, r.UploadID, r.Chunks, r.Size, r.DeviceID, r.UpdatedAt.UTC().Format(time.RFC3339Nano), r.Editor, r.NativeID, r.FormatVersion, r.Title, r.Workspace, r.ProjectID, r.ProjectName, r.Checksum, r.OriginLabel,
		r.Conversation, r.Version, r.Author, formatOptional(r.ActivityAt), historyJSON(r.History))
	return err
}

func (s *Store) RemoteArtifacts(ctx context.Context) ([]RemoteArtifact, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT chat_key, upload_id, chunks, size, device_id, updated_at, editor, native_id, format_version, title, workspace, project_id, project_name, checksum, origin_label,
  conversation, version, author, activity_at, history
FROM remote_artifacts ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteArtifact
	for rows.Next() {
		var r RemoteArtifact
		var updated, activity, history string
		if err := rows.Scan(&r.ChatKey, &r.UploadID, &r.Chunks, &r.Size, &r.DeviceID, &updated, &r.Editor, &r.NativeID, &r.FormatVersion, &r.Title, &r.Workspace, &r.ProjectID, &r.ProjectName, &r.Checksum, &r.OriginLabel,
			&r.Conversation, &r.Version, &r.Author, &activity, &history); err != nil {
			return nil, err
		}
		r.UpdatedAt = parseTime(updated)
		if activity != "" {
			r.ActivityAt = parseTime(activity)
		}
		_ = json.Unmarshal([]byte(history), &r.History)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRemoteArtifact forgets a remote chat that no longer exists on the server.
func (s *Store) DeleteRemoteArtifact(ctx context.Context, chatKey string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM remote_artifacts WHERE chat_key = ?`, chatKey)
	return err
}

// ---- delete and export ----

// DeleteLocalChat removes a chat's captured data from LC's store: its events, search entries,
// session and captured artifact row. It never touches the editor's own copy of the chat.
// It returns the artifact payload checksum so the caller can delete the file.
func (s *Store) DeleteLocalChat(ctx context.Context, editor, nativeID string) (checksum string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT checksum FROM artifacts WHERE editor = ? AND native_id = ?`, editor, nativeID).Scan(&checksum)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	for _, q := range []string{
		`DELETE FROM events_fts WHERE session_id = ?1`,
		`DELETE FROM events WHERE session_id = ?1`,
		`DELETE FROM sessions WHERE session_id = ?1`,
	} {
		if _, err := tx.ExecContext(ctx, q, nativeID); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM artifacts WHERE editor = ? AND native_id = ?`, editor, nativeID); err != nil {
		return "", err
	}
	return checksum, tx.Commit()
}

// AllSessionsWithEvents streams every session and its events, for export.
func (s *Store) AllSessionsWithEvents(ctx context.Context, fn func(model.Session, []StoredEvent) error) error {
	sessions, err := s.Sessions(ctx, 1<<30)
	if err != nil {
		return err
	}
	for _, sess := range sessions {
		events, err := s.Events(ctx, sess.ID)
		if err != nil {
			return err
		}
		if err := fn(sess, events); err != nil {
			return err
		}
	}
	return nil
}

// Tombstone records that the user deleted a chat, so capture does not bring it back.
func (s *Store) Tombstone(ctx context.Context, editor, nativeID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO deleted_chats(editor, native_id, deleted_at) VALUES(?, ?, ?)`, editor, nativeID, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// Deleted reports whether the user deleted this chat.
func (s *Store) Deleted(ctx context.Context, editor, nativeID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deleted_chats WHERE editor = ? AND native_id = ?`, editor, nativeID).Scan(&n)
	return n > 0, err
}

func formatOptional(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func historyJSON(h []string) string {
	if len(h) == 0 {
		return "[]"
	}
	raw, _ := json.Marshal(h)
	return string(raw)
}
