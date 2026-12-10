// Package queue holds restores that wait for their editor to close.
//
// An editor must not be running while a chat is written into its storage, but the extension that
// asks for the restore runs inside that editor. So the extension queues the restore and quits the
// editor; the background agent sees it close, applies the restore and opens the editor again.
//
// Each job is one JSON file in the queue directory, written atomically, so the agent and the CLI
// can share it without a lock: only the agent moves a job out of the queued state, and a cancel is
// a separate marker the agent honours.
package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	StatusQueued    = "queued"
	StatusDone      = "done"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
	StatusExpired   = "expired"
)

// DefaultTTL is how long a job waits for its editor to close before it gives up.
const DefaultTTL = 15 * time.Minute

// settle is how long the editor must stay closed before the restore runs. An editor that is
// quitting may still be writing its storage for a moment after its windows disappear.
const settle = 2 * time.Second

// Job is one restore waiting for, or finished after, its editor closes.
type Job struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`

	// What to restore, and where.
	Editor   string `json:"editor"`
	Product  string `json:"product"`
	UserDir  string `json:"userDir"`
	Checksum string `json:"checksum"`
	NativeID string `json:"nativeId"`
	Title    string `json:"title"`
	Folder   string `json:"folder"`
	// Relaunch is the application to open afterwards: a bundle path or an application name.
	Relaunch string `json:"relaunch"`
	// OpenFolder is the folder to open it on. Empty reopens the editor with its own windows, which
	// is what a sync of many chats wants.
	OpenFolder string `json:"openFolder,omitempty"`

	// Mode is "" (continue: add as a new chat), "new" (a conversation not here yet), "update"
	// (replace ReplaceID with the newer copy) or "conflict" (both changed: add it as a new chat and
	// let DetachID become a conversation of its own).
	Mode            string `json:"mode,omitempty"`
	ReplaceID       string `json:"replaceId,omitempty"`
	ReplaceChecksum string `json:"replaceChecksum,omitempty"`
	DetachID        string `json:"detachId,omitempty"`
	// Version of the copy being written, recorded on the chat once it is written.
	Conversation string   `json:"conversation,omitempty"`
	Version      int      `json:"version,omitempty"`
	Author       string   `json:"author,omitempty"`
	History      []string `json:"history,omitempty"`

	Status string `json:"status"`
	// ClosedSince is when the agent first saw the editor closed. The restore waits for settle.
	ClosedSince *time.Time `json:"closedSince,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	Message     string     `json:"message,omitempty"`
	RestoreID   string     `json:"restoreId,omitempty"`
	NewNativeID string     `json:"newNativeId,omitempty"`
}

// Finished reports whether the job will not change any more.
func (j Job) Finished() bool { return j.Status != StatusQueued }

// Dir is the queue directory inside an LC home.
func Dir(home string) string { return filepath.Join(home, "queue") }

func jobPath(dir, id string) string { return filepath.Join(dir, id+".json") }

var validID = func(id string) bool {
	if !strings.HasPrefix(id, "q_") || len(id) > 64 {
		return false
	}
	for _, r := range id[2:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r == '_') {
			return false
		}
	}
	return true
}

var (
	// ErrNotFound means there is no job with that id.
	ErrNotFound = errors.New("no such restore request")
	// ErrNotFinished means the job is still waiting for its editor to close.
	ErrNotFinished = errors.New("this restore has not finished yet")
)

// Add queues a job. It fills in the id, timestamps and status.
func Add(dir string, j Job, now time.Time) (Job, error) {
	var salt [4]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return Job{}, err
	}
	j.ID = "q_" + now.UTC().Format("20060102t150405") + "_" + hex.EncodeToString(salt[:])
	j.CreatedAt = now.UTC()
	if j.ExpiresAt.IsZero() {
		j.ExpiresAt = j.CreatedAt.Add(DefaultTTL)
	}
	j.Status = StatusQueued
	return j, save(dir, j)
}

// Get reads one job.
func Get(dir, id string) (Job, error) {
	if !validID(id) {
		return Job{}, ErrNotFound
	}
	raw, err := os.ReadFile(jobPath(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	var j Job
	if err := json.Unmarshal(raw, &j); err != nil {
		return Job{}, fmt.Errorf("restore request %s is damaged: %w", id, err)
	}
	return j, nil
}

// List returns every job, oldest first. Damaged files are skipped.
func List(dir string) ([]Job, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		if j, err := Get(dir, id); err == nil {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].CreatedAt.Before(out[b].CreatedAt) })
	return out, nil
}

