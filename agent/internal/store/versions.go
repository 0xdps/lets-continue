package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// A conversation is one chat as the person sees it, across machines. Each machine holds its own
// copy under its own native id (a restore always gets a fresh id), and copies of the same
// conversation share a conversation id.
//
// Every change to a copy gets a version "n@device": the next number, made on that device. A copy
// keeps the recent versions it has been through (its history), like commits. Comparing two copies
// then works like git: if mine is in their history they continued from me (fast-forward); if theirs
// is in mine I am ahead; otherwise both changed and they diverged.
type ChatVersion struct {
	Conversation string
	Version      int
	Author       string
	// History lists recent versions, oldest first, ending with the current one.
	History []string
	// PendingApply is set when another machine's copy was just written into this chat. The next
	// capture records that copy and is not a change made here.
	PendingApply bool
}

// historyLimit bounds how far back two copies can be compared. Older divergence reads as a conflict,
// which keeps both copies, so the limit can never lose a message.
const historyLimit = 64

// ID is the version's name, "n@device".
func (v ChatVersion) ID() string { return fmt.Sprintf("%d@%s", v.Version, v.Author) }

// Same reports whether two copies hold the same version.
func (v ChatVersion) Same(o ChatVersion) bool { return v.Version == o.Version && v.Author == o.Author }

// Descends reports whether v continued from o: o's version is in v's history.
func (v ChatVersion) Descends(o ChatVersion) bool { return slices.Contains(v.History, o.ID()) }

func (v ChatVersion) next(author string) ChatVersion {
	v.Version++
	v.Author = author
	v.History = append(slices.Clone(v.History), v.ID())
	if len(v.History) > historyLimit {
		v.History = v.History[len(v.History)-historyLimit:]
	}
	return v
}

// OwnConversation is the conversation id of a chat that started on this machine.
func OwnConversation(editor, nativeID string) string { return editor + ":" + nativeID }

// first is the version of a chat seen for the first time.
func first(editor, nativeID, author string) ChatVersion {
	v := ChatVersion{Conversation: OwnConversation(editor, nativeID), Version: 1, Author: author}
	v.History = []string{v.ID()}
	return v
}

func scanVersion(scan func(...any) error) (ChatVersion, error) {
	var v ChatVersion
	var history string
	var pending int
	if err := scan(&v.Conversation, &v.Version, &v.Author, &history, &pending); err != nil {
		return v, err
	}
	v.PendingApply = pending != 0
	if err := json.Unmarshal([]byte(history), &v.History); err != nil || len(v.History) == 0 {
		v.History = []string{v.ID()}
	}
	return v, nil
}

// ChatVersions returns every local chat's version, keyed by editor + "/" + native id.
func (s *Store) ChatVersions(ctx context.Context) (map[string]ChatVersion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT editor, native_id, conversation, version, author, history, pending_apply FROM chat_versions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ChatVersion{}
	for rows.Next() {
		var editor, id string
		v, err := scanVersion(func(dest ...any) error { return rows.Scan(append([]any{&editor, &id}, dest...)...) })
		if err != nil {
			return nil, err
		}
		out[editor+"/"+id] = v
	}
	return out, rows.Err()
}

// ChatVersionOf returns one chat's version. A chat captured before versions existed reads as its
// own conversation at version 1, made here.
func (s *Store) ChatVersionOf(ctx context.Context, editor, nativeID string) (ChatVersion, error) {
	row := s.db.QueryRowContext(ctx, `SELECT conversation, version, author, history, pending_apply FROM chat_versions WHERE editor = ? AND native_id = ?`, editor, nativeID)
	v, err := scanVersion(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return first(editor, nativeID, s.deviceID), nil
	}
	return v, err
}

// VersionOrDefault is ChatVersionOf over a map from ChatVersions.
func (s *Store) VersionOrDefault(all map[string]ChatVersion, editor, nativeID string) ChatVersion {
	if v, ok := all[editor+"/"+nativeID]; ok {
		return v
	}
	return first(editor, nativeID, s.deviceID)
}

// SetChatVersion records a chat's place in its conversation, for example after another machine's
// copy was written into it.
func (s *Store) SetChatVersion(ctx context.Context, editor, nativeID string, v ChatVersion) error {
	return putVersion(ctx, s.db, editor, nativeID, v)
}

// RecordRestoredVersion assigns the incoming version and, on a conflict, splits off the local copy
// in the same transaction so a sync can see both conversations.
func (s *Store) RecordRestoredVersion(ctx context.Context, editor, nativeID string, v ChatVersion, detachID string) error {
	if detachID == "" {
		return s.SetChatVersion(ctx, editor, nativeID, v)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	row := tx.QueryRowContext(ctx, `SELECT conversation, version, author, history, pending_apply FROM chat_versions WHERE editor = ? AND native_id = ?`, editor, detachID)
	local, err := scanVersion(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		local = first(editor, detachID, s.deviceID)
	} else if err != nil {
		return err
	}
	local.Conversation = OwnConversation(editor, detachID)
	if local.Conversation == v.Conversation {
		// The original chat already owns this ID. Give its fork a name of its own.
		local.Conversation += ":fork:" + nativeID
	}
	if err := putVersion(ctx, tx, editor, detachID, local); err != nil {
		return err
	}
	if err := putVersion(ctx, tx, editor, nativeID, v); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET uploaded_checksum = '' WHERE editor = ? AND native_id = ?`, editor, detachID); err != nil {
		return err
	}
	return tx.Commit()
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func putVersion(ctx context.Context, db execer, editor, nativeID string, v ChatVersion) error {
	if len(v.History) == 0 {
		v.History = []string{v.ID()}
	}
	history, err := json.Marshal(v.History)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO chat_versions(editor, native_id, conversation, version, author, history, pending_apply) VALUES(?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(editor, native_id) DO UPDATE SET conversation = excluded.conversation, version = excluded.version, author = excluded.author,
  history = excluded.history, pending_apply = excluded.pending_apply`,
		editor, nativeID, v.Conversation, v.Version, v.Author, string(history), boolInt(v.PendingApply))
	return err
}

// noteChange is called when a capture finds new content for a chat: a change made here is a new
// version, unless the content is another machine's copy that was just written in.
func noteChange(ctx context.Context, tx *sql.Tx, editor, nativeID, deviceID string) error {
	row := tx.QueryRowContext(ctx, `SELECT conversation, version, author, history, pending_apply FROM chat_versions WHERE editor = ? AND native_id = ?`, editor, nativeID)
	v, err := scanVersion(row.Scan)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return putVersion(ctx, tx, editor, nativeID, first(editor, nativeID, deviceID))
	case err != nil:
		return err
	case v.PendingApply:
		v.PendingApply = false
		return putVersion(ctx, tx, editor, nativeID, v)
	}
	return putVersion(ctx, tx, editor, nativeID, v.next(deviceID))
}

// TombstoneConversation records that the person deleted a conversation, so copies on other
// machines are not brought back.
func (s *Store) TombstoneConversation(ctx context.Context, conversation string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO deleted_conversations(conversation, deleted_at) VALUES(?, ?)`, conversation, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// ConversationDeleted checks the local tombstone again before a queued restore writes.
func (s *Store) ConversationDeleted(ctx context.Context, conversation string) (bool, error) {
	var deleted bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deleted_conversations WHERE conversation = ?)`, conversation).Scan(&deleted)
	return deleted, err
}

// DeletedConversations returns the conversations the person deleted here.
func (s *Store) DeletedConversations(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT conversation FROM deleted_conversations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out[c] = true
	}
	return out, rows.Err()
}
