package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/capture"
	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/importer"
	"github.com/0xdps/lets-continue/agent/internal/ingest"
	"github.com/0xdps/lets-continue/agent/internal/install"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/normalize"
	"github.com/0xdps/lets-continue/agent/internal/project"
	"github.com/0xdps/lets-continue/agent/internal/queue"
	"github.com/0xdps/lets-continue/agent/internal/restore"
	"github.com/0xdps/lets-continue/agent/internal/spool"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage(os.Stdout)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage(os.Stdout)
		return 0
	case "version", "-v", "--version":
		fmt.Println("letscontinue " + version)
		return 0
	case "hook":
		return runHook(args[1:])
	case "api":
		return runAPI(args[1:])
	case "serve":
		return runServe()
	case "ingest":
		return runIngest()
	case "status":
		return runStatus()
	case "sessions":
		return runSessions()
	case "capture":
		return runCapture()
	case "restore":
		return runRestore(args[1:])
	case "link":
		return runLink(args[1:])
	case "unlink":
		return runUnlink(args[1:])
	case "key":
		return runKey(args[1:])
	case "devices":
		return runDevices(args[1:])
	case "push", "pull", "sync":
		return runSyncCmd(args[0], args[1:])
	case "continue":
		return runContinue(args[1:])
	case "delete":
		return runDelete(args[1:])
	case "export":
		return runExport(args[1:])
	case "policy":
		return runPolicy(args[1:])
	case "artifacts":
		return runArtifacts(args[1:])
	case "show":
		return runShow(args[1:])
	case "search":
		return runSearch(args[1:])
	case "finalize":
		return runFinalize(args[1:])
	case "import":
		return runImport(args[1:])
	case "install":
		return runInstall(args[1:])
	case "uninstall":
		return runUninstall()
	case "projects":
		return runProjects()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
		usage(os.Stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `LetsContinue (letscontinue) captures local AI chat events from Cursor and VS Code hooks.

  letscontinue serve              ingest the local spool until stopped
  letscontinue ingest             ingest pending spool files once
  letscontinue status             capture and sync-eligibility summary
  letscontinue sessions           list local sessions
  letscontinue capture            copy the editors' native chat records once
  letscontinue artifacts [verify] list captured native chats, or check their files
  letscontinue restore <chat>     put a captured chat back into its editor as a new chat
  letscontinue link               link this machine to your account (encrypted sync)
  letscontinue unlink             stop syncing this machine
  letscontinue sync | push | pull send and fetch chats (also runs in the background agent)
  letscontinue continue [chat]    pick a chat from any of your machines and restore it here
  letscontinue devices            list your machines, or: letscontinue devices revoke <id>
  letscontinue key show           show the recovery key
  letscontinue delete <chat>      delete a chat here and in the cloud
  letscontinue export <dir>       write all your data to plain files
  letscontinue policy             show or change what is excluded or kept local
  letscontinue show <session-id>  print one session
  letscontinue search <query>     search local transcripts
  letscontinue finalize <session> mark a session finalized
  letscontinue import <file>      import a VS Code chat export or messages JSON
  letscontinue projects           list projects (repositories) seen on this machine
  letscontinue install            register user-level hooks and start the local agent
  letscontinue uninstall          remove hooks and the login agent
  letscontinue hook               called by Cursor and VS Code; not used directly
  letscontinue version            print the version

Captured chats stay in ~/.lc until a later encrypted sync exists.
Keep work repositories off the cloud with project rules in ~/.lc/config.json,
for example "localOnlyProjects": ["github.com/acme/*"].
`)
}

func runHook(args []string) int {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	source := fs.String("source", model.SourceCursor, "cursor or vscode")
	_ = fs.Parse(args)
	raw, _ := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
	event := hookEvent(raw)
	defer fmt.Println(normalize.Response(*source, event))

	home, err := openHome()
	if err != nil {
		logHook(err)
		return 0
	}
	_, incoming, _, _, _ := config.Paths(home)
	if _, err := spool.Write(incoming, *source, raw); err != nil {
		logHook(err)
	}
	return 0
}

