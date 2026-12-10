package main

// "letscontinue api" is the machine interface the editor extension uses. Every operation writes exactly one
// JSON object to stdout and exits 0, or writes {"error": {...}} and exits 1. "link" is the one
// exception: it streams one JSON event per line and reads the recovery key from stdin if needed.
//
// The shapes here are a contract with extension. Add fields freely; do not rename or remove
// them without changing the extension in the same commit.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/crypt"
	"github.com/0xdps/lets-continue/agent/internal/install"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/project"
	"github.com/0xdps/lets-continue/agent/internal/queue"
	"github.com/0xdps/lets-continue/agent/internal/restore"
	"github.com/0xdps/lets-continue/agent/internal/syncer"
)

// apiVersion changes when a shape changes incompatibly, together with API_VERSION in
// extension/src/compat.ts. Adding a field is not such a change.
// 2: the helper is installed as ~/.lc/bin/letscontinue (it was ~/.lc/bin/lc), so an extension that
// looks for the old name must not install it.
const apiVersion = 2

// apiStdout and apiStdin are variables so tests can capture them.
var (
	apiStdout io.Writer = os.Stdout
	apiStdin  io.Reader = os.Stdin
)

// apiError is a failure the extension can act on. Code is stable; Message is for people.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Folder  string `json:"folder,omitempty"`
	Product string `json:"product,omitempty"`
}

func (e *apiError) Error() string { return e.Message }

func apiErr(code, msg string) error { return &apiError{Code: code, Message: msg} }

const apiUsage = `usage: letscontinue api <operation> [arguments]

operations: state, install, uninstall, link, unlink, key, devices, revoke <device>,
sync, chats [--refresh], continue <chat>, incoming [--refresh], pull [--app name] [--relaunch app] [--chat id --into folder],
cancel <request>, results, dismiss <request>,
undo <restore>, delete <chat> [--local-only], export <dir>, policy,
policy-set <exclude|local-only|remove> <rule> [--path]`

func runAPI(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, apiUsage)
		return 2
	}
	ctx := context.Background()
	op, rest := args[0], args[1:]
	var (
		out any
		err error
	)
	switch op {
	case "state":
		out, err = apiState(ctx)
	case "install":
		out, err = apiInstall()
	case "uninstall":
		out, err = apiUninstall()
	case "link":
		return apiLink(ctx, rest)
	case "unlink":
		out, err = apiUnlink(ctx, rest)
	case "key":
		out, err = apiKey()
	case "devices":
		out, err = apiDevices(ctx)
	case "revoke":
		out, err = apiRevoke(ctx, rest)
	case "sync":
		out, err = apiSync(ctx)
	case "chats":
		out, err = apiChats(ctx, rest)
	case "continue":
		out, err = apiContinue(ctx, rest)
	case "incoming":
		out, err = apiIncomingList(ctx, rest)
	case "pull":
		out, err = apiPull(ctx, rest)
	case "cancel":
		out, err = apiCancel(rest)
	case "results":
		out, err = apiResults()
	case "dismiss":
		out, err = apiDismiss(rest)
	case "undo":
		out, err = apiUndo(ctx, rest)
	case "delete":
		out, err = apiDelete(ctx, rest)
	case "export":
		out, err = apiExport(ctx, rest)
	case "policy":
		out, err = apiPolicy(ctx)
	case "policy-set":
		out, err = apiPolicySet(ctx, rest)
	default:
		err = apiErr("usage", fmt.Sprintf("unknown operation %q. %s", op, apiUsage))
	}
	if err != nil {
		return writeAPIError(err)
	}
	writeJSONLine(out)
	return 0
}

func writeJSONLine(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		raw, _ = json.Marshal(map[string]any{"error": apiError{Code: "internal", Message: err.Error()}})
	}
	fmt.Fprintln(apiStdout, string(raw))
}

func writeAPIError(err error) int {
	var ae *apiError
	if !errors.As(err, &ae) {
		ae = &apiError{Code: classify(err), Message: err.Error()}
	}
	writeJSONLine(map[string]any{"error": ae})
	return 1
}

