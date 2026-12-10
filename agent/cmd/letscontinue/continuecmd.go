package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/store"
	"github.com/0xdps/lets-continue/agent/internal/syncer"
)

// ---- continue ----

// choice is one chat the user could continue, wherever its data currently is.
type choice struct {
	Title, Project, Editor, Where string
	NativeID                      string
	Updated                       time.Time
	Size                          int64
	Local                         *store.ArtifactRow
	Remote                        *store.RemoteArtifact
}

func buildChoices(ctx context.Context, st *store.Store, deviceID string) ([]choice, error) {
	locals, err := st.Artifacts(ctx, 100000)
	if err != nil {
		return nil, err
	}
	remotes, err := st.RemoteArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	byKey := map[string]*choice{}
	var out []*choice
	for i := range locals {
		l := &locals[i]
		c := &choice{Title: l.Title, Project: l.ProjectName, Editor: l.Editor, NativeID: l.NativeID, Updated: l.SourceUpdatedAt, Size: int64(l.Size), Local: l, Where: "this machine only"}
		byKey[l.Editor+"/"+l.NativeID] = c
		out = append(out, c)
	}
	for i := range remotes {
		r := &remotes[i]
		if c, ok := byKey[r.Editor+"/"+r.NativeID]; ok {
			c.Remote = r
			c.Where = "this machine and the cloud"
			if a := activity(*r); a.After(c.Updated) {
				c.Updated = a
			}
			continue
		}
		where := "cloud, from " + r.OriginLabel
		if r.DeviceID == deviceID {
			where = "cloud (uploaded here)"
		}
		out = append(out, &choice{Title: r.Title, Project: r.ProjectName, Editor: r.Editor, NativeID: r.NativeID, Updated: r.UpdatedAt, Size: r.Size, Remote: r, Where: where})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	res := make([]choice, len(out))
	for i, c := range out {
		res[i] = *c
	}
	return res, nil
}

func matchChoices(all []choice, query string) []choice {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []choice
	for _, c := range all {
		if strings.EqualFold(c.NativeID, query) {
			return []choice{c}
		}
		if strings.HasPrefix(strings.ToLower(c.NativeID), q) ||
			strings.Contains(strings.ToLower(c.Title), q) || strings.Contains(strings.ToLower(c.Project), q) {
			out = append(out, c)
		}
	}
	return out
}

func printChoices(w io.Writer, list []choice, numbered bool) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	head := "ID\tEDITOR\tPROJECT\tUPDATED\tWHERE\tTITLE"
	if numbered {
		head = "#\t" + head
	}
	fmt.Fprintln(tw, head)
	for i, c := range list {
		title := c.Title
		if title == "" {
			title = "(untitled)"
		}
		row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s", shortID(c.NativeID), c.Editor, orDash(c.Project), c.Updated.Local().Format("2006-01-02 15:04"), c.Where, title)
		if numbered {
			row = strconv.Itoa(i+1) + "\t" + row
		}
		fmt.Fprintln(tw, row)
	}
	tw.Flush()
}

func runContinue(args []string) int {
	query := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		query, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("continue", flag.ContinueOnError)
	into := fs.String("into", "", "folder to restore into")
	app := fs.String("app", "", "which installed editor to restore into")
	userDir := fs.String("user-dir", "", "the editor's User directory (custom or scratch profile)")
	dry := fs.Bool("dry-run", false, "check everything, write nothing")
	list := fs.Bool("list", false, "only list the chats")
	offline := fs.Bool("offline", false, "do not contact the server; use the chats already known")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	l, err := openLinked(os.Stderr)
	if err != nil {
		return fail(err)
	}
	defer l.close()
	ctx := context.Background()

	if !*offline {
		var rep syncer.Report
		if err := l.engine.PullArtifacts(ctx, &rep); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not refresh from the cloud (%v); showing what is already known\n", err)
		}
	}
	all, err := buildChoices(ctx, l.st, l.cloud.DeviceID)
	if err != nil {
		return fail(err)
	}
	if len(all) == 0 {
		fmt.Println("no chats yet. Run: letscontinue sync")
		return 0
	}
	matches := all
	if query != "" {
		if matches = matchChoices(all, query); len(matches) == 0 {
			return fail(fmt.Errorf("no chat matches %q", query))
		}
	}
	if len(matches) > 20 {
		matches = matches[:20]
	}
	var picked choice
	switch {
	case *list:
		printChoices(os.Stdout, matches, false)
		return 0
	case len(matches) == 1 && query != "":
		picked = matches[0]
	case !isTerminal(os.Stdin):
		printChoices(os.Stderr, matches, false)
		return fail(errors.New("choose one: letscontinue continue <id or words from the title>"))
	default:
		printChoices(os.Stdout, matches, true)
		fmt.Print("\nContinue which chat? Number: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		n, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || n < 1 || n > len(matches) {
			return fail(errors.New("no chat chosen"))
		}
		picked = matches[n-1]
	}
	return continueChat(ctx, l, picked, *into, *app, *userDir, *dry)
}

