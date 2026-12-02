package install

import (
	"os"
	"os/exec"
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

func TestHookCommandMatchesOnlyOurs(t *testing.T) {
	for command, want := range map[string]bool{
		"/Users/a b/.lc/bin/letscontinue hook --source cursor": true,
		"/Users/a b/.lc/bin/lc hook --source cursor":           true,
		"lc hook":                                  true,
		"/usr/local/bin/notletscontinue hook":      false,
		"/usr/local/bin/calc hook --source cursor": false,
		"other.sh":                                 false,
	} {
		if got := hookCommand.MatchString(command); got != want {
			t.Errorf("hookCommand.MatchString(%q) = %v, want %v", command, got, want)
		}
	}
}

// Upgrading from 0.1.x, which installed the helper as lc: the hooks are replaced, not doubled, and
// the old binary goes.
func TestInstallReplacesTheOldLcName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	lcHome := filepath.Join(home, ".lc")
	if err := os.MkdirAll(filepath.Join(lcHome, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(lcHome, "bin", "lc")
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	locs, err := UserLocations()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(locs.CursorHooks), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := mergeCursor(locs.CursorHooks, old+" hook --source cursor"); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "letscontinue")
	if err := os.WriteFile(exe, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Install(lcHome, exe, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(lcHome, "bin", "letscontinue")); string(got) != "new" {
		t.Fatalf("installed helper = %q", got)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old lc binary must be removed, stat err = %v", err)
	}
	raw, _ := os.ReadFile(locs.CursorHooks)
	if strings.Contains(string(raw), "/bin/lc hook") || strings.Count(string(raw), "letscontinue hook --source cursor") != len(cursorEvents) {
		t.Errorf("hooks must point at letscontinue once per event:\n%s", raw)
	}
	if c, _, _ := HookStatus(); !c {
		t.Error("HookStatus must see the new hooks")
	}
}

func TestHookCommandsQuoteTheirPath(t *testing.T) {
	for path, want := range map[string]string{
		"/Users/ada/.lc/bin/letscontinue":          "/Users/ada/.lc/bin/letscontinue",
		"/Users/Ada Lovelace/.lc/bin/letscontinue": "'/Users/Ada Lovelace/.lc/bin/letscontinue'",
		"/Users/o'brien/.lc/bin/letscontinue":      `'/Users/o'\''brien/.lc/bin/letscontinue'`,
		"/tmp/$(touch pwned)/letscontinue":         "'/tmp/$(touch pwned)/letscontinue'",
	} {
		if got := shellQuote(path); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", path, got, want)
		}
		// A quoted command is still recognised as ours, so a reinstall replaces it.
		if cmd := shellQuote(path) + " hook --source cursor"; !hookCommand.MatchString(cmd) {
			t.Errorf("not recognised: %s", cmd)
		}
	}
}

func TestAQuotedHookRunsFromAPathWithSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Ada Lovelace's Mac", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "letscontinue")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"ran $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", "-c", shellQuote(bin)+" hook --source cursor").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ran hook --source cursor" {
		t.Errorf("hook through a shell: %q %v", out, err)
	}
}