// classify gives common failures a stable code.
func classify(err error) string {
	switch {
	case errors.Is(err, cloud.ErrUnauthorized):
		return "unauthorized"
	case errors.Is(err, crypt.ErrNewerFormat):
		return "update_required"
	case errors.Is(err, restore.ErrEditorRunning):
		return "editor_running"
	case errors.Is(err, restore.ErrUnsupported):
		return "unsupported_format"
	case errors.Is(err, restore.ErrWorkspaceUnknown):
		return "folder_unknown"
	case errors.Is(err, queue.ErrNotFound):
		return "not_found"
	case errors.Is(err, queue.ErrNotFinished):
		return "not_finished"
	case errors.Is(err, errLinkExpired):
		return "link_expired"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return "network"
	}
	var ce *cloud.Error
	if errors.As(err, &ce) && (ce.Status >= 500 || ce.Status == 429) {
		return "server"
	}
	return "failed"
}

func needArgs(rest []string, n int, usage string) error {
	if len(rest) != n {
		return apiErr("usage", "usage: letscontinue api "+usage)
	}
	return nil
}

func ts(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

// ---- state ----

type apiStateOut struct {
	API     int    `json:"api"`
	Version string `json:"version"`
	Home    string `json:"home"`
	Agent   struct {
		Installed bool    `json:"installed"`
		Running   bool    `json:"running"`
		SeenAt    *string `json:"seenAt"`
		// Version is the version of letscontinue the agent last ran, so the extension can update an old one.
		Version string `json:"version"`
	} `json:"agent"`
	Hooks struct {
		Cursor bool `json:"cursor"`
		VSCode bool `json:"vscode"`
	} `json:"hooks"`
	Linked  bool `json:"linked"`
	Account *struct {
		UserID   string `json:"userId"`
		DeviceID string `json:"deviceId"`
		Server   string `json:"server"`
		HasKey   bool   `json:"hasKey"`
	} `json:"account"`
	Sync struct {
		LastSyncAt    *string `json:"lastSyncAt"`
		LastError     string  `json:"lastError"`
		PendingEvents int     `json:"pendingEvents"`
		PendingChats  int     `json:"pendingChats"`
		// Incoming is how many conversations another machine has newer copies of; IncomingChats
		// names the first few.
		Incoming      int           `json:"incoming"`
		IncomingChats []apiIncoming `json:"incomingChats"`
		// HeldForUpdate counts items another computer saved with a newer LetsContinue. This one
		// holds them back until it is updated.
		HeldForUpdate int `json:"heldForUpdate"`
	} `json:"sync"`
	Chats struct {
		Captured      int `json:"captured"`
		BlockedSecret int `json:"blockedSecret"`
		LocalOnly     int `json:"localOnly"`
		Unsupported   int `json:"unsupported"`
	} `json:"chats"`
	// Restores are finished restore requests the extension has not dismissed, and queued ones.
	Restores []queue.Job `json:"restores"`
}

// agentFresh is how recently the agent must have checked in to count as running. It checks in
// every capture cycle.
const agentFresh = 3 * captureEvery

func apiState(ctx context.Context) (apiStateOut, error) {
	var out apiStateOut
	out.API, out.Version = apiVersion, version
	home, st, _, err := openStore()
	if err != nil {
		return out, err
	}
	defer st.Close()
	out.Home = home

	if locs, err := install.UserLocations(); err == nil {
		_, statErr := os.Stat(locs.LaunchAgent)
		out.Agent.Installed = statErr == nil
	}
	if seen, _ := st.State(ctx, stateAgentSeen); seen != "" {
		if t, err := time.Parse(time.RFC3339, seen); err == nil {
			out.Agent.SeenAt = ts(t)
			out.Agent.Running = time.Since(t) < agentFresh
		}
	}
	out.Agent.Version, _ = st.State(ctx, stateAgentVersion)
	out.Hooks.Cursor, out.Hooks.VSCode, _ = install.HookStatus()

	if c, _ := config.LoadCloud(home); c != nil {
		_, hasKey, _ := config.LoadKey(home)
		out.Linked = true
		out.Account = &struct {
			UserID   string `json:"userId"`
			DeviceID string `json:"deviceId"`
			Server   string `json:"server"`
			HasKey   bool   `json:"hasKey"`
		}{c.UserID, c.DeviceID, c.Server, hasKey}
	}
	if at, _ := st.State(ctx, "last_sync_at"); at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			out.Sync.LastSyncAt = ts(t)
		}
	}
	out.Sync.LastError, _ = st.State(ctx, "last_sync_error")
	if n, _ := st.State(ctx, stateHeldForUpdate); n != "" {
		out.Sync.HeldForUpdate, _ = strconv.Atoi(n)
	}
	out.Sync.PendingEvents, _ = st.PendingEventCount(ctx)
	if waiting, err := st.PendingArtifacts(ctx); err == nil {
		out.Sync.PendingChats = len(waiting)
	}
	out.Sync.IncomingChats = []apiIncoming{}
	if c, _ := config.LoadCloud(home); c != nil {
		if items, err := gatherPull(ctx, st, c.DeviceID); err == nil {
			out.Sync.Incoming = len(items)
			if len(items) > 5 {
				items = items[:5]
			}
			out.Sync.IncomingChats = toAPIIncoming(items)
		}
	}
	if sum, err := st.ArtifactSummary(ctx, model.UploadBlocked, model.UploadLocalOnly); err == nil {
		out.Chats.Captured, out.Chats.BlockedSecret, out.Chats.LocalOnly, out.Chats.Unsupported = sum.Total, sum.Blocked, sum.LocalOnly, sum.Unsupported
	}
	out.Restores, err = queue.List(queue.Dir(home))
	if out.Restores == nil {
		out.Restores = []queue.Job{}
	}
	return out, err
}

