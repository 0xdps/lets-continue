package artifact

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// workspaceDir writes workspaceStorage/<id>/workspace.json with the given JSON.
func workspaceDir(t *testing.T, id, workspaceJSON string) string {
	t.Helper()
	userDir := t.TempDir()
	dir := filepath.Join(userDir, "workspaceStorage", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(workspaceJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	return userDir
}

func TestWorkspaceFoldersOfAFolderWindow(t *testing.T) {
	if got := WorkspaceFolders(workspaceDir(t, "w", `{"folder":"file:///work/app"}`), "w"); !reflect.DeepEqual(got, []string{"/work/app"}) {
		t.Errorf("local folder: %v", got)
	}
	remote := "vscode-remote://ssh-remote%2Bdevbox/home/me/app"
	if got := WorkspaceFolders(workspaceDir(t, "w", `{"folder":"`+remote+`"}`), "w"); !reflect.DeepEqual(got, []string{remote}) {
		t.Errorf("a remote folder stays a URI: %v", got)
	}
	// The path Meta.Workspace records is unchanged: remote folders are still "".
	if got := workspaceFolder(workspaceDir(t, "w", `{"folder":"`+remote+`"}`), "w"); got != "" {
		t.Errorf("workspaceFolder = %q", got)
	}
	if got := WorkspaceFolders(t.TempDir(), "missing"); got != nil {
		t.Errorf("unreadable: %v", got)
	}
	if got := WorkspaceFolders(t.TempDir(), ""); got != nil {
		t.Errorf("no workspace: %v", got)
	}
}

func TestWorkspaceFoldersOfAMultiRootWorkspace(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "team.code-workspace")
	content := `{
	// comments and trailing commas are allowed in .code-workspace files
	"folders": [
		{ "path": "app" },
		{ "path": "/abs/olute", },
		{ "uri": "file:///from/uri" }, /* a block comment */
		{ "uri": "vscode-remote://ssh-remote+devbox/home/me/secret" },
		{ "name": "a string with // and /* inside", "path": "lib" },
	],
}`
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	got := WorkspaceFolders(workspaceDir(t, "w", `{"workspace":"file://`+file+`"}`), "w")
	want := []string{filepath.Join(root, "app"), "/abs/olute", "/from/uri", "vscode-remote://ssh-remote+devbox/home/me/secret", filepath.Join(root, "lib")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders = %v\nwant %v", got, want)
	}
	if got := WorkspaceFolders(workspaceDir(t, "w", `{"workspace":"file:///no/such.code-workspace"}`), "w"); got != nil {
		t.Errorf("unreadable workspace file: %v", got)
	}
}
