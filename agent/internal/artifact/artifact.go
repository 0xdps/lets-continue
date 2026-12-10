// Package artifact reads an editor's native chat records so they can be restored later.
//
// Readers are read-only. They never write to an editor's store. Chats can be hundreds of
// megabytes, so entries stream from the reader through a Sink; nothing holds a whole chat in memory.
package artifact

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	EditorCursor     = "cursor"
	EditorVSCode     = "vscode"
	EditorClaudeCode = "claude-code"

	KindKV             = "kv"             // Cursor cursorDiskKV row
	KindComposerHeader = "composerHeader" // Cursor composerHeaders row, JSON of its columns
	KindFile           = "file"           // VS Code session file
	KindIndex          = "index"          // VS Code chat.ChatSessionStore.index entry
	KindClaudeRecord   = "claude-record"  // one Claude Code transcript record

	fileFormat = "lc-artifact/1"
)

// Entry is one stored row or file belonging to a chat.
type Entry struct {
	Kind  string `json:"k"`
	Key   string `json:"key"`
	Value []byte `json:"v"`
	// Text records that the source value was TEXT rather than BLOB, so a restore writes the same type.
	Text bool `json:"t,omitempty"`
}

// Meta describes a chat. Readers learn it before emitting any entry.
type Meta struct {
	Editor        string
	NativeID      string
	FormatVersion string
	// Supported is false for a format version LC has not been tested against. Such chats are
	// archived but must not be restored.
	Supported bool
	Title     string
	Workspace string
	UpdatedAt time.Time
	// Folders are every folder of the chat's workspace, for the exclude and local-only rules: one
	// for a folder window, several for a multi-root workspace, none when there is no folder. A
	// folder not on this computer (SSH, dev container, WSL) is kept as its URI. Not written to the
	// artifact file.
	Folders []string
}

// Sink receives a chat's entries in a deterministic order.
type Sink interface {
	Add(Entry) error
}

// Open is called once, after a reader has confirmed the chat has content and before the first
// entry. Returning ErrSkip drops the chat without reading its entries.
type Open func(Meta) (Sink, error)

var (
	// ErrNotFound means the chat is not in the store (a placeholder header, or deleted).
	ErrNotFound = errors.New("chat not found")
	// ErrEmpty means the chat has no conversation yet.
	ErrEmpty = errors.New("chat is empty")
	// ErrSkip is returned by an Open func to drop a chat, for example by privacy policy.
	ErrSkip = errors.New("chat skipped")
	// ErrCorrupt means a saved artifact does not match its checksum.
	ErrCorrupt = errors.New("artifact is corrupt")
)

// ValidNativeID reports whether id looks like an editor's chat id. Cursor and VS Code both use
// UUIDs. Restore replaces the id throughout a chat's data, so an empty or very short id from a
// damaged or crafted artifact would rewrite unrelated bytes.
func ValidNativeID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, c := range id {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// IsSupported reports whether a format version string, as recorded in an artifact, is one LC has
// been tested against and may restore.
func IsSupported(formatVersion string) bool {
	editorFormat, version, ok := strings.Cut(formatVersion, "/")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(version)
	if err != nil {
		return false
	}
	switch editorFormat {
	case "cursor-composer":
		return cursorSupported[n]
	case "vscode-session":
		return vscodeSupported[n]
	case "claude-code-transcript":
		return n == 1
	}
	return false
}

// Result describes a committed artifact.
type Result struct {
	Checksum string
	Size     int // total bytes of entry values
	Entries  int
}

func newHash(m Meta) hash.Hash {
	h := sha256.New()
	writePart(h, []byte(m.Editor))
	writePart(h, []byte(m.NativeID))
	return h
}

func writePart(h hash.Hash, b []byte) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(b)))
	h.Write(n[:])
	h.Write(b)
}

func hashEntry(h hash.Hash, e Entry) {
	writePart(h, []byte(e.Kind))
	writePart(h, []byte(e.Key))
	writePart(h, e.Value)
}

type checksumSink struct{ hash.Hash }

func (s checksumSink) Add(e Entry) error {
	hashEntry(s.Hash, e)
	return nil
}

