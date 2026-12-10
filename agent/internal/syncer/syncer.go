// Package syncer moves a machine's captured chats to and from the cloud. Everything it sends is
// sealed with the account key first, and everything it receives is authenticated before use.
package syncer

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/cloud"
	"github.com/0xdps/lets-continue/agent/internal/crypt"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

const (
	chunkSize        = 8 << 20
	eventBatchLimit  = 500
	maxBatchesPerRun = 40
	cursorKey        = "events_cursor"
)

// Formats of what is sealed inside, next to the envelope version in crypt. Readers accept their
// own version and hold back anything newer (errNewer) for after an update: another of the
// person's computers may already run a newer LetsContinue. Bump one only for a change older
// readers would misread. Adding a field they can ignore is not such a change.
const (
	eventsFormat = 1
	metaFormat   = 1
)

// Engine runs sync for one linked machine.
type Engine struct {
	Store        *store.Store
	Client       *cloud.Client
	Key          crypt.Key
	DeviceID     string
	ArtifactsDir string
	// QuietFor is how long a chat must be unchanged before its artifact is uploaded, so a chat
	// that is being written to is not uploaded over and over.
	QuietFor time.Duration
	// MaxArtifactBytes skips chats whose archive is larger. Zero means no limit.
	MaxArtifactBytes int64
	SyncClaudeCode   bool
	Log              io.Writer
	Now              func() time.Time
}

// Report counts what one run did. Skipped items are listed so nothing is dropped silently.
type Report struct {
	EventsPushed      int
	EventsPulled      int
	ArtifactsPushed   int
	ArtifactsWaiting  int // changed recently, will upload once quiet
	ArtifactsTooLarge []string
	RemoteChats       int
	// ArtifactsPruned counts this machine's cloud copies removed because another machine's copy
	// holds everything in them.
	ArtifactsPruned int
	// ArtifactsCovered counts chats not uploaded because the cloud already has that version.
	ArtifactsCovered int
	BadBatches       int
	// NewerFormat counts items another computer saved with a newer LetsContinue. They are held
	// back, not dropped, and come in once this computer is updated.
	NewerFormat int
	// Pulled is set when the run looked at what other machines sent, so NewerFormat is current.
	Pulled bool
	Errors []error
}

func (r *Report) fail(err error) { r.Errors = append(r.Errors, err) }

// Err returns the first error, or nil.
func (r Report) Err() error {
	if len(r.Errors) == 0 {
		return nil
	}
	return errors.Join(r.Errors...)
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) logf(format string, args ...any) {
	if e.Log != nil {
		fmt.Fprintf(e.Log, "sync: "+format+"\n", args...)
	}
}

// Run does a full sync: push, then pull. A failing step does not stop the others, except that a
// revoked device stops everything.
func (e *Engine) Run(ctx context.Context) Report {
	var rep Report
	steps := []func(context.Context, *Report) error{e.PushEvents, e.PushArtifacts, e.PullEvents, e.PullArtifacts, e.PruneCopies}
	for _, step := range steps {
		if err := guard(ctx, step, &rep); err != nil {
			rep.fail(err)
			if errors.Is(err, cloud.ErrUnauthorized) || ctx.Err() != nil {
				break
			}
		}
	}
	return rep
}

// guard runs one sync step, turning a panic into an error. Sync talks to a server and decodes
// what other computers uploaded; a bug there must fail that cycle, not take down the background
// agent, which also records chats and would otherwise crash again on every restart.
func guard(ctx context.Context, step func(context.Context, *Report) error, rep *Report) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("sync step failed unexpectedly: %v", r)
		}
	}()
	return step(ctx, rep)
}

