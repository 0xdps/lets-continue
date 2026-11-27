package crypt

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestSealOpenRoundTripAndBinding(t *testing.T) {
	k, _ := NewKey()
	msg := []byte("secret chat text")
	sealed, err := k.Seal(msg, []byte("events|chatA"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, msg) {
		t.Fatal("ciphertext contains the plaintext")
	}
	got, err := k.Open(sealed, []byte("events|chatA"))
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("got %q err %v", got, err)
	}
	if _, err := k.Open(sealed, []byte("events|chatB")); !errors.Is(err, ErrOpen) {
		t.Error("a blob moved to another chat must not open")
	}
	other, _ := NewKey()
	if _, err := other.Open(sealed, []byte("events|chatA")); !errors.Is(err, ErrOpen) {
		t.Error("the wrong key must not open")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := k.Open(sealed, []byte("events|chatA")); !errors.Is(err, ErrOpen) {
		t.Error("an altered blob must not open")
	}
	if _, err := k.Open([]byte("short"), nil); !errors.Is(err, ErrOpen) {
		t.Error("a truncated blob must not open")
	}
	a, _ := k.Seal(msg, nil)
	b, _ := k.Seal(msg, nil)
	if bytes.Equal(a, b) {
		t.Error("nonces must be random")
	}
}

func TestChatKeyIsStableKeyedAndOpaque(t *testing.T) {
	k, _ := NewKey()
	other, _ := NewKey()
	id := k.ChatKey("cursor", "abc")
	if len(id) != 32 || id != k.ChatKey("cursor", "abc") {
		t.Errorf("not stable: %q", id)
	}
	if id == k.ChatKey("vscode", "abc") || id == k.ChatKey("cursor", "abd") || id == other.ChatKey("cursor", "abc") {
		t.Error("chat key must depend on editor, id and account key")
	}
	if strings.Contains(id, "abc") {
		t.Error("chat key must not reveal the id")
	}
}

func TestRecoveryKeyRoundTripAndTypoDetection(t *testing.T) {
	k, _ := NewKey()
	text := k.Recovery()
	if !strings.HasPrefix(text, "lc1-") {
		t.Fatalf("recovery = %s", text)
	}
	for _, variant := range []string{text, strings.ToLower(text), strings.ReplaceAll(text, "-", " "), "  " + text + "\n"} {
		got, err := ParseRecovery(variant)
		if err != nil || got != k {
			t.Errorf("ParseRecovery(%q) = %v", variant, err)
		}
	}
	runes := []rune(text)
	i := len(runes) / 2
	for runes[i] == '-' {
		i++
	}
	if runes[i] == 'A' {
		runes[i] = 'B'
	} else {
		runes[i] = 'A'
	}
	if _, err := ParseRecovery(string(runes)); !errors.Is(err, ErrBadRecoveryKey) {
		t.Error("a single changed character must be rejected")
	}
	for _, bad := range []string{"", "lc1-", "hello", text[:20]} {
		if _, err := ParseRecovery(bad); !errors.Is(err, ErrBadRecoveryKey) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestKeyCheck(t *testing.T) {
	k, _ := NewKey()
	other, _ := NewKey()
	blob, err := k.KeyCheck()
	if err != nil {
		t.Fatal(err)
	}
	if !k.VerifyKeyCheck(blob) || other.VerifyKeyCheck(blob) || k.VerifyKeyCheck([]byte("junk")) {
		t.Error("key check must accept only the right key")
	}
}

func TestKeyHexRoundTrip(t *testing.T) {
	k, _ := NewKey()
	got, err := KeyFromHex(k.Hex() + "\n")
	if err != nil || got != k {
		t.Errorf("got %v err %v", got, err)
	}
	if _, err := KeyFromHex("abcd"); err == nil {
		t.Error("short key accepted")
	}
}
