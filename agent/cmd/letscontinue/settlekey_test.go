package main

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/crypt"
)

// An account set up by a newer LetsContinue must ask for an update, not call the recovery key wrong.
func TestKeyCheckFromANewerVersionAsksForAnUpdate(t *testing.T) {
	key, _ := crypt.NewKey()
	blob, err := key.KeyCheck()
	if err != nil {
		t.Fatal(err)
	}
	blob[2]++ // "LC" then the envelope version
	check := base64.StdEncoding.EncodeToString(blob)

	_, _, err = settleKey(context.Background(), t.TempDir(), nil, cloud.Me{KeyCheck: &check}, key.Recovery(), nil)
	if !errors.Is(err, crypt.ErrNewerFormat) {
		t.Fatalf("got %v, want ErrNewerFormat", err)
	}
	if code := classify(err); code != "update_required" {
		t.Errorf("classified as %q", code)
	}
}
