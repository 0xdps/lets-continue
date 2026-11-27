// Package restore writes a captured chat back into an editor's own chat list as a new chat.
//
// Restore never overwrites an existing chat. Every write goes through one transaction (or one
// atomic file rename), and an undo manifest records exactly what was added so it can be reversed.
// The target editor must not be running: its main process caches storage and would overwrite
// the write, and a window reload does not show a restored chat (Phase 0).
package restore

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrEditorRunning means the target editor must be quit before a restore.
var ErrEditorRunning = errors.New("the editor is running")

// listProcesses returns the command line of every process. A variable so tests can fake it.
var listProcesses = func() ([]string, error) {
	out, err := exec.Command("ps", "-axo", "command=").Output()
	if err != nil {
		return nil, err
	}
	return strings.Split(string(out), "\n"), nil
}

// optionLike matches a command-line option, such as " -c" or " --flag". App names can contain
// " - " ("Visual Studio Code - Insiders"), so a dash alone is not an option.
var optionLike = regexp.MustCompile(` -{1,2}[A-Za-z]`)

// defaultDataDirs maps an application bundle to the data directory it uses when started without
// --user-data-dir.
var defaultDataDirs = map[string]string{
	"Cursor.app":                        "Cursor",
	"Visual Studio Code.app":            "Code",
	"Visual Studio Code - Insiders.app": "Code - Insiders",
}

// Running reports whether an editor is using the data directory that holds userDir (its "User"
// folder). It tells a scratch profile (started with --user-data-dir) apart from the default one,
// so testing in a scratch profile does not depend on whether your normal editor is open.
func Running(userDir string) (bool, error) {
	dataDir := filepath.Dir(filepath.Clean(userDir))
	lines, err := listProcesses()
	if err != nil {
		return false, fmt.Errorf("cannot list processes: %w", err)
	}
	return runningIn(lines, dataDir), nil
}

func runningIn(lines []string, dataDir string) bool {
	base := filepath.Base(dataDir)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, " --type=") {
			continue // helper processes; the main process is enough
		}
		// The process must be the editor itself. A shell or script whose command line merely
		// mentions the editor's path or flags is not the editor.
		i := strings.Index(line, ".app/Contents/MacOS/")
		if i < 0 {
			continue
		}
		exe := line[:i+len(".app")]
		if !strings.HasPrefix(exe, "/") || strings.Contains(exe, " /") || optionLike.MatchString(exe) {
			continue
		}
		// A profile started with --user-data-dir is identified by that directory.
		if j := strings.Index(line, "--user-data-dir"); j >= 0 {
			if strings.Contains(line[j:], dataDir) {
				return true
			}
			continue
		}
		// Otherwise the editor uses its application's default directory.
		if defaultDataDirs[exe[strings.LastIndex(exe, "/")+1:]] == base {
			return true
		}
	}
	return false
}