// ---- install ----

func apiInstall() (any, error) {
	locs, agentErr, err := installHere(true)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": true, "cursorHooks": locs.CursorHooks, "vscodeHooks": locs.VSCodeHooks, "launchAgent": locs.LaunchAgent, "agentRunning": agentErr == nil}
	if agentErr != nil {
		out["agentError"] = agentErr.Error()
	}
	return out, nil
}

func apiUninstall() (any, error) {
	if err := uninstallHere(); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// ---- link ----

// apiLink streams events: {"event":"code",...}, {"event":"approved"}, then possibly
// {"event":"needs_recovery_key","error":...} after which it reads one line from stdin, and finally
// {"event":"linked",...} or {"event":"error","error":{...}}.
func apiLink(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("api link", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o linkOptions
	linkFlags(fs, &o)
	if err := fs.Parse(args); err != nil {
		return writeAPIError(apiErr("usage", err.Error()))
	}
	in := bufio.NewReader(apiStdin)
	emit := func(v map[string]any) { writeJSONLine(v) }
	res, err := linkMachine(ctx, o, linkUI{
		code: func(url, code string, expires time.Time) {
			emit(map[string]any{"event": "code", "url": url, "userCode": code, "expiresAt": ts(expires)})
		},
		waiting:  func() {},
		approved: func() { emit(map[string]any{"event": "approved"}) },
		askRecovery: func(prev error) (string, error) {
			ev := map[string]any{"event": "needs_recovery_key"}
			if prev != nil {
				ev["error"] = prev.Error()
			}
			emit(ev)
			line, _ := in.ReadString('\n')
			if strings.TrimSpace(line) == "" {
				return "", apiErr("recovery_key_needed", "linking stopped: no recovery key was entered")
			}
			return line, nil
		},
	})
	if err != nil {
		var ae *apiError
		if !errors.As(err, &ae) {
			ae = &apiError{Code: classify(err), Message: err.Error()}
		}
		emit(map[string]any{"event": "error", "error": ae})
		return 1
	}
	ev := map[string]any{"event": "linked", "userId": res.userID, "deviceId": res.deviceID, "server": res.server, "alreadyLinked": res.already}
	if res.recovery != "" {
		ev["recoveryKey"] = res.recovery
	}
	emit(ev)
	return 0
}

func apiUnlink(ctx context.Context, args []string) (any, error) {
	forget := len(args) == 1 && args[0] == "--forget-key"
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	c, err := config.LoadCloud(home)
	if err != nil {
		return nil, err
	}
	warning := ""
	if c != nil {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := cloud.New(c.Server, c.Secret).RevokeDevice(ctx, c.DeviceID); err != nil && !errors.Is(err, cloud.ErrUnauthorized) {
			warning = "the server could not be told; this machine was unlinked locally only"
		}
	}
	if err := config.ClearCloud(home, forget); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "wasLinked": c != nil, "warning": warning}, nil
}

func apiKey() (any, error) {
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	key, ok, err := config.LoadKey(home)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apiErr("not_linked", "this machine has no account key yet. Link it first")
	}
	return map[string]any{"recoveryKey": key.Recovery()}, nil
}