// ReadChecksum hashes a native chat the same way capture does, without storing an artifact.
func ReadChecksum(read func(Open) error) (string, error) {
	var h hash.Hash
	if err := read(func(m Meta) (Sink, error) {
		h = newHash(m)
		return checksumSink{h}, nil
	}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Writer streams entries into a gzip file named by the checksum of its content. Readers emit
// entries in a deterministic order, so the same chat state always produces the same file.
type Writer struct {
	dir  string
	tmp  *os.File
	buf  *bufio.Writer
	zw   *gzip.Writer
	enc  *json.Encoder
	h    hash.Hash
	size int
	n    int
	done bool
}

// NewWriter starts an artifact in dir.
func NewWriter(dir string, m Meta) (*Writer, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return nil, err
	}
	w := &Writer{dir: dir, tmp: tmp, h: newHash(m)}
	w.buf = bufio.NewWriterSize(tmp, 1<<20)
	w.zw = gzip.NewWriter(w.buf)
	w.enc = json.NewEncoder(w.zw)
	header := map[string]string{"format": fileFormat, "editor": m.Editor, "nativeId": m.NativeID, "formatVersion": m.FormatVersion}
	if err := w.enc.Encode(header); err != nil {
		w.Abort()
		return nil, err
	}
	return w, nil
}

// Add appends one entry.
func (w *Writer) Add(e Entry) error {
	hashEntry(w.h, e)
	w.size += len(e.Value)
	w.n++
	return w.enc.Encode(e)
}

// Commit finishes the file and moves it to its checksum name. If that file already exists the
// new copy is discarded.
func (w *Writer) Commit() (Result, error) {
	res := Result{Checksum: hex.EncodeToString(w.h.Sum(nil)), Size: w.size, Entries: w.n}
	if err := w.zw.Close(); err != nil {
		w.Abort()
		return res, err
	}
	if err := w.buf.Flush(); err != nil {
		w.Abort()
		return res, err
	}
	if err := w.tmp.Chmod(0o600); err != nil {
		w.Abort()
		return res, err
	}
	if err := w.tmp.Close(); err != nil {
		os.Remove(w.tmp.Name())
		return res, err
	}
	w.done = true
	dest := Path(w.dir, res.Checksum)
	if _, err := os.Stat(dest); err == nil {
		return res, os.Remove(w.tmp.Name())
	}
	return res, os.Rename(w.tmp.Name(), dest)
}

// Abort discards a partly written artifact. It is safe to call after Commit.
func (w *Writer) Abort() {
	if w.done {
		return
	}
	w.done = true
	w.tmp.Close()
	os.Remove(w.tmp.Name())
}

// Reader streams a saved artifact back and verifies its checksum at the end.
type Reader struct {
	f    *os.File
	zr   *gzip.Reader
	dec  *json.Decoder
	h    hash.Hash
	sum  string
	meta Meta
}

// OpenReader opens the artifact with this checksum.
func OpenReader(dir, checksum string) (*Reader, error) {
	f, err := os.Open(Path(dir, checksum))
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	r := &Reader{f: f, zr: zr, dec: json.NewDecoder(zr), sum: checksum}
	var header map[string]string
	if err := r.dec.Decode(&header); err != nil || header["format"] != fileFormat {
		r.Close()
		return nil, fmt.Errorf("%w: bad header", ErrCorrupt)
	}
	r.meta = Meta{Editor: header["editor"], NativeID: header["nativeId"], FormatVersion: header["formatVersion"]}
	r.h = newHash(r.meta)
	return r, nil
}

// Meta returns the identity recorded in the file header.
func (r *Reader) Meta() Meta { return r.meta }

// Next returns the next entry, or io.EOF after the last one if the checksum matches.
func (r *Reader) Next() (Entry, error) {
	var e Entry
	if err := r.dec.Decode(&e); err != nil {
		if errors.Is(err, io.EOF) {
			if got := hex.EncodeToString(r.h.Sum(nil)); got != r.sum {
				return Entry{}, fmt.Errorf("%w: checksum %s", ErrCorrupt, got)
			}
			return Entry{}, io.EOF
		}
		return Entry{}, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	hashEntry(r.h, e)
	return e, nil
}

func (r *Reader) Close() error {
	r.zr.Close()
	return r.f.Close()
}

// Verify reads the whole artifact and checks its checksum.
func Verify(dir, checksum string) error {
	r, err := OpenReader(dir, checksum)
	if err != nil {
		return err
	}
	defer r.Close()
	for {
		if _, err := r.Next(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// Remove deletes a saved artifact file. A missing file is not an error.
func Remove(dir, checksum string) error {
	err := os.Remove(Path(dir, checksum))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ValidChecksum reports whether s is an artifact checksum: 64 lowercase hex digits. A checksum
// from synced metadata must pass before it is used in a file path.
func ValidChecksum(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// Path is where an artifact with this checksum is stored.
func Path(dir, checksum string) string {
	return filepath.Join(dir, checksum+".json.gz")
}
