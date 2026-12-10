package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/queue"
	"github.com/0xdps/lets-continue/agent/internal/restore"
	"github.com/0xdps/lets-continue/agent/internal/store"
	"github.com/0xdps/lets-continue/agent/internal/syncer"
)

// Pull kinds: what bringing a conversation in will do.
const (
	pullNew      = "new"      // not on this machine yet: add it
	pullUpdate   = "update"   // this machine's copy is older and unchanged: replace it in place
	pullConflict = "conflict" // both machines changed it: add the other copy and keep both
)

// pullItem is one conversation another machine has a copy of that this machine should take.
type pullItem struct {
	Kind         string
	Remote       store.RemoteArtifact
	Version      store.ChatVersion
	Local        *store.ArtifactRow
	LocalVersion store.ChatVersion
}

// pullInputs is what incoming needs, gathered from the store.
type pullInputs struct {
	locals   []store.ArtifactRow
	versions func(editor, nativeID string) store.ChatVersion
	remotes  []store.RemoteArtifact
	deleted  map[string]bool
	deviceID string
	editors  map[string]bool // editors installed here; chats for others cannot be written
}

// incoming lists, per conversation, the copy from another machine this machine should take. Like
// git: if their copy continued from ours it replaces ours; if ours continued from theirs we are
// ahead; if neither, both changed and the other copy is added beside ours.
func incoming(in pullInputs) []pullItem {
	locals := map[string]int{} // conversation -> index into in.locals
	mine := map[string]bool{}
	for i, l := range in.locals {
		mine[l.Editor+"/"+l.NativeID] = true
		conv := in.versions(l.Editor, l.NativeID).Conversation
		if j, ok := locals[conv]; !ok || l.SourceUpdatedAt.After(in.locals[j].SourceUpdatedAt) {
			locals[conv] = i
		}
	}
	best := map[string]pullItem{}
	for _, r := range in.remotes {
		if r.DeviceID == in.deviceID || mine[r.Editor+"/"+r.NativeID] || !artifact.IsSupported(r.FormatVersion) || !in.editors[r.Editor] {
			continue
		}
		v := r.ChatVersion()
		if in.deleted[v.Conversation] {
			continue
		}
		cur, ok := best[v.Conversation]
		if !ok || v.Descends(cur.Version) || (!cur.Version.Descends(v) && newer(r, v, cur.Remote, cur.Version)) {
			best[v.Conversation] = pullItem{Remote: r, Version: v}
		}
	}
	var out []pullItem
	for conv, item := range best {
		i, ok := locals[conv]
		if !ok {
			item.Kind = pullNew
			out = append(out, item)
			continue
		}
		local := in.locals[i]
		lv := in.versions(local.Editor, local.NativeID)
		switch {
		case lv.Same(item.Version), lv.Descends(item.Version):
			continue // in sync, or this machine is ahead
		case item.Version.Descends(lv):
			item.Kind = pullUpdate
		default:
			item.Kind = pullConflict
		}
		item.Local, item.LocalVersion = &local, lv
		out = append(out, item)
	}
	sort.Slice(out, func(a, b int) bool { return activity(out[a].Remote).After(activity(out[b].Remote)) })
	return out
}

func newer(r store.RemoteArtifact, v store.ChatVersion, o store.RemoteArtifact, ov store.ChatVersion) bool {
	if v.Version != ov.Version {
		return v.Version > ov.Version
	}
	return activity(r).After(activity(o))
}

// activity is when the chat last changed in its editor, or its upload time for older uploads.
func activity(r store.RemoteArtifact) time.Time {
	if !r.ActivityAt.IsZero() {
		return r.ActivityAt
	}
	return r.UpdatedAt
}