// ---- devices ----

func apiDevices(ctx context.Context) (any, error) {
	l, err := openLinkedAPI()
	if err != nil {
		return nil, err
	}
	defer l.close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	devices, current, err := l.engine.Client.Devices(ctx)
	if err != nil {
		return nil, err
	}
	type dev struct {
		ID         string  `json:"id"`
		Label      string  `json:"label"`
		CreatedAt  string  `json:"createdAt"`
		LastSeenAt *string `json:"lastSeenAt"`
		RevokedAt  *string `json:"revokedAt"`
		Current    bool    `json:"current"`
	}
	list := make([]dev, 0, len(devices))
	for _, d := range devices {
		list = append(list, dev{d.ID, d.Label, d.CreatedAt, d.LastSeenAt, d.RevokedAt, d.ID == current})
	}
	return map[string]any{"devices": list}, nil
}

func apiRevoke(ctx context.Context, args []string) (any, error) {
	if err := needArgs(args, 1, "revoke <device-id>"); err != nil {
		return nil, err
	}
	l, err := openLinkedAPI()
	if err != nil {
		return nil, err
	}
	defer l.close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := l.engine.Client.RevokeDevice(ctx, args[0]); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "revoked": args[0], "self": args[0] == l.cloud.DeviceID}, nil
}

func openLinkedAPI() (*linkedEnv, error) {
	l, err := openLinked(io.Discard)
	if err != nil {
		return nil, apiErr("not_linked", err.Error())
	}
	return l, nil
}

// ---- sync ----