func hookEvent(raw []byte) string {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	for _, key := range []string{"hook_event_name", "hookEventName"} {
		if s, ok := payload[key].(string); ok {
			return s
		}
	}
	return ""
}

func logHook(err error) {
	home, homeErr := config.Home()
	if homeErr != nil {
		return
	}
	_ = os.MkdirAll(home, 0o700)
	f, openErr := os.OpenFile(filepath.Join(home, "hook.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if openErr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), err.Error())
}

func runServe() int {
	home, st, cfg, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(os.Stderr, "letscontinue serve home=%s\n", home)
	capturer := newCapturer(home, st, cfg, os.Stderr)
	assignProjects(ctx, st)
	go syncLoop(ctx, home, st, os.Stderr)
	lastCapture := time.Time{}
	for {
		if time.Since(lastCapture) >= captureEvery {
			lastCapture = time.Now()
			// Rules and tuning in config.json apply without restarting the agent.
			if fresh, err := config.Load(home); err == nil {
				if cfg.CaptureClaudeCode != fresh.CaptureClaudeCode {
					capturer.Sources = captureSources(fresh)
				}
				cfg = fresh
				capturer.Config = fresh
			}
			trimLog(filepath.Join(home, "serve.log"))
			// The extension reads this to tell a stopped agent from a quiet one.
			_ = st.SetState(ctx, stateAgentSeen, time.Now().UTC().Format(time.RFC3339))
			_ = st.SetState(ctx, stateAgentVersion, version)
			if _, err := st.MarkIdle(ctx, time.Now().Add(-time.Duration(cfg.IdleAfterMinutes)*time.Minute)); err != nil {
				fmt.Fprintf(os.Stderr, "mark idle: %v\n", err)
			}
			if res := capturer.Once(ctx); res.Captured > 0 || res.Failed > 0 {
				fmt.Fprintf(os.Stderr, "captured %d chats, %d failed\n", res.Captured, res.Failed)
			}
		}
		processRestores(ctx, home, st, os.Stderr)
		result, err := ingest.Once(ctx, home, cfg, st, os.Stderr)
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "ingest: %v\n", err)
		}
		if result.Ingested > 0 || result.Failed > 0 {
			fmt.Fprintf(os.Stderr, "ingested %d failed %d\n", result.Ingested, result.Failed)
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(time.Second):
		}
	}
}

// stateAgentSeen is refreshed by the running agent every capture cycle.
const (
	stateAgentSeen    = "agent_seen_at"
	stateAgentVersion = "agent_version"
	// stateHeldForUpdate counts items from a newer LetsContinue that this one held back.
	stateHeldForUpdate = "sync_held_for_update"
)

// processRestores applies queued restores whose editor has closed, then reopens the editor.
func processRestores(ctx context.Context, home string, st *store.Store, log io.Writer) {
	done, err := queue.Process(ctx, queue.Dir(home), queue.Deps{
		Running: restore.Running,
		Restore: func(ctx context.Context, j queue.Job) (string, string, error) {
			return applyRestore(ctx, home, st, log, j)
		},
		Launch: launchEditor,
		Now:    time.Now,
	})
	if err != nil {
		fmt.Fprintf(log, "restore queue: %v\n", err)
	}
	for _, j := range done {
		fmt.Fprintf(log, "restore %s %s: %s %s\n", j.ID, j.Status, orDash(j.Title), j.Message)
	}
}