// Server-assigned identifiers. Anything else in a listing is skipped instead of being used to
// build a request, a log line or a path.
var (
	batchIDPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	chatKeyPattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	uploadIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// maxChunks matches the server's limit on chunks per artifact.
const maxChunks = 128

// ---- events ----

type eventPayload struct {
	V     int              `json:"v"`
	Batch store.EventBatch `json:"batch"`
}

func eventAAD(chatKey, batchID string) []byte { return []byte("events|" + chatKey + "|" + batchID) }

// formatOf reads only the "v" of a sealed JSON payload, so a newer payload whose other fields this
// build cannot decode is still recognised as newer. It returns 0 if there is none.
func formatOf(raw []byte) int {
	var head struct {
		V int `json:"v"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return 0
	}
	return head.V
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipBytes(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(io.LimitReader(zr, 256<<20))
}

// PushEvents uploads events that have not reached the server. An event is marked uploaded only
// after the server confirmed its batch, so a failure at any point just retries later.
func (e *Engine) PushEvents(ctx context.Context, rep *Report) error {
	for run := 0; run < maxBatchesPerRun; run++ {
		batches, err := e.Store.PendingEventBatches(ctx, eventBatchLimit)
		if err != nil {
			return err
		}
		if len(batches) == 0 {
			return nil
		}
		for _, b := range batches {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := e.pushBatch(ctx, b); err != nil {
				return fmt.Errorf("push events for %s: %w", b.Session.ID, err)
			}
			rep.EventsPushed += len(b.Events)
		}
	}
	return nil
}

func (e *Engine) pushBatch(ctx context.Context, b store.EventBatch) error {
	raw, err := json.Marshal(eventPayload{V: eventsFormat, Batch: b})
	if err != nil {
		return err
	}
	zipped, err := gzipBytes(raw)
	if err != nil {
		return err
	}
	chatKey := e.Key.ChatKey(b.Session.SourceIDE, b.Session.ID)
	id := b.ID()
	sealed, err := e.Key.Seal(zipped, eventAAD(chatKey, id))
	if err != nil {
		return err
	}
	if err := e.Client.PutEvents(ctx, id, chatKey, sealed); err != nil {
		return err
	}
	ids := make([]string, len(b.Events))
	for i, ev := range b.Events {
		ids[i] = ev.EventID
	}
	return e.Store.MarkEventsUploaded(ctx, ids)
}

// PullEvents imports other machines' events. The cursor advances only past batches that were
// imported or skipped as unreadable, never past one that failed to download, and not past one
// from a newer LetsContinue: that one and everything after it wait for this computer's update.
func (e *Engine) PullEvents(ctx context.Context, rep *Report) error {
	rep.Pulled = true
	cursorText, err := e.Store.State(ctx, cursorKey)
	if err != nil {
		return err
	}
	cursor, _ := strconv.ParseInt(cursorText, 10, 64)
	for {
		list, err := e.Client.ListEvents(ctx, cursor, 200)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return nil
		}
		for _, item := range list {
			if err := ctx.Err(); err != nil {
				return err
			}
			// The listing is everything after the cursor, in order. A server that repeats or goes
			// back would otherwise keep this loop going forever.
			if item.ServerSeq <= cursor {
				return fmt.Errorf("the server listed batch %d after %d: its event list is out of order", item.ServerSeq, cursor)
			}
			if !batchIDPattern.MatchString(item.BatchID) || !chatKeyPattern.MatchString(item.ChatKey) {
				rep.BadBatches++
				e.logf("skipping a batch with malformed identifiers at %d", item.ServerSeq)
			} else if item.DeviceID != e.DeviceID {
				n, err := e.pullBatch(ctx, item)
				switch {
				case err == nil:
					rep.EventsPulled += n
				case errors.Is(err, errNewer):
					rep.NewerFormat++
					e.logf("holding back batch %s and later ones: %v", shortID(item.BatchID), err)
					return nil
				case errors.Is(err, errUnreadable):
					rep.BadBatches++
					e.logf("skipping unreadable batch %s: %v", shortID(item.BatchID), err)
				default:
					return fmt.Errorf("pull batch %s: %w", shortID(item.BatchID), err)
				}
			}
			cursor = item.ServerSeq
			if err := e.Store.SetState(ctx, cursorKey, strconv.FormatInt(cursor, 10)); err != nil {
				return err
			}
		}
	}
}

var errUnreadable = errors.New("unreadable")

// errNewer marks data from a newer LetsContinue. It is the same as crypt.ErrNewerFormat, so callers
// that only see the crypt error classify it the same way.
var errNewer = crypt.ErrNewerFormat

func (e *Engine) pullBatch(ctx context.Context, item cloud.EventBatch) (int, error) {
	sealed, err := e.Client.GetEvents(ctx, item.BatchID)
	if err != nil {
		return 0, err
	}
	zipped, err := e.Key.Open(sealed, eventAAD(item.ChatKey, item.BatchID))
	if errors.Is(err, crypt.ErrNewerFormat) {
		return 0, errNewer
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errUnreadable, err)
	}
	raw, err := gunzipBytes(zipped)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errUnreadable, err)
	}
	if v := formatOf(raw); v > eventsFormat {
		return 0, fmt.Errorf("%w (event format %d)", errNewer, v)
	}
	var p eventPayload
	if err := json.Unmarshal(raw, &p); err != nil || p.V != eventsFormat || p.Batch.Session.ID == "" {
		return 0, fmt.Errorf("%w: unrecognised batch", errUnreadable)
	}
	return e.Store.ImportRemote(ctx, p.Batch)
}

// ---- native chats ----

// Meta is what the server cannot see: it is sealed together with a chat's upload.
type Meta struct {
	// V is the meta format (metaFormat).
	V             int    `json:"v"`
	Editor        string `json:"editor"`
	NativeID      string `json:"nativeId"`
	FormatVersion string `json:"formatVersion"`
	Title         string `json:"title"`
	Workspace     string `json:"workspace"`
	ProjectID     string `json:"projectId"`
	ProjectName   string `json:"projectName"`
	Checksum      string `json:"checksum"`
	OriginDevice  string `json:"originDevice"`
	OriginLabel   string `json:"originLabel"`
	// Where this copy stands in its conversation across machines. Absent in uploads from before.
	Conversation string    `json:"conversation,omitempty"`
	Version      int       `json:"version,omitempty"`
	Author       string    `json:"author,omitempty"`
	History      []string  `json:"history,omitempty"`
	ActivityAt   time.Time `json:"activityAt,omitzero"`
}

func metaAAD(chatKey, uploadID string) []byte { return []byte("meta|" + chatKey + "|" + uploadID) }
func chunkAAD(chatKey, uploadID string, n int) []byte {
	return []byte("art|" + chatKey + "|" + uploadID + "|" + strconv.Itoa(n))
}

// uploadID is derived from the content, so retrying the same upload reuses the same objects.
func uploadID(chatKey, checksum string) string {
	sum := sha256.Sum256([]byte(chatKey + "|" + checksum))
	return hex.EncodeToString(sum[:16])
}

// PushArtifacts uploads chats whose content changed and has stayed unchanged for QuietFor.
func (e *Engine) PushArtifacts(ctx context.Context, rep *Report) error {
	pending, err := e.Store.PendingArtifacts(ctx)
	if err != nil {
		return err
	}
	remotes, err := e.Store.RemoteArtifacts(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, row := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if row.Editor == artifact.EditorClaudeCode && !e.SyncClaudeCode {
			continue
		}
		// A chat just brought in from another machine is that machine's version: the cloud has it.
		if v, err := e.Store.ChatVersionOf(ctx, row.Editor, row.NativeID); err == nil && !v.PendingApply && e.redundant(v, remotes) {
			if err := e.Store.MarkArtifactUploaded(ctx, row.Editor, row.NativeID, row.Checksum); err != nil {
				return err
			}
			rep.ArtifactsCovered++
			continue
		}
		if e.now().Sub(row.SourceUpdatedAt) < e.QuietFor {
			rep.ArtifactsWaiting++
			continue
		}
		info, err := os.Stat(artifact.Path(e.ArtifactsDir, row.Checksum))
		if err != nil {
			return fmt.Errorf("artifact file for %s is missing: %w", row.NativeID, err)
		}
		if e.MaxArtifactBytes > 0 && info.Size() > e.MaxArtifactBytes {
			rep.ArtifactsTooLarge = append(rep.ArtifactsTooLarge, row.Title)
			continue
		}
		if err := e.pushArtifact(ctx, row, info.Size()); err != nil {
			if errors.Is(err, cloud.ErrUnauthorized) {
				return err
			}
			rep.fail(fmt.Errorf("upload chat %s: %w", shortID(row.NativeID), err))
			if firstErr == nil {
				firstErr = err
			}
			if !cloud.Retryable(err) {
				continue
			}
			return nil // the network is the likely cause; stop and retry later
		}
		rep.ArtifactsPushed++
	}
	return nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (e *Engine) pushArtifact(ctx context.Context, row store.ArtifactRow, size int64) error {
	chatKey := e.Key.ChatKey(row.Editor, row.NativeID)
	upload := uploadID(chatKey, row.Checksum)
	f, err := os.Open(artifact.Path(e.ArtifactsDir, row.Checksum))
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, chunkSize)
	chunks := 0
	for {
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			sealed, serr := e.Key.Seal(buf[:n], chunkAAD(chatKey, upload, chunks))
			if serr != nil {
				return serr
			}
			if err := e.Client.PutChunk(ctx, chatKey, upload, chunks, sealed); err != nil {
				return err
			}
			chunks++
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if chunks == 0 {
		return errors.New("empty artifact")
	}
	ver, err := e.Store.ChatVersionOf(ctx, row.Editor, row.NativeID)
	if err != nil {
		return err
	}
	meta, err := json.Marshal(Meta{
		V: metaFormat, Editor: row.Editor, NativeID: row.NativeID, FormatVersion: row.FormatVersion, Title: row.Title, Workspace: row.Workspace,
		ProjectID: row.ProjectID, ProjectName: row.ProjectName, Checksum: row.Checksum, OriginDevice: e.DeviceID,
		Conversation: ver.Conversation, Version: ver.Version, Author: ver.Author, History: ver.History, ActivityAt: row.SourceUpdatedAt.UTC(),
	})
	if err != nil {
		return err
	}
	sealedMeta, err := e.Key.Seal(meta, metaAAD(chatKey, upload))
	if err != nil {
		return err
	}
	if err := e.Client.Commit(ctx, chatKey, cloud.Commit{UploadID: upload, Chunks: chunks, Size: size, Meta: base64.StdEncoding.EncodeToString(sealedMeta)}); err != nil {
		return err
	}
	return e.Store.MarkArtifactUploaded(ctx, row.Editor, row.NativeID, row.Checksum)
}

// PullArtifacts refreshes the list of chats the server holds. Payloads are fetched only when asked for.
func (e *Engine) PullArtifacts(ctx context.Context, rep *Report) error {
	rep.Pulled = true
	list, err := e.Client.ListArtifacts(ctx)
	if err != nil {
		return err
	}
	labels := map[string]string{}
	if devices, _, err := e.Client.Devices(ctx); err == nil {
		for _, d := range devices {
			labels[d.ID] = d.Label
		}
	}
	have := map[string]bool{}
	for _, item := range list {
		if !chatKeyPattern.MatchString(item.ChatKey) || !uploadIDPattern.MatchString(item.UploadID) || item.Chunks < 1 || item.Chunks > maxChunks || item.Size < 0 {
			rep.BadBatches++
			e.logf("skipping a chat listing with malformed identifiers")
			continue
		}
		sealed, err := base64.StdEncoding.DecodeString(item.Meta)
		if err != nil {
			rep.BadBatches++
			continue
		}
		plain, err := e.Key.Open(sealed, metaAAD(item.ChatKey, item.UploadID))
		if errors.Is(err, crypt.ErrNewerFormat) {
			rep.NewerFormat++
			e.logf("holding back chat %s: %v", shortID(item.ChatKey), err)
			continue
		}
		if err != nil {
			rep.BadBatches++
			e.logf("skipping chat %s: %v", shortID(item.ChatKey), err)
			continue
		}
		if v := formatOf(plain); v > metaFormat {
			rep.NewerFormat++
			e.logf("holding back chat %s: saved with chat format %d by a newer LetsContinue", shortID(item.ChatKey), v)
			continue
		}
		var m Meta
		if json.Unmarshal(plain, &m) != nil || m.V != metaFormat || m.Editor == "" || m.NativeID == "" || !artifact.ValidChecksum(m.Checksum) {
			rep.BadBatches++
			continue
		}
		// The chat key must be the one this metadata hashes to, or the server swapped entries.
		if e.Key.ChatKey(m.Editor, m.NativeID) != item.ChatKey {
			rep.BadBatches++
			e.logf("skipping chat %s: its metadata does not match its key", shortID(item.ChatKey))
			continue
		}
		updated, _ := time.Parse(time.RFC3339Nano, item.UpdatedAt)
		label := labels[item.DeviceID]
		if label == "" {
			label = item.DeviceID
		}
		if err := e.Store.PutRemoteArtifact(ctx, store.RemoteArtifact{
			ChatKey: item.ChatKey, UploadID: item.UploadID, Chunks: item.Chunks, Size: item.Size, DeviceID: item.DeviceID, UpdatedAt: updated,
			Editor: m.Editor, NativeID: m.NativeID, FormatVersion: m.FormatVersion, Title: m.Title, Workspace: m.Workspace,
			ProjectID: m.ProjectID, ProjectName: m.ProjectName, Checksum: m.Checksum, OriginLabel: label,
			Conversation: m.Conversation, Version: m.Version, Author: m.Author, History: m.History, ActivityAt: m.ActivityAt,
		}); err != nil {
			return err
		}
		have[item.ChatKey] = true
		rep.RemoteChats++
	}
	known, err := e.Store.RemoteArtifacts(ctx)
	if err != nil {
		return err
	}
	for _, r := range known {
		if !have[r.ChatKey] {
			if err := e.Store.DeleteRemoteArtifact(ctx, r.ChatKey); err != nil {
				return err
			}
		}
	}
	return nil
}

// Download fetches a remote chat's payload into the artifacts directory and verifies it. It
// returns the checksum to restore from. A payload already on disk and valid is reused.
//
// What the listing says about the chat came from another computer, so it is checked before use:
// the checksum names the file and must be a checksum, the payload must be exactly the size the
// uploader declared (which bounds what is written to disk), and the file is verified in a private
// temporary folder before it takes its place.
func (e *Engine) Download(ctx context.Context, r store.RemoteArtifact) (string, error) {
	if !artifact.ValidChecksum(r.Checksum) {
		return "", fmt.Errorf("%w: the chat's checksum is malformed", errUnreadable)
	}
	if r.Chunks < 1 || r.Chunks > maxChunks || r.Size < 0 || r.Size > int64(r.Chunks)*chunkSize {
		return "", fmt.Errorf("%w: the chat declares %d bytes in %d chunks", errUnreadable, r.Size, r.Chunks)
	}
	if artifact.Verify(e.ArtifactsDir, r.Checksum) == nil {
		return r.Checksum, nil
	}
	if err := os.MkdirAll(e.ArtifactsDir, 0o700); err != nil {
		return "", err
	}
	tmpDir, err := os.MkdirTemp(e.ArtifactsDir, ".dl-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	path := artifact.Path(tmpDir, r.Checksum)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	var written int64
	for n := 0; n < r.Chunks; n++ {
		sealed, err := e.Client.GetChunk(ctx, r.ChatKey, r.UploadID, n)
		if err != nil {
			f.Close()
			return "", err
		}
		plain, err := e.Key.Open(sealed, chunkAAD(r.ChatKey, r.UploadID, n))
		if err != nil {
			f.Close()
			return "", fmt.Errorf("chunk %d: %w", n, err)
		}
		if written+int64(len(plain)) > r.Size {
			f.Close()
			return "", fmt.Errorf("%w: the chat is larger than the %d bytes it declares", errUnreadable, r.Size)
		}
		if _, err := f.Write(plain); err != nil {
			f.Close()
			return "", err
		}
		written += int64(len(plain))
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if written != r.Size {
		return "", fmt.Errorf("%w: the chat has %d bytes, not the %d it declares", errUnreadable, written, r.Size)
	}
	if err := artifact.Verify(tmpDir, r.Checksum); err != nil {
		return "", fmt.Errorf("downloaded chat failed its integrity check: %w", err)
	}
	if err := os.Rename(path, artifact.Path(e.ArtifactsDir, r.Checksum)); err != nil {
		return "", err
	}
	return r.Checksum, nil
}

// DeleteChat removes a chat from the server: its artifact and event batches.
func (e *Engine) DeleteChat(ctx context.Context, editor, nativeID string) error {
	return e.Client.DeleteChat(ctx, e.Key.ChatKey(editor, nativeID))
}