func apiSync(ctx context.Context) (any, error) {
	l, err := openLinkedAPI()
	if err != nil {
		return nil, err
	}
	defer l.close()
	refreshLocal(ctx, l)
	rep := l.engine.Run(ctx)
	recordSync(ctx, l.st, rep)
	out := map[string]any{
		"eventsUploaded": rep.EventsPushed, "eventsDownloaded": rep.EventsPulled,
		"chatsUploaded": rep.ArtifactsPushed, "chatsWaiting": rep.ArtifactsWaiting,
		"chatsInCloud": rep.RemoteChats, "tooLarge": nonNil(rep.ArtifactsTooLarge), "unreadable": rep.BadBatches,
		"heldForUpdate": rep.NewerFormat,
	}
	if err := rep.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---- chats ----

type apiChat struct {
	ID        string  `json:"id"`
	Editor    string  `json:"editor"`
	Title     string  `json:"title"`
	Project   string  `json:"project"`
	ProjectID string  `json:"projectId"`
	Workspace string  `json:"workspace"`
	UpdatedAt *string `json:"updatedAt"`
	Size      int64   `json:"size"`
	// Location is "local" (only here), "both" (here and in the cloud) or "cloud".
	Location string `json:"location"`
	// Origin is the name of the machine that uploaded the cloud copy.
	Origin      string `json:"origin"`
	OriginIsMe  bool   `json:"originIsMe"`
	Supported   bool   `json:"supported"`
	UploadState string `json:"uploadState"`
}

func apiChats(ctx context.Context, args []string) (any, error) {
	refresh := len(args) == 1 && args[0] == "--refresh"
	home, st, _, err := openStore()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	c, _ := config.LoadCloud(home)
	deviceID := ""
	warning := ""
	if c != nil {
		deviceID = c.DeviceID
		if refresh {
			if l, err := openLinked(io.Discard); err == nil {
				var rep syncer.Report
				if err := l.engine.PullArtifacts(ctx, &rep); err != nil {
					warning = "could not refresh from the cloud: " + err.Error()
				}
				l.close()
			}
		}
	}
	all, err := buildChoices(ctx, st, deviceID)
	if err != nil {
		return nil, err
	}
	list := make([]apiChat, 0, len(all))
	for _, ch := range all {
		if ch.Editor == artifact.EditorClaudeCode {
			continue // Claude Code is offered by the terminal flow during the preview.
		}
		a := apiChat{ID: ch.NativeID, Editor: ch.Editor, Title: ch.Title, Project: ch.Project, UpdatedAt: ts(ch.Updated), Size: ch.Size}
		switch {
		case ch.Local != nil && ch.Remote != nil:
			a.Location = "both"
		case ch.Local != nil:
			a.Location = "local"
		default:
			a.Location = "cloud"
		}
		if ch.Local != nil {
			a.ProjectID, a.Workspace, a.Supported, a.UploadState = ch.Local.ProjectID, ch.Local.Workspace, ch.Local.Supported, ch.Local.UploadState
		}
		if ch.Remote != nil {
			a.Origin, a.OriginIsMe = ch.Remote.OriginLabel, ch.Remote.DeviceID == deviceID
			if ch.Local == nil {
				a.ProjectID, a.Workspace, a.Supported = ch.Remote.ProjectID, ch.Remote.Workspace, artifact.IsSupported(ch.Remote.FormatVersion)
			}
		}
		list = append(list, a)
	}
	return map[string]any{"chats": list, "warning": warning}, nil
}

// ---- continue ----

// apiContinue prepares a chat and queues its restore. The background agent writes it once the
// target editor is closed, then opens the editor again. The response says whether that editor is
// running now, so the extension knows to ask for a restart.
func apiContinue(ctx context.Context, args []string) (any, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil, apiErr("usage", "usage: letscontinue api continue <chat> [--app name] [--into folder] [--relaunch app]")
	}
	ref := args[0]
	fs := flag.NewFlagSet("api continue", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	app := fs.String("app", "", "editor to restore into when several are installed")
	into := fs.String("into", "", "folder to restore into")
	relaunch := fs.String("relaunch", "", "application to open afterwards (bundle path or name)")
	userDir := fs.String("user-dir", "", "the editor's User directory")
	if err := fs.Parse(args[1:]); err != nil {
		return nil, apiErr("usage", err.Error())
	}
	l, err := openLinkedAPI()
	if err != nil {
		return nil, err
	}
	defer l.close()
	all, err := buildChoices(ctx, l.st, l.cloud.DeviceID)
	if err != nil {
		return nil, err
	}
	var picked *choice
	for i := range all {
		if all[i].NativeID == ref {
			picked = &all[i]
			break
		}
	}
	if picked == nil {
		return nil, apiErr("not_found", "that chat is not known on this machine. Refresh the list and try again")
	}
	if picked.Editor == artifact.EditorClaudeCode {
		return nil, apiErr("unsupported_editor", "continue a Claude Code session from the terminal with letscontinue continue")
	}
	row, err := restoreRow(ctx, l, *picked, false, io.Discard)
	if err != nil {
		return nil, apiErr("download_failed", err.Error())
	}
	if !row.Supported {
		return nil, apiErr("unsupported_format", fmt.Sprintf("this chat was saved by an editor version LetsContinue has not been tested with (%s), so it cannot be opened yet", row.FormatVersion))
	}
	target, err := pickTarget(row.Editor, *app, *userDir)
	if err != nil {
		return nil, apiErr("no_editor", err.Error())
	}
	folder, how, err := pickFolder(ctx, l.st, row, *into)
	if err != nil {
		return nil, apiErr("no_folder", "this machine has no folder for the chat's project. Choose one to open it in")
	}
	if _, err := restore.WorkspaceDir(target.UserDir, folder); err != nil {
		return nil, folderUnknown(err, folder, target.Product)
	}
	app2 := *relaunch
	if app2 == "" {
		app2 = appName(target.Product)
	}
	req := queue.Job{
		Editor: row.Editor, Product: target.Product, UserDir: target.UserDir,
		Checksum: row.Checksum, NativeID: row.NativeID, Title: row.Title,
		Folder: folder, OpenFolder: folder, Relaunch: app2,
	}
	if picked.Local == nil && picked.Remote != nil {
		// Not on this machine yet: the copy joins the other machine's conversation, so later
		// changes there arrive as updates.
		v := picked.Remote.ChatVersion()
		req.Mode, req.Conversation, req.Version, req.Author, req.History = pullNew, v.Conversation, v.Version, v.Author, v.History
	}
	job, err := queue.Add(queue.Dir(l.home), req, time.Now())
	if err != nil {
		return nil, err
	}
	running, _ := restore.Running(target.UserDir)
	return map[string]any{"request": job, "editorRunning": running, "folder": folder, "folderReason": how}, nil
}

func folderUnknown(err error, folder, product string) *apiError {
	return &apiError{Code: "folder_unknown", Message: explain(err, folder, product), Folder: folder, Product: product}
}

// appName is the macOS application name for an editor product, for "open -a".
func appName(product string) string {
	switch product {
	case "VS Code":
		return "Visual Studio Code"
	case "VS Code Insiders":
		return "Visual Studio Code - Insiders"
	}
	return product
}

func apiCancel(args []string) (any, error) {
	if err := needArgs(args, 1, "cancel <request>"); err != nil {
		return nil, err
	}
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	j, err := queue.Cancel(queue.Dir(home), args[0], time.Now())
	if err != nil {
		return nil, err
	}
	return map[string]any{"request": j}, nil
}

func apiResults() (any, error) {
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	jobs, err := queue.List(queue.Dir(home))
	if err != nil {
		return nil, err
	}
	if jobs == nil {
		jobs = []queue.Job{}
	}
	return map[string]any{"requests": jobs}, nil
}

func apiDismiss(args []string) (any, error) {
	if err := needArgs(args, 1, "dismiss <request>"); err != nil {
		return nil, err
	}
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	if err := queue.Remove(queue.Dir(home), args[0]); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func apiUndo(ctx context.Context, args []string) (any, error) {
	if err := needArgs(args, 1, "undo <restore-id>"); err != nil {
		return nil, err
	}
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	if err := restore.Undo(ctx, config.RestoresDir(home), args[0]); err != nil {
		return nil, apiErr(classify(err), explain(err, "", "the editor"))
	}
	return map[string]any{"ok": true}, nil
}

// ---- delete, export ----

func apiDelete(ctx context.Context, args []string) (any, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil, apiErr("usage", "usage: letscontinue api delete <chat> [--local-only]")
	}
	localOnly := len(args) == 2 && args[1] == "--local-only"
	home, st, _, err := openStore()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	editor, nativeID, title, err := resolveChat(ctx, st, args[0])
	if err != nil {
		return nil, apiErr("not_found", err.Error())
	}
	alsoCloud := !localOnly && canReachCloud(home)
	if err := removeChat(ctx, home, st, editor, nativeID, alsoCloud); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "title": title, "cloud": alsoCloud}, nil
}

