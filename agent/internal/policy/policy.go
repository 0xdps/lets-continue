// Package policy decides what happens to a chat under the exclude and local-only rules.
//
// Rules are checked against every folder of the chat's workspace, and the strictest result wins:
// a multi-root workspace with one excluded folder is excluded.
//
// Some folders cannot be fully checked: a remote folder (SSH, dev container, WSL) reported as a
// URI, a path that is not on this computer when there are repository rules (its git remote cannot
// be read, so "github.com/acme/*" could never match it), or no folder at all. When rules of your
// own apply and a chat's workspace cannot be fully checked, the chat stays local-only rather than
// risk uploading what a rule would have kept. Without rules of your own nothing changes, and
// unknownWorkspaces "sync" turns this off.
package policy

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/match"
	"github.com/0xdps/lets-continue/agent/internal/project"
)

// Outcome is what the rules allow for a chat.
type Outcome int

const (
	// Eligible chats are captured and may be uploaded.
	Eligible Outcome = iota
	// LocalOnly chats are captured but never uploaded.
	LocalOnly
	// Excluded chats are not captured at all.
	Excluded
)

func (o Outcome) String() string {
	switch o {
	case LocalOnly:
		return "local-only"
	case Excluded:
		return "excluded"
	}
	return "eligible"
}

// Resolver finds the project a local folder belongs to.
type Resolver interface {
	Resolve(ctx context.Context, dir string) project.Project
}

// Decision is the outcome, and the project of the first local folder (unknown if there is none),
// which is recorded with the chat.
type Decision struct {
	Outcome Outcome
	Project project.Project
	// Unknown is true when at least one folder could not be checked.
	Unknown bool
}

// Decide applies the rules in cfg to a chat whose workspace has these folders. A folder is a
// path, or a URI for one that is not on this computer.
func Decide(ctx context.Context, cfg config.Config, r Resolver, folders []string) Decision {
	var d Decision
	localOnly := false
	first := true
	for _, folder := range folders {
		dir, ok := asPath(folder)
		if !ok {
			d.Unknown = true
			continue
		}
		proj := r.Resolve(ctx, dir)
		if first {
			d.Project, first = proj, false
		}
		if match.Any(dir, cfg.ExcludeGlobs) || project.Matches(proj, cfg.ExcludeProjects) {
			d.Outcome = Excluded
			return d
		}
		if match.Any(dir, cfg.LocalOnlyGlobs) || project.Matches(proj, cfg.LocalOnlyProjects) {
			localOnly = true
		}
		// A repository rule can only match a folder whose git remote was read. A folder that is not
		// here (a remote machine's path in a hook) has none, so those rules went unchecked.
		if proj.Repo == "" && hasRepositoryRules(cfg) && !isDir(dir) {
			d.Unknown = true
		}
	}
	if len(folders) == 0 {
		d.Unknown = true
	}
	switch {
	case localOnly:
		d.Outcome = LocalOnly
	case d.Unknown && HasOwnRules(cfg) && cfg.UnknownWorkspaces != config.UnknownWorkspacesSync:
		d.Outcome = LocalOnly
	}
	return d
}

// HasOwnRules reports whether the person set any exclude or local-only rule beyond the defaults,
// which only name secret files.
func HasOwnRules(cfg config.Config) bool {
	if len(cfg.LocalOnlyGlobs) > 0 || len(cfg.ExcludeProjects) > 0 || len(cfg.LocalOnlyProjects) > 0 {
		return true
	}
	defaults := config.Default().ExcludeGlobs
	for _, g := range cfg.ExcludeGlobs {
		if !slices.Contains(defaults, g) {
			return true
		}
	}
	return false
}

func hasRepositoryRules(cfg config.Config) bool {
	for _, rules := range [][]string{cfg.ExcludeProjects, cfg.LocalOnlyProjects} {
		for _, rule := range rules {
			if rule = strings.TrimSpace(rule); rule != "" && !strings.HasPrefix(strings.ToLower(rule), "dir:") {
				return true
			}
		}
	}
	return false
}

// asPath returns the folder as a path, or false for a URI of a folder on another machine.
func asPath(folder string) (string, bool) {
	if folder == "" {
		return "", false
	}
	scheme, rest, ok := strings.Cut(folder, "://")
	if !ok {
		return folder, true
	}
	if scheme != "file" {
		return "", false
	}
	if strings.HasPrefix(rest, "/") {
		return rest, true
	}
	// file://host/path: only this computer.
	host, path, _ := strings.Cut(rest, "/")
	if host != "localhost" {
		return "", false
	}
	return "/" + path, true
}

func isDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}
