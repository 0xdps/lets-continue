package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/capture"
	"github.com/0xdps/lets-continue/agent/internal/restore"
)

func TestClaudeCodeSessionRoundTripBetweenLinkedDevices(t *testing.T) {
	ctx := context.Background()
	srv := newFake().serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	const id = "a1ba695a-2335-4047-8825-1b9fa58f5ad4"
	from, into := t.TempDir(), t.TempDir()
	claudeCapture(t, a, from, id, "Source prompt")
	if rep := runOK(t, a); rep.ArtifactsPushed != 0 {
		t.Fatal("Claude Code archive uploaded without opting in")
	}
	a.eng.SyncClaudeCode, b.eng.SyncClaudeCode = true, true
	if rep := runOK(t, a); rep.ArtifactsPushed != 1 {
		t.Fatalf("source upload = %+v", rep)
	}
	runOK(t, b)
	remote, err := b.st.RemoteArtifacts(ctx)
	if err != nil || len(remote) != 1 || remote[0].Editor != artifact.EditorClaudeCode {
		t.Fatalf("destination inventory = %+v, %v", remote, err)
	}
	r := remote[0]
	sum, err := b.eng.Download(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := restore.Restore(ctx, restore.Options{ArtifactsDir: b.dir, RestoresDir: t.TempDir(), Checksum: sum,
		Target: artifact.Source{Editor: artifact.EditorClaudeCode}, SourceFolder: r.Workspace, Folder: into})
	if err != nil {
		t.Fatal(err)
	}
	transcript, err := os.ReadFile(staged.ResumePath)
	if err != nil || !bytes.Contains(transcript, []byte(into)) || !bytes.Contains(transcript, []byte("Source prompt")) {
		t.Fatalf("staged continuation lost the history or destination: %v", err)
	}
	v := r.ChatVersion()
	if err := b.st.SetChatVersion(ctx, artifact.EditorClaudeCode, staged.NewNativeID, v); err != nil {
		t.Fatal(err)
	}
	claudeCapture(t, b, into, staged.NewNativeID, "Source prompt", "Destination follow-up")
	if rep := runOK(t, b); rep.ArtifactsPushed != 1 {
		t.Fatalf("first follow-up did not upload: %+v", rep)
	}
	runOK(t, a)
	back, err := a.st.RemoteArtifacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range back {
		if item.DeviceID == "dev_b" {
			next := item.ChatVersion()
			if next.Conversation != v.Conversation || !next.Descends(v) || next.ID() == v.ID() {
				t.Fatalf("follow-up did not continue the source version: %+v", next)
			}
			return
		}
	}
	t.Fatal("the original machine did not see the follow-up")
}

func claudeCapture(t *testing.T, m *machine, folder, id string, prompts ...string) {
	t.Helper()
	profile := t.TempDir()
	dir := filepath.Join(profile, "projects", "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var transcript bytes.Buffer
	for _, prompt := range prompts {
		record := map[string]any{"type": "user", "sessionId": id, "cwd": folder,
			"message": map[string]string{"role": "user", "content": prompt}}
		if err := json.NewEncoder(&transcript).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, transcript.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
	c := capture.Capturer{Store: m.st, Dir: m.dir,
		Sources: []artifact.Source{{Editor: artifact.EditorClaudeCode, UserDir: profile}}}
	if got := c.Once(context.Background()); got.Captured != 1 {
		t.Fatalf("capture = %+v", got)
	}
}
