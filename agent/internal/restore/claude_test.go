package restore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
)

func TestClaudeCaptureAndRestoreStagesPortableTranscript(t *testing.T) {
	ctx := context.Background()
	source, dest := t.TempDir(), t.TempDir()
	artifacts, restores := t.TempDir(), t.TempDir()
	const id = "08120567-b607-4f35-a3d4-9f7a410ea850"
	path := filepath.Join(t.TempDir(), id+".jsonl")
	raw := strings.Join([]string{
		`{"type":"session-owner","sessionId":"` + id + `","accountUuid":"source-account"}`,
		`{"type":"user","sessionId":"` + id + `","cwd":` + jsonString(filepath.Join(source, "lib")) + `,"permissionMode":"source-mode","message":{"role":"user","content":` + jsonString("Mention "+source+" in the history") + `}}`,
		`{"type":"file-history-snapshot","sessionId":"` + id + `","snapshot":"old snapshot"}`,
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	ref := artifact.ClaudeRef{ID: id, Path: path, Size: info.Size(), ModTime: info.ModTime()}
	sum := capture(t, artifacts, func(open artifact.Open) error { return artifact.ReadClaude(ctx, ref, open) })
	res, err := Restore(ctx, Options{ArtifactsDir: artifacts, RestoresDir: restores,
		Checksum: sum, Target: artifact.Source{Editor: artifact.EditorClaudeCode}, Folder: dest, SourceFolder: source})
	if err != nil {
		t.Fatal(err)
	}
	if res.NewNativeID == id || !artifact.ValidNativeID(res.NewNativeID) {
		t.Fatalf("expected an independent Claude Code fork ID: %q", res.NewNativeID)
	}
	staged, err := os.ReadFile(res.ResumePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(staged); !strings.Contains(got, `"cwd":`+jsonString(filepath.Join(dest, "lib"))) ||
		!strings.Contains(got, jsonString("Mention "+source+" in the history")) ||
		strings.Contains(got, "source-account") || strings.Contains(got, "source-mode") || strings.Contains(got, "old snapshot") {
		t.Fatalf("unexpected staged transcript: %s", got)
	}
	if err := Undo(ctx, restores, res.RestoreID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(res.ResumePath); !os.IsNotExist(err) {
		t.Fatalf("staged transcript after undo: %v", err)
	}
}

func jsonString(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}