func apiExport(ctx context.Context, args []string) (any, error) {
	if err := needArgs(args, 1, "export <empty-directory>"); err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(args[0])
	if err != nil {
		return nil, err
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return nil, apiErr("not_empty", "choose an empty folder for the export")
	}
	home, st, _, err := openStore()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	n, err := exportData(ctx, home, st, dir)
	if err != nil {
		return nil, err
	}
	return map[string]any{"dir": dir, "sessions": n.Sessions, "events": n.Events, "chats": n.Chats}, nil
}

// ---- policy ----

type apiProject struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Repo   string `json:"repo"`
	Source string `json:"source"`
	Chats  int    `json:"chats"`
	// Rule is the rule that applies to it: "exclude", "local-only" or "" (synced).
	Rule string `json:"rule"`
	// Pattern is the project's own rule string, for adding or removing a rule for just this project.
	Pattern string `json:"pattern"`
}

func apiPolicy(ctx context.Context) (any, error) {
	_, st, cfg, err := openStore()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	assignProjects(ctx, st)
	projects, err := st.Projects(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]apiProject, 0, len(projects))
	for _, p := range projects {
		pp := project.Project{ID: p.ID, Repo: p.Repo, Name: p.Name, Source: p.Source}
		rule := ""
		switch {
		case project.Matches(pp, cfg.ExcludeProjects):
			rule = "exclude"
		case project.Matches(pp, cfg.LocalOnlyProjects):
			rule = "local-only"
		}
		pattern := p.Repo
		if pattern == "" {
			pattern = p.ID
		}
		list = append(list, apiProject{ID: p.ID, Name: p.Name, Repo: p.Repo, Source: p.Source, Chats: p.Sessions + p.Artifacts, Rule: rule, Pattern: pattern})
	}
	return map[string]any{
		"excludeProjects": nonNil(cfg.ExcludeProjects), "localOnlyProjects": nonNil(cfg.LocalOnlyProjects),
		"excludePaths": nonNil(cfg.ExcludeGlobs), "localOnlyPaths": nonNil(cfg.LocalOnlyGlobs),
		"projects": list,
	}, nil
}

