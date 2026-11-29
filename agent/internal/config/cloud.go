package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/crypt"
)

// DefaultServer is the production API. LC_SERVER or `letscontinue link --server` overrides it.
const DefaultServer = "https://api.letscontinue.app"

// Cloud is this machine's link to an account. The secret never leaves the machine; the server
// holds only its hash.
type Cloud struct {
	Server   string    `json:"server"`
	DeviceID string    `json:"deviceId"`
	Secret   string    `json:"secret"`
	UserID   string    `json:"userId"`
	LinkedAt time.Time `json:"linkedAt"`
}

func cloudPath(home string) string { return filepath.Join(home, "cloud.json") }
func keyPath(home string) string   { return filepath.Join(home, "key") }

// LoadCloud returns the link, or nil if this machine is not linked.
func LoadCloud(home string) (*Cloud, error) {
	raw, err := os.ReadFile(cloudPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Cloud
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Server == "" || c.Secret == "" {
		return nil, nil
	}
	return &c, nil
}

func SaveCloud(home string, c Cloud) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(cloudPath(home), append(raw, '\n'))
}

// ClearCloud forgets the link. The account key is kept unless removeKey is set.
func ClearCloud(home string, removeKey bool) error {
	for _, p := range []string{cloudPath(home)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if removeKey {
		if err := os.Remove(keyPath(home)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// LoadKey returns the account key, or ok=false if this machine has none.
func LoadKey(home string) (key crypt.Key, ok bool, err error) {
	raw, err := os.ReadFile(keyPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return crypt.Key{}, false, nil
	}
	if err != nil {
		return crypt.Key{}, false, err
	}
	key, err = crypt.KeyFromHex(string(raw))
	return key, err == nil, err
}

func SaveKey(home string, key crypt.Key) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	return writePrivate(keyPath(home), []byte(key.Hex()+"\n"))
}

// writePrivate writes a file only the owner can read, replacing any previous one atomically.
func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
