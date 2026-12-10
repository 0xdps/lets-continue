package cloud

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTheSecretIsOnlySentOverHTTPSOrToThisComputer(t *testing.T) {
	for _, ok := range []string{"https://api.letscontinue.app", "http://localhost:8787", "http://127.0.0.1:8787", "http://[::1]:8787"} {
		if err := CheckServer(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://api.letscontinue.app", "http://192.168.1.5:8787", "ftp://x", "api.letscontinue.app", ""} {
		if err := CheckServer(bad); !errors.Is(err, ErrInsecureServer) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	// A client saved with an http address refuses to send anything.
	c := New("http://sync.example.com", "secret")
	if _, err := c.Me(context.Background()); !errors.Is(err, ErrInsecureServer) {
		t.Errorf("request over plain http: %v", err)
	}
}

func TestAnOversizedResponseIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat("x", 1<<20)
		for i := 0; i <= maxResponseBytes>>20; i++ {
			_, _ = w.Write([]byte(chunk))
		}
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "secret").GetEvents(context.Background(), strings.Repeat("a", 64)); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("err = %v", err)
	}
}

func TestIdentifiersAreEscapedInPaths(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.URL.EscapedPath() }))
	defer srv.Close()
	_ = New(srv.URL, "secret").DeleteChat(context.Background(), "../../v1/devices/x/revoke")
	if got != "/v1/chats/..%2F..%2Fv1%2Fdevices%2Fx%2Frevoke" {
		t.Errorf("path = %s", got)
	}
}
