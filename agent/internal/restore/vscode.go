package restore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
)

const vscodeIndexKey = "chat.ChatSessionStore.index"

func restoreVSCode(ctx context.Context, r *artifact.Reader, o Options, m *Manifest, wsID string, now time.Time) (string, error) {
	var file, index []byte
	for {
		e, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch e.Kind {
		case artifact.KindFile:
			file = e.Value
		case artifact.KindIndex:
			index = e.Value
		}
	}
	if file == nil {
		return "", errors.New("the artifact has no session file")
	}
	oldID := r.Meta().NativeID
	data := bytes.ReplaceAll(file, []byte(oldID), []byte(m.NewNativeID))
	first := data
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		first = data[:i]
	}
	var snap struct {
		Kind int `json:"kind"`
		V    struct {
			SessionID  string `json:"sessionId"`
			Title      string `json:"customTitle"`
			CreationMs int64  `json:"creationDate"`
		} `json:"v"`
	}
	if err := json.Unmarshal(first, &snap); err != nil || snap.Kind != 0 {
		return "", errors.New("the session file does not start with a snapshot")
	}

	wsDir := filepath.Join(o.Target.UserDir, "workspaceStorage", wsID)
	sessionsDir := filepath.Join(wsDir, "chatSessions")
	path := filepath.Join(sessionsDir, m.NewNativeID+".jsonl")
	var previous []byte
	var previousInfo os.FileInfo
	mode := os.FileMode(0o644)
	if o.ReplaceID != "" {
		ref, err := findVSCodeSession(o.Target.UserDir, o.ReplaceID)
		if err != nil {
			return "", err
		}
		path = ref.Path
		wsDir = filepath.Dir(filepath.Dir(path))
		previousInfo, err = os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrLocalChatDeleted
		}
		if err != nil {
			return "", err
		}
		mode = previousInfo.Mode().Perm()
		previous, err = os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrLocalChatDeleted
		}
		if err != nil {
			return "", err
		}
		if err := compareLocalChat(o.ReplaceChecksum, func(open artifact.Open) error {
			return artifact.ReadVSCodeFile(ctx, o.Target.UserDir, ref, previous, open)
		}); err != nil {
			return "", err
		}
	} else if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		return "", err
	}
	m.File = path
	m.IndexDB = filepath.Join(wsDir, "state.vscdb")
	// Record the paths before writing, so undo can find what was added.
	if _, err := saveManifest(o.RestoresDir, m); err != nil {
		return "", err
	}
	if err := requireClosed(o.Target); err != nil {
		return "", err
	}
	if previousInfo != nil {
		current, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrLocalChatDeleted
		}
		if err != nil {
			return "", err
		}
		if !os.SameFile(previousInfo, current) || previousInfo.Size() != current.Size() || !previousInfo.ModTime().Equal(current.ModTime()) {
			return "", errLocalChatChanged
		}
	}
	if err := writeFileAtomic(path, data, mode); err != nil {
		return "", err
	}

	title, err := addVSCodeIndexEntry(ctx, m.IndexDB, m.NewNativeID, index, snap.V.Title, snap.V.CreationMs, now)
	if err != nil {
		if previous != nil {
			if rollbackErr := writeFileAtomic(path, previous, mode); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("restore the previous session file: %w", rollbackErr))
			}
		} else if removeErr := os.Remove(path); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
		return "", err
	}
	return title, nil
}

func findVSCodeSession(userDir, id string) (artifact.VSCodeRef, error) {
	refs, err := artifact.VSCodeChats(userDir)
	if err != nil {
		return artifact.VSCodeRef{}, err
	}
	var found artifact.VSCodeRef
	for _, ref := range refs {
		if ref.SessionID != id {
			continue
		}
		if found.Path != "" {
			return artifact.VSCodeRef{}, errors.New("the local chat is in more than one workspace; its files were left alone")
		}
		found = ref
	}
	if found.Path == "" {
		return artifact.VSCodeRef{}, ErrLocalChatDeleted
	}
	return found, nil
}

