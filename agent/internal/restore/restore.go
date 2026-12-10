package restore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	_ "modernc.org/sqlite"
)

var (
	// ErrWrongEditor means the artifact came from a different editor than the target.
	ErrWrongEditor = errors.New("the chat was captured in a different editor")
	// ErrUnsupported means the artifact's format version has not been tested, so LC will not write it.
	ErrUnsupported = errors.New("the chat's format version is not supported for restore")
	// ErrUndoReplaced means the restore updated an existing chat, so removing it would remove the chat.
	ErrUndoReplaced = errors.New("this restore updated an existing chat and cannot be undone by removing it")
	// ErrLocalChatDeleted means an incoming update would recreate a deleted chat.
	ErrLocalChatDeleted = errors.New("the local chat was deleted, so the incoming copy was left alone")
	// ErrUnexpectedContent means the artifact holds something a capture never produces: data for
	// another chat, a blob that does not match its key, or a malformed chat id. Nothing is written.
	ErrUnexpectedContent = errors.New("the chat contains data LetsContinue does not write, so it was not restored")
	errLocalChatChanged  = errors.New("the local chat changed while the update was waiting")
)

// Options describe one restore.
type Options struct {
	ArtifactsDir string
	RestoresDir  string
	Checksum     string          // the artifact to restore
	Target       artifact.Source // the editor to restore into and its "User" directory
	Folder       string          // local folder the chat should appear under
	SourceFolder string          // original workspace for rebasing structured paths in a Claude Code transcript
	// ReplaceID, when set, is an existing chat in the target editor whose content is replaced by
	// this artifact, keeping its id: how a newer copy from another machine updates a chat in place.
	// Without it the chat is added as a new chat and nothing is overwritten.
	ReplaceID       string
	ReplaceChecksum string // fingerprint of the captured local version the incoming chat continues from
	Now             func() time.Time
}

// Result describes a finished restore.
type Result struct {
	RestoreID    string
	NewNativeID  string
	Editor       string
	Workspace    string
	ManifestPath string
	SourceTitle  string
	ResumePath   string // path to a staged Claude Code transcript
}

// checkRunning is a variable so tests can fake the process check.
var checkRunning = Running

// Restore writes a chat into a closed editor. If a queued replacement has since diverged, the
// incoming chat is saved as a separate copy. Missing chats are never recreated by a replacement.
func Restore(ctx context.Context, o Options) (*Result, error) {
	if o.ReplaceID != "" && (!artifact.ValidNativeID(o.ReplaceID) || !artifact.ValidChecksum(o.ReplaceChecksum)) {
		return nil, errors.New("the queued update has no valid local version to compare against; sync again to prepare it")
	}
	res, err := restoreChat(ctx, o)
	if errors.Is(err, errLocalChatChanged) {
		o.ReplaceID = ""
		return restoreChat(ctx, o)
	}
	return res, err
}

func compareLocalChat(expected string, read func(artifact.Open) error) error {
	sum, err := artifact.ReadChecksum(read)
	switch {
	case errors.Is(err, artifact.ErrNotFound):
		return ErrLocalChatDeleted
	case errors.Is(err, artifact.ErrEmpty):
		return errLocalChatChanged
	case err != nil:
		return fmt.Errorf("could not verify the local chat before replacing it: %w", err)
	case sum != expected:
		return errLocalChatChanged
	}
	return nil
}

// CheckLocalChat checks that a known local chat still exists before restoring a conflict copy.
func CheckLocalChat(ctx context.Context, target artifact.Source, id string) error {
	if target.Editor == artifact.EditorVSCode {
		_, err := findVSCodeSession(target.UserDir, id)
		return err
	}
	err := artifact.ReadCursor(ctx, target.UserDir, id, func(artifact.Meta) (artifact.Sink, error) {
		return nil, artifact.ErrSkip
	})
	switch {
	case errors.Is(err, artifact.ErrNotFound):
		return ErrLocalChatDeleted
	case errors.Is(err, artifact.ErrEmpty), errors.Is(err, artifact.ErrSkip):
		return nil
	default:
		return err
	}
}

func requireClosed(target artifact.Source) error {
	running, err := checkRunning(target.UserDir)
	if err == nil && running {
		return fmt.Errorf("%w: quit %s completely, then run the restore again", ErrEditorRunning, target.Product)
	}
	return err
}

