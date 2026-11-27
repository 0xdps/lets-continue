package artifact

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pbVarint(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			out = append(out, b|0x80)
			continue
		}
		return append(out, b)
	}
}

func pbBytes(field int, data []byte) []byte {
	out := pbVarint(uint64(field<<3 | 2))
	out = append(out, pbVarint(uint64(len(data)))...)
	return append(out, data...)
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func hashOf(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

// newCursorUserDir builds a Cursor "User" directory holding one synthetic chat and one unrelated chat.
func newCursorUserDir(t *testing.T, version int) (userDir, composerID string, blobKeys []string) {
	t.Helper()
	userDir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(userDir, "globalStorage"), 0o755); err != nil {
		t.Fatal(err)
	}
	wsDir := filepath.Join(userDir, "workspaceStorage", "ws123")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "workspace.json"), []byte(`{"folder":"file:///tmp/project"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(userDir, "globalStorage", "state.vscdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec(t, db, `CREATE TABLE cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`)
	mustExec(t, db, `CREATE TABLE composerHeaders (composerId TEXT PRIMARY KEY, workspaceId TEXT, createdAt INTEGER, lastUpdatedAt INTEGER, isArchived INTEGER, isSubagent INTEGER, recency INTEGER, checkpointAt INTEGER, value TEXT, subagentTypeName TEXT)`)

	composerID = "aaaaaaaa-0000-4000-8000-000000000001"
	other := "aaaaaaaa-0000-4000-8000-000000000011" // shares a long prefix with composerID

	leaf := []byte(`{"role":"user","content":"hello"}`)
	step := pbBytes(1, hashOf(leaf))
	msg := []byte(`{"role":"assistant","content":"hi"}`)
	turn := append(pbBytes(1, hashOf(msg)), pbBytes(2, step)...)
	state := append(pbBytes(1, hashOf(msg)), pbBytes(8, hashOf(turn))...)
	state = append(state, pbBytes(9, hashOf([]byte("not stored")))...)

	var blobs [][]byte
	// step is embedded in turn rather than stored on its own, so it has no blob row
	blobs = append(blobs, leaf, msg, turn)
	for _, b := range blobs {
		key := "agentKv:blob:" + hex.EncodeToString(hashOf(b))
		mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, key, b)
		blobKeys = append(blobKeys, key)
	}

	composer, _ := json.Marshal(map[string]any{
		"_v": version, "composerId": composerID, "name": "Synthetic chat", "lastUpdatedAt": 1700000000000,
		"conversationState": "~" + base64.StdEncoding.EncodeToString(state),
	})
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "composerData:"+composerID, string(composer))
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "bubbleId:"+composerID+":b1", `{"text":"hello"}`)
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "checkpointId:"+composerID+":c1", `{}`)
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "ofsContent:"+composerID+":f", `edit state`)
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "bubbleId:"+other+":b1", `{"text":"someone else"}`)
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "composerData:"+other, `{"_v":18,"conversationState":"~"}`)
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "composerData:placeholder", `{"_v":18,"conversationState":"~"}`)
	mustExec(t, db, `INSERT INTO composerHeaders(composerId,workspaceId,createdAt,lastUpdatedAt,isArchived,isSubagent,recency,checkpointAt,value) VALUES(?,?,?,?,?,?,?,?,?)`,
		composerID, "ws123", 1, 1700000000000, 0, 0, 5, 6, `{"name":"Synthetic chat"}`)
	return userDir, composerID, blobKeys
}

type collector struct {
	meta    Meta
	entries []Entry
	opened  int
}

func (c *collector) Add(e Entry) error { c.entries = append(c.entries, e); return nil }

func (c *collector) open(m Meta) (Sink, error) {
	c.meta = m
	c.opened++
	return c, nil
}

func (c *collector) keys() map[string]bool {
	out := map[string]bool{}
	for _, e := range c.entries {
		out[e.Key] = true
	}
	return out
}

func TestReadCursorCollectsChatRowsAndBlobClosure(t *testing.T) {
	userDir, id, blobKeys := newCursorUserDir(t, 18)
	var a collector
	if err := ReadCursor(context.Background(), userDir, id, a.open); err != nil {
		t.Fatal(err)
	}
	keys := a.keys()
	for _, k := range append([]string{"composerData:" + id, "bubbleId:" + id + ":b1", "checkpointId:" + id + ":c1", id}, blobKeys...) {
		if !keys[k] {
			t.Errorf("missing entry %s", k)
		}
	}
	for k := range keys {
		if strings.Contains(k, "someone else") || strings.HasPrefix(k, "ofsContent:") || strings.Contains(k, "0000000011") {
			t.Errorf("unexpected entry %s", k)
		}
	}
	if keys["agentKv:blob:"+hex.EncodeToString(hashOf([]byte("not stored")))] {
		t.Error("an unresolved 32-byte field must not become an entry")
	}
	if !a.meta.Supported || a.meta.FormatVersion != "cursor-composer/18" {
		t.Errorf("version = %s supported = %v", a.meta.FormatVersion, a.meta.Supported)
	}
	if a.meta.Workspace != "/tmp/project" || a.meta.Title != "Synthetic chat" {
		t.Errorf("workspace = %q title = %q", a.meta.Workspace, a.meta.Title)
	}
}

func TestReadCursorMarksUnknownVersionUnsupported(t *testing.T) {
	userDir, id, _ := newCursorUserDir(t, 99)
	var a collector
	if err := ReadCursor(context.Background(), userDir, id, a.open); err != nil {
		t.Fatal(err)
	}
	if a.meta.Supported {
		t.Error("an untested format version must not be marked restorable")
	}
}

func TestReadCursorMissingAndEmpty(t *testing.T) {
	userDir, _, _ := newCursorUserDir(t, 18)
	var a collector
	if err := ReadCursor(context.Background(), userDir, "nope", a.open); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing chat: %v", err)
	}
	if err := ReadCursor(context.Background(), userDir, "placeholder", a.open); !errors.Is(err, ErrEmpty) {
		t.Errorf("empty chat: %v", err)
	}
	if a.opened != 0 {
		t.Error("open must not be called for a missing or empty chat")
	}
}

func TestCursorChatsListsHeaders(t *testing.T) {
	userDir, id, _ := newCursorUserDir(t, 18)
	refs, err := CursorChats(context.Background(), userDir)
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs = %v err = %v", refs, err)
	}
	if refs[0].ComposerID != id || refs[0].Name != "Synthetic chat" || refs[0].Stamp() != "1700000000000" {
		t.Errorf("ref = %+v", refs[0])
	}
}

func TestReadCursorSkipDoesNotEmitEntries(t *testing.T) {
	userDir, id, _ := newCursorUserDir(t, 18)
	err := ReadCursor(context.Background(), userDir, id, func(Meta) (Sink, error) { return nil, ErrSkip })
	if !errors.Is(err, ErrSkip) {
		t.Errorf("err = %v", err)
	}
}

func TestWriterReaderRoundTripAndTamperDetection(t *testing.T) {
	dir := t.TempDir()
	meta := Meta{Editor: EditorCursor, NativeID: "x", FormatVersion: "cursor-composer/18"}
	write := func(values ...string) Result {
		w, err := NewWriter(dir, meta)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range values {
			if err := w.Add(Entry{Kind: KindKV, Key: string(rune('a' + i)), Value: []byte(v), Text: i == 0}); err != nil {
				t.Fatal(err)
			}
		}
		res, err := w.Commit()
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := write("one", "\x00\x01")
	if first.Entries != 2 || first.Size != 5 {
		t.Errorf("result = %+v", first)
	}
	if again := write("one", "\x00\x01"); again.Checksum != first.Checksum {
		t.Error("the same content must give the same checksum")
	}
	if other := write("one", "changed"); other.Checksum == first.Checksum {
		t.Error("different content must give a different checksum")
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".tmp-") {
			t.Errorf("leftover temp file %s", f.Name())
		}
	}

	r, err := OpenReader(dir, first.Checksum)
	if err != nil {
		t.Fatal(err)
	}
	var got []Entry
	for {
		e, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	r.Close()
	if r.Meta().NativeID != "x" || len(got) != 2 || !got[0].Text || got[1].Text || string(got[1].Value) != "\x00\x01" {
		t.Errorf("meta = %+v entries = %+v", r.Meta(), got)
	}
	if err := Verify(dir, first.Checksum); err != nil {
		t.Errorf("verify: %v", err)
	}

	// A file stored under another entry's checksum must be rejected.
	other := write("one", "changed")
	if err := os.Rename(Path(dir, other.Checksum), Path(dir, "00ff")); err != nil {
		t.Fatal(err)
	}
	if err := Verify(dir, "00ff"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("verify of mismatched file: %v", err)
	}
	if err := os.WriteFile(Path(dir, "bad"), []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Verify(dir, "bad"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("verify of garbage: %v", err)
	}
	if err := Remove(dir, first.Checksum); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir, first.Checksum); err != nil {
		t.Errorf("removing twice: %v", err)
	}
}

func TestAbortLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, Meta{Editor: EditorVSCode, NativeID: "y"})
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Add(Entry{Kind: KindFile, Key: "k", Value: []byte("v")})
	w.Abort()
	w.Abort()
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("left %d files", len(files))
	}
}

func newVSCodeUserDir(t *testing.T, version int, withIndex bool) (string, VSCodeRef) {
	t.Helper()
	userDir := t.TempDir()
	ws := filepath.Join(userDir, "workspaceStorage", "wshash")
	if err := os.MkdirAll(filepath.Join(ws, "chatSessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "workspace.json"), []byte(`{"folder":"file:///tmp/vsproject"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, _ := json.Marshal(map[string]any{"kind": 0, "v": map[string]any{
		"version": version, "sessionId": "sess-1", "requests": []any{map[string]any{"requestId": "r1"}},
	}})
	file := filepath.Join(ws, "chatSessions", "sess-1.jsonl")
	if err := os.WriteFile(file, append(snap, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(ws, "state.vscdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec(t, db, `CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`)
	if withIndex {
		idx, _ := json.Marshal(map[string]any{"version": 1, "entries": map[string]any{
			"sess-1": map[string]any{"sessionId": "sess-1", "title": "Indexed title"},
			"other":  map[string]any{"sessionId": "other", "title": "Other"},
		}})
		mustExec(t, db, `INSERT INTO ItemTable(key,value) VALUES('chat.ChatSessionStore.index', ?)`, string(idx))
	}
	refs, err := VSCodeChats(userDir)
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs = %v err = %v", refs, err)
	}
	return userDir, refs[0]
}

func TestReadVSCodeCapturesSessionAndOnlyItsIndexEntry(t *testing.T) {
	userDir, ref := newVSCodeUserDir(t, 3, true)
	var a collector
	if err := ReadVSCode(context.Background(), userDir, ref, a.open); err != nil {
		t.Fatal(err)
	}
	if ref.SessionID != "sess-1" || ref.WorkspaceHash != "wshash" {
		t.Errorf("ref = %+v", ref)
	}
	if len(a.entries) != 2 || a.entries[0].Kind != KindFile || a.entries[1].Kind != KindIndex {
		t.Fatalf("entries = %+v", a.entries)
	}
	if strings.Contains(string(a.entries[1].Value), "Other") {
		t.Error("the index entry of another session leaked into the artifact")
	}
	if !a.meta.Supported || a.meta.Title != "Indexed title" || a.meta.Workspace != "/tmp/vsproject" {
		t.Errorf("meta = %+v", a.meta)
	}
}

func TestReadVSCodeWithoutIndexAndUnknownVersion(t *testing.T) {
	userDir, ref := newVSCodeUserDir(t, 7, false)
	var a collector
	if err := ReadVSCode(context.Background(), userDir, ref, a.open); err != nil {
		t.Fatal(err)
	}
	if a.meta.Supported || len(a.entries) != 1 {
		t.Errorf("supported = %v entries = %d", a.meta.Supported, len(a.entries))
	}
}

func TestReadVSCodeSkipsEmptySession(t *testing.T) {
	userDir := t.TempDir()
	dir := filepath.Join(userDir, "workspaceStorage", "w", "chatSessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "e.jsonl"), []byte(`{"kind":0,"v":{"version":3,"requests":[]}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refs, _ := VSCodeChats(userDir)
	var a collector
	if err := ReadVSCode(context.Background(), userDir, refs[0], a.open); !errors.Is(err, ErrEmpty) {
		t.Errorf("err = %v", err)
	}
}