func continueChat(ctx context.Context, l *linkedEnv, c choice, into, app, userDir string, dry bool) int {
	row, err := restoreRow(ctx, l, c, dry, os.Stdout)
	if err != nil {
		return fail(err)
	}
	if !row.Supported {
		fmt.Fprintf(os.Stderr, "this chat's format (%s) has not been tested, so it will not be restored\n", row.FormatVersion)
		return 1
	}
	target, err := pickTarget(row.Editor, app, userDir)
	if err != nil {
		return fail(err)
	}
	folder, how, err := pickFolder(ctx, l.st, row, into)
	if err != nil {
		return fail(err)
	}
	var incoming *store.ChatVersion
	if row.Editor == artifact.EditorClaudeCode && c.Remote != nil && c.Remote.Checksum == row.Checksum {
		v := c.Remote.ChatVersion()
		incoming = &v
	}
	return doRestore(ctx, l.st, l.home, row, target, folder, how, dry, incoming)
}

// restoreRow makes sure the chat's payload is on this machine and returns the row to restore from.
// Progress goes to out.
func restoreRow(ctx context.Context, l *linkedEnv, c choice, dry bool, out io.Writer) (store.ArtifactRow, error) {
	useLocal := c.Local != nil && (c.Remote == nil || c.Local.Checksum == c.Remote.Checksum || !c.Remote.UpdatedAt.After(c.Local.SourceUpdatedAt))
	if useLocal {
		return *c.Local, nil
	}
	r := c.Remote
	if dry {
		fmt.Fprintf(out, "download: %s (%s) would be fetched from the cloud\n", orDash(r.Title), humanSize(int(r.Size)))
	} else {
		fmt.Fprintf(out, "downloading %q (%s)...\n", orDash(r.Title), humanSize(int(r.Size)))
		if _, err := l.engine.Download(ctx, *r); err != nil {
			return store.ArtifactRow{}, fmt.Errorf("download failed: %w", err)
		}
	}
	return store.ArtifactRow{
		Editor: r.Editor, NativeID: r.NativeID, FormatVersion: r.FormatVersion, Supported: artifact.IsSupported(r.FormatVersion),
		Title: r.Title, Workspace: r.Workspace, ProjectID: r.ProjectID, ProjectName: r.ProjectName, Checksum: r.Checksum, Size: int(r.Size),
	}, nil
}

// ---- delete ----

func runDelete(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(os.Stderr, "usage: letscontinue delete <chat> [--local-only] [--yes]")
		return 2
	}
	ref := args[0]
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	localOnly := fs.Bool("local-only", false, "delete only on this machine, keep the cloud copy")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	home, st, _, err := openStore()
	if err != nil {
		return fail(err)
	}
	defer st.Close()
	ctx := context.Background()

	editor, nativeID, title, err := resolveChat(ctx, st, ref)
	if err != nil {
		return fail(err)
	}
	alsoCloud := !*localOnly && canReachCloud(home)

	fmt.Printf("chat: %s (%s, %s)\n", orDash(title), editor, shortID(nativeID))
	fmt.Println("This removes LetsContinue's captured copy of the chat on this machine")
	if alsoCloud {
		fmt.Println("and its encrypted copy in the cloud.")
	} else {
		fmt.Println("(the cloud copy, if any, stays).")
	}
	fmt.Println("It does NOT delete the chat from Cursor or VS Code, and copies already on your other machines stay there.")
	if !*yes {
		if !isTerminal(os.Stdin) {
			return fail(errors.New("not a terminal: pass --yes to confirm"))
		}
		fmt.Print("Delete? [y/N] ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Println("cancelled")
			return 1
		}
	}
	if err := removeChat(ctx, home, st, editor, nativeID, alsoCloud); err != nil {
		return fail(err)
	}
	fmt.Println("deleted")
	return 0
}

