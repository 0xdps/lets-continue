package restore

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// ErrWorkspaceUnknown means the target folder has never been opened in this editor, so the
// editor has no storage directory for it yet. Open the folder once, close the editor, retry.
var ErrWorkspaceUnknown = errors.New("this folder has not been opened in the editor yet")

// WorkspaceDir finds the editor's storage directory for a folder by reading workspace.json in
// each workspaceStorage entry. userDir is the editor's "User" directory. It returns the
// directory's name, which is the workspace ID the editors use.
func WorkspaceDir(userDir, folder string) (string, error) {
	root := filepath.Join(userDir, "workspaceStorage")
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("%w (%v)", ErrWorkspaceUnknown, err)
	}
	want := filepath.Clean(folder)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(root, e.Name(), "workspace.json"))
		if err != nil {
			continue
		}
		var w struct {
			Folder string `json:"folder"`
		}
		if json.Unmarshal(raw, &w) != nil || w.Folder == "" {
			continue
		}
		u, err := url.Parse(w.Folder)
		if err != nil || u.Scheme != "file" {
			continue
		}
		if filepath.Clean(u.Path) == want {
			return e.Name(), nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrWorkspaceUnknown, folder)
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

// Manifest records exactly what a restore added, so Undo can reverse it.
type Manifest struct {
	ID             string    `json:"id"`
	CreatedAt      time.Time `json:"createdAt"`
	Editor         string    `json:"editor"`
	UserDir        string    `json:"userDir"`
	SourceNativeID string    `json:"sourceNativeId"`
	SourceChecksum string    `json:"sourceChecksum"`
	NewNativeID    string    `json:"newNativeId"`
	Workspace      string    `json:"workspace"`
	// Replaced is set when the restore updated an existing chat (NewNativeID) in place.
	Replaced bool `json:"replaced,omitempty"`

	// VS Code
	File    string `json:"file,omitempty"`    // session file created
	IndexDB string `json:"indexDb,omitempty"` // workspace database whose chat index gained an entry

	// Cursor
	GlobalDB string   `json:"globalDb,omitempty"`
	KVKeys   []string `json:"kvKeys,omitempty"` // rows added, excluding shared content-addressed blobs
}

func saveManifest(dir string, m *Manifest) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, m.ID+".json")
	return path, os.WriteFile(path, append(raw, '\n'), 0o600)
}

func loadManifest(dir, id string) (*Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return &m, nil
}
