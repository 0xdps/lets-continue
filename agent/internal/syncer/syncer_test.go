package syncer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/crypt"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

// fakeServer is a small in-memory stand-in for the sync API. It holds only opaque bytes, like the
// real one, and lets tests corrupt or withhold data.
type fakeServer struct {
	mu        sync.Mutex
	batches   []fakeBatch
	batchData map[string][]byte
	chunks    map[string][]byte
	artifacts map[string]cloud.RemoteArtifact
	down      bool
	failBatch string // batch id whose download returns 500
	requests  int
}

type fakeBatch struct {
	seq               int64
	id, device, chatK string
	size              int64
}

func newFake() *fakeServer {
	return &fakeServer{batchData: map[string][]byte{}, chunks: map[string][]byte{}, artifacts: map[string]cloud.RemoteArtifact{}}
}

func (f *fakeServer) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests++
		if f.down {
			http.Error(w, `{"error":"down"}`, http.StatusServiceUnavailable)
			return
		}
		device := strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "secret-")
		if device == "" || device == "revoked" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		body, _ := io.ReadAll(r.Body)
		reply := func(v any) { json.NewEncoder(w).Encode(v) }
		switch {
		case parts[1] == "events" && r.Method == http.MethodPut:
			if _, dup := f.batchData[parts[2]]; !dup {
				f.batchData[parts[2]] = body
				f.batches = append(f.batches, fakeBatch{int64(len(f.batches) + 1), parts[2], device, r.Header.Get("X-LC-Chat-Key"), int64(len(body))})
			}
			reply(map[string]bool{"ok": true})
		case parts[1] == "events" && r.Method == http.MethodGet && len(parts) == 2:
			after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
			var out []map[string]any
			for _, b := range f.batches {
				if b.seq > after {
					out = append(out, map[string]any{"server_seq": b.seq, "batch_id": b.id, "device_id": b.device, "chat_key": b.chatK, "size": b.size})
				}
			}
			reply(map[string]any{"batches": out})
		case parts[1] == "events" && r.Method == http.MethodGet:
			if parts[2] == f.failBatch {
				http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
				return
			}
			w.Write(f.batchData[parts[2]])
		case parts[1] == "artifacts" && r.Method == http.MethodPut:
			f.chunks[strings.Join(parts[2:], "/")] = body
			reply(map[string]bool{"ok": true})
		case parts[1] == "artifacts" && r.Method == http.MethodPost:
			var c cloud.Commit
			json.Unmarshal(body, &c)
			f.artifacts[parts[2]] = cloud.RemoteArtifact{ChatKey: parts[2], UploadID: c.UploadID, Chunks: c.Chunks, Size: c.Size, Meta: c.Meta, DeviceID: device, UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
			reply(map[string]bool{"ok": true})
		case parts[1] == "artifacts" && r.Method == http.MethodGet && len(parts) == 2:
			var out []cloud.RemoteArtifact
			for _, a := range f.artifacts {
				out = append(out, a)
			}
			reply(map[string]any{"artifacts": out})
		case parts[1] == "artifacts" && r.Method == http.MethodGet:
			data, ok := f.chunks[strings.Join(parts[2:], "/")]
			if !ok {
				http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
				return
			}
			w.Write(data)
		case parts[1] == "chats" && r.Method == http.MethodDelete:
			delete(f.artifacts, parts[2])
			reply(map[string]bool{"ok": true})
		case parts[1] == "devices":
			reply(map[string]any{"devices": []map[string]string{{"device_id": "dev_a", "label": "Office Mac", "created_at": "x"}}, "current": device})
		default:
			http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type machine struct {
	st  *store.Store
	eng *Engine
	dir string
}

func newMachine(t *testing.T, srv *httptest.Server, key crypt.Key, device string) *machine {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "lc.db"), device)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dir := t.TempDir()
	return &machine{st: st, dir: dir, eng: &Engine{
		Store: st, Client: cloud.New(srv.URL, "secret-"+device), Key: key, DeviceID: device, ArtifactsDir: dir,
		QuietFor: time.Minute, Now: func() time.Time { return time.Now() },
	}}
}