func restoreChat(ctx context.Context, o Options) (*Result, error) {
	r, err := artifact.OpenReader(o.ArtifactsDir, o.Checksum)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	meta := r.Meta()
	if meta.Editor != o.Target.Editor {
		return nil, fmt.Errorf("%w: %s chat, %s target", ErrWrongEditor, meta.Editor, o.Target.Editor)
	}
	if !artifact.IsSupported(meta.FormatVersion) {
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, meta.FormatVersion)
	}
	if !artifact.ValidNativeID(meta.NativeID) {
		return nil, fmt.Errorf("%w: chat id %q", ErrUnexpectedContent, meta.NativeID)
	}
	var wsID string
	if meta.Editor == artifact.EditorClaudeCode {
		if o.ReplaceID != "" {
			return nil, errors.New("Claude Code sessions are resumed as a new fork")
		}
		if err := CheckClaudeFolder(o.Folder); err != nil {
			return nil, err
		}
	} else {
		if err := requireClosed(o.Target); err != nil {
			return nil, err
		}
		wsID, err = WorkspaceDir(o.Target.UserDir, o.Folder)
		if err != nil {
			return nil, err
		}
	}
	newID := o.ReplaceID
	if newID == "" {
		if newID, err = newUUID(); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	if o.Now != nil {
		now = o.Now()
	}
	var salt [2]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, err
	}
	m := &Manifest{
		ID:             "r_" + now.UTC().Format("20060102T150405") + "_" + hex.EncodeToString(salt[:]),
		CreatedAt:      now.UTC(),
		Editor:         meta.Editor,
		UserDir:        o.Target.UserDir,
		SourceNativeID: meta.NativeID,
		SourceChecksum: o.Checksum,
		NewNativeID:    newID,
		Workspace:      o.Folder,
		Replaced:       o.ReplaceID != "",
	}
	if meta.Editor == artifact.EditorClaudeCode {
		m.File = claudeTranscriptPath(o.RestoresDir, m.ID)
	}
	path, err := saveManifest(o.RestoresDir, m)
	if err != nil {
		return nil, err
	}
	var title string
	switch meta.Editor {
	case artifact.EditorVSCode:
		title, err = restoreVSCode(ctx, r, o, m, wsID, now)
	case artifact.EditorCursor:
		title, err = restoreCursor(ctx, r, o, m, wsID, now)
	case artifact.EditorClaudeCode:
		err = stageClaude(ctx, r, o.SourceFolder, o.Folder, m.File)
	default:
		err = fmt.Errorf("unknown editor %q", meta.Editor)
	}
	if err != nil {
		os.Remove(path) // nothing was added, or it was rolled back
		return nil, err
	}
	res := &Result{RestoreID: m.ID, NewNativeID: newID, Editor: meta.Editor, Workspace: o.Folder, ManifestPath: path, SourceTitle: title}
	if meta.Editor == artifact.EditorClaudeCode {
		res.ResumePath = m.File
	}
	return res, nil
}

// Undo removes what a restore added. It leaves any other chat, and the shared content-addressed
// blobs Cursor stores, untouched.
func Undo(ctx context.Context, restoresDir, id string) error {
	m, err := loadManifest(restoresDir, id)
	if err != nil {
		return err
	}
	if m.Replaced {
		return ErrUndoReplaced
	}
	if m.Editor == artifact.EditorClaudeCode {
		if filepath.Base(id) != id || m.ID != id {
			return errors.New("invalid Claude Code restore id")
		}
		if err := os.Remove(claudeTranscriptPath(restoresDir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return os.Remove(filepath.Join(restoresDir, id+".json"))
	}
	running, err := checkRunning(m.UserDir)
	if err != nil {
		return err
	}
	if running {
		return fmt.Errorf("%w: quit the editor completely, then undo again", ErrEditorRunning)
	}
	switch m.Editor {
	case artifact.EditorVSCode:
		err = undoVSCode(ctx, m)
	case artifact.EditorCursor:
		err = undoCursor(ctx, m)
	default:
		err = fmt.Errorf("unknown editor %q", m.Editor)
	}
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(restoresDir, id+".json"))
}

// openRW opens an editor database for writing, waiting briefly if it is busy.
func openRW(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