func applyRestore(ctx context.Context, home string, st *store.Store, log io.Writer, j queue.Job) (string, string, error) {
	if j.Conversation != "" {
		deleted, err := st.ConversationDeleted(ctx, j.Conversation)
		if err != nil {
			return "", "", err
		}
		if deleted {
			return "", "", restore.ErrLocalChatDeleted
		}
	}
	target := artifact.Source{Editor: j.Editor, Product: j.Product, UserDir: j.UserDir}
	if j.DetachID != "" {
		if err := restore.CheckLocalChat(ctx, target, j.DetachID); err != nil {
			return "", "", err
		}
	}
	res, err := restore.Restore(ctx, restore.Options{
		ArtifactsDir:    config.ArtifactsDir(home),
		RestoresDir:     config.RestoresDir(home),
		Checksum:        j.Checksum,
		Target:          target,
		Folder:          j.Folder,
		ReplaceID:       j.ReplaceID,
		ReplaceChecksum: j.ReplaceChecksum,
	})
	if err != nil {
		return "", "", errors.New(explain(err, j.Folder, j.Product))
	}
	if j.ReplaceID != "" && res.NewNativeID != j.ReplaceID {
		// The local chat changed after the update was queued. Keep it as its own conversation.
		j.DetachID = j.ReplaceID
	}
	if err := recordRestored(ctx, st, j, res.NewNativeID); err != nil {
		fmt.Fprintf(log, "restore %s: written, but its version was not recorded: %v\n", j.ID, err)
	}
	return res.RestoreID, res.NewNativeID, nil
}