func (m *machine) addEvents(t *testing.T, session, upload string, texts ...string) {
	t.Helper()
	var recs []store.Record
	for i, text := range texts {
		recs = append(recs, store.Record{ProjectID: "git:github.com/acme/app", UploadState: upload, Event: model.Event{
			SessionID: session, SourceIDE: model.SourceCursor, Actor: model.ActorUser, Kind: model.KindPrompt, Text: text,
			OccurredAt: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC), Workspace: "/work/app",
		}})
	}
	if err := m.st.PutProject(context.Background(), store.Project{ID: "git:github.com/acme/app", Name: "app", Repo: "github.com/acme/app", Source: "git"}); err != nil {
		t.Fatal(err)
	}
	if err := m.st.Ingest(context.Background(), fmt.Sprintf("sp-%s-%s-%d", session, texts[0], time.Now().UnixNano()), recs); err != nil {
		t.Fatal(err)
	}
}

// addArtifact stores a captured chat the way the agent does and returns its checksum.
func (m *machine) addArtifact(t *testing.T, nativeID, title string, payload []byte, updated time.Time) string {
	t.Helper()
	if err := m.st.PutProject(context.Background(), store.Project{ID: "git:github.com/acme/app", Name: "app", Repo: "github.com/acme/app", Source: "git"}); err != nil {
		t.Fatal(err)
	}
	meta := artifact.Meta{Editor: artifact.EditorVSCode, NativeID: nativeID, FormatVersion: "vscode-session/3", Supported: true, Title: title}
	w, err := artifact.NewWriter(m.dir, meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(artifact.Entry{Kind: artifact.KindFile, Key: "chatSessions/" + nativeID + ".jsonl", Value: payload, Text: true}); err != nil {
		t.Fatal(err)
	}
	res, err := w.Commit()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.st.PutArtifact(context.Background(), store.ArtifactRow{
		Editor: artifact.EditorVSCode, NativeID: nativeID, FormatVersion: meta.FormatVersion, Supported: true, Title: title, Workspace: "/work/app",
		ProjectID: "git:github.com/acme/app", SourceStamp: "1", Checksum: res.Checksum, Size: res.Size, UploadState: model.UploadEligible, SourceUpdatedAt: updated, CapturedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	return res.Checksum
}

func mustKey(t *testing.T) crypt.Key {
	t.Helper()
	k, err := crypt.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func runOK(t *testing.T, m *machine) Report {
	t.Helper()
	rep := m.eng.Run(context.Background())
	if err := rep.Err(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	return rep
}

func TestEventsMoveBetweenMachinesOnce(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	a.addEvents(t, "chat1", model.UploadEligible, "first question", "second question")

	rep := runOK(t, a)
	if rep.EventsPushed != 2 {
		t.Fatalf("pushed %d", rep.EventsPushed)
	}
	if again := runOK(t, a); again.EventsPushed != 0 || again.EventsPulled != 0 {
		t.Errorf("second run = %+v", again)
	}
	for _, data := range f.batchData {
		if bytes.Contains(data, []byte("first question")) || bytes.Contains(data, []byte("github.com/acme")) {
			t.Fatal("the server received plaintext")
		}
	}

	rep = runOK(t, b)
	if rep.EventsPulled != 2 {
		t.Fatalf("pulled %d", rep.EventsPulled)
	}
	events, err := b.st.Events(context.Background(), "chat1")
	if err != nil || len(events) != 2 || events[0].DeviceID != "dev_a" || events[1].Text != "second question" {
		t.Fatalf("events = %+v err %v", events, err)
	}
	hits, _ := b.st.Search(context.Background(), "second question", 5)
	if len(hits) != 1 {
		t.Errorf("pulled events must be searchable: %v", hits)
	}
	sessions, _ := b.st.Sessions(context.Background(), 5)
	if len(sessions) != 1 || sessions[0].ProjectName != "app" || sessions[0].OriginDeviceID != "dev_a" || sessions[0].Status != model.StatusIdle {
		t.Errorf("sessions = %+v", sessions)
	}
	if again := runOK(t, b); again.EventsPulled != 0 || again.EventsPushed != 0 {
		t.Errorf("imported events must not bounce back: %+v", again)
	}
	if len(f.batches) != 1 {
		t.Errorf("batches on server = %d", len(f.batches))
	}
}

func TestOnlyEligibleEventsAreUploaded(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	a := newMachine(t, srv, mustKey(t), "dev_a")
	a.addEvents(t, "private", model.UploadLocalOnly, "stays home")
	a.addEvents(t, "secret", model.UploadBlocked, "has a token")
	a.addEvents(t, "public", model.UploadEligible, "fine to sync")
	rep := runOK(t, a)
	if rep.EventsPushed != 1 || len(f.batches) != 1 {
		t.Fatalf("pushed %d, batches %d", rep.EventsPushed, len(f.batches))
	}
	if n, _ := a.st.PendingEventCount(context.Background()); n != 0 {
		t.Errorf("only ineligible events should remain: %d pending", n)
	}
}

func TestOfflineKeepsEventsAndRecovers(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	a := newMachine(t, srv, mustKey(t), "dev_a")
	a.addEvents(t, "chat1", model.UploadEligible, "written offline")
	f.down = true
	rep := a.eng.Run(context.Background())
	if rep.Err() == nil || !cloud.Retryable(rep.Errors[0]) {
		t.Fatalf("expected a retryable error, got %v", rep.Err())
	}
	if n, _ := a.st.PendingEventCount(context.Background()); n != 1 {
		t.Fatalf("the event must stay pending, got %d", n)
	}
	f.down = false
	if rep := runOK(t, a); rep.EventsPushed != 1 {
		t.Errorf("after recovery pushed %d", rep.EventsPushed)
	}
}

func TestUnauthorizedStopsEverything(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	a := newMachine(t, srv, mustKey(t), "dev_a")
	a.eng.Client.Secret = "revoked"
	a.addEvents(t, "c", model.UploadEligible, "x")
	f.mu.Lock()
	f.requests = 0
	f.mu.Unlock()
	rep := a.eng.Run(context.Background())
	if rep.Err() == nil || f.requests > 1 {
		t.Errorf("err %v after %d requests; a rejected device must stop at once", rep.Err(), f.requests)
	}
}

func TestPullDoesNotSkipABatchThatFailedToDownload(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	a.addEvents(t, "c1", model.UploadEligible, "one")
	runOK(t, a)
	a.addEvents(t, "c2", model.UploadEligible, "two")
	runOK(t, a)
	f.failBatch = f.batches[0].id
	if rep := b.eng.Run(context.Background()); rep.Err() == nil {
		t.Fatal("expected the failed download to be reported")
	}
	if s, _ := b.st.Sessions(context.Background(), 5); len(s) != 0 {
		t.Fatalf("nothing past the failed batch may be imported: %+v", s)
	}
	f.failBatch = ""
	if rep := runOK(t, b); rep.EventsPulled != 2 {
		t.Errorf("after recovery pulled %d, want both batches", rep.EventsPulled)
	}
}

func TestWrongKeyAndTamperedDataAreRejected(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	a := newMachine(t, srv, mustKey(t), "dev_a")
	a.addEvents(t, "c1", model.UploadEligible, "private words")
	runOK(t, a)

	stranger := newMachine(t, srv, mustKey(t), "dev_s")
	rep := runOK(t, stranger)
	if rep.EventsPulled != 0 || rep.BadBatches != 1 {
		t.Errorf("wrong key: %+v", rep)
	}
	if s, _ := stranger.st.Sessions(context.Background(), 5); len(s) != 0 {
		t.Error("nothing may be imported with the wrong key")
	}

	// A server that swaps a batch under another chat key must be caught by the bound associated data.
	f.mu.Lock()
	f.batches[0].chatK = strings.Repeat("0", 32)
	f.mu.Unlock()
	friend := newMachine(t, srv, a.eng.Key, "dev_f")
	if rep := runOK(t, friend); rep.EventsPulled != 0 || rep.BadBatches != 1 {
		t.Errorf("moved batch: %+v", rep)
	}
}

func TestArtifactRoundTripIsEncryptedChunkedAndVerified(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	// Random bytes do not compress, so the archive spans several chunks.
	payload := make([]byte, 20<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	payload = append([]byte("SECRET-MARKER "), payload...)
	sum := a.addArtifact(t, "native-1", "Redis pooling", payload, time.Now().Add(-time.Hour))

	rep := runOK(t, a)
	if rep.ArtifactsPushed != 1 {
		t.Fatalf("pushed %d", rep.ArtifactsPushed)
	}
	if len(f.chunks) < 2 {
		t.Errorf("expected several chunks, got %d", len(f.chunks))
	}
	for _, c := range f.chunks {
		if bytes.Contains(c, []byte("SECRET-MARKER")) {
			t.Fatal("plaintext reached the server")
		}
	}
	if again := runOK(t, a); again.ArtifactsPushed != 0 {
		t.Errorf("unchanged chat uploaded again: %+v", again)
	}

	rep = runOK(t, b)
	remote, _ := b.st.RemoteArtifacts(context.Background())
	if rep.RemoteChats != 1 || len(remote) != 1 {
		t.Fatalf("remote = %+v rep = %+v", remote, rep)
	}
	r := remote[0]
	if r.Title != "Redis pooling" || r.Editor != artifact.EditorVSCode || r.NativeID != "native-1" || r.ProjectName != "app" || r.Checksum != sum || r.OriginLabel != "Office Mac" && r.OriginLabel != "dev_a" {
		t.Errorf("remote = %+v", r)
	}
	got, err := b.eng.Download(context.Background(), r)
	if err != nil || got != sum {
		t.Fatalf("download = %s %v", got, err)
	}
	if err := artifact.Verify(b.dir, sum); err != nil {
		t.Fatalf("downloaded file does not verify: %v", err)
	}
	orig, _ := os.ReadFile(artifact.Path(a.dir, sum))
	copied, _ := os.ReadFile(artifact.Path(b.dir, sum))
	if !bytes.Equal(orig, copied) {
		t.Error("the downloaded archive differs from the original")
	}
}

func TestArtifactDownloadRejectsTamperingAndWrongKey(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	a.addArtifact(t, "n1", "t", []byte("conversation"), time.Now().Add(-time.Hour))
	runOK(t, a)
	runOK(t, b)
	remote, _ := b.st.RemoteArtifacts(context.Background())

	for k, v := range f.chunks {
		v[len(v)-1] ^= 1
		f.chunks[k] = v
	}
	if _, err := b.eng.Download(context.Background(), remote[0]); err == nil {
		t.Error("an altered chunk must fail to download")
	}
	if entries, _ := os.ReadDir(b.dir); len(entries) != 0 {
		t.Errorf("a failed download must leave nothing behind: %v", entries)
	}

	stranger := newMachine(t, srv, mustKey(t), "dev_s")
	if rep := runOK(t, stranger); rep.RemoteChats != 0 || rep.BadBatches == 0 {
		t.Errorf("wrong key must not list chats: %+v", rep)
	}
}

func TestArtifactUploadWaitsForQuietAndSkipsHuge(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	a := newMachine(t, srv, mustKey(t), "dev_a")
	a.addArtifact(t, "busy", "Still being written", []byte("x"), time.Now())
	a.addArtifact(t, "huge", "Enormous chat", bytes.Repeat([]byte("abcdefghij"), 5000), time.Now().Add(-time.Hour))
	a.eng.MaxArtifactBytes = 100
	rep := runOK(t, a)
	if rep.ArtifactsPushed != 0 || rep.ArtifactsWaiting != 1 || len(rep.ArtifactsTooLarge) != 1 || rep.ArtifactsTooLarge[0] != "Enormous chat" {
		t.Errorf("report = %+v", rep)
	}
	a.eng.QuietFor = 0
	a.eng.MaxArtifactBytes = 0
	if rep := runOK(t, a); rep.ArtifactsPushed != 2 {
		t.Errorf("once allowed, both upload: %+v", rep)
	}
}

func TestChangedChatReplacesItsRemoteVersion(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	old := a.addArtifact(t, "n1", "v1", []byte("first"), time.Now().Add(-time.Hour))
	runOK(t, a)
	runOK(t, b)
	updated := a.addArtifact(t, "n1", "v2", []byte("second version"), time.Now().Add(-time.Hour))
	runOK(t, a)
	runOK(t, b)
	remote, _ := b.st.RemoteArtifacts(context.Background())
	if len(remote) != 1 || remote[0].Checksum != updated || remote[0].Checksum == old || remote[0].Title != "v2" {
		t.Errorf("remote = %+v", remote)
	}
}

func TestTheCloudKeepsOneCopyPerConversation(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	ctx := context.Background()
	old := time.Now().Add(-time.Hour)

	// A's chat goes up.
	a.addArtifact(t, "chat-a", "Retry bug", []byte(`{"kind":0,"v":{"sessionId":"chat-a"}}`), old)
	runOK(t, a)
	if len(f.artifacts) != 1 {
		t.Fatalf("cloud after A = %d copies", len(f.artifacts))
	}

	// B brings it in as its own chat: the same version, so B does not upload a second copy.
	runOK(t, b)
	av, _ := a.st.ChatVersionOf(ctx, artifact.EditorVSCode, "chat-a")
	brought := av
	brought.PendingApply = true
	if err := b.st.SetChatVersion(ctx, artifact.EditorVSCode, "chat-b", brought); err != nil {
		t.Fatal(err)
	}
	b.addArtifact(t, "chat-b", "Retry bug", []byte(`{"kind":0,"v":{"sessionId":"chat-b"}}`), old)
	rep := runOK(t, b)
	if rep.ArtifactsCovered != 1 || rep.ArtifactsPushed != 0 || len(f.artifacts) != 1 {
		t.Fatalf("B uploaded a copy the cloud already has: covered=%d pushed=%d cloud=%d", rep.ArtifactsCovered, rep.ArtifactsPushed, len(f.artifacts))
	}

	// B continues the chat: its copy is newer and goes up.
	b.addArtifact(t, "chat-b", "Retry bug", []byte(`{"kind":0,"v":{"sessionId":"chat-b","more":1}}`), old)
	if rep = runOK(t, b); rep.ArtifactsPushed != 1 || len(f.artifacts) != 2 {
		t.Fatalf("B's continuation: pushed=%d cloud=%d", rep.ArtifactsPushed, len(f.artifacts))
	}

	// A sees B continued from A's version and removes its own copy. A's local chat stays.
	if rep = runOK(t, a); rep.ArtifactsPruned != 1 || len(f.artifacts) != 1 {
		t.Fatalf("A did not step back: pruned=%d cloud=%d", rep.ArtifactsPruned, len(f.artifacts))
	}
	for k := range f.artifacts {
		if k != key.ChatKey(artifact.EditorVSCode, "chat-b") {
			t.Fatal("the newer copy was removed instead of the older one")
		}
	}
	if sum, _ := a.st.ArtifactChecksum(ctx, artifact.EditorVSCode, "chat-a"); sum == "" {
		t.Fatal("pruning removed the chat on A")
	}
	// Nothing more to do, and A does not upload its old copy again.
	if rep = runOK(t, a); rep.ArtifactsPruned != 0 || rep.ArtifactsPushed != 0 || len(f.artifacts) != 1 {
		t.Fatalf("second run: pruned=%d pushed=%d cloud=%d", rep.ArtifactsPruned, rep.ArtifactsPushed, len(f.artifacts))
	}
}

func TestTwoCopiesOfOneVersionKeepExactlyOne(t *testing.T) {
	v := store.ChatVersion{Conversation: "c", Version: 3, Author: "dev_x", History: []string{"3@dev_x"}}
	copyFrom := func(device string) store.RemoteArtifact {
		return store.RemoteArtifact{DeviceID: device, Conversation: "c", Version: 3, Author: "dev_x", History: []string{"3@dev_x"}}
	}
	// Neither b nor c wrote it: the smaller id keeps its copy.
	if !coveredBy(v, "dev_c", copyFrom("dev_b")) || coveredBy(v, "dev_b", copyFrom("dev_c")) {
		t.Fatal("exactly one of two equal copies must step back")
	}
	// The author's copy is always the one kept.
	if !coveredBy(v, "dev_a", copyFrom("dev_x")) || coveredBy(v, "dev_x", copyFrom("dev_a")) {
		t.Fatal("the author's copy must be kept")
	}
}

// A computer that runs an older LetsContinue must hold back what a newer one saved, say so, and
// pick it up once updated: never drop it as unreadable or skip past it.
func TestDataFromANewerVersionIsHeldBackNotDropped(t *testing.T) {
	f := newFake()
	srv := f.serve(t)
	key := mustKey(t)
	a, b := newMachine(t, srv, key, "dev_a"), newMachine(t, srv, key, "dev_b")
	ctx := context.Background()

	// Events: the first batch was written in a newer event format, the second in today's.
	a.addEvents(t, "c1", model.UploadEligible, "one")
	runOK(t, a)
	a.addEvents(t, "c2", model.UploadEligible, "two")
	runOK(t, a)
	first := f.batches[0]
	original := f.batchData[first.id]
	raw, _ := json.Marshal(map[string]any{"v": eventsFormat + 1, "batch": map[string]any{"shape": "unknown to this build"}})
	zipped, _ := gzipBytes(raw)
	newer, err := key.Seal(zipped, eventAAD(first.chatK, first.id))
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.batchData[first.id] = newer
	f.mu.Unlock()

	rep := runOK(t, b)
	if !rep.Pulled || rep.NewerFormat != 1 || rep.EventsPulled != 0 || rep.BadBatches != 0 {
		t.Fatalf("a newer batch must hold back it and everything after it: %+v", rep)
	}
	if again := runOK(t, b); again.NewerFormat != 1 || again.EventsPulled != 0 {
		t.Fatalf("it must stay held back, not skipped: %+v", again)
	}
	// "Updating" this computer is modelled by the batch becoming readable to it.
	f.mu.Lock()
	f.batchData[first.id] = original
	f.mu.Unlock()
	if rep := runOK(t, b); rep.EventsPulled != 2 || rep.NewerFormat != 0 {
		t.Fatalf("after the update both batches must come in: %+v", rep)
	}

	// Chats: one with a newer meta format, one with a newer envelope.
	a.addArtifact(t, "native-new-meta", "From the future", []byte("x"), time.Now().Add(-time.Hour))
	a.addArtifact(t, "native-new-envelope", "Also from the future", []byte("y"), time.Now().Add(-time.Hour))
	a.addArtifact(t, "native-today", "Today", []byte("z"), time.Now().Add(-time.Hour))
	runOK(t, a)
	f.mu.Lock()
	for chatKey, art := range f.artifacts {
		sealed, _ := base64.StdEncoding.DecodeString(art.Meta)
		plain, err := key.Open(sealed, metaAAD(chatKey, art.UploadID))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		json.Unmarshal(plain, &m)
		switch m["nativeId"] {
		case "native-new-meta":
			m["v"] = metaFormat + 1
			m["history"] = "a shape this build cannot decode"
			plain, _ = json.Marshal(m)
			sealed, _ = key.Seal(plain, metaAAD(chatKey, art.UploadID))
		case "native-new-envelope":
			sealed[2]++ // "LC" then the envelope version
		default:
			continue
		}
		art.Meta = base64.StdEncoding.EncodeToString(sealed)
		f.artifacts[chatKey] = art
	}
	f.mu.Unlock()

	rep = runOK(t, b)
	if rep.NewerFormat != 2 || rep.RemoteChats != 1 || rep.BadBatches != 0 {
		t.Fatalf("newer chats must be held back and counted, today's listed: %+v", rep)
	}
	remote, _ := b.st.RemoteArtifacts(ctx)
	if len(remote) != 1 || remote[0].NativeID != "native-today" {
		t.Errorf("only today's chat may be offered: %+v", remote)
	}
}
