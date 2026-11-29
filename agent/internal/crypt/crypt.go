// Package crypt holds the account key and the sealing of everything that leaves the machine.
//
// One random 32-byte account key protects all of a user's data. Sub-keys are derived per purpose
// so a key used for one thing is never used for another. Sealed blobs are XChaCha20-Poly1305
// with a random nonce; associated data ties a blob to its purpose and position.
//
// Every sealed blob starts with "LC" and one byte naming its envelope format, so a blob written by a newer
// LetsContinue is recognised as such (ErrNewerFormat) instead of looking like damaged data. Your
// computers can run different versions for a while; the older one must hold such data back and
// ask to be updated, never treat it as unreadable.
package crypt

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const KeySize = 32

// ErrBadRecoveryKey means a recovery key is malformed or fails its checksum.
var ErrBadRecoveryKey = errors.New("that is not a valid recovery key")

// ErrOpen means a blob did not authenticate: wrong key, or it was altered or moved.
var ErrOpen = errors.New("could not decrypt: wrong key, or the data was altered")

// ErrNewerFormat means a blob was sealed by a newer version of LetsContinue than this one.
var ErrNewerFormat = errors.New("saved by a newer version of LetsContinue: update LetsContinue on this computer")

// Envelope formats. A new one gets the next number and keeps the old ones readable.
const (
	// envelopeV1: "LC", the version byte, a 24-byte random nonce, then XChaCha20-Poly1305
	// ciphertext under the "data/v1" sub-key.
	envelopeV1 byte = 1
	// envelopeLatest is what Seal writes and the newest one Open understands.
	envelopeLatest = envelopeV1
)

// magic starts every sealed blob. Without it, damaged data would often look like a newer format.
const magic = "LC"

const headerSize = len(magic) + 1

// IsNewerFormat reports whether a sealed blob uses an envelope newer than this build knows.
func IsNewerFormat(sealed []byte) bool {
	return len(sealed) >= headerSize && string(sealed[:len(magic)]) == magic && sealed[len(magic)] > envelopeLatest
}

// Key is the account key.
type Key [KeySize]byte

// NewKey creates a random account key.
func NewKey() (Key, error) {
	var k Key
	_, err := io.ReadFull(rand.Reader, k[:])
	return k, err
}

func (k Key) derive(label string) []byte {
	out := make([]byte, KeySize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, k[:], nil, []byte("letscontinue/"+label)), out); err != nil {
		panic(err) // HKDF over a 32-byte output cannot run out of data
	}
	return out
}

// Seal encrypts plaintext. aad is not encrypted but must be supplied again to Open.
func (k Key) Seal(plaintext, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(k.derive("data/v1"))
	if err != nil {
		return nil, err
	}
	out := make([]byte, headerSize+aead.NonceSize(), headerSize+aead.NonceSize()+len(plaintext)+aead.Overhead())
	copy(out, magic)
	out[len(magic)] = envelopeV1
	nonce := out[headerSize:]
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return aead.Seal(out, nonce, plaintext, aad), nil
}

// Open reverses Seal. It returns ErrNewerFormat for a blob from a newer LetsContinue and ErrOpen
// for anything that does not authenticate.
func (k Key) Open(sealed, aad []byte) ([]byte, error) {
	if len(sealed) < headerSize || string(sealed[:len(magic)]) != magic {
		return nil, ErrOpen
	}
	switch v := sealed[len(magic)]; {
	case v == envelopeV1:
	case v > envelopeLatest:
		return nil, ErrNewerFormat
	default:
		return nil, ErrOpen
	}
	aead, err := chacha20poly1305.NewX(k.derive("data/v1"))
	if err != nil {
		return nil, err
	}
	body := sealed[headerSize:]
	if len(body) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrOpen
	}
	plain, err := aead.Open(nil, body[:aead.NonceSize()], body[aead.NonceSize():], aad)
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}

// ChatKey is the server-visible identifier of a chat. It is a keyed hash, so the server can tell
// two uploads are the same chat but cannot learn which editor or native id it is.
func (k Key) ChatKey(editor, nativeID string) string {
	mac := hmac.New(sha256.New, k.derive("chat-id/v1"))
	mac.Write([]byte(editor + "/" + nativeID))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

const keyCheckText = "letscontinue key check v1"

// KeyCheck is a sealed known string. The server keeps one so a wrong recovery key is caught
// when linking a second machine.
func (k Key) KeyCheck() ([]byte, error) { return k.Seal([]byte(keyCheckText), []byte("key-check")) }

// VerifyKeyCheck reports whether the key opens the stored check.
func (k Key) VerifyKeyCheck(blob []byte) bool {
	plain, err := k.Open(blob, []byte("key-check"))
	return err == nil && string(plain) == keyCheckText
}

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

const recoveryPrefix = "lc1-"

// Recovery renders the key for a person to write down: "lc1-" and base32 in groups of five,
// ending in a two-byte checksum so a typo is caught before it is used.
func (k Key) Recovery() string {
	sum := sha256.Sum256(append([]byte("lc-recovery"), k[:]...))
	raw := append(append([]byte{}, k[:]...), sum[:2]...)
	s := enc.EncodeToString(raw)
	var groups []string
	for len(s) > 5 {
		groups = append(groups, s[:5])
		s = s[5:]
	}
	groups = append(groups, s)
	return recoveryPrefix + strings.Join(groups, "-")
}

// ParseRecovery reads a recovery key. Case, spaces and dashes are forgiven.
func ParseRecovery(s string) (Key, error) {
	s = strings.NewReplacer("-", "", " ", "", "\n", "", "\t", "").Replace(strings.ToUpper(s))
	s = strings.TrimPrefix(s, "LC1") // the base32 alphabet has no "1", so this is unambiguous
	raw, err := enc.DecodeString(s)
	if err != nil || len(raw) != KeySize+2 {
		return Key{}, ErrBadRecoveryKey
	}
	var k Key
	copy(k[:], raw[:KeySize])
	sum := sha256.Sum256(append([]byte("lc-recovery"), k[:]...))
	if raw[KeySize] != sum[0] || raw[KeySize+1] != sum[1] {
		return Key{}, ErrBadRecoveryKey
	}
	return k, nil
}

// Bytes and KeyFromBytes are for storing the key in a file.
func (k Key) Hex() string { return hex.EncodeToString(k[:]) }

func KeyFromHex(s string) (Key, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != KeySize {
		return Key{}, fmt.Errorf("stored key is damaged")
	}
	var k Key
	copy(k[:], raw)
	return k, nil
}
