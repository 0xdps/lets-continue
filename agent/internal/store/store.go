package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/model"
	_ "modernc.org/sqlite"
)

// Record is a normalized event plus the upload policy decided at ingest.
type Record struct {
	ProjectID      string
	Event          model.Event
	UploadState    string
	ScanCategories []string
}

// Status is the local capture summary.
type Status struct {
	Projects     int
	Sessions     int
	Capturing    int
	Idle         int
	Paused       int
	Finalized    int
	Events       int
	Blocked      int
	LocalOnly    int
	PendingSpool int
	LastEventAt  *time.Time
}

type Store struct {
	db       *sql.DB
	deviceID string
}

// Open opens the database, creating or upgrading it. deviceID identifies this machine and is
// stamped on every event it captures.
func Open(path, deviceID string) (*Store, error) {
	if deviceID == "" {
		return nil, errors.New("store: a device id is required")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, deviceID: deviceID}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	}
	for _, stmt := range pragmas {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	for _, stmt := range schemaStatements {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return s.migrateColumns()
}

// migrateColumns brings a database created by an earlier version up to date. The vault column
// is gone (privacy is per project now) and chats gained a project.
func (s *Store) migrateColumns() error {
	has := func(table, column string) (bool, error) {
		rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return false, err
			}
			if name == column {
				return true, nil
			}
		}
		return false, rows.Err()
	}
	steps := []struct{ table, column, ddl string }{
		{"sessions", "project_id", `ALTER TABLE sessions ADD COLUMN project_id TEXT NOT NULL DEFAULT ''`},
		{"artifacts", "project_id", `ALTER TABLE artifacts ADD COLUMN project_id TEXT NOT NULL DEFAULT ''`},
		{"sessions", "origin_device_id", `ALTER TABLE sessions ADD COLUMN origin_device_id TEXT NOT NULL DEFAULT ''`},
		{"events", "device_id", `ALTER TABLE events ADD COLUMN device_id TEXT NOT NULL DEFAULT ''`},
		{"events", "uploaded_at", `ALTER TABLE events ADD COLUMN uploaded_at TEXT`},
		{"artifacts", "uploaded_checksum", `ALTER TABLE artifacts ADD COLUMN uploaded_checksum TEXT NOT NULL DEFAULT ''`},
		{"remote_artifacts", "conversation", `ALTER TABLE remote_artifacts ADD COLUMN conversation TEXT NOT NULL DEFAULT ''`},
		{"remote_artifacts", "version", `ALTER TABLE remote_artifacts ADD COLUMN version INTEGER NOT NULL DEFAULT 0`},
		{"remote_artifacts", "author", `ALTER TABLE remote_artifacts ADD COLUMN author TEXT NOT NULL DEFAULT ''`},
		{"remote_artifacts", "activity_at", `ALTER TABLE remote_artifacts ADD COLUMN activity_at TEXT NOT NULL DEFAULT ''`},
		{"remote_artifacts", "history", `ALTER TABLE remote_artifacts ADD COLUMN history TEXT NOT NULL DEFAULT '[]'`},
	}
	for _, st := range steps {
		ok, err := has(st.table, st.column)
		if err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
		if !ok {
			if _, err := s.db.Exec(st.ddl); err != nil {
				return fmt.Errorf("migrate: %w", err)
			}
		}
	}
	// Everything captured before devices existed came from this machine.
	for _, q := range []string{
		`UPDATE events SET device_id = ? WHERE device_id = ''`,
		`UPDATE sessions SET origin_device_id = ? WHERE origin_device_id = ''`,
	} {
		if _, err := s.db.Exec(q, s.deviceID); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// Sequence numbers are per device now, so two machines can number the same chat independently.
	for _, q := range []string{
		`DROP INDEX IF EXISTS events_session_seq`,
		`CREATE UNIQUE INDEX IF NOT EXISTS events_session_device_seq ON events(session_id, device_id, sequence)`,
		`UPDATE sessions SET status = 'finalized' WHERE status = 'finalized_local'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if ok, err := has("sessions", "vault"); err != nil {
		return fmt.Errorf("migrate: %w", err)
	} else if ok {
		if _, err := s.db.Exec(`ALTER TABLE sessions DROP COLUMN vault`); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS sessions (
  session_id TEXT PRIMARY KEY,
  source_ide TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  origin_device_id TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  workspace TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  started_at TEXT,
  last_event_at TEXT,
  finalized_at TEXT,
  completion_reason TEXT NOT NULL DEFAULT '',
  capability_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
)`,
	`CREATE TABLE IF NOT EXISTS events (
  event_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  device_id TEXT NOT NULL DEFAULT '',
  sequence INTEGER NOT NULL,
  occurred_at TEXT NOT NULL,
  actor TEXT NOT NULL,
  kind TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  metadata_json TEXT NOT NULL DEFAULT '{}',
  payload_hash TEXT NOT NULL,
  upload_state TEXT NOT NULL,
  scan_json TEXT NOT NULL DEFAULT '[]',
  spool_id TEXT NOT NULL,
  FOREIGN KEY(session_id) REFERENCES sessions(session_id)
)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS events_session_hash ON events(session_id, payload_hash)`,
	`CREATE INDEX IF NOT EXISTS events_session_time ON events(session_id, occurred_at)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
  event_id UNINDEXED,
  session_id UNINDEXED,
  text,
  tokenize = 'unicode61'
)`,
	`CREATE TABLE IF NOT EXISTS artifacts (
  editor TEXT NOT NULL,
  native_id TEXT NOT NULL,
  format_version TEXT NOT NULL,
  supported INTEGER NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  workspace TEXT NOT NULL DEFAULT '',
  source_stamp TEXT NOT NULL,
  checksum TEXT NOT NULL,
  size INTEGER NOT NULL,
  upload_state TEXT NOT NULL,
  scan_json TEXT NOT NULL DEFAULT '[]',
  source_updated_at TEXT,
  captured_at TEXT NOT NULL,
  PRIMARY KEY (editor, native_id)
)`,
	`CREATE TABLE IF NOT EXISTS projects (
  project_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  repo TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL,
  first_seen_at TEXT NOT NULL
)`,
	`CREATE TABLE IF NOT EXISTS deleted_chats (
  editor TEXT NOT NULL,
  native_id TEXT NOT NULL,
  deleted_at TEXT NOT NULL,
  PRIMARY KEY (editor, native_id)
)`,
	`CREATE TABLE IF NOT EXISTS sync_state (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
)`,
	`CREATE TABLE IF NOT EXISTS remote_artifacts (
  chat_key TEXT PRIMARY KEY,
  upload_id TEXT NOT NULL,
  chunks INTEGER NOT NULL,
  size INTEGER NOT NULL,
  device_id TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  editor TEXT NOT NULL,
  native_id TEXT NOT NULL,
  format_version TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  workspace TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  project_name TEXT NOT NULL DEFAULT '',
  checksum TEXT NOT NULL,
  origin_label TEXT NOT NULL DEFAULT ''
)`,
	`CREATE TABLE IF NOT EXISTS chat_versions (
  editor TEXT NOT NULL,
  native_id TEXT NOT NULL,
  conversation TEXT NOT NULL,
  version INTEGER NOT NULL,
  author TEXT NOT NULL,
  history TEXT NOT NULL DEFAULT '[]',
  pending_apply INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (editor, native_id)
)`,
	`CREATE INDEX IF NOT EXISTS chat_versions_conversation ON chat_versions (conversation)`,
	`CREATE TABLE IF NOT EXISTS deleted_conversations (
  conversation TEXT PRIMARY KEY,
  deleted_at TEXT NOT NULL
)`,
	`CREATE TABLE IF NOT EXISTS spool_receipts (
  spool_id TEXT PRIMARY KEY,
  ingested_at TEXT NOT NULL
)`,
}

// Seen reports whether this spool delivery was already committed.
func (s *Store) Seen(ctx context.Context, spoolID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM spool_receipts WHERE spool_id = ?`, spoolID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Ingest commits one spool delivery. A second call with the same spool id does nothing.
func (s *Store) Ingest(ctx context.Context, spoolID string, records []Record) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var existing int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM spool_receipts WHERE spool_id = ?`, spoolID).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	now := time.Now().UTC()
	for _, rec := range records {
		if err := insertRecord(ctx, tx, s.deviceID, spoolID, rec, now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO spool_receipts(spool_id, ingested_at) VALUES(?, ?)`, spoolID, now.Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

func insertRecord(ctx context.Context, tx *sql.Tx, deviceID, spoolID string, rec Record, now time.Time) error {
	ev := rec.Event
	if ev.SessionID == "" {
		return fmt.Errorf("event missing session id")
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = now
	}
	if ev.Metadata == nil {
		ev.Metadata = map[string]any{}
	}
	var gone int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM deleted_chats WHERE native_id = ?`, ev.SessionID).Scan(&gone); err == nil {
		return nil // the user deleted this chat; later events must not bring it back
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	hash := payloadHash(ev)
	idSum := sha256.Sum256([]byte(ev.SessionID + "\n" + hash))
	eventID := hex.EncodeToString(idSum[:])
	var dup int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM events WHERE session_id = ? AND payload_hash = ?`, ev.SessionID, hash).Scan(&dup)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	session, err := loadSession(ctx, tx, ev.SessionID)
	if err != nil {
		return err
	}
	if session == nil {
		session = &model.Session{
			ID:             ev.SessionID,
			SourceIDE:      ev.SourceIDE,
			ProjectID:      rec.ProjectID,
			OriginDeviceID: deviceID,
			Workspace:      ev.Workspace,
			Status:         model.StatusCapturing,
			StartedAt:      ev.OccurredAt,
		}
	}
	if session.Workspace == "" {
		session.Workspace = ev.Workspace
	}
	if session.ProjectID == "" {
		session.ProjectID = rec.ProjectID
	}
	if session.SourceIDE == "" {
		session.SourceIDE = ev.SourceIDE
	}
	session.Status = nextStatus(session.Status, ev.Signal)
	session.Capability = session.Capability.Merge(ev.Capability)
	session.LastEventAt = ev.OccurredAt
	if ev.Signal == model.SignalFinalize {
		t := ev.OccurredAt
		session.FinalizedAt = &t
		if reason, _ := ev.Metadata["reason"].(string); reason != "" {
			session.CompletionReason = reason
		}
	}
	if ev.Signal == model.SignalStart && session.Status == model.StatusCapturing {
		session.FinalizedAt = nil
		session.CompletionReason = ""
	}
	if session.Title == "" && ev.Kind == model.KindPrompt {
		session.Title = titleOf(ev.Text)
	}

	if err := saveSession(ctx, tx, session, now); err != nil {
		return err
	}

	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence), 0) + 1 FROM events WHERE session_id = ? AND device_id = ?`, ev.SessionID, deviceID).Scan(&seq); err != nil {
		return err
	}
	meta, err := json.Marshal(ev.Metadata)
	if err != nil {
		return err
	}
	scanRaw, err := json.Marshal(rec.ScanCategories)
	if err != nil {
		return err
	}
	upload := rec.UploadState
	if upload == "" {
		upload = model.UploadEligible
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO events(event_id, session_id, device_id, sequence, occurred_at, actor, kind, text, metadata_json, payload_hash, upload_state, scan_json, spool_id)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		eventID, ev.SessionID, deviceID, seq, ev.OccurredAt.UTC().Format(time.RFC3339Nano), ev.Actor, ev.Kind, ev.Text, string(meta), hash, upload, string(scanRaw), spoolID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(ev.Text) != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO events_fts(event_id, session_id, text) VALUES(?, ?, ?)`, eventID, ev.SessionID, ev.Text); err != nil {
			return err
		}
	}
	return nil
}

func nextStatus(current, signal string) string {
	switch signal {
	case model.SignalFinalize:
		return model.StatusFinalized
	case model.SignalPause:
		if current == model.StatusFinalized {
			return current
		}
		return model.StatusPaused
	case model.SignalStart:
		return model.StatusCapturing
	default:
		// Any other event means the chat is in use again, unless it has ended.
		if current == "" || current == model.StatusIdle || current == model.StatusPaused {
			return model.StatusCapturing
		}
		return current
	}
}

// MarkIdle moves chats that have been quiet since before the cutoff from capturing to idle.
// It never touches paused or finalized chats, and any new event wakes an idle chat.
func (s *Store) MarkIdle(ctx context.Context, quietSince time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE sessions SET status = ?, updated_at = ?
WHERE status = ? AND COALESCE(last_event_at, created_at) < ?`,
		model.StatusIdle, time.Now().UTC().Format(time.RFC3339Nano), model.StatusCapturing, quietSince.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func loadSession(ctx context.Context, tx *sql.Tx, id string) (*model.Session, error) {
	var (
		s          model.Session
		started    sql.NullString
		last       sql.NullString
		finalized  sql.NullString
		capability string
	)
	err := tx.QueryRowContext(ctx, `
SELECT session_id, source_ide, project_id, origin_device_id, title, workspace, status, started_at, last_event_at, finalized_at, completion_reason, capability_json
FROM sessions WHERE session_id = ?`, id).Scan(
		&s.ID, &s.SourceIDE, &s.ProjectID, &s.OriginDeviceID, &s.Title, &s.Workspace, &s.Status, &started, &last, &finalized, &s.CompletionReason, &capability,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.StartedAt = parseTime(started.String)
	s.LastEventAt = parseTime(last.String)
	if finalized.Valid && finalized.String != "" {
		t := parseTime(finalized.String)
		s.FinalizedAt = &t
	}
	_ = json.Unmarshal([]byte(capability), &s.Capability)
	return &s, nil
}

func saveSession(ctx context.Context, tx *sql.Tx, s *model.Session, now time.Time) error {
	capRaw, err := json.Marshal(s.Capability)
	if err != nil {
		return err
	}
	var finalized any
	if s.FinalizedAt != nil {
		finalized = s.FinalizedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO sessions(session_id, source_ide, project_id, origin_device_id, title, workspace, status, started_at, last_event_at, finalized_at, completion_reason, capability_json, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(session_id) DO UPDATE SET
  source_ide = excluded.source_ide,
  project_id = CASE WHEN sessions.project_id = '' THEN excluded.project_id ELSE sessions.project_id END,
  title = excluded.title,
  workspace = CASE WHEN sessions.workspace = '' THEN excluded.workspace ELSE sessions.workspace END,
  status = excluded.status,
  started_at = excluded.started_at,
  last_event_at = excluded.last_event_at,
  finalized_at = excluded.finalized_at,
  completion_reason = excluded.completion_reason,
  capability_json = excluded.capability_json,
  updated_at = excluded.updated_at`,
		s.ID, s.SourceIDE, s.ProjectID, s.OriginDeviceID, s.Title, s.Workspace, s.Status,
		formatTime(s.StartedAt), formatTime(s.LastEventAt), finalized, s.CompletionReason, string(capRaw),
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	return err
}

// Finalize marks a session finalized by an explicit user action.
func (s *Store) Finalize(ctx context.Context, sessionID, reason string) error {
	if reason == "" {
		reason = "user"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
UPDATE sessions SET status = ?, completion_reason = ?, finalized_at = ?, updated_at = ? WHERE session_id = ?`,
		model.StatusFinalized, reason, now, now, sessionID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("session %s not found", sessionID)
	}
	return nil
}

func (s *Store) Status(ctx context.Context) (Status, error) {
	var out Status
	err := s.db.QueryRowContext(ctx, `
SELECT
  COUNT(*),
  COALESCE(SUM(CASE WHEN status = 'capturing' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN status = 'idle' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN status = 'paused' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN status = 'finalized' THEN 1 ELSE 0 END), 0)
FROM sessions`).Scan(&out.Sessions, &out.Capturing, &out.Idle, &out.Paused, &out.Finalized)
	if err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects`).Scan(&out.Projects); err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&out.Events); err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE upload_state = ?`, model.UploadBlocked).Scan(&out.Blocked); err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE upload_state = ?`, model.UploadLocalOnly).Scan(&out.LocalOnly); err != nil {
		return out, err
	}
	var last sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(last_event_at) FROM sessions`).Scan(&last); err != nil {
		return out, err
	}
	if last.Valid && last.String != "" {
		t := parseTime(last.String)
		out.LastEventAt = &t
	}
	return out, nil
}

func (s *Store) Sessions(ctx context.Context, limit int) ([]model.Session, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT s.session_id, s.source_ide, s.project_id, s.origin_device_id, COALESCE(p.name, ''), s.title, s.workspace, s.status, s.started_at, s.last_event_at, s.finalized_at, s.completion_reason, s.capability_json,
  (SELECT COUNT(*) FROM events e WHERE e.session_id = s.session_id)
FROM sessions s LEFT JOIN projects p ON p.project_id = s.project_id
ORDER BY COALESCE(s.last_event_at, s.created_at) DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Session
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSession(rows rowScanner) (model.Session, error) {
	var (
		s          model.Session
		started    sql.NullString
		last       sql.NullString
		finalized  sql.NullString
		capability string
	)
	err := rows.Scan(&s.ID, &s.SourceIDE, &s.ProjectID, &s.OriginDeviceID, &s.ProjectName, &s.Title, &s.Workspace, &s.Status, &started, &last, &finalized, &s.CompletionReason, &capability, &s.EventCount)
	if err != nil {
		return s, err
	}
	s.StartedAt = parseTime(started.String)
	s.LastEventAt = parseTime(last.String)
	if finalized.Valid && finalized.String != "" {
		t := parseTime(finalized.String)
		s.FinalizedAt = &t
	}
	_ = json.Unmarshal([]byte(capability), &s.Capability)
	return s, nil
}

// StoredEvent is an event row for display.
type StoredEvent struct {
	ID          string
	Sequence    int
	OccurredAt  time.Time
	Actor       string
	Kind        string
	Text        string
	UploadState string
	DeviceID    string
}

func (s *Store) Events(ctx context.Context, sessionID string) ([]StoredEvent, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT event_id, sequence, occurred_at, actor, kind, text, upload_state, device_id
FROM events WHERE session_id = ? ORDER BY occurred_at, device_id, sequence`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredEvent
	for rows.Next() {
		var ev StoredEvent
		var occurred string
		if err := rows.Scan(&ev.ID, &ev.Sequence, &occurred, &ev.Actor, &ev.Kind, &ev.Text, &ev.UploadState, &ev.DeviceID); err != nil {
			return nil, err
		}
		ev.OccurredAt = parseTime(occurred)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) HasText(ctx context.Context, sessionID, actor, kind, text string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
SELECT 1 FROM events WHERE session_id = ? AND actor = ? AND kind = ? AND text = ? LIMIT 1`,
		sessionID, actor, kind, text).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) Search(ctx context.Context, query string, limit int) ([]model.Hit, error) {
	if limit <= 0 {
		limit = 20
	}
	match := ftsQuery(query)
	if match == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT e.event_id, e.session_id, s.source_ide, s.title, e.actor, e.kind, e.text, e.occurred_at
FROM events_fts
JOIN events e ON e.event_id = events_fts.event_id
JOIN sessions s ON s.session_id = e.session_id
WHERE events_fts MATCH ?
ORDER BY e.occurred_at DESC
LIMIT ?`, match, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Hit
	for rows.Next() {
		var hit model.Hit
		var occurred, text string
		if err := rows.Scan(&hit.EventID, &hit.SessionID, &hit.SourceIDE, &hit.Title, &hit.Actor, &hit.Kind, &text, &occurred); err != nil {
			return nil, err
		}
		hit.Excerpt = excerpt(text, 180)
		hit.Occurred = parseTime(occurred)
		out = append(out, hit)
	}
	return out, rows.Err()
}

func payloadHash(ev model.Event) string {
	spoolID, _ := ev.Metadata["spoolId"].(string)
	sum := sha256.Sum256([]byte(ev.Actor + "\n" + ev.Kind + "\n" + ev.GenerationID + "\n" + spoolID + "\n" + ev.Text))
	return hex.EncodeToString(sum[:])
}

func titleOf(text string) string {
	line := strings.TrimSpace(strings.Split(text, "\n")[0])
	if len(line) > 80 {
		line = line[:80]
	}
	return line
}

func excerpt(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= n {
		return text
	}
	return text[:n] + "…"
}

func ftsQuery(q string) string {
	var parts []string
	for _, field := range strings.Fields(q) {
		field = strings.Trim(field, `"'*:()`)
		if field == "" {
			continue
		}
		parts = append(parts, `"`+strings.ReplaceAll(field, `"`, "")+`"`)
	}
	return strings.Join(parts, " AND ")
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t
	}
	return time.Time{}
}

func formatTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}
