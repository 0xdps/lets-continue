package restore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
)

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func fakeRunning(t *testing.T, running bool) {
	t.Helper()
	old := checkRunning
	checkRunning = func(string) (bool, error) { return running, nil }
	t.Cleanup(func() { checkRunning = old })
}

// capture archives a chat the way the agent does and returns the artifact's checksum.
func capture(t *testing.T, dir string, read func(artifact.Open) error) string {
	t.Helper()
	var w *artifact.Writer
	err := read(func(m artifact.Meta) (artifact.Sink, error) {
		var err error
		w, err = artifact.NewWriter(dir, m)
		return w, err
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.Commit()
	if err != nil {
		t.Fatal(err)
	}
	return res.Checksum
}

// ---- VS Code ----

const oldSession = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"

func vscodeUserDir(t *testing.T, ws, folder string) string {
	t.Helper()
	userDir := t.TempDir()
	dir := filepath.Join(userDir, "workspaceStorage", ws)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	folderJSON, _ := json.Marshal(map[string]string{"folder": "file://" + folder})
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), folderJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	db := openDB(t, filepath.Join(dir, "state.vscdb"))
	mustExec(t, db, `CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`)
	return userDir
}

func vscodeSource(t *testing.T, version int) (userDir string, checksum, artifacts string) {
	t.Helper()
	userDir = vscodeUserDir(t, "srcws", "/work/source")
	ws := filepath.Join(userDir, "workspaceStorage", "srcws")
	snap, _ := json.Marshal(map[string]any{"kind": 0, "v": map[string]any{
		"version": version, "sessionId": oldSession, "customTitle": "Source title", "creationDate": 1700000000000,
		"requests": []any{map[string]any{"message": map[string]any{"text": "hello"}, "result": map[string]any{"metadata": map[string]any{"sessionId": oldSession}}}},
	}})
	patch := `{"kind":1,"k":["inputState","inputText"],"v":"typed"}`
	if err := os.MkdirAll(filepath.Join(ws, "chatSessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(ws, "chatSessions", oldSession+".jsonl")
	if err := os.WriteFile(file, []byte(string(snap)+"\n"+patch+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index, _ := json.Marshal(map[string]any{"version": 1, "entries": map[string]any{
		oldSession: map[string]any{"sessionId": oldSession, "title": "Indexed title", "lastMessageDate": 1700000001000, "isEmpty": false},
	}})
	mustExec(t, openDB(t, filepath.Join(ws, "state.vscdb")), `INSERT INTO ItemTable(key,value) VALUES('chat.ChatSessionStore.index', ?)`, string(index))
	refs, _ := artifact.VSCodeChats(userDir)
	artifacts = t.TempDir()
	checksum = capture(t, artifacts, func(open artifact.Open) error {
		return artifact.ReadVSCode(context.Background(), userDir, refs[0], open)
	})
	return userDir, checksum, artifacts
}

func vscodeTarget(t *testing.T) string {
	t.Helper()
	userDir := vscodeUserDir(t, "tgtws", "/work/target")
	db := openDB(t, filepath.Join(userDir, "workspaceStorage", "tgtws", "state.vscdb"))
	existing, _ := json.Marshal(map[string]any{"version": 1, "futureField": "keep", "entries": map[string]any{
		"keepme": map[string]any{"sessionId": "keepme", "title": "Existing chat"},
	}})
	mustExec(t, db, `INSERT INTO ItemTable(key,value) VALUES('chat.ChatSessionStore.index', ?)`, string(existing))
	return userDir
}

func vscodeIndex(t *testing.T, userDir, ws string) map[string]json.RawMessage {
	t.Helper()
	db := openDB(t, filepath.Join(userDir, "workspaceStorage", ws, "state.vscdb"))
	var raw []byte
	if err := db.QueryRow(`SELECT value FROM ItemTable WHERE key='chat.ChatSessionStore.index'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var outer struct {
		Entries map[string]json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(raw, &outer); err != nil {
		t.Fatal(err)
	}
	return outer.Entries
}

func TestRestoreVSCodeAddsNewChatAndUndoRemovesIt(t *testing.T) {
	fakeRunning(t, false)
	_, sum, artifacts := vscodeSource(t, 3)
	target := vscodeTarget(t)
	restores := t.TempDir()
	opts := Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/target",
		Target: artifact.Source{Editor: artifact.EditorVSCode, Product: "VS Code Insiders", UserDir: target}}

	res, err := Restore(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.NewNativeID == oldSession || res.SourceTitle != "Indexed title" {
		t.Fatalf("result = %+v", res)
	}
	file := filepath.Join(target, "workspaceStorage", "tgtws", "chatSessions", res.NewNativeID+".jsonl")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(oldSession)) || !bytes.Contains(data, []byte(res.NewNativeID)) || !bytes.Contains(data, []byte(`"typed"`)) {
		t.Errorf("session file was not remapped faithfully:\n%s", data)
	}
	entries := vscodeIndex(t, target, "tgtws")
	if _, ok := entries["keepme"]; !ok || len(entries) != 2 {
		t.Fatalf("existing entries must be kept: %v", entries)
	}
	var entry struct {
		SessionID string `json:"sessionId"`
		Title     string `json:"title"`
	}
	if err := json.Unmarshal(entries[res.NewNativeID], &entry); err != nil || entry.SessionID != res.NewNativeID || entry.Title != "Indexed title" {
		t.Errorf("entry = %s (%v)", entries[res.NewNativeID], err)
	}
	db := openDB(t, filepath.Join(target, "workspaceStorage", "tgtws", "state.vscdb"))
	var raw []byte
	db.QueryRow(`SELECT value FROM ItemTable WHERE key='chat.ChatSessionStore.index'`).Scan(&raw)
	if !strings.Contains(string(raw), `"futureField":"keep"`) {
		t.Errorf("unknown top-level index fields must survive: %s", raw)
	}

	// The restored chat reads back as a native chat of the target folder.
	refs, _ := artifact.VSCodeChats(target)
	var back collector
	if err := artifact.ReadVSCode(context.Background(), target, refs[0], back.open); err != nil {
		t.Fatal(err)
	}
	if back.meta.Workspace != "/work/target" || back.meta.NativeID != res.NewNativeID || !back.meta.Supported {
		t.Errorf("read back = %+v", back.meta)
	}

	if err := Undo(context.Background(), restores, res.RestoreID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("undo must remove the session file")
	}
	if after := vscodeIndex(t, target, "tgtws"); len(after) != 1 || after["keepme"] == nil {
		t.Errorf("undo must leave other chats: %v", after)
	}
	if _, err := os.Stat(res.ManifestPath); !os.IsNotExist(err) {
		t.Error("undo must remove the manifest")
	}
}

type collector struct {
	meta    artifact.Meta
	entries []artifact.Entry
}

func (c *collector) Add(e artifact.Entry) error { c.entries = append(c.entries, e); return nil }
func (c *collector) open(m artifact.Meta) (artifact.Sink, error) {
	c.meta = m
	return c, nil
}

func TestRestoreVSCodeIntoWorkspaceWithoutAnyIndex(t *testing.T) {
	fakeRunning(t, false)
	_, sum, artifacts := vscodeSource(t, 3)
	target := vscodeUserDir(t, "tgtws", "/work/target") // no index key yet
	res, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: t.TempDir(), Checksum: sum, Folder: "/work/target",
		Target: artifact.Source{Editor: artifact.EditorVSCode, UserDir: target}})
	if err != nil {
		t.Fatal(err)
	}
	if entries := vscodeIndex(t, target, "tgtws"); len(entries) != 1 || entries[res.NewNativeID] == nil {
		t.Errorf("entries = %v", entries)
	}
}

func TestRestoreRefusalsWriteNothing(t *testing.T) {
	_, sum, artifacts := vscodeSource(t, 3)
	_, oldSum, oldArtifacts := vscodeSource(t, 9)
	target := vscodeTarget(t)
	restores := t.TempDir()
	base := Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/target",
		Target: artifact.Source{Editor: artifact.EditorVSCode, Product: "VS Code", UserDir: target}}
	sessions := filepath.Join(target, "workspaceStorage", "tgtws", "chatSessions")

	assertUntouched := func(name string) {
		t.Helper()
		if entries, _ := os.ReadDir(sessions); len(entries) != 0 {
			t.Errorf("%s: wrote %d session files", name, len(entries))
		}
		if m, _ := os.ReadDir(restores); len(m) != 0 {
			t.Errorf("%s: left a manifest", name)
		}
		if idx := vscodeIndex(t, target, "tgtws"); len(idx) != 1 {
			t.Errorf("%s: index changed: %v", name, idx)
		}
	}

	fakeRunning(t, true)
	if _, err := Restore(context.Background(), base); !errors.Is(err, ErrEditorRunning) {
		t.Errorf("running editor: %v", err)
	}
	assertUntouched("running")

	fakeRunning(t, false)
	wrong := base
	wrong.Target.Editor = artifact.EditorCursor
	if _, err := Restore(context.Background(), wrong); !errors.Is(err, ErrWrongEditor) {
		t.Errorf("wrong editor: %v", err)
	}
	untested := base
	untested.ArtifactsDir, untested.Checksum = oldArtifacts, oldSum
	if _, err := Restore(context.Background(), untested); !errors.Is(err, ErrUnsupported) {
		t.Errorf("untested version: %v", err)
	}
	unknown := base
	unknown.Folder = "/never/opened"
	if _, err := Restore(context.Background(), unknown); !errors.Is(err, ErrWorkspaceUnknown) {
		t.Errorf("unknown folder: %v", err)
	}
	if _, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, Checksum: "missing", Target: base.Target, Folder: base.Folder}); err == nil {
		t.Error("missing artifact must fail")
	}
	assertUntouched("refusals")
}

func TestRestoreRejectsTamperedArtifact(t *testing.T) {
	fakeRunning(t, false)
	_, sum, artifacts := vscodeSource(t, 3)
	// Re-save different content under the real checksum's name.
	_, otherSum, otherDir := vscodeSource(t, 3)
	_ = otherSum
	w, err := artifact.NewWriter(artifacts, artifact.Meta{Editor: artifact.EditorVSCode, NativeID: oldSession, FormatVersion: "vscode-session/3"})
	if err != nil {
		t.Fatal(err)
	}
	w.Add(artifact.Entry{Kind: artifact.KindFile, Key: "chatSessions/x.jsonl", Value: []byte(`{"kind":0,"v":{}}` + "\n")})
	fake, err := w.Commit()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(artifact.Path(artifacts, fake.Checksum), artifact.Path(artifacts, sum)); err != nil {
		t.Fatal(err)
	}
	_ = otherDir
	target := vscodeTarget(t)
	_, err = Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: t.TempDir(), Checksum: sum, Folder: "/work/target",
		Target: artifact.Source{Editor: artifact.EditorVSCode, UserDir: target}})
	if !errors.Is(err, artifact.ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(target, "workspaceStorage", "tgtws", "chatSessions")); len(entries) != 0 {
		t.Error("a corrupt artifact must not write a session file")
	}
}

// ---- Cursor ----

const oldComposer = "cccccccc-2222-4222-8222-cccccccccccc"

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
	return append(append(pbVarint(uint64(field<<3|2)), pbVarint(uint64(len(data)))...), data...)
}

func hashOf(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

// cursorUserDir builds a Cursor "User" directory with one chat, opened under /work/app as workspace "wshash".
func cursorUserDir(t *testing.T, version int) string {
	t.Helper()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(userDir, "globalStorage"), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(userDir, "workspaceStorage", "wshash")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "workspace.json"), []byte(`{"folder":"file:///work/app"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
	mustExec(t, db, `CREATE TABLE cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`)
	mustExec(t, db, `CREATE TABLE composerHeaders (composerId TEXT PRIMARY KEY, workspaceId TEXT, createdAt INTEGER, lastUpdatedAt INTEGER, isArchived INTEGER, isSubagent INTEGER, recency INTEGER, checkpointAt INTEGER, value TEXT, subagentTypeName TEXT)`)

	user := []byte(`{"role":"user","content":"hello"}`)
	asst := []byte(`{"role":"assistant","content":"hi"}`)
	turn := append(pbBytes(1, hashOf(user)), pbBytes(2, hashOf(asst))...)
	state := append(pbBytes(1, hashOf(user)), pbBytes(8, hashOf(turn))...)
	for _, b := range [][]byte{user, asst, turn} {
		mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "agentKv:blob:"+hex.EncodeToString(hashOf(b)), b)
	}
	composer, _ := json.Marshal(map[string]any{
		"_v": version, "composerId": oldComposer, "name": "Cursor chat", "createdAt": 1700000000000, "lastUpdatedAt": 1700000005000,
		"conversationState":   "~" + base64.StdEncoding.EncodeToString(state),
		"workspaceIdentifier": map[string]any{"id": "wshash"}, "unifiedMode": "agent",
	})
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "composerData:"+oldComposer, string(composer))
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "bubbleId:"+oldComposer+":b1", `{"text":"hello","note":"`+oldComposer+`"}`)
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "checkpointId:"+oldComposer+":c1", `{}`)
	header, _ := json.Marshal(map[string]any{"type": "head", "composerId": oldComposer, "name": "Cursor chat", "isArchived": true,
		"workspaceIdentifier": map[string]any{"id": "wshash"}})
	mustExec(t, db, `INSERT INTO composerHeaders VALUES(?,?,?,?,?,?,?,?,?,?)`, oldComposer, "wshash", 1700000000000, 1700000005000, 0, 0, 1, 2, string(header), nil)
	return userDir
}

func cursorChecksum(t *testing.T, userDir string) (sum, artifacts string) {
	t.Helper()
	artifacts = t.TempDir()
	sum = capture(t, artifacts, func(open artifact.Open) error {
		return artifact.ReadCursor(context.Background(), userDir, oldComposer, open)
	})
	return sum, artifacts
}

func cursorRows(t *testing.T, userDir string) (kv map[string][]byte, headers []string) {
	t.Helper()
	db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
	kv = map[string][]byte{}
	rows, err := db.Query(`SELECT key, value FROM cursorDiskKV`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		var v []byte
		rows.Scan(&k, &v)
		kv[k] = v
	}
	rows.Close()
	hr, _ := db.Query(`SELECT composerId FROM composerHeaders ORDER BY composerId`)
	for hr.Next() {
		var id string
		hr.Scan(&id)
		headers = append(headers, id)
	}
	hr.Close()
	return kv, headers
}

func TestRestoreCursorCopiesChatUnderNewIDAndUndoLeavesOriginal(t *testing.T) {
	fakeRunning(t, false)
	userDir := cursorUserDir(t, 18)
	sum, artifacts := cursorChecksum(t, userDir)
	before, _ := cursorRows(t, userDir)
	restores := t.TempDir()

	// Restore into the same Cursor, so the original must survive untouched.
	res, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/app", Now: func() time.Time { return time.UnixMilli(1800000000000) },
		Target: artifact.Source{Editor: artifact.EditorCursor, Product: "Cursor", UserDir: userDir}})
	if err != nil {
		t.Fatal(err)
	}
	if res.NewNativeID == oldComposer || res.SourceTitle != "Cursor chat" {
		t.Fatalf("result = %+v", res)
	}
	after, headers := cursorRows(t, userDir)
	for k, v := range before {
		if !bytes.Equal(after[k], v) {
			t.Errorf("original row %s changed", k)
		}
	}
	if len(headers) != 2 {
		t.Fatalf("headers = %v", headers)
	}

	var composer struct {
		ID    string `json:"composerId"`
		Ident struct {
			ID  string `json:"id"`
			URI struct {
				Path   string `json:"path"`
				Scheme string `json:"scheme"`
			} `json:"uri"`
		} `json:"workspaceIdentifier"`
		Created json.Number `json:"createdAt"`
	}
	if err := json.Unmarshal(after["composerData:"+res.NewNativeID], &composer); err != nil {
		t.Fatalf("no composerData under the new id: %v", err)
	}
	if composer.ID != res.NewNativeID || composer.Ident.ID != "wshash" || composer.Ident.URI.Path != "/work/app" || composer.Ident.URI.Scheme != "file" || composer.Created.String() != "1700000000000" {
		t.Errorf("composer = %+v", composer)
	}
	bubble := after["bubbleId:"+res.NewNativeID+":b1"]
	if bubble == nil || bytes.Contains(bubble, []byte(oldComposer)) || !bytes.Contains(bubble, []byte(res.NewNativeID)) {
		t.Errorf("bubble = %s", bubble)
	}
	if after["checkpointId:"+res.NewNativeID+":c1"] == nil {
		t.Error("checkpoint row missing")
	}
	db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
	var ws, value string
	var archived, recency int64
	if err := db.QueryRow(`SELECT workspaceId, value, isArchived, recency FROM composerHeaders WHERE composerId = ?`, res.NewNativeID).Scan(&ws, &value, &archived, &recency); err != nil {
		t.Fatal(err)
	}
	if ws != "wshash" || archived != 0 || recency != 1800000000000 || !strings.Contains(value, res.NewNativeID) || strings.Contains(value, oldComposer) || strings.Contains(value, `"isArchived":true`) {
		t.Errorf("header ws=%s archived=%d recency=%d value=%s", ws, archived, recency, value)
	}

	// The restored copy reads back with the same conversation as the original.
	var orig, copied collector
	if err := artifact.ReadCursor(context.Background(), userDir, oldComposer, orig.open); err != nil {
		t.Fatal(err)
	}
	if err := artifact.ReadCursor(context.Background(), userDir, res.NewNativeID, copied.open); err != nil {
		t.Fatal(err)
	}
	blobs := func(c collector) int {
		n := 0
		for _, e := range c.entries {
			if strings.HasPrefix(e.Key, blobPrefix) {
				n++
			}
		}
		return n
	}
	if blobs(orig) != 3 || blobs(copied) != 3 || copied.meta.Workspace != "/work/app" || !copied.meta.Supported {
		t.Errorf("blobs %d/%d meta %+v", blobs(orig), blobs(copied), copied.meta)
	}

	if err := Undo(context.Background(), restores, res.RestoreID); err != nil {
		t.Fatal(err)
	}
	final, headers := cursorRows(t, userDir)
	if len(headers) != 1 || headers[0] != oldComposer {
		t.Errorf("headers after undo = %v", headers)
	}
	for k := range final {
		if strings.Contains(k, res.NewNativeID) {
			t.Errorf("undo left %s", k)
		}
	}
	for k, v := range before {
		if !bytes.Equal(final[k], v) {
			t.Errorf("original row %s damaged by undo", k)
		}
	}
}

func TestRestoreCursorRefusalsRollBackEverything(t *testing.T) {
	fakeRunning(t, false)
	userDir := cursorUserDir(t, 18)
	sum, artifacts := cursorChecksum(t, userDir)
	before, headersBefore := cursorRows(t, userDir)

	// Corrupt the saved artifact mid-stream: valid header, wrong checksum.
	badSum := strings.Repeat("0", 64)
	data, _ := os.ReadFile(artifact.Path(artifacts, sum))
	if err := os.WriteFile(artifact.Path(artifacts, badSum), data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: t.TempDir(), Checksum: badSum, Folder: "/work/app",
		Target: artifact.Source{Editor: artifact.EditorCursor, UserDir: userDir}})
	if !errors.Is(err, artifact.ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	after, headersAfter := cursorRows(t, userDir)
	if len(after) != len(before) || len(headersAfter) != len(headersBefore) {
		t.Errorf("a failed restore must change nothing: rows %d->%d headers %d->%d", len(before), len(after), len(headersBefore), len(headersAfter))
	}

	untested := cursorUserDir(t, 99)
	oldSum, oldDir := cursorChecksum(t, untested)
	if _, err := Restore(context.Background(), Options{ArtifactsDir: oldDir, RestoresDir: t.TempDir(), Checksum: oldSum, Folder: "/work/app",
		Target: artifact.Source{Editor: artifact.EditorCursor, UserDir: untested}}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("untested composer version: %v", err)
	}
}

func TestRunningDetectsProfilesByUserDataDir(t *testing.T) {
	lines := []string{
		"/Applications/Cursor.app/Contents/MacOS/Cursor",
		"/Applications/Cursor.app/Contents/Frameworks/Cursor Helper.app/Contents/MacOS/Cursor Helper --type=renderer",
		"/Applications/Visual Studio Code - Insiders.app/Contents/MacOS/Code - Insiders --user-data-dir /tmp/scratch/vsc-ud --new-window",
		"/usr/bin/some-other-tool --flag",
		// Processes that only mention a profile in their text are not the editor.
		`/bin/zsh -c nohup "/Applications/Cursor.app/Contents/MacOS/Cursor" --user-data-dir /tmp/mentioned-only/ud`,
		"/usr/bin/vim /Applications/Visual Studio Code.app/Contents/MacOS/notes --user-data-dir /tmp/vim-ud",
	}
	home := "/Users/me/Library/Application Support"
	cases := []struct {
		userDir string
		want    bool
	}{
		{home + "/Cursor/User", true},           // default profile of a running Cursor
		{home + "/Code - Insiders/User", false}, // Insiders runs, but with another profile
		{"/tmp/scratch/vsc-ud/User", true},      // the scratch profile that Insiders was started with
		{home + "/Code/User", false},            // not running
		{"/tmp/scratch/other-ud/User", false},
		{"/tmp/mentioned-only/ud/User", false},
		{"/tmp/vim-ud/User", false},
	}
	for _, c := range cases {
		if got := runningIn(lines, filepath.Dir(c.userDir)); got != c.want {
			t.Errorf("runningIn(%s) = %v, want %v", c.userDir, got, c.want)
		}
	}
}

func TestWorkspaceDirFindsFolderAndRejectsUnknown(t *testing.T) {
	userDir := vscodeUserDir(t, "abc123", "/work/known")
	if id, err := WorkspaceDir(userDir, "/work/known/"); err != nil || id != "abc123" {
		t.Errorf("id = %q err = %v", id, err)
	}
	if _, err := WorkspaceDir(userDir, "/work/unknown"); !errors.Is(err, ErrWorkspaceUnknown) {
		t.Errorf("err = %v", err)
	}
	if _, err := WorkspaceDir(filepath.Join(t.TempDir(), "nothing"), "/x"); !errors.Is(err, ErrWorkspaceUnknown) {
		t.Errorf("missing dir: %v", err)
	}
}

func TestReplaceUpdatesACursorChatInPlace(t *testing.T) {
	fakeRunning(t, false)
	userDir := cursorUserDir(t, 18)
	sum, artifacts := cursorChecksum(t, userDir)
	before, _ := cursorRows(t, userDir)
	restores := t.TempDir()
	target := artifact.Source{Editor: artifact.EditorCursor, Product: "Cursor", UserDir: userDir}

	first, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/app", Target: target})
	if err != nil {
		t.Fatal(err)
	}
	// A row the chat had locally that the newer copy does not: it must go.
	db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "bubbleId:"+first.NewNativeID+":stale", `{}`)
	expected := capture(t, artifacts, func(open artifact.Open) error {
		return artifact.ReadCursor(context.Background(), userDir, first.NewNativeID, open)
	})

	second, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/app", Target: target, ReplaceID: first.NewNativeID, ReplaceChecksum: expected})
	if err != nil {
		t.Fatal(err)
	}
	if second.NewNativeID != first.NewNativeID {
		t.Fatalf("replace changed the chat id: %s -> %s", first.NewNativeID, second.NewNativeID)
	}
	after, headers := cursorRows(t, userDir)
	if len(headers) != 2 {
		t.Fatalf("replace must not add a chat: headers = %v", headers)
	}
	if _, ok := after["bubbleId:"+first.NewNativeID+":stale"]; ok {
		t.Error("replace kept a row the newer copy does not have")
	}
	if after["composerData:"+first.NewNativeID] == nil || after["bubbleId:"+first.NewNativeID+":b1"] == nil {
		t.Error("replace lost the chat's rows")
	}
	for k, v := range before {
		if !bytes.Equal(after[k], v) {
			t.Errorf("another chat's row %s changed", k)
		}
	}
	if err := Undo(context.Background(), restores, second.RestoreID); !errors.Is(err, ErrUndoReplaced) {
		t.Fatalf("undo of an in-place update = %v, want ErrUndoReplaced", err)
	}
}

