package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const launchLabel = "app.letscontinue.agent"

// BinaryName is the helper's command. It was "lc" before 0.2.0; that name is taken by other tools
// on many machines, so the full name is used.
const BinaryName = "letscontinue"

// legacyBinaryName is what 0.1.x installed. Installing replaces it, and its hooks.
const legacyBinaryName = "lc"

// hookCommand matches our hook command inside a configured hook entry, under either name, with
// the path quoted (see shellQuote) or not.
var hookCommand = regexp.MustCompile(`(?:^|[/\s])(?:letscontinue|lc)['"]? hook(?:\s|$)`)

// shellQuote returns path ready to use in a shell command. The editors run hook commands through a
// shell, so a path with a space would break the hook, and other characters would be interpreted. A
// path of only plain characters is left as it is, so existing hook entries stay the same.
func shellQuote(path string) string {
	plain := path != ""
	for _, c := range path {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("/._-+:@%=,", c)) {
			plain = false
			break
		}
	}
	if plain {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

var cursorEvents = []string{
	"sessionStart",
	"sessionEnd",
	"beforeSubmitPrompt",
	"afterAgentResponse",
	"preToolUse",
	"postToolUse",
	"postToolUseFailure",
	"stop",
}

var vscodeEvents = []string{
	"SessionStart",
	"SessionEnd",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"Stop",
}

// Locations are the user-level hook files LetsContinue edits.
type Locations struct {
	CursorHooks string
	VSCodeHooks string
	LaunchAgent string
}

func UserLocations() (Locations, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Locations{}, err
	}
	return Locations{
		CursorHooks: filepath.Join(home, ".cursor", "hooks.json"),
		VSCodeHooks: filepath.Join(home, ".copilot", "hooks", "letscontinue.json"),
		LaunchAgent: filepath.Join(home, "Library", "LaunchAgents", launchLabel+".plist"),
	}, nil
}

// Install copies the current binary into ~/.lc/bin and registers hooks. Hooks and a binary left
// by an earlier version under the old name are replaced.
func Install(lcHome, exePath string, withAgent bool) (Locations, error) {
	if err := os.MkdirAll(filepath.Join(lcHome, "bin"), 0o700); err != nil {
		return Locations{}, err
	}
	dest := filepath.Join(lcHome, "bin", BinaryName)
	if filepath.Clean(exePath) != filepath.Clean(dest) {
		if err := copyFile(exePath, dest); err != nil {
			return Locations{}, err
		}
	}
	if err := os.Chmod(dest, 0o755); err != nil {
		return Locations{}, err
	}
	locs, err := UserLocations()
	if err != nil {
		return Locations{}, err
	}
	if err := mergeCursor(locs.CursorHooks, shellQuote(dest)+" hook --source cursor"); err != nil {
		return locs, err
	}
	if err := writeVSCode(locs.VSCodeHooks, shellQuote(dest)+" hook --source vscode"); err != nil {
		return locs, err
	}
	if withAgent && runtime.GOOS == "darwin" {
		if err := writeLaunchAgent(locs.LaunchAgent, dest, lcHome); err != nil {
			return locs, err
		}
	}
	// Nothing points at the old binary any more: the hooks and the login agent were rewritten above.
	// A running copy keeps its own file until it is restarted.
	if legacy := filepath.Join(lcHome, "bin", legacyBinaryName); filepath.Clean(legacy) != filepath.Clean(exePath) {
		if err := os.Remove(legacy); err != nil && !errors.Is(err, os.ErrNotExist) {
			return locs, err
		}
	}
	return locs, nil
}

func mergeCursor(path, command string) error {
	cfg := map[string]any{"version": 1, "hooks": map[string]any{}}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("cursor hooks: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if cfg["version"] == nil {
		cfg["version"] = 1
	}
	hooks, _ := cfg["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
		cfg["hooks"] = hooks
	}
	for _, event := range cursorEvents {
		hooks[event] = upsertCommand(hooks[event], command, true)
	}
	return writeJSON(path, cfg)
}

func writeVSCode(path, command string) error {
	hooks := map[string]any{}
	raw, err := os.ReadFile(path)
	if err == nil {
		var existing map[string]any
		if err := json.Unmarshal(raw, &existing); err != nil {
			return fmt.Errorf("vscode hooks: %w", err)
		}
		if h, ok := existing["hooks"].(map[string]any); ok {
			hooks = h
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, event := range vscodeEvents {
		hooks[event] = upsertCommand(hooks[event], command, false)
	}
	return writeJSON(path, map[string]any{"hooks": hooks})
}

func upsertCommand(existing any, command string, cursor bool) []any {
	var list []any
	if items, ok := existing.([]any); ok {
		list = items
	}
	filtered := make([]any, 0, len(list)+1)
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			filtered = append(filtered, item)
			continue
		}
		current, _ := m["command"].(string)
		if hookCommand.MatchString(current) {
			continue
		}
		filtered = append(filtered, item)
	}
	entry := map[string]any{"command": command}
	if cursor {
		entry["failClosed"] = false
	} else {
		entry["type"] = "command"
	}
	filtered = append(filtered, entry)
	return filtered
}

func writeLaunchAgent(path, bin, lcHome string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	logPath := filepath.Join(lcHome, "serve.log")
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>LC_HOME</key>
    <string>%s</string>
  </dict>
</dict>
</plist>
`, launchLabel, xmlEscape(bin), xmlEscape(logPath), xmlEscape(logPath), xmlEscape(lcHome))
	return os.WriteFile(path, []byte(body), 0o644)
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o600)
}

// copyFile replaces dst with a copy of src through a temporary file and a rename, so a running
// copy of dst (the login agent) keeps its own file and is never overwritten in place. macOS kills
// a process whose executable pages change under it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".lc-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Uninstall removes LetsContinue hook commands and the login agent plist.
func Uninstall() (Locations, error) {
	locs, err := UserLocations()
	if err != nil {
		return Locations{}, err
	}
	if err := removeCommands(locs.CursorHooks); err != nil {
		return locs, err
	}
	if err := removeCommands(locs.VSCodeHooks); err != nil {
		return locs, err
	}
	if err := os.Remove(locs.LaunchAgent); err != nil && !errors.Is(err, os.ErrNotExist) {
		return locs, err
	}
	return locs, nil
}

func removeCommands(path string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	hooks, _ := cfg["hooks"].(map[string]any)
	if hooks == nil {
		return nil
	}
	for event, existing := range hooks {
		items, ok := existing.([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(items))
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				kept = append(kept, item)
				continue
			}
			current, _ := m["command"].(string)
			if hookCommand.MatchString(current) {
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = kept
		}
	}
	return writeJSON(path, cfg)
}

// HookStatus reports whether the installed command is present.
func HookStatus() (cursor bool, vscode bool, err error) {
	locs, err := UserLocations()
	if err != nil {
		return false, false, err
	}
	cursor = fileContains(locs.CursorHooks, BinaryName+" hook --source cursor")
	vscode = fileContains(locs.VSCodeHooks, BinaryName+" hook --source vscode")
	return cursor, vscode, nil
}

func fileContains(path, needle string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), needle)
}