// removeChat deletes LetsContinue's copy of a chat on this machine and, if alsoCloud, in the cloud.
// The cloud copy goes first, so a failure there leaves everything in place.
func removeChat(ctx context.Context, home string, st *store.Store, editor, nativeID string, alsoCloud bool) error {
	// Copies of this conversation on other machines must not come back as updates.
	if v, err := st.ChatVersionOf(ctx, editor, nativeID); err == nil {
		if err := st.TombstoneConversation(ctx, v.Conversation); err != nil {
			return err
		}
	}
	if alsoCloud {
		c, err := config.LoadCloud(home)
		if err != nil || c == nil {
			return errors.New("this machine is not linked, so the cloud copy cannot be deleted")
		}
		key, ok, err := config.LoadKey(home)
		if err != nil || !ok {
			return errors.New("the account key is missing from this machine")
		}
		ctxT, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := cloud.New(c.Server, c.Secret).DeleteChat(ctxT, key.ChatKey(editor, nativeID)); err != nil {
			return fmt.Errorf("could not delete the cloud copy, so nothing was deleted: %w", err)
		}
		remote, _ := st.RemoteArtifacts(ctx)
		for _, r := range remote {
			if r.Editor == editor && r.NativeID == nativeID {
				_ = st.DeleteRemoteArtifact(ctx, r.ChatKey)
			}
		}
	}
	checksum, err := st.DeleteLocalChat(ctx, editor, nativeID)
	if err != nil {
		return err
	}
	if err := st.Tombstone(ctx, editor, nativeID); err != nil {
		return err
	}
	if checksum != "" {
		if inUse, err := st.ChecksumInUse(ctx, checksum); err == nil && !inUse {
			_ = artifact.Remove(config.ArtifactsDir(home), checksum)
		}
	}
	return nil
}

// resolveChat finds one chat by native id or prefix, among captured chats, sessions and cloud chats.
func resolveChat(ctx context.Context, st *store.Store, ref string) (editor, nativeID, title string, err error) {
	type hit struct{ editor, id, title string }
	seen := map[string]hit{}
	add := func(e, id, t string) { seen[e+"/"+id] = hit{e, id, t} }
	arts, err := st.FindArtifacts(ctx, ref)
	if err != nil {
		return "", "", "", err
	}
	for _, a := range arts {
		add(a.Editor, a.NativeID, a.Title)
	}
	sessions, err := st.Sessions(ctx, 100000)
	if err != nil {
		return "", "", "", err
	}
	for _, s := range sessions {
		if s.ID == ref || strings.HasPrefix(s.ID, ref) {
			add(s.SourceIDE, s.ID, s.Title)
		}
	}
	remotes, err := st.RemoteArtifacts(ctx)
	if err != nil {
		return "", "", "", err
	}
	for _, r := range remotes {
		if r.NativeID == ref || strings.HasPrefix(r.NativeID, ref) {
			add(r.Editor, r.NativeID, r.Title)
		}
	}
	switch len(seen) {
	case 0:
		return "", "", "", fmt.Errorf("no chat matches %q", ref)
	case 1:
		for _, h := range seen {
			return h.editor, h.id, h.title, nil
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches %d chats; use more of the id:\n", ref, len(seen))
	for _, h := range seen {
		fmt.Fprintf(&b, "  %s  %s  %s\n", h.id, h.editor, h.title)
	}
	return "", "", "", errors.New(strings.TrimRight(b.String(), "\n"))
}

// canReachCloud reports whether this machine is linked and has the account key.
func canReachCloud(home string) bool {
	c, _ := config.LoadCloud(home)
	_, ok, _ := config.LoadKey(home)
	return c != nil && ok
}

// ---- export ----

func runExport(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue export <new-directory>")
		return 2
	}
	dir := args[0]
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fail(fmt.Errorf("%s is not empty", dir))
	}
	home, st, _, err := openStore()
	if err != nil {
		return fail(err)
	}
	defer st.Close()
	ctx := context.Background()
	n, err := exportData(ctx, home, st, dir)
	if err != nil {
		return fail(err)
	}
	fmt.Printf("exported %d sessions, %d events and %d native chats to %s\n", n.Sessions, n.Events, n.Chats, dir)
	fmt.Println("The export is plain text and is not encrypted. Protect it like the chats themselves.")
	return 0
}