// launchEditor opens an application (bundle path or name) on a folder.
func launchEditor(app, folder string) error {
	args := []string{"-a", app}
	if folder != "" {
		args = append(args, folder)
	}
	if out, err := exec.Command("open", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// maxLogBytes bounds serve.log, which the login agent appends to forever.
const maxLogBytes = 10 << 20

func trimLog(path string) {
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogBytes {
		_ = os.Truncate(path, 0)
	}
}

// syncLoop keeps a linked machine in sync in the background. It runs apart from capture, so a
// slow upload never delays recording a chat. Failures back off; capture never waits for the network.
func syncLoop(ctx context.Context, home string, st *store.Store, log io.Writer) {
	const maxBackoff = 5 * time.Minute
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	backoff := time.Duration(0)
	paused := false
	for {
		cfg, err := config.Load(home)
		if err != nil {
			cfg = config.Default()
		}
		interval := time.Duration(cfg.SyncIntervalSeconds) * time.Second
		c, _ := config.LoadCloud(home)
		key, haveKey, _ := config.LoadKey(home)
		if c == nil || !haveKey {
			if !wait(10 * time.Second) {
				return
			}
			continue
		}
		rep := newEngine(home, st, cfg, c, key, log).Run(ctx)
		recordSync(ctx, st, rep)
		switch err := rep.Err(); {
		case err == nil:
			backoff, paused = 0, false
			if rep.EventsPushed+rep.EventsPulled+rep.ArtifactsPushed > 0 {
				fmt.Fprintf(log, "synced: up %d events %d chats, down %d events\n", rep.EventsPushed, rep.ArtifactsPushed, rep.EventsPulled)
			}
		case errors.Is(err, cloud.ErrUnauthorized):
			if !paused {
				fmt.Fprintln(log, "sync paused: this device was revoked or unlinked. Run: letscontinue link --relink")
			}
			paused = true
			backoff = time.Minute
		default:
			if backoff == 0 {
				backoff = interval
			} else if backoff *= 2; backoff > maxBackoff {
				backoff = maxBackoff
			}
			fmt.Fprintf(log, "sync failed (retrying in %s): %v\n", backoff, err)
		}
		next := interval
		if backoff > next {
			next = backoff
		}
		if !wait(next) {
			return
		}
	}
}

func runIngest() int {
	home, st, cfg, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	result, err := ingest.Once(context.Background(), home, cfg, st, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("ingested %d failed %d\n", result.Ingested, result.Failed)
	return 0
}

// captureEvery is how often serve re-reads the editors' chat stores.
const captureEvery = 15 * time.Second

func newCapturer(home string, st *store.Store, cfg config.Config, log io.Writer) *capture.Capturer {
	return &capture.Capturer{Store: st, Config: cfg, Dir: config.ArtifactsDir(home), Sources: captureSources(cfg), Log: log}
}

func captureSources(cfg config.Config) []artifact.Source {
	sources := artifact.Sources()
	if cfg.CaptureClaudeCode {
		if source, err := artifact.ClaudeSource(); err == nil {
			sources = append(sources, source)
		}
	}
	return sources
}

func assignProjects(ctx context.Context, st *store.Store) {
	if n, err := capture.AssignProjects(ctx, st, &project.Resolver{}); err != nil {
		fmt.Fprintf(os.Stderr, "assign projects: %v\n", err)
	} else if n > 0 {
		fmt.Fprintf(os.Stderr, "assigned projects to %d workspaces\n", n)
	}
}

func runProjects() int {
	_, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	assignProjects(context.Background(), st)
	projects, err := st.Projects(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(projects) == 0 {
		fmt.Println("no projects yet")
		return 0
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tSESSIONS\tNATIVE CHATS\tIDENTIFIED BY")
	for _, p := range projects {
		by := "git remote"
		if p.Source != "git" {
			by = "folder name only"
		}
		label := p.Repo
		if label == "" {
			label = p.Name
		}
		fmt.Fprintf(w, "%s\t%d\t%d\t%s\n", label, p.Sessions, p.Artifacts, by)
	}
	w.Flush()
	return 0
}

func runCapture() int {
	home, st, cfg, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	if err := config.EnsureDirs(home); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	capturer := newCapturer(home, st, cfg, os.Stderr)
	assignProjects(context.Background(), st)
	if len(capturer.Sources) == 0 {
		fmt.Println("no capture sources found on this machine")
		return 0
	}
	// A one-off run has no streaming chats to wait out, so do not defer recently changed ones.
	capturer.Now = func() time.Time { return time.Now().Add(time.Hour) }
	for _, src := range capturer.Sources {
		fmt.Printf("source: %s (%s)\n", src.Product, src.UserDir)
	}
	res := capturer.Once(context.Background())
	fmt.Printf("captured %d, unchanged %d, skipped %d, failed %d\n", res.Captured, res.Unchanged, res.Skipped, res.Failed)
	if res.Failed > 0 {
		return 1
	}
	return 0
}

func runArtifacts(args []string) int {
	home, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	rows, err := st.Artifacts(context.Background(), 1000)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 1 && args[0] == "verify" {
		bad := 0
		for _, r := range rows {
			if err := artifact.Verify(config.ArtifactsDir(home), r.Checksum); err != nil {
				bad++
				fmt.Printf("BAD  %s/%s: %v\n", r.Editor, r.NativeID, err)
			}
		}
		fmt.Printf("verified %d artifacts, %d bad\n", len(rows)-bad, bad)
		if bad > 0 {
			return 1
		}
		return 0
	}
	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue artifacts [verify]")
		return 2
	}
	if len(rows) == 0 {
		fmt.Println("no captured chats (run: letscontinue capture)")
		return 0
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tEDITOR\tFORMAT\tRESTORE\tUPLOAD\tSIZE\tUPDATED\tPROJECT\tTITLE")
	for _, r := range rows {
		title := r.Title
		if title == "" {
			title = "(untitled)"
		}
		restore := "yes"
		if !r.Supported {
			restore = "no (untested format)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", shortID(r.NativeID), r.Editor, r.FormatVersion, restore, r.UploadState, humanSize(r.Size), r.SourceUpdatedAt.Local().Format("2006-01-02 15:04"), orDash(r.ProjectName), title)
	}
	w.Flush()
	return 0
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func printSyncStatus(ctx context.Context, home string, st *store.Store) {
	c, _ := config.LoadCloud(home)
	if c == nil {
		fmt.Println("remote sync:    not linked (local archive only). Run: letscontinue link")
		return
	}
	fmt.Printf("remote sync:    linked as %s on %s (device %s)\n", c.UserID, c.Server, c.DeviceID)
	pending, _ := st.PendingEventCount(ctx)
	waiting, _ := st.PendingArtifacts(ctx)
	fmt.Printf("                %d events and %d chats waiting to upload\n", pending, len(waiting))
	if at, _ := st.State(ctx, "last_sync_at"); at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			fmt.Printf("                last successful sync: %s\n", t.Local().Format("2006-01-02 15:04:05"))
		}
	} else {
		fmt.Println("                never synced yet. Run: letscontinue sync")
	}
	if msg, _ := st.State(ctx, "last_sync_error"); msg != "" {
		fmt.Printf("                last error: %s\n", msg)
	}
	if n, _ := st.State(ctx, stateHeldForUpdate); n != "" && n != "0" {
		fmt.Printf("                %s items held back: saved by a newer LetsContinue. Update LetsContinue here.\n", n)
	}
}

func runStatus() int {
	home, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	status, err := st.Status(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_, incoming, _, _, _ := config.Paths(home)
	pending, _ := spool.List(incoming)
	cursorHook, vscodeHook, _ := install.HookStatus()
	fmt.Printf("home:           %s\n", home)
	fmt.Printf("projects:       %d\n", status.Projects)
	fmt.Printf("sessions:       %d (capturing %d, idle %d, paused %d, finalized %d)\n", status.Sessions, status.Capturing, status.Idle, status.Paused, status.Finalized)
	fmt.Printf("events:         %d\n", status.Events)
	fmt.Printf("upload blocked: %d secret, %d local-only\n", status.Blocked, status.LocalOnly)
	fmt.Printf("pending spool:  %d\n", len(pending))
	if sum, err := st.ArtifactSummary(context.Background(), model.UploadBlocked, model.UploadLocalOnly); err == nil {
		fmt.Printf("native chats:   %d captured (%d untested format, %d blocked by secret scan, %d local-only)\n", sum.Total, sum.Unsupported, sum.Blocked, sum.LocalOnly)
	}
	if status.LastEventAt != nil {
		fmt.Printf("last event:     %s\n", status.LastEventAt.Local().Format(time.RFC3339))
	} else {
		fmt.Printf("last event:     none\n")
	}
	fmt.Printf("cursor hook:    %s\n", yesNo(cursorHook))
	fmt.Printf("vscode hook:    %s\n", yesNo(vscodeHook))
	printSyncStatus(context.Background(), home, st)
	return 0
}

func runSessions() int {
	_, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	sessions, err := st.Sessions(context.Background(), 50)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(sessions) == 0 {
		fmt.Println("no sessions")
		return 0
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "STATUS\tIDE\tEVENTS\tWHEN\tPROJECT\tTITLE\tSESSION")
	for _, session := range sessions {
		when := ""
		if !session.LastEventAt.IsZero() {
			when = session.LastEventAt.Local().Format("2006-01-02 15:04")
		}
		title := session.Title
		if title == "" {
			title = "(untitled)"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", session.Status, session.SourceIDE, session.EventCount, when, orDash(session.ProjectName), title, session.ID)
	}
	w.Flush()
	return 0
}

func runShow(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue show <session-id>")
		return 2
	}
	_, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	events, err := st.Events(context.Background(), args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(events) == 0 {
		fmt.Fprintf(os.Stderr, "no events for %s\n", args[0])
		return 1
	}
	fmt.Printf("session %s\n\n", args[0])
	for _, ev := range events {
		fmt.Printf("#%d %s %s %s [%s]\n", ev.Sequence, ev.OccurredAt.Local().Format(time.RFC3339), ev.Actor, ev.Kind, ev.UploadState)
		fmt.Println(ev.Text)
		fmt.Println()
	}
	return 0
}

func runSearch(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue search <query>")
		return 2
	}
	_, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	hits, err := st.Search(context.Background(), strings.Join(args, " "), 20)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(hits) == 0 {
		fmt.Println("no matches")
		return 0
	}
	for _, hit := range hits {
		title := hit.Title
		if title == "" {
			title = hit.SessionID
		}
		fmt.Printf("%s\n  %s · %s · %s\n  %s\n\n", title, hit.SourceIDE, hit.Actor, hit.Occurred.Local().Format(time.RFC3339), hit.Excerpt)
	}
	return 0
}

func runFinalize(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue finalize <session-id>")
		return 2
	}
	_, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	if err := st.Finalize(context.Background(), args[0], "user"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("finalized %s\n", args[0])
	return 0
}

func runImport(args []string) int {
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue import <file> [session-id]")
		return 2
	}
	sessionID := ""
	if len(args) == 2 {
		sessionID = args[1]
	}
	events, err := importer.File(args[0], sessionID)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	home, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	_ = home
	spoolID := "import:" + events[0].SessionID
	if err := st.Ingest(context.Background(), spoolID, ingest.ImportRecords(events, false)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("imported %d events into %s\n", len(events), events[0].SessionID)
	return 0
}

func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	noAgent := fs.Bool("no-agent", false, "do not register a login agent")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	locs, agentErr, err := installHere(!*noAgent)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	home, _ := openHome()
	fmt.Printf("binary:       %s\n", filepath.Join(home, "bin", "lc"))
	fmt.Printf("cursor hooks: %s\n", locs.CursorHooks)
	fmt.Printf("vscode hooks: %s\n", locs.VSCodeHooks)
	if !*noAgent && locs.LaunchAgent != "" {
		fmt.Printf("launch agent: %s\n", locs.LaunchAgent)
		if agentErr != nil {
			fmt.Fprintf(os.Stderr, "launch agent not loaded: %v\n", agentErr)
			fmt.Fprintf(os.Stderr, "start it with: launchctl bootstrap gui/%d %s\n", os.Getuid(), locs.LaunchAgent)
		} else {
			fmt.Println("local agent:  running")
		}
	}
	fmt.Println("hooks append events only. The agent commits them to the local database.")
	return 0
}

// installHere copies letscontinue into ~/.lc/bin, registers the editor hooks and, with withAgent, starts the
// login agent. agentErr reports a login agent that was written but could not be started.
func installHere(withAgent bool) (locs install.Locations, agentErr error, err error) {
	home, err := openHome()
	if err != nil {
		return locs, nil, err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return locs, nil, err
	}
	if _, statErr := os.Stat(filepath.Join(home, "config.json")); statErr != nil {
		if err := config.Save(home, cfg); err != nil {
			return locs, nil, err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return locs, nil, err
	}
	if locs, err = install.Install(home, exe, withAgent); err != nil {
		return locs, nil, err
	}
	// The version next to the binary tells verify.sh which release to rebuild it from, without
	// running the helper it is checking.
	if err := os.WriteFile(filepath.Join(home, "bin", "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		return locs, nil, err
	}
	if withAgent && locs.LaunchAgent != "" {
		agentErr = bootLaunchAgent(locs.LaunchAgent)
	}
	return locs, agentErr, nil
}

func runUninstall() int {
	if err := uninstallHere(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("removed LetsContinue hooks and login agent")
	fmt.Println("the local database in ~/.lc was left in place")
	return 0
}

func uninstallHere() error {
	locs, err := install.Uninstall()
	if err != nil {
		return err
	}
	target := "gui/" + strconv.Itoa(os.Getuid())
	_ = exec.Command("launchctl", "bootout", target, locs.LaunchAgent).Run()
	return nil
}

func bootLaunchAgent(plist string) error {
	target := "gui/" + strconv.Itoa(os.Getuid())
	_ = exec.Command("launchctl", "bootout", target, plist).Run()
	return exec.Command("launchctl", "bootstrap", target, plist).Run()
}

func openHome() (string, error) {
	home, err := config.Home()
	if err != nil {
		return "", err
	}
	if err := config.EnsureDirs(home); err != nil {
		return "", err
	}
	return home, nil
}

func openStore() (string, *store.Store, config.Config, error) {
	home, err := openHome()
	if err != nil {
		return "", nil, config.Config{}, err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return "", nil, config.Config{}, err
	}
	db, _, _, _, _ := config.Paths(home)
	device, err := config.LoadDevice(home)
	if err != nil {
		return "", nil, config.Config{}, err
	}
	st, err := store.Open(db, device.ID)
	if err != nil {
		return "", nil, config.Config{}, err
	}
	return home, st, cfg, nil
}

func yesNo(v bool) string {
	if v {
		return "installed"
	}
	return "not installed"
}
