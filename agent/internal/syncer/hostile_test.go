package syncer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
