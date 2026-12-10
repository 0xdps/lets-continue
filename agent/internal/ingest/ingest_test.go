package ingest

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/spool"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

func TestIngestSearchFinalizeAndSecrets(t *testing.T) {
	home := t.TempDir()
	if err := config.EnsureDirs(home); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ExcludeGlobs = append(cfg.ExcludeGlobs, "**/private-app/**")
	cfg.LocalOnlyGlobs = []string{"**/local-only/**"}
	db, incoming, _, _, _ := config.Paths(home)
	st, err := store.Open(db, "dev_test")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	write := func(payload string) {
		t.Helper()
		if _, err := spool.Write(incoming, model.SourceCursor, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"hook_event_name":"beforeSubmitPrompt","conversation_id":"conv-1","generation_id":"g1","prompt":"where is the retry loop","workspace_roots":["/work/app"]}`)
	write(`{"hook_event_name":"afterAgentResponse","conversation_id":"conv-1","generation_id":"g1","text":"the retry loop is in the agent"}`)
	write(`{"hook_event_name":"postToolUse","conversation_id":"conv-1","tool_name":"Shell","tool_output":"token ghp_abcdefghijklmnopqrstuvwxyz0123456789"}`)
	write(`{"hook_event_name":"beforeSubmitPrompt","conversation_id":"conv-2","prompt":"office notes","workspace_roots":["/work/private-app"]}`)
	write(`{"hook_event_name":"beforeSubmitPrompt","conversation_id":"conv-3","prompt":"stays on this machine","workspace_roots":["/work/local-only"]}`)
	write(`{"hook_event_name":"sessionEnd","session_id":"conv-1","reason":"completed"}`)
	write(`{"hook_event_name":"sessionEnd","session_id":"conv-1","reason":"user_close"}`)

	var log bytes.Buffer
	result, err := Once(context.Background(), home, cfg, st, &log)
	if err != nil {
		t.Fatal(err)
	}
	if result.Ingested != 7 || result.Failed != 0 {
		t.Fatalf("result = %#v log=%s", result, log.String())
	}

	again, err := Once(context.Background(), home, cfg, st, &log)
	if err != nil {
		t.Fatal(err)
	}
	if again.Ingested != 0 {
		t.Fatalf("second pass ingested %d", again.Ingested)
	}

	hits, err := st.Search(context.Background(), "retry loop", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("expected search hit")
	}

	events, err := st.Events(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	var blocked bool
	for _, ev := range events {
		if ev.UploadState == model.UploadBlocked {
			blocked = true
			if bytes.Contains([]byte(ev.Text), []byte("ghp_")) {
				// value stays local; upload is blocked
			}
		}
	}
	if !blocked {
		t.Fatal("expected secret to block upload eligibility")
	}

	sessions, err := st.Sessions(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var conv1Status, conv2State string
	for _, session := range sessions {
		if session.ID == "conv-1" {
			conv1Status = session.Status
			if session.Title != "where is the retry loop" {
				t.Fatalf("title = %q", session.Title)
			}
		}
	}
	if conv1Status != model.StatusFinalized {
		t.Fatalf("conv-1 status = %s, want finalized; ambiguous completed must not win over user_close", conv1Status)
	}
	conv2Events, err := st.Events(context.Background(), "conv-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv2Events) != 0 {
		t.Fatalf("excluded workspace was stored: %#v", conv2Events)
	}
	conv3Events, err := st.Events(context.Background(), "conv-3")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv3Events) != 1 || conv3Events[0].UploadState != model.UploadLocalOnly {
		t.Fatalf("local-only = %#v", conv3Events)
	}
	_ = conv2State

	pending, err := spool.List(incoming)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("spool not drained: %v", pending)
	}
	if _, err := filepath.Abs(home); err != nil {
		t.Fatal(err)
	}
}

func TestQuietSessionStaysOpen(t *testing.T) {
	home := t.TempDir()
	if err := config.EnsureDirs(home); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	db, incoming, _, _, _ := config.Paths(home)
	st, err := store.Open(db, "dev_test")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := spool.Write(incoming, model.SourceCursor, []byte(`{"hook_event_name":"beforeSubmitPrompt","conversation_id":"quiet","prompt":"still working"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := spool.Write(incoming, model.SourceCursor, []byte(`{"hook_event_name":"stop","conversation_id":"quiet","status":"completed"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := Once(context.Background(), home, cfg, st, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	sessions, err := st.Sessions(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Status != model.StatusCapturing {
		t.Fatalf("status = %#v", sessions)
	}
}

func TestProjectRulesFollowTheProjectNotThePath(t *testing.T) {
	home := t.TempDir()
	if err := config.EnsureDirs(home); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ExcludeProjects = []string{"dir:clientwork"}
	cfg.LocalOnlyProjects = []string{"dir:officeapp"}
	db, incoming, _, _, _ := config.Paths(home)
	st, err := store.Open(db, "dev_test")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, p := range []struct{ id, workspace string }{
		{"excluded", "/home/me/anywhere/clientwork"},
		{"local", "/Users/other/code/OfficeApp"},
		{"plain", "/home/me/hobby"},
	} {
		payload := `{"hook_event_name":"beforeSubmitPrompt","conversation_id":"` + p.id + `","prompt":"note ` + p.id + `","workspace_roots":["` + p.workspace + `"]}`
		if _, err := spool.Write(incoming, model.SourceCursor, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	if _, err := Once(context.Background(), home, cfg, st, &log); err != nil {
		t.Fatal(err)
	}
	sessions, _ := st.Sessions(context.Background(), 10)
	byID := map[string]model.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	if _, ok := byID["excluded"]; ok {
		t.Error("a project excluded by rule must not be stored, wherever it lives")
	}
	if byID["local"].ProjectID != "dir:officeapp" || byID["plain"].ProjectID != "dir:hobby" {
		t.Errorf("projects: local=%q plain=%q", byID["local"].ProjectID, byID["plain"].ProjectID)
	}
	for id, want := range map[string]string{"local": model.UploadLocalOnly, "plain": model.UploadEligible} {
		events, _ := st.Events(context.Background(), id)
		if len(events) == 0 {
			t.Fatalf("%s: no events", id)
		}
		if events[0].UploadState != want {
			t.Errorf("%s upload state = %s", id, events[0].UploadState)
		}
	}
	projects, _ := st.Projects(context.Background())
	if len(projects) != 2 {
		t.Errorf("projects = %+v", projects)
	}
}

func TestRulesCoverEveryRootAndRemotePaths(t *testing.T) {
	home := t.TempDir()
	if err := config.EnsureDirs(home); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ExcludeGlobs = append(cfg.ExcludeGlobs, "**/private")
	cfg.LocalOnlyProjects = []string{"github.com/acme/*"}
	db, incoming, _, _, _ := config.Paths(home)
	st, err := store.Open(db, "dev_test")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	here := t.TempDir()
	for id, roots := range map[string]string{
		// The second root of a multi-root workspace is excluded.
		"multi": `["` + here + `","/home/me/private"]`,
		// A Remote-SSH chat reports the remote machine's path, which has no git remote here.
		"remote": `["/home/me/acme-billing"]`,
		// A folder on this computer without a repository is checked normally.
		"plain": `["` + here + `"]`,
	} {
		payload := `{"hook_event_name":"beforeSubmitPrompt","conversation_id":"` + id + `","prompt":"note","workspace_roots":` + roots + `}`
		if _, err := spool.Write(incoming, model.SourceCursor, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	if _, err := Once(context.Background(), home, cfg, st, &log); err != nil {
		t.Fatal(err)
	}
	if events, _ := st.Events(context.Background(), "multi"); len(events) != 0 {
		t.Error("a workspace with an excluded root must not be stored")
	}
	for id, want := range map[string]string{"remote": model.UploadLocalOnly, "plain": model.UploadEligible} {
		events, _ := st.Events(context.Background(), id)
		if len(events) == 0 || events[0].UploadState != want {
			t.Errorf("%s: %+v, want %s", id, events, want)
		}
	}
}
