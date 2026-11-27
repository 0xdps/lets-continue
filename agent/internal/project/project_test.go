package project

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func TestNormalizeRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/Acme/API.git":                 "github.com/acme/api",
		"https://github.com/acme/api":                     "github.com/acme/api",
		"git@github.com:Acme/api.git":                     "github.com/acme/api",
		"ssh://git@github.com:22/acme/api.git":            "github.com/acme/api",
		"https://user:ghp_secrettoken@github.com/a/b.git": "github.com/a/b",
		"git@gitlab.example.com:group/sub/repo.git":       "gitlab.example.com/group/sub/repo",
		"  https://github.com/acme/api/  ":                "github.com/acme/api",
		"":                                                "",
		"not a remote":                                    "",
		"https://github.com":                              "",
		"/local/path/repo.git":                            "",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeRemoteNeverKeepsCredentials(t *testing.T) {
	got := NormalizeRemote("https://me:hunter2@github.com/acme/api.git")
	if got != "github.com/acme/api" {
		t.Fatalf("got %q", got)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestIdentifyUsesRemoteFromAnySubfolder(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "remote", "add", "origin", "git@github.com:Acme/Billing.git")
	sub := dir + "/pkg/deep"
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dir, sub} {
		p := Identify(context.Background(), d)
		if p.ID != "git:github.com/acme/billing" || p.Name != "billing" || p.Source != SourceGit || p.Repo != "github.com/acme/billing" {
			t.Errorf("Identify(%s) = %+v", d, p)
		}
	}
}

func TestIdentifyFallsBackToFirstRemoteThenFolder(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "remote", "add", "upstream", "https://github.com/acme/lib.git")
	if p := Identify(context.Background(), dir); p.ID != "git:github.com/acme/lib" {
		t.Errorf("without origin: %+v", p)
	}
	plain := t.TempDir()
	p := Identify(context.Background(), plain)
	if p.Source != SourceFolder || p.Repo != "" || p.ID == "" {
		t.Errorf("no remote: %+v", p)
	}
}

func TestIdentifyUnknownAndMissing(t *testing.T) {
	if p := Identify(context.Background(), ""); p.Known() {
		t.Errorf("empty dir: %+v", p)
	}
	if p := Identify(context.Background(), "/no/such/place/MyApp"); p.ID != "dir:myapp" {
		t.Errorf("missing dir: %+v", p)
	}
}

func TestResolverCaches(t *testing.T) {
	r := &Resolver{}
	a := r.Resolve(context.Background(), "/no/such/Cached")
	b := r.Resolve(context.Background(), "/no/such/Cached")
	if a != b || len(r.cache) != 1 {
		t.Errorf("a=%+v b=%+v cache=%d", a, b, len(r.cache))
	}
}

func TestMatches(t *testing.T) {
	api := Project{ID: "git:github.com/acme/api", Repo: "github.com/acme/api"}
	deep := Project{ID: "git:gitlab.com/g/sub/repo", Repo: "gitlab.com/g/sub/repo"}
	scratch := Project{ID: "dir:scratch"}
	cases := []struct {
		p     Project
		rules []string
		want  bool
	}{
		{api, []string{"github.com/acme/*"}, true},
		{api, []string{"GitHub.com/Acme/API"}, true},
		{api, []string{"github.com/other/*"}, false},
		{api, []string{"github.com/acme/**"}, true},
		{api, []string{"github.com/acm/**"}, false},
		{deep, []string{"gitlab.com/g/*"}, false},
		{deep, []string{"gitlab.com/g/**"}, true},
		{scratch, []string{"dir:scratch"}, true},
		{api, []string{"", "  "}, false},
		{Project{}, []string{"**"}, false},
		{api, nil, false},
	}
	for i, c := range cases {
		if got := Matches(c.p, c.rules); got != c.want {
			t.Errorf("case %d: Matches(%+v, %v) = %v", i, c.p, c.rules, got)
		}
	}
}
