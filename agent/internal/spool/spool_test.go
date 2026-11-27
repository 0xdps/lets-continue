package spool

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "incoming")
	path, err := Write(dir, "cursor", []byte(`{"hook_event_name":"stop","conversation_id":"c1"}`))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("spool file mode = %v, want owner-only", info.Mode().Perm())
	}
	doc, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Source != "cursor" || doc.SpoolID == "" || doc.ReceivedAt.IsZero() || doc.AdapterVersion == "" {
		t.Errorf("doc = %+v", doc)
	}
	if doc.Payload["conversation_id"] != "c1" {
		t.Errorf("payload = %v", doc.Payload)
	}
	if !strings.HasSuffix(path, doc.SpoolID+".json") {
		t.Errorf("file name %s does not carry the spool id %s", path, doc.SpoolID)
	}
}

func TestWriteKeepsUnusualPayloads(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]struct {
		payload string
		key     string
	}{
		"not json":   {"definitely not json", "_unparsed"},
		"array":      {`[1,2,3]`, "_value"},
		"string":     {`"hello"`, "_value"},
		"empty body": {``, ""},
	}
	for name, c := range cases {
		path, err := Write(dir, "vscode", []byte(c.payload))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		doc, err := Read(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.key == "" {
			if len(doc.Payload) != 0 {
				t.Errorf("%s: payload = %v", name, doc.Payload)
			}
			continue
		}
		if _, ok := doc.Payload[c.key]; !ok {
			t.Errorf("%s: payload %v lacks %s", name, doc.Payload, c.key)
		}
	}
}

func TestListIsOrderedAndSkipsPartialFiles(t *testing.T) {
	dir := t.TempDir()
	var written []string
	for i := 0; i < 5; i++ {
		p, err := Write(dir, "cursor", []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		written = append(written, p)
	}
	for _, junk := range []string{".half.tmp", ".hidden.json", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, junk), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("listed %d files: %v", len(got), got)
	}
	if !sort.StringsAreSorted(got) {
		t.Errorf("not in name order: %v", got)
	}
	for i := range written {
		if got[i] != written[i] {
			t.Errorf("order differs from write order at %d: %s vs %s", i, got[i], written[i])
		}
	}
}

func TestWriteLeavesNoTempFilesAndIDsAreUnique(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		p, err := Write(dir, "cursor", []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if seen[p] {
			t.Fatalf("duplicate spool file %s", p)
		}
		seen[p] = true
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
	if len(entries) != 50 {
		t.Errorf("%d files", len(entries))
	}
}

func TestListMissingDirIsEmpty(t *testing.T) {
	got, err := List(filepath.Join(t.TempDir(), "nope"))
	if err != nil || len(got) != 0 {
		t.Errorf("got %v err %v", got, err)
	}
}

func TestReadRejectsCorruptAndFillsMissingID(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bad); err == nil {
		t.Error("a corrupt spool file must be an error so ingest can quarantine it")
	}
	noID := filepath.Join(dir, "20260101T000000.000000000-abc.json")
	if err := os.WriteFile(noID, []byte(`{"source":"cursor","payload":{"a":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := Read(noID)
	if err != nil {
		t.Fatal(err)
	}
	if doc.SpoolID != "20260101T000000.000000000-abc" {
		t.Errorf("spool id = %q", doc.SpoolID)
	}
	if _, err := Read(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file must be an error")
	}
}
