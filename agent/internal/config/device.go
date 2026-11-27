package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Device identifies this machine to LetsContinue. The ID is created once, kept in the home
// directory, and stamped on every event this machine captures so histories from different
// machines never collide.
type Device struct {
	ID        string    `json:"deviceId"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"createdAt"`
}

// LoadDevice returns this machine's device, creating it on first use.
func LoadDevice(home string) (Device, error) {
	path := filepath.Join(home, "device.json")
	raw, err := os.ReadFile(path)
	if err == nil {
		var d Device
		if err := json.Unmarshal(raw, &d); err != nil {
			return Device{}, err
		}
		if d.ID != "" {
			return d, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Device{}, err
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Device{}, err
	}
	label, _ := os.Hostname()
	d := Device{ID: "dev_" + hex.EncodeToString(id[:]), Label: label, CreatedAt: time.Now().UTC()}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return Device{}, err
	}
	raw, err = json.MarshalIndent(d, "", "  ")
	if err != nil {
		return Device{}, err
	}
	return d, os.WriteFile(path, append(raw, '\n'), 0o600)
}
