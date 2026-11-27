// Package project identifies which project a workspace belongs to, the same way on every machine.
//
// A project is a repository, identified by its normalized git remote, so a chat captured in
// ~/work/api on one laptop and ~/code/api on another is recognised as the same project.
package project

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	SourceGit    = "git"    // identified by remote URL: stable across machines
	SourceFolder = "folder" // no remote: only the folder name, so it may collide across machines
)

// Project is a repository identity.
type Project struct {
	// ID is "git:<host>/<owner>/<repo>" or "dir:<folder name>". Empty when the workspace is unknown.
	ID string
	// Repo is the normalized "<host>/<owner>/<repo>", empty without a remote.
	Repo   string
	Name   string
	Source string
}

// Known reports whether a project was identified.
func (p Project) Known() bool { return p.ID != "" }

var scpLike = regexp.MustCompile(`^(?:[^@/\s]+@)?([^:/\s]+):(.+)$`)

// NormalizeRemote turns any git remote URL into "<host>/<owner>/<repo>" in lower case, dropping
// credentials, ports, a trailing ".git" and the scheme. It returns "" for something unusable.
func NormalizeRemote(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var host, path string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else if m := scpLike.FindStringSubmatch(raw); m != nil {
		host, path = m[1], m[2]
	} else {
		return ""
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	path = strings.TrimSuffix(path, "/")
	if host == "" || path == "" {
		return ""
	}
	return strings.ToLower(host + "/" + path)
}

// Identify works out the project for a workspace folder. It runs git with a short timeout and
// never prompts. A folder that is not a repository, or has no remote, falls back to its name.
func Identify(ctx context.Context, dir string) Project {
	if dir == "" {
		return Project{}
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fallback(dir)
	}
	if repo := NormalizeRemote(gitRemote(ctx, dir)); repo != "" {
		return Project{ID: "git:" + repo, Repo: repo, Name: filepath.Base(repo), Source: SourceGit}
	}
	return fallback(dir)
}

func fallback(dir string) Project {
	name := filepath.Base(filepath.Clean(dir))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return Project{}
	}
	return Project{ID: "dir:" + strings.ToLower(name), Name: name, Source: SourceFolder}
}

// gitRemote returns the origin URL, or the first remote's URL when there is no origin.
func gitRemote(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	run := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	if url := run("config", "--get", "remote.origin.url"); url != "" {
		return url
	}
	out := run("config", "--get-regexp", `^remote\..*\.url$`)
	if line, _, _ := strings.Cut(out, "\n"); line != "" {
		if _, v, ok := strings.Cut(line, " "); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Matches reports whether the project matches any rule. A rule is a glob over the normalized
// repository, such as "github.com/acme/*" (one level) or "github.com/acme/**" (any depth).
// A project without a remote is matched by its ID, such as "dir:scratch".
func Matches(p Project, rules []string) bool {
	target := p.Repo
	if target == "" {
		target = p.ID
	}
	if target == "" {
		return false
	}
	for _, rule := range rules {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "" {
			continue
		}
		if prefix, ok := strings.CutSuffix(rule, "/**"); ok {
			if target == prefix || strings.HasPrefix(target, prefix+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(rule, target); ok {
			return true
		}
	}
	return false
}

// Resolver caches Identify results, because a workspace's project rarely changes and git is slow.
type Resolver struct {
	TTL time.Duration

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	p  Project
	at time.Time
}

func (r *Resolver) Resolve(ctx context.Context, dir string) Project {
	ttl := r.TTL
	if ttl == 0 {
		ttl = 10 * time.Minute
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cache == nil {
		r.cache = map[string]cached{}
	}
	if c, ok := r.cache[dir]; ok && time.Since(c.at) < ttl {
		return c.p
	}
	p := Identify(ctx, dir)
	r.cache[dir] = cached{p, time.Now()}
	return p
}