func apiPolicySet(ctx context.Context, args []string) (any, error) {
	path := false
	var rest []string
	for _, a := range args {
		if a == "--path" {
			path = true
			continue
		}
		rest = append(rest, a)
	}
	if err := needArgs(rest, 2, "policy-set <exclude|local-only|remove> <rule> [--path]"); err != nil {
		return nil, err
	}
	home, err := openHome()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	changed, err := applyPolicy(&cfg, rest[0], rest[1], path)
	if err != nil {
		return nil, apiErr("usage", err.Error())
	}
	if changed {
		if err := config.Save(home, cfg); err != nil {
			return nil, err
		}
	}
	return apiPolicy(ctx)
}

// applyPolicy adds or removes one rule. It reports whether anything changed.
func applyPolicy(cfg *config.Config, verb, rule string, path bool) (bool, error) {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return false, errors.New("empty rule")
	}
	lists := map[string]*[]string{"exclude": &cfg.ExcludeProjects, "local-only": &cfg.LocalOnlyProjects}
	if path {
		lists = map[string]*[]string{"exclude": &cfg.ExcludeGlobs, "local-only": &cfg.LocalOnlyGlobs}
	}
	switch verb {
	case "exclude", "local-only":
		// A project has one rule: setting one removes it from the other list.
		for v, list := range lists {
			if v != verb {
				*list = without(*list, rule)
			}
		}
		list := lists[verb]
		for _, r := range *list {
			if r == rule {
				return false, nil
			}
		}
		*list = append(*list, rule)
		return true, nil
	case "remove":
		removed := false
		for _, list := range lists {
			if kept := without(*list, rule); len(kept) != len(*list) {
				*list, removed = kept, true
			}
		}
		if !removed {
			return false, fmt.Errorf("no such rule %q", rule)
		}
		return true, nil
	}
	return false, fmt.Errorf("unknown rule type %q: use exclude, local-only or remove", verb)
}

func without(list []string, v string) []string {
	out := []string{}
	for _, r := range list {
		if r != v {
			out = append(out, r)
		}
	}
	return out
}
