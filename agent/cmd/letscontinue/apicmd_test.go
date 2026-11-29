package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/queue"
)

// apiHome points lc at an empty home (and an empty user home, so nothing real is read or written).
func apiHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("LC_HOME", home)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LC_SERVER", "")
	t.Setenv("LC_WEB", "")
	return home
}

// callAPI runs "lc api <args>" and returns the exit code and each JSON line it wrote.
func callAPI(t *testing.T, stdin string, args ...string) (int, []map[string]any) {
	t.Helper()
	var out bytes.Buffer
	oldOut, oldIn := apiStdout, apiStdin
	apiStdout, apiStdin = &out, strings.NewReader(stdin)
	defer func() { apiStdout, apiStdin = oldOut, oldIn }()
	code := run(append([]string{"api"}, args...))
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("output is not JSON: %q", line)
		}
		lines = append(lines, m)
	}
	return code, lines
}

func one(t *testing.T, code int, lines []map[string]any, wantCode int) map[string]any {
	t.Helper()
	if code != wantCode || len(lines) != 1 {
		t.Fatalf("exit %d with %d lines %v, want exit %d and one line", code, len(lines), lines, wantCode)
	}
	return lines[0]
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestAPIStateOnAFreshMachine(t *testing.T) {
	apiHome(t)
	code, lines := callAPI(t, "", "state")
	m := one(t, code, lines, 0)
	if m["linked"] != false || m["account"] != nil {
		t.Fatalf("fresh machine reported as linked: %v", m)
	}
	if agent := m["agent"].(map[string]any); agent["running"] != false || agent["installed"] != false {
		t.Fatalf("agent = %v", agent)
	}
	if r, ok := m["restores"].([]any); !ok || len(r) != 0 {
		t.Fatalf("restores = %v, want an empty list", m["restores"])
	}
	if m["api"] != float64(apiVersion) {
		t.Fatalf("api = %v", m["api"])
	}
}

func TestAPIErrorsAreJSON(t *testing.T) {
	apiHome(t)
	cases := map[string][]string{
		"usage":      {"no-such-op"},
		"not_linked": {"devices"},
		"not_found":  {"cancel", "q_20260101t000000_00000000"},
	}
	for want, args := range cases {
		code, lines := callAPI(t, "", args...)
		if got := errCode(one(t, code, lines, 1)); got != want {
			t.Errorf("%v: error code %q, want %q", args, got, want)
		}
	}
	code, lines := callAPI(t, "", "key")
	if got := errCode(one(t, code, lines, 1)); got != "not_linked" {
		t.Errorf("key on an unlinked machine: %q", got)
	}
}

func TestAPIPolicyRoundTrip(t *testing.T) {
	apiHome(t)
	code, lines := callAPI(t, "", "policy-set", "local-only", "github.com/acme/*")
	m := one(t, code, lines, 0)
	if got := m["localOnlyProjects"].([]any); len(got) != 1 || got[0] != "github.com/acme/*" {
		t.Fatalf("localOnlyProjects = %v", got)
	}
	// A project has one rule: excluding it moves it out of local-only.
	_, lines = callAPI(t, "", "policy-set", "exclude", "github.com/acme/*")
	if lo, ex := lines[0]["localOnlyProjects"].([]any), lines[0]["excludeProjects"].([]any); len(lo) != 0 || len(ex) != 1 {
		t.Fatalf("after exclude: localOnly=%v exclude=%v", lo, ex)
	}
	_, lines = callAPI(t, "", "policy-set", "remove", "github.com/acme/*")
	if ex := lines[0]["excludeProjects"].([]any); len(ex) != 0 {
		t.Fatalf("after remove: exclude=%v", ex)
	}
	code, lines = callAPI(t, "", "policy-set", "remove", "github.com/acme/*")
	if errCode(one(t, code, lines, 1)) != "usage" {
		t.Fatalf("removing a missing rule: %v", lines)
	}
}

func TestAPIRestoreRequests(t *testing.T) {
	home := apiHome(t)
	j, err := queue.Add(queue.Dir(home), queue.Job{Editor: "cursor", Product: "Cursor", Folder: "/x"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	code, lines := callAPI(t, "", "dismiss", j.ID)
	if errCode(one(t, code, lines, 1)) != "not_finished" {
		t.Fatalf("dismissing a queued request should fail: %v", lines)
	}
	code, lines = callAPI(t, "", "cancel", j.ID)
	req := one(t, code, lines, 0)["request"].(map[string]any)
	if req["status"] != queue.StatusCancelled {
		t.Fatalf("cancel: %v", req)
	}
	_, lines = callAPI(t, "", "state")
	if r := lines[0]["restores"].([]any); len(r) != 1 {
		t.Fatalf("state restores = %v", r)
	}
	code, lines = callAPI(t, "", "dismiss", j.ID)
	one(t, code, lines, 0)
	_, lines = callAPI(t, "", "results")
	if r := lines[0]["requests"].([]any); len(r) != 0 {
		t.Fatalf("results after dismiss = %v", r)
	}
}

// fakeServer implements the link endpoints and /v1/me, approving each link on its second poll.
type fakeServer struct {
	mu       sync.Mutex
	polls    int
	keyCheck *string
}

func (f *fakeServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/link/start", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"linkId": "l1", "userCode": "K7QM-4XPB", "expiresAt": time.Now().Add(10 * time.Minute).Format(time.RFC3339Nano)})
	})
	mux.HandleFunc("/v1/link/l1", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.polls++
		status := "pending"
		if f.polls%2 == 0 {
			status = "approved"
		}
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"status": status})
	})
	mux.HandleFunc("/v1/me", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"userId": "USR1", "deviceId": "d", "keyCheck": f.keyCheck})
	})
	mux.HandleFunc("/v1/key-check", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Blob string }
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.keyCheck = &body.Blob
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	return mux
}

