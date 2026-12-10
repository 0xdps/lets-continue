package artifact

import (
	"os"
	"path/filepath"
	"runtime"
)

// Source is one application's local data directory.
type Source struct {
	Editor  string
	Product string // display name, such as "VS Code Insiders"
	UserDir string
}

// ClaudeSource resolves the directory used by Claude Code in this environment.
func ClaudeSource() (Source, error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Source{}, err
		}
		dir = filepath.Join(home, ".claude")
	}
	dir, err := filepath.Abs(dir)
	return Source{Editor: EditorClaudeCode, Product: "Claude Code", UserDir: dir}, err
}

// Sources lists the editor data directories that exist on this machine.
func Sources() []Source {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var base string
	switch runtime.GOOS {
	case "darwin":
		base = filepath.Join(home, "Library", "Application Support")
	case "linux":
		base = filepath.Join(home, ".config")
	default:
		return nil
	}
	candidates := []Source{
		{EditorCursor, "Cursor", filepath.Join(base, "Cursor", "User")},
		{EditorVSCode, "VS Code", filepath.Join(base, "Code", "User")},
		{EditorVSCode, "VS Code Insiders", filepath.Join(base, "Code - Insiders", "User")},
	}
	var out []Source
	for _, s := range candidates {
		if info, err := os.Stat(s.UserDir); err == nil && info.IsDir() {
			out = append(out, s)
		}
	}
	return out
}
