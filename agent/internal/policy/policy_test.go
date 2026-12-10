package policy

import (
	"context"
	"testing"

	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/project"
)

const remote = "vscode-remote://ssh-remote+devbox/home/me/acme-billing"

func rules(change func(*config.Config)) config.Config {
	cfg := config.Default()
	change(&cfg)
	return cfg
}

func decide(cfg config.Config, folders ...string) Decision {
	return Decide(context.Background(), cfg, &project.Resolver{}, folders)
}

func TestWithoutRulesOfYourOwnNothingChanges(t *testing.T) {
	cfg := config.Default() // only the default secret-file globs
	if HasOwnRules(cfg) {
		t.Fatal("the defaults are not rules of your own")
	}
	for _, folders := range [][]string{{remote}, {}, {"/not/on/this/computer"}} {
		if got := decide(cfg, folders...).Outcome; got != Eligible {
			t.Errorf("%v: %s", folders, got)
		}
	}
}

func TestAFolderThatCannotBeCheckedStaysLocalOnly(t *testing.T) {
	cfg := rules(func(c *config.Config) { c.LocalOnlyProjects = []string{"github.com/acme/*"} })
	for name, folders := range map[string][]string{
		"remote over SSH":               {remote},
		"dev container":                 {"vscode-remote://dev-container+abc/workspaces/app"},
		"WSL":                           {"vscode-remote://wsl+Ubuntu/home/me/app"},
		"no folder":                     {},
		"a path that is not here":       {"/home/me/acme-billing"},
		"a file URI from another host":  {"file://devbox/home/me/app"},
		"one root of several is remote": {t.TempDir(), remote},
	} {
		d := decide(cfg, folders...)
		if d.Outcome != LocalOnly || !d.Unknown {
			t.Errorf("%s: %s (unknown %v)", name, d.Outcome, d.Unknown)
		}
	}
	sync := rules(func(c *config.Config) {
		c.LocalOnlyProjects = []string{"github.com/acme/*"}
		c.UnknownWorkspaces = config.UnknownWorkspacesSync
	})
	if got := decide(sync, remote).Outcome; got != Eligible {
		t.Errorf("unknownWorkspaces sync: %s", got)
	}
}

func TestAFolderHereWithoutARepositoryIsChecked(t *testing.T) {
	cfg := rules(func(c *config.Config) { c.LocalOnlyProjects = []string{"github.com/acme/*"} })
	d := decide(cfg, t.TempDir())
	if d.Outcome != Eligible || d.Unknown {
		t.Errorf("%s (unknown %v)", d.Outcome, d.Unknown)
	}
}

func TestFolderNameRulesWorkOnAnyPath(t *testing.T) {
	cfg := rules(func(c *config.Config) {
		c.ExcludeProjects = []string{"dir:clientwork"}
		c.LocalOnlyProjects = []string{"dir:officeapp"}
	})
	if got := decide(cfg, "/anywhere/clientwork").Outcome; got != Excluded {
		t.Errorf("excluded by name: %s", got)
	}
	if got := decide(cfg, "/elsewhere/OfficeApp").Outcome; got != LocalOnly {
		t.Errorf("local-only by name: %s", got)
	}
	if got := decide(cfg, "/home/me/hobby").Outcome; got != Eligible {
		t.Errorf("no rule: %s", got)
	}
}

func TestEveryRootOfAWorkspaceCounts(t *testing.T) {
	cfg := rules(func(c *config.Config) {
		c.ExcludeGlobs = append(c.ExcludeGlobs, "**/private")
		c.LocalOnlyGlobs = []string{"**/office"}
	})
	if got := decide(cfg, "/home/me/app", "/home/me/private").Outcome; got != Excluded {
		t.Errorf("second root excluded: %s", got)
	}
	if got := decide(cfg, "/home/me/app", "/home/me/office").Outcome; got != LocalOnly {
		t.Errorf("second root local-only: %s", got)
	}
	if got := decide(cfg, "/home/me/office", "/home/me/private").Outcome; got != Excluded {
		t.Errorf("excluded beats local-only: %s", got)
	}
	if d := decide(cfg, "/home/me/app", "/home/me/office"); d.Project.ID != "dir:app" {
		t.Errorf("project of the first root: %+v", d.Project)
	}
}

func TestFileURIs(t *testing.T) {
	for in, want := range map[string]string{"/a/b": "/a/b", "file:///a/b": "/a/b", "file://localhost/a/b": "/a/b"} {
		if got, ok := asPath(in); !ok || got != want {
			t.Errorf("%s -> %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", remote, "file://devbox/a"} {
		if _, ok := asPath(in); ok {
			t.Errorf("%s should not be a local path", in)
		}
	}
}