func gatherPull(ctx context.Context, st *store.Store, deviceID string) ([]pullItem, error) {
	locals, err := st.Artifacts(ctx, 100000)
	if err != nil {
		return nil, err
	}
	versions, err := st.ChatVersions(ctx)
	if err != nil {
		return nil, err
	}
	remotes, err := st.RemoteArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	deleted, err := st.DeletedConversations(ctx)
	if err != nil {
		return nil, err
	}
	editors := map[string]bool{}
	for _, s := range artifact.Sources() {
		editors[s.Editor] = true
	}
	return incoming(pullInputs{
		locals:   locals,
		versions: func(e, n string) store.ChatVersion { return st.VersionOrDefault(versions, e, n) },
		remotes:  remotes, deleted: deleted, deviceID: deviceID, editors: editors,
	}), nil
}

// ---- letscontinue api incoming, letscontinue api pull ----

type apiIncoming struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Editor  string  `json:"editor"`
	Title   string  `json:"title"`
	Project string  `json:"project"`
	From    string  `json:"from"`
	At      *string `json:"at"`
}

func toAPIIncoming(items []pullItem) []apiIncoming {
	out := make([]apiIncoming, 0, len(items))
	for _, it := range items {
		out = append(out, apiIncoming{ID: it.Remote.NativeID, Kind: it.Kind, Editor: it.Remote.Editor, Title: it.Remote.Title,
			Project: it.Remote.ProjectName, From: it.Remote.OriginLabel, At: ts(activity(it.Remote))})
	}
	return out
}

func apiIncomingList(ctx context.Context, args []string) (any, error) {
	refresh := len(args) == 1 && args[0] == "--refresh"
	l, err := openLinkedAPI()
	if err != nil {
		return nil, err
	}
	defer l.close()
	warning := ""
	if refresh {
		var rep syncer.Report
		if err := l.engine.PullArtifacts(ctx, &rep); err != nil {
			warning = "could not refresh from the cloud: " + err.Error()
		}
	}
	items, err := gatherPull(ctx, l.st, l.cloud.DeviceID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"incoming": toAPIIncoming(items), "warning": warning}, nil
}

