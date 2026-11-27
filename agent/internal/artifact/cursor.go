package artifact

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// cursorSupported lists the composerData._v values LC has been tested against (Phase 0: Cursor 3.32.4).
var cursorSupported = map[int]bool{18: true}

// cursorPrefixes are the per-chat row families that restore needs. File-edit state
// (ofsContent, codeBlockPartialInlineDiffFates) is machine-specific and deliberately left out.
var cursorPrefixes = []string{"bubbleId:", "checkpointId:", "composerConvHeaders:"}

// CursorRef identifies one chat in Cursor's global database.
type CursorRef struct {
	ComposerID  string
	WorkspaceID string
	UpdatedAt   time.Time
	Name        string
}

// Stamp changes whenever Cursor updates the chat.
func (r CursorRef) Stamp() string { return fmt.Sprintf("%d", r.UpdatedAt.UnixMilli()) }

func openReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(3000)")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// CursorChats lists the chats in Cursor's global state database.
func CursorChats(ctx context.Context, userDir string) ([]CursorRef, error) {
	db, err := openReadOnly(filepath.Join(userDir, "globalStorage", "state.vscdb"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT composerId, COALESCE(workspaceId,''), COALESCE(lastUpdatedAt,0), COALESCE(value,'') FROM composerHeaders`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CursorRef
	for rows.Next() {
		var ref CursorRef
		var ms int64
		var raw string
		if err := rows.Scan(&ref.ComposerID, &ref.WorkspaceID, &ms, &raw); err != nil {
			return nil, err
		}
		ref.UpdatedAt = time.UnixMilli(ms)
		var h struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal([]byte(raw), &h)
		ref.Name = h.Name
		out = append(out, ref)
	}
	return out, rows.Err()
}

// ReadCursor streams one chat from a consistent snapshot. userDir is Cursor's "User" directory.
func ReadCursor(ctx context.Context, userDir, composerID string, open Open) error {
	db, err := openReadOnly(filepath.Join(userDir, "globalStorage", "state.vscdb"))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var composerRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT value FROM cursorDiskKV WHERE key = ?`, "composerData:"+composerID).Scan(&composerRaw)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var composer struct {
		V                int    `json:"_v"`
		Name             string `json:"name"`
		LastUpdatedAt    int64  `json:"lastUpdatedAt"`
		ConversationData string `json:"conversationState"`
	}
	if err := json.Unmarshal(composerRaw, &composer); err != nil {
		return fmt.Errorf("composerData %s: %w", composerID, err)
	}

	meta := Meta{
		Editor:        EditorCursor,
		NativeID:      composerID,
		FormatVersion: fmt.Sprintf("cursor-composer/%d", composer.V),
		Supported:     cursorSupported[composer.V],
		Title:         composer.Name,
		UpdatedAt:     time.UnixMilli(composer.LastUpdatedAt),
	}
	headerEntry, workspaceID, err := cursorHeader(ctx, tx, composerID)
	if err != nil {
		return err
	}
	meta.Workspace = workspaceFolder(userDir, workspaceID)

	stateRefs, err := decodeState(composer.ConversationData)
	if err != nil {
		return err
	}
	hasBubbles, err := keyRangeHasRows(ctx, tx, "bubbleId:"+composerID+":")
	if err != nil {
		return err
	}
	hasBlobs := false
	for _, ref := range stateRefs {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM cursorDiskKV WHERE key = ?`, blobKey(ref)).Scan(&one)
		if err == nil {
			hasBlobs = true
			break
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	// Placeholder chats carry a conversationState but no messages, so judge emptiness by content.
	if !hasBubbles && !hasBlobs {
		return ErrEmpty
	}

	sink, err := open(meta)
	if err != nil {
		return err
	}
	if err := sink.Add(Entry{Kind: KindKV, Key: "composerData:" + composerID, Value: composerRaw, Text: true}); err != nil {
		return err
	}
	var diag []byte
	err = tx.QueryRowContext(ctx, `SELECT value FROM cursorDiskKV WHERE key = ?`, "composerRootWriterDiagnostic:"+composerID).Scan(&diag)
	if err == nil {
		if err := sink.Add(Entry{Kind: KindKV, Key: "composerRootWriterDiagnostic:" + composerID, Value: diag, Text: true}); err != nil {
			return err
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	for _, prefix := range cursorPrefixes {
		if err := streamRange(ctx, tx, prefix+composerID+":", sink); err != nil {
			return err
		}
	}
	if headerEntry != nil {
		if err := sink.Add(*headerEntry); err != nil {
			return err
		}
	}
	return streamBlobClosure(ctx, tx, stateRefs, sink)
}

// cursorHeader returns the composerHeaders row as an entry, plus its workspace ID.
func cursorHeader(ctx context.Context, tx *sql.Tx, composerID string) (*Entry, string, error) {
	var h struct {
		WorkspaceID, Value, SubagentTypeName            sql.NullString
		CreatedAt, LastUpdatedAt, Recency, CheckpointAt sql.NullInt64
		IsArchived, IsSubagent                          sql.NullInt64
	}
	err := tx.QueryRowContext(ctx, `SELECT workspaceId, value, subagentTypeName, createdAt, lastUpdatedAt, recency, checkpointAt, isArchived, isSubagent FROM composerHeaders WHERE composerId = ?`, composerID).
		Scan(&h.WorkspaceID, &h.Value, &h.SubagentTypeName, &h.CreatedAt, &h.LastUpdatedAt, &h.Recency, &h.CheckpointAt, &h.IsArchived, &h.IsSubagent)
	if err == sql.ErrNoRows {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	raw, err := json.Marshal(map[string]any{
		"workspaceId": h.WorkspaceID.String, "value": h.Value.String, "subagentTypeName": h.SubagentTypeName.String,
		"createdAt": h.CreatedAt.Int64, "lastUpdatedAt": h.LastUpdatedAt.Int64, "recency": h.Recency.Int64,
		"checkpointAt": h.CheckpointAt.Int64, "isArchived": h.IsArchived.Int64, "isSubagent": h.IsSubagent.Int64,
	})
	if err != nil {
		return nil, "", err
	}
	return &Entry{Kind: KindComposerHeader, Key: composerID, Value: raw, Text: true}, h.WorkspaceID.String, nil
}

// decodeState returns the hashes referenced by conversationState.
func decodeState(state string) ([][]byte, error) {
	if !strings.HasPrefix(state, "~") {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(padBase64(state[1:]))
	if err != nil {
		return nil, fmt.Errorf("conversationState: %w", err)
	}
	return references(raw, 0), nil
}

func blobKey(ref []byte) string { return "agentKv:blob:" + hex.EncodeToString(ref) }

func keyRangeHasRows(ctx context.Context, tx *sql.Tx, prefix string) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM cursorDiskKV WHERE key >= ? AND key < ? LIMIT 1`, prefix, prefixEnd(prefix)).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// prefixEnd is the smallest string greater than every string with this prefix.
func prefixEnd(prefix string) string {
	return prefix[:len(prefix)-1] + string(prefix[len(prefix)-1]+1)
}

func streamRange(ctx context.Context, tx *sql.Tx, prefix string, sink Sink) error {
	rows, err := tx.QueryContext(ctx, `SELECT key, value FROM cursorDiskKV WHERE key >= ? AND key < ? ORDER BY key`, prefix, prefixEnd(prefix))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		if err := sink.Add(Entry{Kind: KindKV, Key: k, Value: v, Text: true}); err != nil {
			return err
		}
	}
	return rows.Err()
}

// streamBlobClosure emits every blob reachable from the given hashes, each once, breadth first.
func streamBlobClosure(ctx context.Context, tx *sql.Tx, seeds [][]byte, sink Sink) error {
	seen := map[string]bool{}
	queue := seeds
	for i := 0; i < len(queue); i++ {
		key := blobKey(queue[i])
		if seen[key] {
			continue
		}
		seen[key] = true
		var v []byte
		err := tx.QueryRowContext(ctx, `SELECT value FROM cursorDiskKV WHERE key = ?`, key).Scan(&v)
		if err == sql.ErrNoRows {
			continue // a 32-byte field that is not a blob reference
		}
		if err != nil {
			return err
		}
		if err := sink.Add(Entry{Kind: KindKV, Key: key, Value: v}); err != nil {
			return err
		}
		queue = append(queue, references(v, 0)...)
	}
	return nil
}

func padBase64(s string) string {
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return s
}

// workspaceFolder resolves a workspace storage hash to its folder path using workspace.json.
func workspaceFolder(userDir, workspaceID string) string {
	if workspaceID == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(userDir, "workspaceStorage", workspaceID, "workspace.json"))
	if err != nil {
		return ""
	}
	var w struct {
		Folder string `json:"folder"`
	}
	if json.Unmarshal(raw, &w) != nil || w.Folder == "" {
		return ""
	}
	u, err := url.Parse(w.Folder)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	return u.Path
}
