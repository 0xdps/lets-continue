package spool

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/normalize"
)

const adapterVersion = "0.1.0"

// File is one captured hook delivery on disk.
type File struct {
	Path string
	Doc  normalize.Document
}

type envelope struct {
	SpoolID        string          `json:"spoolId"`
	ReceivedAt     time.Time       `json:"receivedAt"`
	Source         string          `json:"source"`
	AdapterVersion string          `json:"adapterVersion"`
	Payload        json.RawMessage `json:"payload"`
}

// Write stores one hook payload as its own file. The write is renamed into
// place so a reader never observes a partial document.
func Write(incomingDir, source string, payload []byte) (string, error) {
	if err := os.MkdirAll(incomingDir, 0o700); err != nil {
		return "", err
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(payloadValue(payload))
	if err != nil {
		return "", err
	}
	env := envelope{
		SpoolID:        id,
		ReceivedAt:     time.Now().UTC(),
		Source:         source,
		AdapterVersion: adapterVersion,
		Payload:        body,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	final := filepath.Join(incomingDir, id+".json")
	tmp := filepath.Join(incomingDir, "."+id+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return final, nil
}

func payloadValue(payload []byte) any {
	if len(payload) == 0 {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal(payload, &v); err != nil {
		return map[string]any{"_unparsed": string(payload)}
	}
	if _, ok := v.(map[string]any); !ok {
		return map[string]any{"_value": v}
	}
	return json.RawMessage(payload)
}

// List returns incoming spool files in name order, skipping partial temp files.
func List(incomingDir string) ([]string, error) {
	entries, err := os.ReadDir(incomingDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || stringsHasDotPrefix(name) || filepath.Ext(name) != ".json" {
			continue
		}
		paths = append(paths, filepath.Join(incomingDir, name))
	}
	return paths, nil
}

func stringsHasDotPrefix(name string) bool {
	return len(name) > 0 && name[0] == '.'
}

// Read loads a spool envelope.
func Read(path string) (normalize.Document, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return normalize.Document{}, err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return normalize.Document{}, fmt.Errorf("spool %s: %w", filepath.Base(path), err)
	}
	doc := normalize.Document{
		SpoolID:        env.SpoolID,
		ReceivedAt:     env.ReceivedAt,
		Source:         env.Source,
		AdapterVersion: env.AdapterVersion,
	}
	if len(env.Payload) > 0 {
		if err := json.Unmarshal(env.Payload, &doc.Payload); err != nil {
			return normalize.Document{}, fmt.Errorf("spool payload %s: %w", filepath.Base(path), err)
		}
	}
	if doc.Payload == nil {
		doc.Payload = map[string]any{}
	}
	if doc.SpoolID == "" {
		doc.SpoolID = stringsTrimExt(filepath.Base(path))
	}
	return doc, nil
}

func stringsTrimExt(name string) string {
	return name[:len(name)-len(filepath.Ext(name))]
}

func newID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return time.Now().UTC().Format("20060102T150405.000000000") + "-" + hex.EncodeToString(buf[:]), nil
}
