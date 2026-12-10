package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

type env struct {
	t       *testing.T
	userDir string
	st      *store.Store
	dir     string
	now     time.Time
	cap     *Capturer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, userDir: t.TempDir(), dir: t.TempDir(), now: time.Now()}
	st, err := store.Open(filepath.Join(t.TempDir(), "lc.db"), "dev_test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	e.cap = &Capturer{
		Store: st, Config: config.Default(), Dir: e.dir,
		Sources: []artifact.Source{{Editor: artifact.EditorVSCode, Product: "VS Code", UserDir: e.userDir}},
		Now:     func() time.Time { return e.now },
	}
	return e
}

func TestClaudeCaptureUsesAllTranscriptWorkspacesAndScansToolResults(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.cap.Sources = []artifact.Source{{Editor: artifact.EditorClaudeCode, Product: "Claude Code", UserDir: e.userDir}}
	first, second := t.TempDir(), t.TempDir()
	const id = "5bc00400-4027-46b2-b511-2a0db10a00cd"
	dir := filepath.Join(e.userDir, "projects", "session-project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, id+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(file)
	for _, row := range []map[string]any{
		{"type": "user", "sessionId": id, "cwd": first, "message": map[string]any{"role": "user", "content": "Check this only locally"}},
		{"type": "user", "sessionId": id, "cwd": second, "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "tool_result", "content": "ghp_abcdefghijklmnopqrstuvwxyz1234567890"}}}},
	} {
		if err := enc.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	e.now = time.Now().Add(time.Minute)
	e.cap.Config.ExcludeGlobs = []string{second}
	if got := e.cap.Once(ctx); got.Captured != 0 || got.Skipped != 1 {
		t.Fatalf("excluded transcript = %+v", got)
	}
	e.cap.Config.ExcludeGlobs = nil
	// Scratch a fresh snapshot so the capturer rechecks the changed policy.
	stamp := time.Now().Add(-time.Second)
	if err := os.Chtimes(file.Name(), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if got := e.cap.Once(ctx); got.Captured != 1 || got.Failed != 0 {
		t.Fatalf("captured transcript = %+v", got)
	}
	rows, err := e.st.Artifacts(ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].UploadState != model.UploadBlocked || rows[0].Workspace != first {
		t.Fatalf("expected a blocked Claude Code artifact, got %+v, %v", rows, err)
	}
}

// session writes a VS Code chat for a workspace folder and ages it past the settle time.
func (e *env) session(id, folder, text string) string {
	e.t.Helper()
	ws := filepath.Join(e.userDir, "workspaceStorage", "hash-"+id)
	if err := os.MkdirAll(filepath.Join(ws, "chatSessions"), 0o755); err != nil {
		e.t.Fatal(err)
	}
	folderJSON, _ := json.Marshal(map[string]string{"folder": "file://" + folder})
	if err := os.WriteFile(filepath.Join(ws, "workspace.json"), folderJSON, 0o644); err != nil {
		e.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(ws, "state.vscdb"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`); err != nil {
		e.t.Fatal(err)
	}
	path := filepath.Join(ws, "chatSessions", id+".jsonl")
	e.write(path, text)
	return path
}

func (e *env) write(path, text string) {
	e.t.Helper()
	snap, _ := json.Marshal(map[string]any{"kind": 0, "v": map[string]any{
		"version": 3, "requests": []any{map[string]any{"message": map[string]any{"text": text}}},
	}})
	if err := os.WriteFile(path, append(snap, '\n'), 0o644); err != nil {
		e.t.Fatal(err)
	}
	old := e.now.Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) rows() map[string]store.ArtifactRow {
	e.t.Helper()
	rows, err := e.st.Artifacts(context.Background(), 0)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]store.ArtifactRow{}
	for _, r := range rows {
		out[r.NativeID] = r
	}
	return out
}

func TestCaptureThenUnchangedThenRecaptureRemovesOldPayload(t *testing.T) {
	e := newEnv(t)
	path := e.session("s1", "/work/app", "first")
	ctx := context.Background()

	if res := e.cap.Once(ctx); res.Captured != 1 || res.Failed != 0 {
		t.Fatalf("first pass = %+v", res)
	}
	row := e.rows()["s1"]
	if row.UploadState != model.UploadEligible || !row.Supported || row.Workspace != "/work/app" {
		t.Fatalf("row = %+v", row)
	}
	if err := artifact.Verify(e.dir, row.Checksum); err != nil {
		t.Fatalf("payload: %v", err)
	}

	if res := e.cap.Once(ctx); res.Unchanged != 1 || res.Captured != 0 {
		t.Fatalf("second pass = %+v", res)
	}

	e.write(path, "second")
	if res := e.cap.Once(ctx); res.Captured != 1 {
		t.Fatalf("after change = %+v", res)
	}
	next := e.rows()["s1"]
	if next.Checksum == row.Checksum {
		t.Fatal("checksum did not change")
	}
	if _, err := os.Stat(artifact.Path(e.dir, row.Checksum)); !os.IsNotExist(err) {
		t.Error("the replaced payload file should have been removed")
	}
}

func TestCaptureSameContentNewMtimeIsUnchanged(t *testing.T) {
	e := newEnv(t)
	path := e.session("s1", "/work/app", "same")
	e.cap.Once(context.Background())
	older := e.now.Add(-2 * time.Minute)
	if err := os.Chtimes(path, older, older); err != nil {
		t.Fatal(err)
	}
	if res := e.cap.Once(context.Background()); res.Unchanged != 1 || res.Captured != 0 {
		t.Fatalf("pass = %+v", res)
	}
}

func TestCaptureWaitsForQuietChat(t *testing.T) {
	e := newEnv(t)
	path := e.session("s1", "/work/app", "streaming")
	if err := os.Chtimes(path, e.now, e.now); err != nil {
		t.Fatal(err)
	}
	if res := e.cap.Once(context.Background()); res.Captured != 0 || res.Skipped != 1 {
		t.Fatalf("pass = %+v", res)
	}
	e.now = e.now.Add(10 * time.Second)
	if res := e.cap.Once(context.Background()); res.Captured != 1 {
		t.Fatalf("after settling = %+v", res)
	}
}

func TestCapturePolicy(t *testing.T) {
	e := newEnv(t)
	e.cap.Config.ExcludeGlobs = []string{"**/private"}
	e.cap.Config.LocalOnlyGlobs = []string{"**/office"}
	e.session("excluded", "/home/me/private", "x")
	e.session("local", "/home/me/office", "x")
	e.session("secret", "/home/me/app", "token ghp_"+strings.Repeat("a", 36))
	e.session("plain", "/home/me/app", "nothing sensitive")

	res := e.cap.Once(context.Background())
	if res.Captured != 3 || res.Skipped != 1 {
		t.Fatalf("pass = %+v", res)
	}
	rows := e.rows()
	if _, ok := rows["excluded"]; ok {
		t.Error("an excluded workspace must not be captured")
	}
	if rows["local"].UploadState != model.UploadLocalOnly {
		t.Errorf("local = %s", rows["local"].UploadState)
	}
	if rows["secret"].UploadState != model.UploadBlocked || len(rows["secret"].ScanCategories) == 0 {
		t.Errorf("secret = %+v", rows["secret"])
	}
	if rows["plain"].UploadState != model.UploadEligible {
		t.Errorf("plain = %s", rows["plain"].UploadState)
	}
}

func TestCaptureProjectRules(t *testing.T) {
	e := newEnv(t)
	e.cap.Config.ExcludeProjects = []string{"dir:clientwork"}
	e.cap.Config.LocalOnlyProjects = []string{"dir:officeapp"}
	e.session("excluded", "/anywhere/clientwork", "x")
	e.session("local", "/elsewhere/OfficeApp", "x")
	e.session("plain", "/home/me/hobby", "x")

	res := e.cap.Once(context.Background())
	if res.Captured != 2 || res.Skipped != 1 {
		t.Fatalf("pass = %+v", res)
	}
	rows := e.rows()
	if _, ok := rows["excluded"]; ok {
		t.Error("an excluded project must not be captured")
	}
	if rows["local"].UploadState != model.UploadLocalOnly || rows["local"].ProjectID != "dir:officeapp" {
		t.Errorf("local = %+v", rows["local"])
	}
	if rows["plain"].UploadState != model.UploadEligible || rows["plain"].ProjectID != "dir:hobby" {
		t.Errorf("plain = %+v", rows["plain"])
	}
	projects, _ := e.st.Projects(context.Background())
	if len(projects) != 2 {
		t.Errorf("projects = %+v", projects)
	}
}

// setWorkspace replaces a session's workspace.json, written by e.session.
func (e *env) setWorkspace(id, workspaceJSON string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.userDir, "workspaceStorage", "hash-"+id, "workspace.json"), []byte(workspaceJSON), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func TestCaptureRulesCoverRemoteAndMultiRootWorkspaces(t *testing.T) {
	e := newEnv(t)
	e.cap.Config.ExcludeGlobs = append(e.cap.Config.ExcludeGlobs, "**/private")
	e.cap.Config.LocalOnlyProjects = []string{"github.com/acme/*"}

	// A chat over Remote-SSH: its git remote cannot be read here, so acme's rule cannot be checked.
	e.session("remote", "/ignored", "x")
	e.setWorkspace("remote", `{"folder":"vscode-remote://ssh-remote+devbox/home/me/acme-billing"}`)

	// A multi-root workspace whose second folder is excluded.
	root := t.TempDir()
	file := filepath.Join(root, "team.code-workspace")
	if err := os.WriteFile(file, []byte(`{"folders":[{"path":"app"},{"path":"private"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	e.session("multi", "/ignored", "x")
	e.setWorkspace("multi", `{"workspace":"file://`+file+`"}`)

	res := e.cap.Once(context.Background())
	if res.Captured != 1 || res.Skipped != 1 {
		t.Fatalf("pass = %+v", res)
	}
	rows := e.rows()
	if rows["remote"].UploadState != model.UploadLocalOnly {
		t.Errorf("remote chat = %s, want local-only", rows["remote"].UploadState)
	}
	if _, ok := rows["multi"]; ok {
		t.Error("a workspace with an excluded folder must not be captured")
	}
}

func TestCaptureRemoteWorkspacesSyncWhenAsked(t *testing.T) {
	e := newEnv(t)
	e.cap.Config.LocalOnlyProjects = []string{"github.com/acme/*"}
	e.cap.Config.UnknownWorkspaces = config.UnknownWorkspacesSync
	e.session("remote", "/ignored", "x")
	e.setWorkspace("remote", `{"folder":"vscode-remote://ssh-remote+devbox/home/me/hobby"}`)
	e.cap.Once(context.Background())
	if got := e.rows()["remote"].UploadState; got != model.UploadEligible {
		t.Errorf("remote chat = %s", got)
	}
}
