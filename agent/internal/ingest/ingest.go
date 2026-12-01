package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/normalize"
	"github.com/0xdps/lets-continue/agent/internal/policy"
	"github.com/0xdps/lets-continue/agent/internal/project"
	"github.com/0xdps/lets-continue/agent/internal/scan"
	"github.com/0xdps/lets-continue/agent/internal/spool"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

// Result is one pass over the incoming spool.
type Result struct {
	Ingested int
	Skipped  int
	Failed   int
}

// projects is shared across passes so git is not run for every spool file.
var projects = &project.Resolver{}

// Once processes every pending spool file and returns.
func Once(ctx context.Context, home string, cfg config.Config, st *store.Store, log io.Writer) (Result, error) {
	_, incoming, archive, failed, _ := config.Paths(home)
	paths, err := spool.List(incoming)
	if err != nil {
		return Result{}, err
	}
	var result Result
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := processFile(ctx, cfg, st, path, archive, failed, log); err != nil {
			result.Failed++
			fmt.Fprintf(log, "ingest %s: %v\n", filepath.Base(path), err)
			continue
		}
		result.Ingested++
	}
	return result, nil
}

func processFile(ctx context.Context, cfg config.Config, st *store.Store, path, archive, failed string, log io.Writer) error {
	doc, err := spool.Read(path)
	if err != nil {
		return moveFailed(path, failed, err)
	}
	seen, err := st.Seen(ctx, doc.SpoolID)
	if err != nil {
		return err
	}
	if seen {
		return archiveFile(path, archive)
	}

	events := normalize.Events(doc, cfg.IncludeThoughts, cfg.ToolResultMaxBytes)
	events = appendTranscript(events, doc, cfg.ToolResultMaxBytes)
	if len(events) == 0 {
		if err := st.Ingest(ctx, doc.SpoolID, nil); err != nil {
			return err
		}
		return archiveFile(path, archive)
	}
	workspace := events[0].Workspace
	// Every root of a multi-root workspace, not just the first.
	folders := events[0].Roots
	if len(folders) == 0 && workspace != "" {
		folders = []string{workspace}
	}
	decision := policy.Decide(ctx, cfg, projects, folders)
	proj := decision.Project
	if decision.Outcome == policy.Excluded {
		fmt.Fprintf(log, "excluded %s (%s)\n", doc.SpoolID, workspace)
		if err := st.Ingest(ctx, doc.SpoolID, nil); err != nil {
			return err
		}
		return archiveFile(path, archive)
	}

	localOnly := decision.Outcome == policy.LocalOnly
	projectID := ""
	if proj.Known() {
		projectID = proj.ID
		if err := st.PutProject(ctx, store.Project{ID: proj.ID, Name: proj.Name, Repo: proj.Repo, Source: proj.Source}); err != nil {
			return err
		}
	}
	var records []store.Record
	seenText := map[string]bool{}
	for _, ev := range events {
		if ev.Metadata["fromTranscript"] == true {
			key := ev.Actor + "\n" + ev.Kind + "\n" + ev.Text
			if seenText[key] {
				continue
			}
			exists, err := st.HasText(ctx, ev.SessionID, ev.Actor, ev.Kind, ev.Text)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			seenText[key] = true
		}
		upload := model.UploadEligible
		var categories []string
		for _, finding := range scan.Scan(ev.Text) {
			categories = append(categories, finding.Category)
		}
		if len(categories) > 0 {
			upload = model.UploadBlocked
		} else if localOnly {
			upload = model.UploadLocalOnly
		}
		records = append(records, store.Record{ProjectID: projectID, Event: ev, UploadState: upload, ScanCategories: categories})
	}
	if err := st.Ingest(ctx, doc.SpoolID, records); err != nil {
		return err
	}
	return archiveFile(path, archive)
}

func appendTranscript(events []model.Event, doc normalize.Document, toolMax int) []model.Event {
	var path string
	for _, ev := range events {
		if p, ok := ev.Metadata["transcriptPath"].(string); ok && p != "" {
			path = p
			break
		}
	}
	if path == "" {
		if p, ok := doc.Payload["transcript_path"].(string); ok {
			path = p
		} else if p, ok := doc.Payload["transcriptPath"].(string); ok {
			path = p
		}
	}
	if path == "" {
		return events
	}
	body, gap := normalize.ReadTranscript(path, 2<<20)
	base := model.Event{SourceIDE: doc.Source, SessionID: sessionFrom(events, doc), Workspace: workspaceFrom(events)}
	if len(events) > 0 {
		base = events[0]
	}
	if gap != "" {
		note := base
		note.Actor = model.ActorSystem
		note.Kind = model.KindSessionNote
		note.Signal = model.SignalNone
		note.Text = gap
		note.Metadata = map[string]any{"gap": true, "transcriptPath": path, "spoolId": doc.SpoolID}
		return append(events, note)
	}
	extra := normalize.TranscriptEvents(base, body)
	_ = toolMax
	return append(events, extra...)
}

func sessionFrom(events []model.Event, doc normalize.Document) string {
	if len(events) > 0 && events[0].SessionID != "" {
		return events[0].SessionID
	}
	return "unscoped:" + doc.SpoolID
}

func workspaceFrom(events []model.Event) string {
	if len(events) > 0 {
		return events[0].Workspace
	}
	return ""
}

func archiveFile(path, archive string) error {
	if err := os.MkdirAll(archive, 0o700); err != nil {
		return err
	}
	dest := filepath.Join(archive, filepath.Base(path))
	return os.Rename(path, dest)
}

func moveFailed(path, failed string, reason error) error {
	if err := os.MkdirAll(failed, 0o700); err != nil {
		return err
	}
	dest := filepath.Join(failed, filepath.Base(path))
	if err := os.Rename(path, dest); err != nil {
		return err
	}
	note := dest + ".error"
	_ = os.WriteFile(note, []byte(reason.Error()+"\n"), 0o600)
	return errors.New(reason.Error())
}

// ImportRecords builds store records for a manual import.
func ImportRecords(events []model.Event, localOnly bool) []store.Record {
	var records []store.Record
	for _, ev := range events {
		upload := model.UploadEligible
		var categories []string
		for _, finding := range scan.Scan(ev.Text) {
			categories = append(categories, finding.Category)
		}
		if len(categories) > 0 {
			upload = model.UploadBlocked
		} else if localOnly {
			upload = model.UploadLocalOnly
		}
		records = append(records, store.Record{Event: ev, UploadState: upload, ScanCategories: categories})
	}
	return records
}

// MarshalPayload is used by tests that want the on-disk envelope shape.
func MarshalPayload(v any) ([]byte, error) {
	return json.Marshal(v)
}