type exportCounts struct{ Sessions, Events, Chats int }

// exportData writes every session, event and captured chat to plain files in dir.
func exportData(ctx context.Context, home string, st *store.Store, dir string) (exportCounts, error) {
	if err := os.MkdirAll(filepath.Join(dir, "artifacts"), 0o700); err != nil {
		return exportCounts{}, err
	}
	sessionsF, err := os.OpenFile(filepath.Join(dir, "sessions.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return exportCounts{}, err
	}
	defer sessionsF.Close()
	eventsF, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return exportCounts{}, err
	}
	defer eventsF.Close()
	se, ee := json.NewEncoder(sessionsF), json.NewEncoder(eventsF)
	sessions, events := 0, 0
	err = st.AllSessionsWithEvents(ctx, func(s model.Session, evs []store.StoredEvent) error {
		sessions++
		if err := se.Encode(map[string]any{"id": s.ID, "editor": s.SourceIDE, "project": s.ProjectName, "projectId": s.ProjectID, "workspace": s.Workspace, "title": s.Title, "status": s.Status, "startedAt": s.StartedAt, "lastEventAt": s.LastEventAt}); err != nil {
			return err
		}
		for _, e := range evs {
			events++
			if err := ee.Encode(map[string]any{"session": s.ID, "device": e.DeviceID, "sequence": e.Sequence, "at": e.OccurredAt, "actor": e.Actor, "kind": e.Kind, "text": e.Text}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return exportCounts{}, err
	}
	rows, err := st.Artifacts(ctx, 100000)
	if err != nil {
		return exportCounts{}, err
	}
	var manifest []map[string]any
	for _, r := range rows {
		if err := copyFile(artifact.Path(config.ArtifactsDir(home), r.Checksum), artifact.Path(filepath.Join(dir, "artifacts"), r.Checksum)); err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %v\n", shortID(r.NativeID), err)
			continue
		}
		manifest = append(manifest, map[string]any{"editor": r.Editor, "nativeId": r.NativeID, "title": r.Title, "project": r.ProjectName, "formatVersion": r.FormatVersion, "checksum": r.Checksum, "file": "artifacts/" + r.Checksum + ".json.gz"})
	}
	raw, _ := json.MarshalIndent(map[string]any{"exportedAt": time.Now().UTC(), "format": "letscontinue-export/1", "artifacts": manifest}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, '\n'), 0o600); err != nil {
		return exportCounts{}, err
	}
	return exportCounts{sessions, events, len(manifest)}, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ---- policy ----

func runPolicy(args []string) int {
	home, err := openHome()
	if err != nil {
		return fail(err)
	}
	cfg, err := config.Load(home)
	if err != nil {
		return fail(err)
	}
	if len(args) == 0 {
		printList("excluded projects (never captured)", cfg.ExcludeProjects)
		printList("local-only projects (captured, never uploaded)", cfg.LocalOnlyProjects)
		printList("excluded paths", cfg.ExcludeGlobs)
		printList("local-only paths", cfg.LocalOnlyGlobs)
		return 0
	}
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	path := fs.Bool("path", false, "the rule is a folder path glob instead of a project (e.g. github.com/acme/*)")
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue policy [exclude|local-only|remove] [--path] <rule>")
		return 2
	}
	verb := args[0]
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: letscontinue policy [exclude|local-only|remove] [--path] <rule>")
		return 2
	}
	rule := strings.TrimSpace(fs.Arg(0))
	if rule == "" {
		return fail(errors.New("empty rule"))
	}
	switch verb {
	case "exclude", "local-only", "remove":
	default:
		fmt.Fprintln(os.Stderr, "usage: letscontinue policy [exclude|local-only|remove] [--path] <rule>")
		return 2
	}
	changed, err := applyPolicy(&cfg, verb, rule, *path)
	if err != nil {
		return fail(err)
	}
	if !changed {
		fmt.Println("already set")
		return 0
	}
	if err := config.Save(home, cfg); err != nil {
		return fail(err)
	}
	fmt.Println("saved. The running agent picks it up within a few seconds.")
	fmt.Println("Rules apply to chats captured from now on. Already-uploaded chats stay until you run: letscontinue delete <chat>")
	return 0
}

func printList(title string, items []string) {
	fmt.Printf("%s:\n", title)
	if len(items) == 0 {
		fmt.Println("  (none)")
	}
	for _, i := range items {
		fmt.Println("  " + i)
	}
}