// Cancel withdraws a job that has not run yet. A finished job is left as it is.
func Cancel(dir, id string, now time.Time) (Job, error) {
	j, err := Get(dir, id)
	if err != nil {
		return Job{}, err
	}
	if j.Finished() {
		return j, nil
	}
	finish(&j, StatusCancelled, "cancelled before the editor closed", now)
	return j, save(dir, j)
}

// Remove deletes a finished job, once its result has been seen.
func Remove(dir, id string) error {
	j, err := Get(dir, id)
	if err != nil {
		return err
	}
	if !j.Finished() {
		return ErrNotFinished
	}
	return os.Remove(jobPath(dir, id))
}

// Deps are the outside effects of processing, so tests can replace them.
type Deps struct {
	// Running reports whether the editor that owns userDir is running.
	Running func(userDir string) (bool, error)
	// Restore writes the chat into the editor. It returns the restore id and the new chat id.
	Restore func(ctx context.Context, j Job) (restoreID, newNativeID string, err error)
	// Launch opens the editor on a folder.
	Launch func(app, folder string) error
	Now    func() time.Time
}

// Process moves every queued job forward by one step. It is cheap to call every second: a job
// whose editor is still open is only checked. It returns the jobs that finished in this call.
func Process(ctx context.Context, dir string, d Deps) ([]Job, error) {
	jobs, err := List(dir)
	if err != nil {
		return nil, err
	}
	now := d.Now()
	var finished []Job
	defer func() { relaunchEditors(dir, finished, d.Launch) }()
	for _, j := range jobs {
		if j.Finished() {
			continue
		}
		if now.After(j.ExpiresAt) {
			finish(&j, StatusExpired, fmt.Sprintf("%s was not closed within %s, so the chat was not added", j.Product, DefaultTTL), now)
			if err := save(dir, j); err != nil {
				return finished, err
			}
			finished = append(finished, j)
			continue
		}
		running, err := d.Running(j.UserDir)
		if err != nil || running {
			if j.ClosedSince != nil {
				j.ClosedSince = nil
				if err := save(dir, j); err != nil {
					return finished, err
				}
			}
			continue
		}
		if j.ClosedSince == nil {
			t := now
			j.ClosedSince = &t
			if err := save(dir, j); err != nil {
				return finished, err
			}
		}
		if now.Sub(*j.ClosedSince) < settle {
			continue
		}
		// Re-read: the user may have cancelled while the editor was closing.
		if fresh, err := Get(dir, j.ID); err != nil || fresh.Finished() {
			continue
		}
		restoreID, newID, err := d.Restore(ctx, j)
		if err != nil {
			finish(&j, StatusFailed, err.Error(), now)
		} else {
			message := ""
			if j.ReplaceID != "" && j.ReplaceID != newID {
				message = "The local chat changed while the update was waiting. Both copies were kept."
			}
			finish(&j, StatusDone, message, now)
			j.RestoreID, j.NewNativeID = restoreID, newID
		}
		if err := save(dir, j); err != nil {
			return finished, err
		}
		finished = append(finished, j)
	}
	return finished, nil
}

// Relaunch only after applying the whole batch, since reopening would block the next restore.
func relaunchEditors(dir string, finished []Job, launch func(app, folder string) error) {
	launched := map[string]bool{}
	for i := range finished {
		j := &finished[i]
		key := j.Relaunch + "\x00" + j.OpenFolder
		if j.Relaunch == "" || j.Status == StatusExpired || launched[key] {
			continue
		}
		launched[key] = true
		if err := launch(j.Relaunch, j.OpenFolder); err != nil {
			j.Message = strings.TrimSpace(j.Message + " (could not reopen the editor: " + err.Error() + ")")
			_ = save(dir, *j)
		}
	}
}

func finish(j *Job, status, msg string, now time.Time) {
	t := now.UTC()
	j.Status, j.Message, j.FinishedAt, j.ClosedSince = status, msg, &t, nil
}

func save(dir string, j Job) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".job-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), jobPath(dir, j.ID))
}