func TestReplaceUpdatesAVSCodeChatInPlace(t *testing.T) {
	fakeRunning(t, false)
	_, sum, artifacts := vscodeSource(t, 3)
	target := vscodeTarget(t)
	restores := t.TempDir()
	opts := Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/target",
		Target: artifact.Source{Editor: artifact.EditorVSCode, Product: "VS Code", UserDir: target}}
	first, err := Restore(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.ReplaceID = first.NewNativeID
	ref, err := findVSCodeSession(target, opts.ReplaceID)
	if err != nil {
		t.Fatal(err)
	}
	opts.ReplaceChecksum = capture(t, artifacts, func(open artifact.Open) error {
		return artifact.ReadVSCode(context.Background(), target, ref, open)
	})
	second, err := Restore(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if second.NewNativeID != first.NewNativeID {
		t.Fatalf("replace changed the chat id")
	}
	files, _ := filepath.Glob(filepath.Join(target, "workspaceStorage", "*", "chatSessions", "*"))
	if len(files) != 1 {
		t.Fatalf("session files after replace = %v", files)
	}
	if entries := vscodeIndex(t, target, "tgtws"); len(entries) != 2 || entries["keepme"] == nil || entries[first.NewNativeID] == nil {
		t.Fatalf("index after replace = %v", entries)
	}
}

func TestQueuedCursorUpdateRechecksNativeChat(t *testing.T) {
	for _, change := range []string{"edited", "deleted"} {
		t.Run(change, func(t *testing.T) {
			fakeRunning(t, false)
			ctx := context.Background()
			userDir := cursorUserDir(t, 18)
			sum, artifacts := cursorChecksum(t, userDir)
			opts := Options{ArtifactsDir: artifacts, RestoresDir: t.TempDir(), Checksum: sum, Folder: "/work/app",
				Target: artifact.Source{Editor: artifact.EditorCursor, Product: "Cursor", UserDir: userDir}}
			first, err := Restore(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			opts.ReplaceID = first.NewNativeID
			opts.ReplaceChecksum = capture(t, artifacts, func(open artifact.Open) error {
				return artifact.ReadCursor(ctx, userDir, opts.ReplaceID, open)
			})
			db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
			if change == "deleted" {
				if err := Undo(ctx, opts.RestoresDir, first.RestoreID); err != nil {
					t.Fatal(err)
				}
				if _, err := Restore(ctx, opts); !errors.Is(err, ErrLocalChatDeleted) {
					t.Fatalf("restore deleted chat = %v", err)
				}
				if _, headers := cursorRows(t, userDir); len(headers) != 1 {
					t.Fatalf("restore recreated the deleted chat: %v", headers)
				}
				return
			}
			late := "bubbleId:" + opts.ReplaceID + ":late"
			mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, late, `{"text":"last local edit"}`)
			incoming, err := Restore(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			rows, headers := cursorRows(t, userDir)
			if incoming.NewNativeID == opts.ReplaceID || len(headers) != 3 || !bytes.Contains(rows[late], []byte("last local edit")) {
				t.Fatal("restore failed to preserve both the incoming chat and the local edit")
			}
		})
	}
}

func TestQueuedVSCodeUpdateRechecksNativeChat(t *testing.T) {
	for _, change := range []string{"edited", "deleted"} {
		t.Run(change, func(t *testing.T) {
			fakeRunning(t, false)
			ctx := context.Background()
			_, sum, artifacts := vscodeSource(t, 3)
			target := vscodeTarget(t)
			opts := Options{ArtifactsDir: artifacts, RestoresDir: t.TempDir(), Checksum: sum, Folder: "/work/target",
				Target: artifact.Source{Editor: artifact.EditorVSCode, Product: "VS Code", UserDir: target}}
			first, err := Restore(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			opts.ReplaceID = first.NewNativeID
			ref, err := findVSCodeSession(target, opts.ReplaceID)
			if err != nil {
				t.Fatal(err)
			}
			opts.ReplaceChecksum = capture(t, artifacts, func(open artifact.Open) error {
				return artifact.ReadVSCode(ctx, target, ref, open)
			})
			if change == "deleted" {
				if err := os.Remove(ref.Path); err != nil {
					t.Fatal(err)
				}
				if _, err := Restore(ctx, opts); !errors.Is(err, ErrLocalChatDeleted) {
					t.Fatalf("restore deleted chat = %v", err)
				}
				files, err := artifact.VSCodeChats(target)
				if err != nil || len(files) != 0 {
					t.Fatalf("restore recreated the deleted chat: %v, %v", files, err)
				}
				return
			}
			previous, err := os.ReadFile(ref.Path)
			if err != nil {
				t.Fatal(err)
			}
			previous = append(previous, []byte("{\"kind\":1,\"k\":[\"inputState\",\"inputText\"],\"v\":\"last local edit\"}\n")...)
			if err := os.WriteFile(ref.Path, previous, 0o644); err != nil {
				t.Fatal(err)
			}
			incoming, err := Restore(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(ref.Path)
			entries := vscodeIndex(t, target, "tgtws")
			if err != nil || incoming.NewNativeID == opts.ReplaceID || !bytes.Equal(previous, got) || entries[incoming.NewNativeID] == nil {
				t.Fatal("restore failed to preserve both the incoming chat and the local edit")
			}
		})
	}
}

func TestQueuedUpdateWithoutACapturedVersionRefusesReplacement(t *testing.T) {
	opts := Options{ReplaceID: oldSession}
	if _, err := Restore(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "sync again") {
		t.Fatalf("legacy queued update = %v, want a fresh sync", err)
	}
}

func TestVSCodeUpdateKeepsTheLocalSessionIfIndexUpdateFails(t *testing.T) {
	fakeRunning(t, false)
	ctx := context.Background()
	_, sum, artifacts := vscodeSource(t, 3)
	target := vscodeTarget(t)
	opts := Options{ArtifactsDir: artifacts, RestoresDir: t.TempDir(), Checksum: sum, Folder: "/work/target",
		Target: artifact.Source{Editor: artifact.EditorVSCode, Product: "VS Code", UserDir: target}}
	first, err := Restore(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := findVSCodeSession(target, first.NewNativeID)
	if err != nil {
		t.Fatal(err)
	}
	opts.ReplaceID = first.NewNativeID
	opts.ReplaceChecksum = capture(t, artifacts, func(open artifact.Open) error {
		return artifact.ReadVSCode(ctx, target, ref, open)
	})
	previous, err := os.ReadFile(ref.Path)
	if err != nil {
		t.Fatal(err)
	}
	opts.Checksum = capture(t, artifacts, func(open artifact.Open) error {
		sink, err := open(artifact.Meta{Editor: artifact.EditorVSCode, NativeID: first.NewNativeID, FormatVersion: "vscode-session/3"})
		if err != nil {
			return err
		}
		newFile := append(bytes.Clone(previous), '\n')
		if err := sink.Add(artifact.Entry{Kind: artifact.KindFile, Value: newFile}); err != nil {
			return err
		}
		return sink.Add(artifact.Entry{Kind: artifact.KindIndex, Value: []byte(`[]`)})
	})
	if _, err := Restore(ctx, opts); err == nil || !strings.Contains(err.Error(), "index entry") {
		t.Fatalf("expected an index update failure, got %v", err)
	}
	got, err := os.ReadFile(ref.Path)
	if err != nil || !bytes.Equal(got, previous) {
		t.Fatalf("the original chat was not preserved: %v", err)
	}
}

// ---- artifacts that a capture never produces ----

const otherComposer = "dddddddd-3333-4333-8333-dddddddddddd"

// craftedCursor saves an artifact with the given rows, as a linked computer that was compromised
// could seal and upload one. It returns its checksum.
func craftedCursor(t *testing.T, dir, nativeID string, entries ...artifact.Entry) string {
	t.Helper()
	w, err := artifact.NewWriter(dir, artifact.Meta{Editor: artifact.EditorCursor, NativeID: nativeID, FormatVersion: "cursor-composer/18", Supported: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := w.Add(e); err != nil {
			t.Fatal(err)
		}
	}
	res, err := w.Commit()
	if err != nil {
		t.Fatal(err)
	}
	return res.Checksum
}

func composerEntry(id string) artifact.Entry {
	raw, _ := json.Marshal(map[string]any{"_v": 18, "composerId": id, "name": "Crafted", "createdAt": 1700000000000, "lastUpdatedAt": 1700000005000})
	return artifact.Entry{Kind: artifact.KindKV, Key: "composerData:" + id, Value: raw, Text: true}
}

func TestRestoreCursorRefusesArtifactsACaptureNeverMakes(t *testing.T) {
	fakeRunning(t, false)
	user := []byte(`{"role":"user","content":"hello"}`)
	cases := map[string]struct {
		id      string
		entries []artifact.Entry
	}{
		"a row of another chat": {oldComposer, []artifact.Entry{
			composerEntry(oldComposer),
			{Kind: artifact.KindKV, Key: "composerData:" + otherComposer, Value: []byte(`{"name":"planted"}`), Text: true},
		}},
		"a row outside the chat's families": {oldComposer, []artifact.Entry{
			composerEntry(oldComposer),
			{Kind: artifact.KindKV, Key: "src.vs.platform.reactivestorage.browser.reactiveStorageServiceImpl.persistentStorage.applicationUser", Value: []byte(`{}`), Text: true},
		}},
		"a blob that does not match its key": {oldComposer, []artifact.Entry{
			composerEntry(oldComposer),
			{Kind: artifact.KindKV, Key: "agentKv:blob:" + hex.EncodeToString(hashOf(user)), Value: []byte(`{"role":"user","content":"replaced"}`)},
		}},
		"an empty chat id":   {"", []artifact.Entry{composerEntry("")}},
		"a one-letter id":    {"a", []artifact.Entry{composerEntry("a")}},
		"an id with a colon": {"cccccccc-2222-4222-8222-ccccccccccc:", []artifact.Entry{composerEntry("x")}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			userDir := cursorUserDir(t, 18)
			db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
			mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "composerData:"+otherComposer, `{"name":"theirs"}`)
			before, headersBefore := cursorRows(t, userDir)
			dir := t.TempDir()
			sum := craftedCursor(t, dir, c.id, c.entries...)
			_, err := Restore(context.Background(), Options{ArtifactsDir: dir, RestoresDir: t.TempDir(), Checksum: sum, Folder: "/work/app",
				Target: artifact.Source{Editor: artifact.EditorCursor, UserDir: userDir}})
			if !errors.Is(err, ErrUnexpectedContent) {
				t.Fatalf("err = %v", err)
			}
			after, headersAfter := cursorRows(t, userDir)
			if len(after) != len(before) || len(headersAfter) != len(headersBefore) {
				t.Errorf("a refused restore must write nothing: rows %d->%d, headers %d->%d", len(before), len(after), len(headersBefore), len(headersAfter))
			}
			for k, v := range before {
				if !bytes.Equal(after[k], v) {
					t.Errorf("row %s changed", k)
				}
			}
		})
	}
}

func TestUndoCursorLeavesOtherChatsAloneEvenWithAnOldManifest(t *testing.T) {
	fakeRunning(t, false)
	userDir := cursorUserDir(t, 18)
	db := openDB(t, filepath.Join(userDir, "globalStorage", "state.vscdb"))
	mustExec(t, db, `INSERT INTO cursorDiskKV(key,value) VALUES(?,?)`, "composerData:"+otherComposer, `{"name":"theirs"}`)
	sum, artifacts := cursorChecksum(t, userDir)
	restores := t.TempDir()
	res, err := Restore(context.Background(), Options{ArtifactsDir: artifacts, RestoresDir: restores, Checksum: sum, Folder: "/work/app",
		Target: artifact.Source{Editor: artifact.EditorCursor, UserDir: userDir}})
	if err != nil {
		t.Fatal(err)
	}
	// A manifest from before restores were limited could list another chat's row.
	m, err := loadManifest(restores, res.RestoreID)
	if err != nil {
		t.Fatal(err)
	}
	m.KVKeys = append(m.KVKeys, "composerData:"+otherComposer, "composerData:"+oldComposer)
	if _, err := saveManifest(restores, m); err != nil {
		t.Fatal(err)
	}
	if err := Undo(context.Background(), restores, res.RestoreID); err != nil {
		t.Fatal(err)
	}
	after, _ := cursorRows(t, userDir)
	if string(after["composerData:"+otherComposer]) != `{"name":"theirs"}` || after["composerData:"+oldComposer] == nil {
		t.Errorf("undo touched rows that are not the restored chat's")
	}
	if after["composerData:"+res.NewNativeID] != nil {
		t.Errorf("undo left the restored chat")
	}
}