// addVSCodeIndexEntry adds the session to the workspace's chat index, leaving every other entry alone.
func addVSCodeIndexEntry(ctx context.Context, dbPath, newID string, source []byte, fallbackTitle string, createdMs int64, now time.Time) (string, error) {
	entry := map[string]any{}
	if source != nil {
		dec := json.NewDecoder(bytes.NewReader(source))
		dec.UseNumber()
		if err := dec.Decode(&entry); err != nil {
			return "", fmt.Errorf("index entry: %w", err)
		}
	} else {
		nowMs := now.UnixMilli()
		if createdMs == 0 {
			createdMs = nowMs
		}
		title := fallbackTitle
		if title == "" {
			title = "Restored chat"
		}
		entry = map[string]any{
			"title": title, "lastMessageDate": nowMs, "timing": map[string]any{"created": createdMs},
			"initialLocation": "panel", "hasPendingEdits": false, "isEmpty": false, "isExternal": false,
			"lastResponseState": 1, "permissionLevel": "default",
		}
	}
	entry["sessionId"] = newID
	title, _ := entry["title"].(string)

	db, err := openRW(dbPath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	outer := map[string]json.RawMessage{"version": json.RawMessage("1")}
	entries := map[string]json.RawMessage{}
	var current []byte
	err = tx.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = ?`, vscodeIndexKey).Scan(&current)
	switch {
	case err == sql.ErrNoRows:
	case err != nil:
		return "", err
	default:
		if err := json.Unmarshal(current, &outer); err != nil {
			return "", fmt.Errorf("chat session index: %w", err)
		}
		if raw, ok := outer["entries"]; ok {
			if err := json.Unmarshal(raw, &entries); err != nil {
				return "", fmt.Errorf("chat session index entries: %w", err)
			}
		}
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	entries[newID] = raw
	if outer["entries"], err = json.Marshal(entries); err != nil {
		return "", err
	}
	updated, err := json.Marshal(outer)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO ItemTable(key, value) VALUES(?, ?)`, vscodeIndexKey, string(updated)); err != nil {
		return "", err
	}
	return title, tx.Commit()
}

// removeVSCodeSession deletes a chat's session file and index entry from every workspace.
func removeVSCodeSession(ctx context.Context, userDir, id string) error {
	if id == "" || strings.ContainsAny(id, "/\\*?[") {
		return fmt.Errorf("unexpected chat id %q", id)
	}
	files, err := filepath.Glob(filepath.Join(userDir, "workspaceStorage", "*", "chatSessions", id+".json*"))
	if err != nil {
		return err
	}
	for _, f := range files {
		wsDir := filepath.Dir(filepath.Dir(f))
		if err := removeIndexEntry(ctx, filepath.Join(wsDir, "state.vscdb"), id); err != nil {
			return err
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func undoVSCode(ctx context.Context, m *Manifest) error {
	if m.File != "" {
		if err := os.Remove(m.File); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if m.IndexDB == "" {
		return nil
	}
	return removeIndexEntry(ctx, m.IndexDB, m.NewNativeID)
}

// removeIndexEntry takes one session out of a workspace's chat index, leaving the others.
func removeIndexEntry(ctx context.Context, dbPath, id string) error {
	db, err := openRW(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current []byte
	err = tx.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = ?`, vscodeIndexKey).Scan(&current)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	outer := map[string]json.RawMessage{}
	if err := json.Unmarshal(current, &outer); err != nil {
		return err
	}
	entries := map[string]json.RawMessage{}
	if raw, ok := outer["entries"]; ok {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return err
		}
	}
	delete(entries, id)
	if outer["entries"], err = json.Marshal(entries); err != nil {
		return err
	}
	updated, err := json.Marshal(outer)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO ItemTable(key, value) VALUES(?, ?)`, vscodeIndexKey, string(updated)); err != nil {
		return err
	}
	return tx.Commit()
}

// writeFileAtomic writes via a temp file and rename so a reader never sees a partial file.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lc-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
