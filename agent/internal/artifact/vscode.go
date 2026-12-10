package artifact

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// vscodeSupported lists the session snapshot versions LC has been tested against (Phase 0: VS Code Insiders 1.149.0).
var vscodeSupported = map[int]bool{3: true}

// VSCodeRef identifies one chat session file in a workspace's storage.
type VSCodeRef struct {
	WorkspaceHash string
	SessionID     string
	Path          string
	ModTime       time.Time
	Size          int64
}

// Stamp changes whenever VS Code appends to the session file.
func (r VSCodeRef) Stamp() string { return fmt.Sprintf("%d:%d", r.ModTime.UnixMilli(), r.Size) }

// VSCodeChats lists chat session files under a VS Code "User" directory.
func VSCodeChats(userDir string) ([]VSCodeRef, error) {
	matches, err := filepath.Glob(filepath.Join(userDir, "workspaceStorage", "*", "chatSessions", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var out []VSCodeRef
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		out = append(out, VSCodeRef{
			WorkspaceHash: filepath.Base(filepath.Dir(filepath.Dir(path))),
			SessionID:     strings.TrimSuffix(filepath.Base(path), ".jsonl"),
			Path:          path,
			ModTime:       info.ModTime(),
			Size:          info.Size(),
		})
	}
	return out, nil
}

// ReadVSCode streams one session file and its index entry. userDir is VS Code's "User" directory.
func ReadVSCode(ctx context.Context, userDir string, ref VSCodeRef, open Open) error {
	raw, err := os.ReadFile(ref.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	return ReadVSCodeFile(ctx, userDir, ref, raw, open)
}

// ReadVSCodeFile reads session bytes the caller has already loaded and adds the current index entry.
func ReadVSCodeFile(ctx context.Context, userDir string, ref VSCodeRef, raw []byte, open Open) error {
	first := raw
	if i := bytes.IndexByte(raw, '\n'); i >= 0 {
		first = raw[:i]
	}
	var snap struct {
		Kind int `json:"kind"`
		V    struct {
			Version  int             `json:"version"`
			Title    string          `json:"customTitle"`
			Requests json.RawMessage `json:"requests"`
		} `json:"v"`
	}
	if err := json.Unmarshal(first, &snap); err != nil {
		return fmt.Errorf("session %s: %w", ref.SessionID, err)
	}
	if snap.Kind != 0 {
		return fmt.Errorf("session %s: first line is not a snapshot", ref.SessionID)
	}
	noRequests := len(bytes.TrimSpace(snap.V.Requests)) <= 2 // "[]" or absent
	if noRequests && bytes.Count(raw, []byte("\n")) <= 1 {
		return ErrEmpty
	}

	meta := Meta{
		Editor:        EditorVSCode,
		NativeID:      ref.SessionID,
		FormatVersion: fmt.Sprintf("vscode-session/%d", snap.V.Version),
		Supported:     vscodeSupported[snap.V.Version],
		Title:         snap.V.Title,
		UpdatedAt:     ref.ModTime,
		Workspace:     workspaceFolder(userDir, ref.WorkspaceHash),
		Folders:       WorkspaceFolders(userDir, ref.WorkspaceHash),
	}
	index, err := vscodeIndexEntry(ctx, filepath.Join(userDir, "workspaceStorage", ref.WorkspaceHash, "state.vscdb"), ref.SessionID)
	if err != nil {
		return err
	}
	if index != nil {
		var e struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(index, &e) == nil && e.Title != "" {
			meta.Title = e.Title
		}
	}

	sink, err := open(meta)
	if err != nil {
		return err
	}
	if err := sink.Add(Entry{Kind: KindFile, Key: "chatSessions/" + ref.SessionID + ".jsonl", Value: raw, Text: true}); err != nil {
		return err
	}
	if index != nil {
		return sink.Add(Entry{Kind: KindIndex, Key: ref.SessionID, Value: index, Text: true})
	}
	return nil
}

// vscodeIndexEntry returns the chat.ChatSessionStore.index entry for a session, or nil if absent.
func vscodeIndexEntry(ctx context.Context, dbPath, sessionID string) (json.RawMessage, error) {
	db, err := openReadOnly(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer db.Close()
	var v []byte
	err = db.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = 'chat.ChatSessionStore.index'`).Scan(&v)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var index struct {
		Entries map[string]json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(v, &index); err != nil {
		return nil, fmt.Errorf("chat session index: %w", err)
	}
	return index.Entries[sessionID], nil
}