type pullSkip struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Reason  string `json:"reason"`
	Code    string `json:"code,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Product string `json:"product,omitempty"`
}

// apiPull downloads every incoming copy and queues writing it. The agent writes them once each
// editor is closed and reopens it once. The response says which editors are running, so the
// extension knows what to restart.
func apiPull(ctx context.Context, args []string) (any, error) {
	fs := flag.NewFlagSet("api pull", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	app := fs.String("app", "", "this editor, to pick it when several of its kind are installed")
	relaunch := fs.String("relaunch", "", "application to reopen for this editor (bundle path)")
	chat := fs.String("chat", "", "retry one incoming chat with an explicit folder")
	into := fs.String("into", "", "the selected local folder for a new chat")
	if err := fs.Parse(args); err != nil {
		return nil, apiErr("usage", err.Error())
	}
	if (*chat == "") != (*into == "") || fs.NArg() != 0 {
		return nil, apiErr("usage", "use --chat and --into together to choose one chat's destination folder")
	}
	l, err := openLinkedAPI()
	if err != nil {
		return nil, err
	}
	defer l.close()
	var rep syncer.Report
	_ = l.engine.PullArtifacts(ctx, &rep) // work from the freshest list; an old one still works
	items, err := gatherPull(ctx, l.st, l.cloud.DeviceID)
	if err != nil {
		return nil, err
	}
	type queuedReq struct {
		apiIncoming
		Request string `json:"request"`
		Product string `json:"product"`
	}
	queued := []queuedReq{}
	skipped := []pullSkip{}
	running := map[string]bool{}
	// A conversation already waiting to be written is not queued twice.
	waiting := map[string]bool{}
	if jobs, err := queue.List(queue.Dir(l.home)); err == nil {
		for _, j := range jobs {
			if !j.Finished() && j.Conversation != "" {
				waiting[j.Conversation] = true
			}
		}
	}
	for _, it := range items {
		if waiting[it.Version.Conversation] || (*chat != "" && it.Remote.NativeID != *chat) {
			continue
		}
		job, err := preparePull(ctx, l, it, *app, *relaunch, *into)
		if err != nil {
			skip := pullSkip{ID: it.Remote.NativeID, Kind: it.Kind, Title: orDash(it.Remote.Title), Reason: err.Error()}
			var e *apiError
			if errors.As(err, &e) {
				skip.Code, skip.Folder, skip.Product = e.Code, e.Folder, e.Product
			}
			skipped = append(skipped, skip)
			continue
		}
		isRunning, seen := running[job.Product]
		if !seen {
			isRunning, _ = restore.Running(job.UserDir)
			running[job.Product] = isRunning
		}
		if !isRunning {
			// An editor that is closed is not opened just to write chats into it.
			job.Relaunch = ""
		}
		added, err := queue.Add(queue.Dir(l.home), job, time.Now())
		if err != nil {
			return nil, err
		}
		queued = append(queued, queuedReq{apiIncoming: toAPIIncoming([]pullItem{it})[0], Request: added.ID, Product: job.Product})
		if *chat != "" {
			break
		}
	}
	return map[string]any{"queued": queued, "skipped": skipped, "editorsRunning": running}, nil
}

// preparePull downloads one copy and builds the restore request for it.
func preparePull(ctx context.Context, l *linkedEnv, it pullItem, app, relaunch, into string) (queue.Job, error) {
	r := it.Remote
	if into != "" && it.Kind != pullNew {
		return queue.Job{}, apiErr("existing_chat", "an update must go into the folder of the existing chat")
	}
	if !strings.EqualFold(editorOfProduct(app), r.Editor) {
		app, relaunch = "", ""
	}
	target, err := pickTarget(r.Editor, app, "")
	if err != nil {
		return queue.Job{}, err
	}
	row := store.ArtifactRow{Editor: r.Editor, NativeID: r.NativeID, Workspace: r.Workspace, ProjectID: r.ProjectID, ProjectName: r.ProjectName, Checksum: r.Checksum}
	if it.Local != nil {
		// Keep the chat where it already is on this machine.
		row.Workspace, row.ProjectID = it.Local.Workspace, it.Local.ProjectID
	}
	folder, _, err := pickFolder(ctx, l.st, row, into)
	if err != nil {
		return queue.Job{}, apiErr("no_folder", "this computer has no folder for "+orDash(r.ProjectName))
	}
	if _, err := restore.WorkspaceDir(target.UserDir, folder); err != nil {
		return queue.Job{}, folderUnknown(err, folder, target.Product)
	}
	if _, err := l.engine.Download(ctx, r); err != nil {
		return queue.Job{}, apiErr("download_failed", "it could not be downloaded: "+err.Error())
	}
	if relaunch == "" {
		relaunch = appName(target.Product)
	}
	job := queue.Job{
		Editor: r.Editor, Product: target.Product, UserDir: target.UserDir, Checksum: r.Checksum, NativeID: r.NativeID,
		Title: r.Title, Folder: folder, Relaunch: relaunch, Mode: it.Kind,
		Conversation: it.Version.Conversation, Version: it.Version.Version, Author: it.Version.Author, History: it.Version.History,
	}
	switch it.Kind {
	case pullUpdate:
		job.ReplaceID = it.Local.NativeID
		job.ReplaceChecksum = it.Local.Checksum
	case pullConflict:
		job.DetachID = it.Local.NativeID
	}
	return job, nil
}

// editorOfProduct maps an editor product name to its chat format family.
func editorOfProduct(product string) string {
	if product == "" {
		return ""
	}
	if strings.EqualFold(product, "Cursor") {
		return artifact.EditorCursor
	}
	return artifact.EditorVSCode
}

// recordRestored records where a written chat stands in its conversation.
func recordRestored(ctx context.Context, st *store.Store, j queue.Job, newID string) error {
	if j.Conversation == "" {
		return nil // a plain continue of a chat already here: the copy is a conversation of its own
	}
	v := store.ChatVersion{Conversation: j.Conversation, Version: j.Version, Author: j.Author, History: j.History, PendingApply: true}
	return st.RecordRestoredVersion(ctx, j.Editor, newID, v, j.DetachID)
}
