package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeCursorKeepsOtherHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	if err := os.WriteFile(path, []byte("{\n  \"version\": 1,\n  \"hooks\": {\n    \"stop\": [{\"command\": \"other.sh\"}]\n  }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeCursor(path, "/opt/lc hook --source cursor"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, part := range []string{"other.sh", "lc hook --source cursor", "beforeSubmitPrompt", "failClosed"} {
		if !strings.Contains(body, part) {
			t.Fatalf("merged hooks missing %s:\n%s", part, body)
		}
	}
	if err := removeCommands(path); err != nil {
		t.Fatal(err)
	}
	cleaned, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cleaned), "lc hook") || !strings.Contains(string(cleaned), "other.sh") {
		t.Fatalf("uninstall result:\n%s", cleaned)
	}
}

func TestHookCommandMatchesOnlyLC(t *testing.T) {
	for command, want := range map[string]bool{
		"/Users/a b/.lc/bin/lc hook --source cursor": true,
		"lc hook": true,
		"/usr/local/bin/calc hook --source cursor": false,
		"other.sh": false,
	} {
		if got := hookCommand.MatchString(command); got != want {
			t.Errorf("hookCommand.MatchString(%q) = %v, want %v", command, got, want)
		}
	}
}
