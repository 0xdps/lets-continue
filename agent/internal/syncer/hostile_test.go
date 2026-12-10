package syncer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/store"
)

// hostileServer answers listings with whatever the test gives it, as a broken or compromised
// server could.
func hostileServer(t *testing.T, events func(after string) string, artifacts string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/events":
			_, _ = w.Write([]byte(events(r.URL.Query().Get("after"))))
		case r.URL.Path == "/v1/artifacts":
			_, _ = w.Write([]byte(artifacts))
		case r.URL.Path == "/v1/devices":
			_, _ = w.Write([]byte(`{"devices":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// within fails the test if fn does not return in time, instead of hanging the suite.
func within(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatal("did not finish: the agent would loop forever")
	}
}

func TestMalformedServerIdentifiersAreSkippedNotFatal(t *testing.T) {
	srv := hostileServer(t, func(after string) string {
		if after == "0" {
			return `{"batches":[{"server_seq":1,"batch_id":"x","device_id":"dev_b","chat_key":"y","size":1}]}`
		}
		return `{"batches":[]}`
	}, `{"artifacts":[{"chat_key":"z","upload_id":"","chunks":0,"size":-1,"meta":"","device_id":"dev_b","updated_at":""}]}`)
	m := newMachine(t, srv, mustKey(t), "dev_a")
	var rep Report
	within(t, 5*time.Second, func() {
		if err := m.eng.PullEvents(context.Background(), &rep); err != nil {
			t.Errorf("pull events: %v", err)
		}
		if err := m.eng.PullArtifacts(context.Background(), &rep); err != nil {
			t.Errorf("pull chats: %v", err)
		}
	})
	if rep.BadBatches != 2 {
		t.Errorf("bad batches = %d, want the malformed batch and chat skipped", rep.BadBatches)
	}
	if cursor, _ := m.st.State(context.Background(), cursorKey); cursor != "1" {
		t.Errorf("cursor = %q: a skipped batch is still passed", cursor)
	}
}

func TestAnEventListThatDoesNotAdvanceStops(t *testing.T) {
	// Always the same batch, whatever the cursor.
	srv := hostileServer(t, func(string) string {
		return `{"batches":[{"server_seq":1,"batch_id":"` + strings.Repeat("a", 64) + `","device_id":"dev_a","chat_key":"` + strings.Repeat("b", 32) + `","size":1}]}`
	}, `{"artifacts":[]}`)
	m := newMachine(t, srv, mustKey(t), "dev_a")
	var err error
	within(t, 5*time.Second, func() { err = m.eng.PullEvents(context.Background(), &Report{}) })
	if err == nil || !strings.Contains(err.Error(), "out of order") {
		t.Errorf("err = %v", err)
	}
}

func TestAPanickingStepFailsTheCycleNotTheAgent(t *testing.T) {
	var rep Report
	err := guard(context.Background(), func(context.Context, *Report) error {
		var s []string
		_ = s[3] // the kind of slip a malformed server value used to cause
		return nil
	}, &rep)
	if err == nil || !strings.Contains(err.Error(), "unexpectedly") {
		t.Errorf("err = %v", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Error("wrong error")
	}
}

func TestDownloadChecksWhatTheListingClaims(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	a.addArtifact(t, "n1", "t", []byte("conversation"), time.Now().Add(-time.Hour))
	runOK(t, a)
	runOK(t, b)
	remote, _ := b.st.RemoteArtifacts(context.Background())
	good := remote[0]

	outside := filepath.Join(filepath.Dir(b.dir), "planted")
	for name, r := range map[string]func(r *store.RemoteArtifact){
		"a checksum that is a path":       func(r *store.RemoteArtifact) { r.Checksum = "../planted" },
		"a checksum that is not hex":      func(r *store.RemoteArtifact) { r.Checksum = strings.Repeat("z", 64) },
		"a declared size that is smaller": func(r *store.RemoteArtifact) { r.Size = good.Size - 1 },
		"a declared size that is larger":  func(r *store.RemoteArtifact) { r.Size = good.Size + 1 },
		"a size the chunks cannot hold":   func(r *store.RemoteArtifact) { r.Size = int64(r.Chunks)*chunkSize + 1 },
		"too many chunks":                 func(r *store.RemoteArtifact) { r.Chunks = maxChunks + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			bad := good
			r(&bad)
			if _, err := b.eng.Download(context.Background(), bad); err == nil {
				t.Fatal("downloaded anyway")
			}
			if entries, _ := os.ReadDir(b.dir); len(entries) != 0 {
				t.Errorf("a refused download must leave nothing behind: %v", entries)
			}
			if _, err := os.Stat(outside + ".json.gz"); err == nil {
				t.Error("wrote outside the artifacts folder")
			}
		})
	}
	if _, err := b.eng.Download(context.Background(), good); err != nil {
		t.Errorf("the genuine chat: %v", err)
	}
}
