package queue

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fake struct {
	now      time.Time
	running  bool
	restores int
	launches []string
	fail     error
}

func (f *fake) deps() Deps {
	return Deps{
		Running: func(string) (bool, error) { return f.running, nil },
		Restore: func(context.Context, Job) (string, string, error) {
			f.restores++
			if f.fail != nil {
				return "", "", f.fail
			}
			return "r_1", "new-id", nil
		},
		Launch: func(app, folder string) error {
			f.launches = append(f.launches, app+"|"+folder)
			return nil
		},
		Now: func() time.Time { return f.now },
	}
}

func job() Job {
	return Job{Editor: "cursor", Product: "Cursor", UserDir: "/u", Checksum: "abc", Folder: "/code/api", OpenFolder: "/code/api", Relaunch: "Cursor"}
}

func TestWaitsForEditorToCloseAndSettle(t *testing.T) {
	dir := t.TempDir()
	f := &fake{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC), running: true}
	j, err := Add(dir, job(), f.now)
	if err != nil {
		t.Fatal(err)
	}

	if done, _ := Process(context.Background(), dir, f.deps()); len(done) != 0 || f.restores != 0 {
		t.Fatalf("restored while the editor was open")
	}

	f.running = false
	if done, _ := Process(context.Background(), dir, f.deps()); len(done) != 0 || f.restores != 0 {
		t.Fatalf("restored the moment the editor closed, before it settled")
	}

	f.now = f.now.Add(3 * time.Second)
	done, err := Process(context.Background(), dir, f.deps())
	if err != nil || len(done) != 1 || f.restores != 1 {
		t.Fatalf("expected one restore, got done=%v restores=%d err=%v", done, f.restores, err)
	}
	got, _ := Get(dir, j.ID)
	if got.Status != StatusDone || got.NewNativeID != "new-id" || got.RestoreID != "r_1" {
		t.Fatalf("job = %+v", got)
	}
	if len(f.launches) != 1 || f.launches[0] != "Cursor|/code/api" {
		t.Fatalf("launches = %v", f.launches)
	}

	// Finished jobs are never run twice.
	f.now = f.now.Add(time.Minute)
	if done, _ := Process(context.Background(), dir, f.deps()); len(done) != 0 || f.restores != 1 {
		t.Fatal("ran a finished job again")
	}
}

func TestReopeningResetsTheSettleTimer(t *testing.T) {
	dir := t.TempDir()
	f := &fake{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	if _, err := Add(dir, job(), f.now); err != nil {
		t.Fatal(err)
	}
	Process(context.Background(), dir, f.deps()) // seen closed
	f.running = true
	f.now = f.now.Add(time.Second)
	Process(context.Background(), dir, f.deps()) // opened again
	f.running = false
	f.now = f.now.Add(time.Second)
	Process(context.Background(), dir, f.deps()) // closed again: timer restarts
	f.now = f.now.Add(time.Second)
	Process(context.Background(), dir, f.deps())
	if f.restores != 0 {
		t.Fatal("restored although the editor was not closed long enough")
	}
}

func TestRestoresBatchBeforeReopeningEditor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := &fake{now: time.Now()}
	for range 2 {
		if _, err := Add(dir, job(), f.now); err != nil {
			t.Fatal(err)
		}
	}
	deps := f.deps()
	launch := deps.Launch
	deps.Launch = func(app, folder string) error {
		f.running = true
		return launch(app, folder)
	}
	if _, err := Process(ctx, dir, deps); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(3 * time.Second)
	done, err := Process(ctx, dir, deps)
	if err != nil || len(done) != 2 || f.restores != 2 || len(f.launches) != 1 {
		t.Fatalf("restored %d, finished %d, launched %v, err %v", f.restores, len(done), f.launches, err)
	}
}

func TestFailedRestoreStillReopensTheEditor(t *testing.T) {
	dir := t.TempDir()
	f := &fake{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC), fail: errors.New("folder unknown")}
	j, _ := Add(dir, job(), f.now)
	Process(context.Background(), dir, f.deps())
	f.now = f.now.Add(3 * time.Second)
	Process(context.Background(), dir, f.deps())
	got, _ := Get(dir, j.ID)
	if got.Status != StatusFailed || got.Message != "folder unknown" {
		t.Fatalf("job = %+v", got)
	}
	if len(f.launches) != 1 {
		t.Fatalf("editor was not reopened after a failed restore: %v", f.launches)
	}
}

func TestCancelAndExpire(t *testing.T) {
	dir := t.TempDir()
	f := &fake{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC), running: true}
	a, _ := Add(dir, job(), f.now)
	b, _ := Add(dir, job(), f.now)

	if _, err := Cancel(dir, a.ID, f.now); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(DefaultTTL + time.Second)
	f.running = false
	done, err := Process(context.Background(), dir, f.deps())
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 1 || done[0].ID != b.ID || done[0].Status != StatusExpired {
		t.Fatalf("done = %+v", done)
	}
	if f.restores != 0 || len(f.launches) != 0 {
		t.Fatal("a cancelled or expired job was restored")
	}
	if got, _ := Get(dir, a.ID); got.Status != StatusCancelled {
		t.Fatalf("cancelled job = %+v", got)
	}

	if err := Remove(dir, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(dir, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed job still there: %v", err)
	}
}

func TestRejectsPathLikeIDs(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"../x", "q_../../etc", "", "q_A"} {
		if _, err := Get(dir, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get(%q) = %v", id, err)
		}
	}
}

func TestManyJobsForOneEditorReopenItOnce(t *testing.T) {
	dir := t.TempDir()
	f := &fake{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	for _, folder := range []string{"/a", "/b", "/c"} {
		j := job()
		j.Folder, j.OpenFolder = folder, ""
		if _, err := Add(dir, j, f.now); err != nil {
			t.Fatal(err)
		}
	}
	Process(context.Background(), dir, f.deps())
	f.now = f.now.Add(3 * time.Second)
	done, _ := Process(context.Background(), dir, f.deps())
	if len(done) != 3 || f.restores != 3 {
		t.Fatalf("done=%d restores=%d", len(done), f.restores)
	}
	if len(f.launches) != 1 || f.launches[0] != "Cursor|" {
		t.Fatalf("a sync of several chats should reopen the editor once, without a folder: %v", f.launches)
	}
}
