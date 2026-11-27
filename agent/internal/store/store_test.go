package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/model"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "lc.db"), "dev_a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func event(session, text, workspace string) model.Event {
	return model.Event{
		SessionID: session, SourceIDE: model.SourceCursor, Actor: model.ActorUser, Kind: model.KindPrompt,
		Text: text, OccurredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Workspace: workspace,
	}
}

func TestOpenMigratesLegacyVaultDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lc.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE sessions (
  session_id TEXT PRIMARY KEY, source_ide TEXT NOT NULL, vault TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
  workspace TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, started_at TEXT, last_event_at TEXT, finalized_at TEXT,
  completion_reason TEXT NOT NULL DEFAULT '', capability_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`INSERT INTO sessions(session_id, source_ide, vault, title, workspace, status, created_at, updated_at)
VALUES('old', 'cursor', 'office', 'Kept title', '/work/app', 'capturing', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := legacy.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	legacy.Close()

	st, err := Open(path, "dev_a")
	if err != nil {
		t.Fatalf("opening a legacy database: %v", err)
	}
	defer st.Close()
	sessions, err := st.Sessions(context.Background(), 10)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v err = %v", sessions, err)
	}
	if sessions[0].Title != "Kept title" || sessions[0].Workspace != "/work/app" || sessions[0].ProjectID != "" {
		t.Errorf("session = %+v", sessions[0])
	}
	var vaultColumns int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name = 'vault'`).Scan(&vaultColumns); err != nil || vaultColumns != 0 {
		t.Errorf("vault column still present (%d) err = %v", vaultColumns, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if again, err := Open(path, "dev_a"); err != nil {
		t.Errorf("second open: %v", err)
	} else {
		again.Close()
	}
}

func TestIngestIsIdempotentAndKeepsFirstProject(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	rec := func(text, project string) Record {
		return Record{ProjectID: project, Event: event("s1", text, "/work/app"), UploadState: model.UploadEligible}
	}
	if err := st.Ingest(ctx, "spool-1", []Record{rec("hello", "git:github.com/acme/app")}); err != nil {
		t.Fatal(err)
	}
	if err := st.Ingest(ctx, "spool-1", []Record{rec("hello again", "x")}); err != nil {
		t.Fatal(err)
	}
	if err := st.Ingest(ctx, "spool-2", []Record{rec("hello", "git:other"), rec("second", "git:other")}); err != nil {
		t.Fatal(err)
	}
	events, err := st.Events(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Sequence != 1 || events[1].Sequence != 2 || events[1].Text != "second" {
		t.Fatalf("events = %+v", events)
	}
	sessions, _ := st.Sessions(ctx, 10)
	if len(sessions) != 1 || sessions[0].ProjectID != "git:github.com/acme/app" || sessions[0].EventCount != 2 {
		t.Fatalf("sessions = %+v", sessions)
	}
	if seen, _ := st.Seen(ctx, "spool-1"); !seen {
		t.Error("spool-1 should be marked seen")
	}
}

func TestProjectsAssignedToExistingWorkspaces(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	if err := st.Ingest(ctx, "a", []Record{{Event: event("s1", "x", "/work/app")}, {Event: event("s2", "y", "/work/other")}, {Event: event("s3", "z", "")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutArtifact(ctx, ArtifactRow{Editor: "vscode", NativeID: "n1", Workspace: "/work/app", SourceStamp: "1", Checksum: "c1", UploadState: model.UploadEligible}); err != nil {
		t.Fatal(err)
	}
	workspaces, err := st.UnassignedWorkspaces(ctx)
	if err != nil || len(workspaces) != 2 {
		t.Fatalf("workspaces = %v err = %v", workspaces, err)
	}
	if err := st.PutProject(ctx, Project{ID: "git:github.com/acme/app", Name: "app", Repo: "github.com/acme/app", Source: "git"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AssignProject(ctx, "/work/app", "git:github.com/acme/app"); err != nil {
		t.Fatal(err)
	}
	projects, err := st.Projects(ctx)
	if err != nil || len(projects) != 1 || projects[0].Sessions != 1 || projects[0].Artifacts != 1 {
		t.Fatalf("projects = %+v err = %v", projects, err)
	}
	left, _ := st.UnassignedWorkspaces(ctx)
	if len(left) != 1 || left[0] != "/work/other" {
		t.Errorf("still unassigned = %v", left)
	}
	// A workspace that already has a project is never reassigned.
	if err := st.AssignProject(ctx, "/work/app", "git:someone/else"); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.Projects(ctx); len(again) != 1 || again[0].Sessions != 1 {
		t.Errorf("reassigned: %+v", again)
	}
	status, err := st.Status(ctx)
	if err != nil || status.Projects != 1 || status.Sessions != 3 || status.Events != 3 {
		t.Errorf("status = %+v err = %v", status, err)
	}
}

func TestArtifactReplaceReportsOldChecksum(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	row := ArtifactRow{Editor: "cursor", NativeID: "n", Workspace: "/w", SourceStamp: "1", Checksum: "one", UploadState: model.UploadEligible}
	if old, err := st.PutArtifact(ctx, row); err != nil || old != "" {
		t.Fatalf("first put: %q %v", old, err)
	}
	row.Checksum, row.SourceStamp = "two", "2"
	if old, err := st.PutArtifact(ctx, row); err != nil || old != "one" {
		t.Fatalf("replace: %q %v", old, err)
	}
	if inUse, _ := st.ChecksumInUse(ctx, "one"); inUse {
		t.Error("the old checksum is no longer referenced")
	}
	if inUse, _ := st.ChecksumInUse(ctx, "two"); !inUse {
		t.Error("the new checksum is referenced")
	}
	row.SourceStamp = "3"
	if old, err := st.PutArtifact(ctx, row); err != nil || old != "" {
		t.Errorf("same content again: %q %v", old, err)
	}
}

func TestSequencesArePerDeviceAndSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lc.db")
	ctx := context.Background()
	rec := func(text string) Record { return Record{Event: event("shared", text, "/w")} }

	a, err := Open(path, "dev_a")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Ingest(ctx, "s1", []Record{rec("one"), rec("two")}); err != nil {
		t.Fatal(err)
	}
	a.Close()

	// The same chat, numbered independently by another machine's history in the same database.
	b, err := Open(path, "dev_b")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Ingest(ctx, "s2", []Record{rec("three"), rec("one")}); err != nil {
		t.Fatalf("a second device must be able to number the same chat from 1: %v", err)
	}
	events, err := b.Events(ctx, "shared")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]int{}
	for _, e := range events {
		got[e.DeviceID] = append(got[e.DeviceID], e.Sequence)
	}
	if len(events) != 3 || len(got["dev_a"]) != 2 || got["dev_a"][1] != 2 || len(got["dev_b"]) != 1 || got["dev_b"][0] != 1 {
		t.Errorf("events = %+v per device = %v", events, got)
	}
	sessions, _ := b.Sessions(ctx, 5)
	if len(sessions) != 1 || sessions[0].OriginDeviceID != "dev_a" {
		t.Errorf("origin device = %+v", sessions)
	}
}

func TestOpenRequiresDeviceAndBackfillsLegacyEvents(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "x.db"), ""); err == nil {
		t.Error("an empty device id must be rejected")
	}
	path := filepath.Join(t.TempDir(), "lc.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE sessions (session_id TEXT PRIMARY KEY, source_ide TEXT NOT NULL, vault TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
  workspace TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, started_at TEXT, last_event_at TEXT, finalized_at TEXT,
  completion_reason TEXT NOT NULL DEFAULT '', capability_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE events (event_id TEXT PRIMARY KEY, session_id TEXT NOT NULL, sequence INTEGER NOT NULL, occurred_at TEXT NOT NULL,
  actor TEXT NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', metadata_json TEXT NOT NULL DEFAULT '{}', payload_hash TEXT NOT NULL,
  upload_state TEXT NOT NULL, scan_json TEXT NOT NULL DEFAULT '[]', spool_id TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX events_session_seq ON events(session_id, sequence)`,
		`INSERT INTO sessions VALUES('old','cursor','personal','t','/w','finalized_local',NULL,NULL,NULL,'', '{}','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO events VALUES('e1','old',1,'2026-01-01T00:00:00Z','user','prompt','first','{}','h1','eligible','[]','sp')`,
		`INSERT INTO events VALUES('e2','old',2,'2026-01-01T00:00:01Z','assistant','response','second','{}','h2','eligible','[]','sp')`,
	} {
		if _, err := legacy.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	legacy.Close()

	st, err := Open(path, "dev_a")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	events, _ := st.Events(ctx, "old")
	if len(events) != 2 || events[0].DeviceID != "dev_a" || events[1].Sequence != 2 {
		t.Fatalf("legacy events = %+v", events)
	}
	if err := st.Ingest(ctx, "new", []Record{{Event: event("old", "third", "/w")}}); err != nil {
		t.Fatal(err)
	}
	events, _ = st.Events(ctx, "old")
	if len(events) != 3 || events[2].Sequence != 3 {
		t.Errorf("numbering must continue after migration: %+v", events)
	}
	sessions, _ := st.Sessions(ctx, 5)
	if sessions[0].Status != model.StatusFinalized || sessions[0].OriginDeviceID != "dev_a" {
		t.Errorf("session = %+v", sessions[0])
	}
}

func TestIdleLifecycle(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	at := func(sec int) model.Event {
		e := event("s", "msg", "/w")
		e.OccurredAt = time.Date(2026, 1, 1, 0, 0, sec, 0, time.UTC)
		return e
	}
	quiet := event("quiet", "old", "/w")
	quiet.OccurredAt = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	ended := event("ended", "bye", "/w")
	ended.OccurredAt = quiet.OccurredAt
	ended.Signal = model.SignalFinalize
	paused := event("paused", "oops", "/w")
	paused.OccurredAt = quiet.OccurredAt
	paused.Signal = model.SignalPause
	if err := st.Ingest(ctx, "a", []Record{{Event: quiet}, {Event: ended}, {Event: paused}, {Event: at(0)}}); err != nil {
		t.Fatal(err)
	}
	n, err := st.MarkIdle(ctx, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || n != 1 {
		t.Fatalf("MarkIdle = %d %v", n, err)
	}
	status := func() map[string]string {
		out := map[string]string{}
		sessions, _ := st.Sessions(ctx, 10)
		for _, s := range sessions {
			out[s.ID] = s.Status
		}
		return out
	}
	got := status()
	if got["quiet"] != model.StatusIdle || got["ended"] != model.StatusFinalized || got["paused"] != model.StatusPaused {
		t.Fatalf("after MarkIdle: %v", got)
	}
	if got["s"] != model.StatusCapturing {
		t.Errorf("a chat quiet since before the cutoff only: %v", got)
	}
	wake := event("quiet", "back again", "/w")
	wake.OccurredAt = time.Now()
	wakePaused := event("paused", "still here", "/w")
	wakePaused.OccurredAt = time.Now()
	if err := st.Ingest(ctx, "b", []Record{{Event: wake}, {Event: wakePaused}}); err != nil {
		t.Fatal(err)
	}
	got = status()
	if got["quiet"] != model.StatusCapturing || got["paused"] != model.StatusCapturing {
		t.Errorf("activity must wake idle and paused chats: %v", got)
	}
	sum, _ := st.Status(ctx)
	if sum.Idle != 0 || sum.Finalized != 1 || sum.Capturing != 3 {
		t.Errorf("status = %+v", sum)
	}
}