func events(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		out = append(out, l["event"].(string))
	}
	return out
}

func TestAPILinkFirstAndSecondMachine(t *testing.T) {
	if testing.Short() {
		t.Skip("link polls every 2 seconds")
	}
	f := &fakeServer{}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()

	// First machine: creates the key and returns the recovery key once.
	apiHome(t)
	code, lines := callAPI(t, "", "link", "--server", srv.URL, "--web", "https://web.example")
	if code != 0 {
		t.Fatalf("link failed: %v", lines)
	}
	if got := strings.Join(events(lines), ","); got != "code,approved,linked" {
		t.Fatalf("events = %s", got)
	}
	if lines[0]["url"] != "https://web.example/link?code=K7QM-4XPB" {
		t.Fatalf("code event = %v", lines[0])
	}
	recovery, _ := lines[2]["recoveryKey"].(string)
	if !strings.HasPrefix(recovery, "lc1-") {
		t.Fatalf("first machine got no recovery key: %v", lines[2])
	}
	_, st := callAPI(t, "", "state")
	if st[0]["linked"] != true {
		t.Fatalf("state after link: %v", st[0])
	}

	// Second machine: asked for the key; a wrong one is refused and asked again.
	apiHome(t)
	code, lines = callAPI(t, "lc1-AAAAA-AAAAA\n"+recovery+"\n", "link", "--server", srv.URL)
	if code != 0 {
		t.Fatalf("second link failed: %v", lines)
	}
	if got := strings.Join(events(lines), ","); got != "code,approved,needs_recovery_key,needs_recovery_key,linked" {
		t.Fatalf("events = %s", got)
	}
	if lines[3]["error"] == nil {
		t.Fatalf("the second prompt should say why the first key was refused: %v", lines[3])
	}
	if _, ok := lines[4]["recoveryKey"]; ok {
		t.Fatal("a second machine must not be handed the recovery key in the link result")
	}

	// A third machine that gives up when asked ends with an error event.
	apiHome(t)
	code, lines = callAPI(t, "\n", "link", "--server", srv.URL)
	last := lines[len(lines)-1]
	if code != 1 || last["event"] != "error" || errCode(last) != "recovery_key_needed" {
		t.Fatalf("exit %d, last = %v", code, last)
	}
}
