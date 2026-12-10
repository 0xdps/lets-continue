package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/restore"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

const restoreUsage = `usage: letscontinue restore <chat> [--into <folder>] [--app <name>] [--user-dir <dir>] [--dry-run]
       letscontinue restore undo <restore-id>

<chat> is a native id or unique prefix from "letscontinue artifacts".
The editor must be quit first. The chat is added as a new chat; nothing is overwritten.
Claude Code prepares a transcript to resume from the terminal.
`

func runRestore(args []string) int {
	if len(args) > 0 && args[0] == "undo" {
		return runRestoreUndo(args[1:])
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(os.Stderr, restoreUsage)
		return 2
	}
	ref := args[0]
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	into := fs.String("into", "", "folder to restore into (default: the chat's own folder, or another folder of the same project)")
	app := fs.String("app", "", "which installed editor to restore into, such as Cursor or Insiders")
	userDir := fs.String("user-dir", "", "the editor's User directory (for a custom or scratch profile)")
	dry := fs.Bool("dry-run", false, "check everything, write nothing")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	ctx := context.Background()
	home, st, _, err := openStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()

	row, err := pickArtifact(ctx, st, ref)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !row.Supported {
		fmt.Fprintf(os.Stderr, "this chat's format (%s) has not been tested, so it will not be restored\n", row.FormatVersion)
		return 1
	}
	target, err := pickTarget(row.Editor, *app, *userDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	folder, how, err := pickFolder(ctx, st, row, *into)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	return doRestore(ctx, st, home, row, target, folder, how, *dry, nil)
}

// doRestore restores a chat whose payload is in the artifacts directory.
func doRestore(ctx context.Context, st *store.Store, home string, row store.ArtifactRow, target artifact.Source, folder, how string, dry bool, incoming *store.ChatVersion) int {
	title := row.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Printf("chat:    %s (%s, %s)\n", title, row.Editor, shortID(row.NativeID))
	fmt.Printf("into:    %s (%s)\n", folder, how)
	fmt.Printf("editor:  %s\n", target.Product)

	if dry {
		return dryRun(target, folder)
	}
	res, err := restore.Restore(ctx, restore.Options{
		ArtifactsDir: config.ArtifactsDir(home),
		RestoresDir:  config.RestoresDir(home),
		Checksum:     row.Checksum,
		Target:       target,
		Folder:       folder,
		SourceFolder: row.Workspace,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, explain(err, folder, target.Product))
		return 1
	}
	if res.ResumePath != "" {
		if incoming != nil {
			// Claude Code first writes the fork when it receives new input. That capture is a new
			// version, so it must not be mistaken for applying the downloaded artifact unchanged.
			v := *incoming
			v.PendingApply = false
			if err := st.SetChatVersion(ctx, row.Editor, res.NewNativeID, v); err != nil {
				return fail(errors.Join(err, restore.Undo(ctx, config.RestoresDir(home), res.RestoreID)))
			}
		}
		fmt.Println("\nContinue the session in Claude Code:")
		fmt.Printf("cd -- %s && CLAUDE_CONFIG_DIR=%s claude --resume %s --fork-session --session-id %s\n",
			shellArg(folder), shellArg(target.UserDir), shellArg(res.ResumePath), shellArg(res.NewNativeID))
		fmt.Printf("To remove the staged transcript: letscontinue restore undo %s\n", res.RestoreID)
		return 0
	}
	fmt.Printf("\nrestored as a new chat %s\n", shortID(res.NewNativeID))
	fmt.Println("Open the editor, open that folder, and find the chat in its chat history.")
	fmt.Println("The conversation is restored. Pending tool calls, approvals and file snapshots are not.")
	fmt.Printf("To remove it again: letscontinue restore undo %s\n", res.RestoreID)
	return 0
}

func shellArg(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func dryRun(target artifact.Source, folder string) int {
	if target.Editor == artifact.EditorClaudeCode {
		if err := restore.CheckClaudeFolder(folder); err != nil {
			return fail(err)
		}
		fmt.Println("dry run: ready to prepare a separate Claude Code session")
		return 0
	}
	problems := 0
	if running, err := restore.Running(target.UserDir); err != nil {
		fmt.Printf("check:   could not tell whether %s is running: %v\n", target.Product, err)
		problems++
	} else if running {
		fmt.Printf("check:   %s is running. Quit it completely before restoring\n", target.Product)
		problems++
	} else {
		fmt.Printf("check:   %s is not running\n", target.Product)
	}
	if id, err := restore.WorkspaceDir(target.UserDir, folder); err != nil {
		fmt.Printf("check:   %v\n", explain(err, folder, target.Product))
		problems++
	} else {
		fmt.Printf("check:   the editor knows this folder (workspace %s)\n", shortID(id))
	}
	if problems > 0 {
		return 1
	}
	fmt.Println("dry run: nothing was written. Ready to restore")
	return 0
}

func runRestoreUndo(args []string) int {
	if len(args) != 1 {
		fmt.Fprint(os.Stderr, restoreUsage)
		return 2
	}
	home, err := openHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := restore.Undo(context.Background(), config.RestoresDir(home), args[0]); err != nil {
		fmt.Fprintln(os.Stderr, explain(err, "", ""))
		return 1
	}
	fmt.Printf("removed the restored chat (%s)\n", args[0])
	return 0
}

func pickArtifact(ctx context.Context, st *store.Store, ref string) (store.ArtifactRow, error) {
	rows, err := st.FindArtifacts(ctx, ref)
	if err != nil {
		return store.ArtifactRow{}, err
	}
	switch len(rows) {
	case 0:
		return store.ArtifactRow{}, fmt.Errorf("no captured chat matches %q (see: letscontinue artifacts)", ref)
	case 1:
		return rows[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches %d chats; use more of the id:\n", ref, len(rows))
	for _, r := range rows {
		fmt.Fprintf(&b, "  %s  %s  %s\n", r.NativeID, r.Editor, r.Title)
	}
	return store.ArtifactRow{}, errors.New(strings.TrimRight(b.String(), "\n"))
}

func pickTarget(editor, app, userDir string) (artifact.Source, error) {
	if editor == artifact.EditorClaudeCode {
		if app != "" && !strings.EqualFold(app, "Claude Code") {
			return artifact.Source{}, errors.New("this transcript resumes in Claude Code")
		}
		target, err := artifact.ClaudeSource()
		if userDir != "" {
			target.UserDir, err = filepath.Abs(userDir)
		}
		return target, err
	}
	if userDir != "" {
		return artifact.Source{Editor: editor, Product: "the editor (custom profile)", UserDir: userDir}, nil
	}
	var matches []artifact.Source
	for _, s := range artifact.Sources() {
		// An exact name wins, so "VS Code" does not also pick "VS Code Insiders".
		if s.Editor == editor && app != "" && strings.EqualFold(s.Product, app) {
			return s, nil
		}
	}
	for _, s := range artifact.Sources() {
		if s.Editor == editor && (app == "" || strings.Contains(strings.ToLower(s.Product), strings.ToLower(app))) {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return artifact.Source{}, fmt.Errorf("no %s installation found on this machine (use --user-dir to point at one)", editor)
	case 1:
		return matches[0], nil
	}
	var names []string
	for _, s := range matches {
		names = append(names, s.Product)
	}
	return artifact.Source{}, fmt.Errorf("several %s editors are installed (%s); choose one with --app", editor, strings.Join(names, ", "))
}

// pickFolder is workspace mapping: the folder the chat was captured in if it exists here,
// otherwise another folder where the same project lives on this machine.
func pickFolder(ctx context.Context, st *store.Store, row store.ArtifactRow, into string) (string, string, error) {
	if into != "" {
		abs, err := filepath.Abs(into)
		if err != nil {
			return "", "", err
		}
		return abs, "given with --into", nil
	}
	if isDir(row.Workspace) {
		return row.Workspace, "the folder the chat was captured in", nil
	}
	folders, err := st.ProjectFolders(ctx, row.ProjectID)
	if err != nil {
		return "", "", err
	}
	for _, f := range folders {
		if isDir(f) {
			return f, "another local folder of the same project", nil
		}
	}
	return "", "", errors.New("cannot tell which folder to restore into: this machine has no folder for the chat's project. Pass --into <folder>")
}

func isDir(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func explain(err error, folder, product string) string {
	switch {
	case errors.Is(err, restore.ErrEditorRunning):
		return err.Error()
	case errors.Is(err, restore.ErrWorkspaceUnknown):
		return fmt.Sprintf("%s has never opened %s. Open that folder in %s once, quit it completely, then run the restore again", product, folder, product)
	case errors.Is(err, restore.ErrUnsupported):
		return err.Error() + " (the editor has probably updated; restore supports only tested versions)"
	}
	return "restore failed: " + err.Error()
}
