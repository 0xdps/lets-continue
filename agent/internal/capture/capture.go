// Package capture copies editors' native chat records into the local archive.
package capture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/0xdps/lets-continue/agent/internal/artifact"
	"github.com/0xdps/lets-continue/agent/internal/config"
	"github.com/0xdps/lets-continue/agent/internal/model"
	"github.com/0xdps/lets-continue/agent/internal/policy"
	"github.com/0xdps/lets-continue/agent/internal/project"
	"github.com/0xdps/lets-continue/agent/internal/scan"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

// settle is how long a chat must be quiet before it is read. A chat that is streaming a
// response changes constantly, and reading it mid-write would only archive a partial state.
const settle = 2 * time.Second

// Result counts what one pass did.
type Result struct {
	Captured  int
	Unchanged int
	Skipped   int // excluded by policy, empty, or still being written
	Failed    int
}

// Capturer reads editor stores and keeps the artifacts table current.
type Capturer struct {
	Store   *store.Store
	Config  config.Config
	Dir     string // artifacts directory
	Sources []artifact.Source
	// Projects identifies each chat's project. Defaults to a shared cache.
	Projects *project.Resolver
	Log      io.Writer
	Now      func() time.Time

	// quiet remembers stamps of chats that held no conversation, so they are not re-read every pass.
	quiet map[string]string
}

// Once makes one pass over every source.
func (c *Capturer) Once(ctx context.Context) Result {
	if c.quiet == nil {
		c.quiet = map[string]string{}
	}
	var res Result
	for _, src := range c.Sources {
		if ctx.Err() != nil {
			return res
		}
		switch src.Editor {
		case artifact.EditorCursor:
			c.cursor(ctx, src, &res)
		case artifact.EditorVSCode:
			c.vscode(ctx, src, &res)
		case artifact.EditorClaudeCode:
			c.claude(ctx, src, &res)
		}
	}
	return res
}

func (c *Capturer) claude(ctx context.Context, src artifact.Source, res *Result) {
	refs, err := artifact.ClaudeChats(src.UserDir)
	if err != nil {
		c.logf("%s: list sessions: %v", src.Product, err)
		res.Failed++
		return
	}
	for _, ref := range refs {
		if ctx.Err() != nil {
			return
		}
		key := src.Editor + "/" + ref.ID
		stamp := ref.Stamp()
		if c.unchanged(ctx, src.Editor, ref.ID, key, stamp, res) {
			continue
		}
		if c.now().Sub(ref.ModTime) < settle {
			res.Skipped++
			continue
		}
		c.capture(ctx, src.Editor, ref.ID, key, stamp, res, func(open artifact.Open) error {
			return artifact.ReadClaude(ctx, ref, open)
		})
	}
}

var sharedProjects = &project.Resolver{}

func (c *Capturer) resolver() *project.Resolver {
	if c.Projects != nil {
		return c.Projects
	}
	return sharedProjects
}

func (c *Capturer) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Capturer) cursor(ctx context.Context, src artifact.Source, res *Result) {
	refs, err := artifact.CursorChats(ctx, src.UserDir)
	if err != nil {
		c.logf("%s: list chats: %v", src.Product, err)
		res.Failed++
		return
	}
	for _, ref := range refs {
		if ctx.Err() != nil {
			return
		}
		key := artifact.EditorCursor + "/" + ref.ComposerID
		if c.unchanged(ctx, artifact.EditorCursor, ref.ComposerID, key, ref.Stamp(), res) {
			continue
		}
		if c.now().Sub(ref.UpdatedAt) < settle {
			res.Skipped++
			continue
		}
		c.capture(ctx, artifact.EditorCursor, ref.ComposerID, key, ref.Stamp(), res, func(open artifact.Open) error {
			return artifact.ReadCursor(ctx, src.UserDir, ref.ComposerID, open)
		})
	}
}

func (c *Capturer) vscode(ctx context.Context, src artifact.Source, res *Result) {
	refs, err := artifact.VSCodeChats(src.UserDir)
	if err != nil {
		c.logf("%s: list chats: %v", src.Product, err)
		res.Failed++
		return
	}
	for _, ref := range refs {
		if ctx.Err() != nil {
			return
		}
		key := artifact.EditorVSCode + "/" + ref.SessionID
		if c.unchanged(ctx, artifact.EditorVSCode, ref.SessionID, key, ref.Stamp(), res) {
			continue
		}
		if c.now().Sub(ref.ModTime) < settle {
			res.Skipped++
			continue
		}
		c.capture(ctx, artifact.EditorVSCode, ref.SessionID, key, ref.Stamp(), res, func(open artifact.Open) error {
			return artifact.ReadVSCode(ctx, src.UserDir, ref, open)
		})
	}
}

// unchanged reports whether the source stamp matches the last capture (or last empty read).
func (c *Capturer) unchanged(ctx context.Context, editor, nativeID, key, stamp string, res *Result) bool {
	if gone, err := c.Store.Deleted(ctx, editor, nativeID); err == nil && gone {
		res.Skipped++
		return true
	}
	if c.quiet[key] == stamp {
		res.Skipped++
		return true
	}
	prev, err := c.Store.ArtifactStamp(ctx, editor, nativeID)
	if err != nil {
		c.logf("%s: %v", key, err)
		res.Failed++
		return true
	}
	if prev == stamp {
		res.Unchanged++
		return true
	}
	return false
}

// policySink applies the secret scan to each entry on its way into the archive. Secret findings
// block upload of the whole chat, because an artifact cannot be redacted without breaking the
// editor's own hashes.
type policySink struct {
	w    *artifact.Writer
	seen map[string]bool
	cats []string
}

func (p *policySink) Add(e artifact.Entry) error {
	for _, f := range scan.ScanBytes(e.Value) {
		if !p.seen[f.Category] {
			p.seen[f.Category] = true
			p.cats = append(p.cats, f.Category)
		}
	}
	return p.w.Add(e)
}

func (c *Capturer) capture(ctx context.Context, editor, nativeID, key, stamp string, res *Result, read func(artifact.Open) error) {
	var (
		w        *artifact.Writer
		meta     artifact.Meta
		sink     *policySink
		decision policy.Decision
	)
	err := read(func(m artifact.Meta) (artifact.Sink, error) {
		decision = policy.Decide(ctx, c.Config, c.resolver(), m.Folders)
		if decision.Outcome == policy.Excluded {
			return nil, artifact.ErrSkip
		}
		var err error
		if w, err = artifact.NewWriter(c.Dir, m); err != nil {
			return nil, err
		}
		meta = m
		sink = &policySink{w: w, seen: map[string]bool{}}
		return sink, nil
	})
	if w != nil {
		defer w.Abort()
	}
	switch {
	case errors.Is(err, artifact.ErrEmpty), errors.Is(err, artifact.ErrNotFound), errors.Is(err, artifact.ErrSkip):
		c.quiet[key] = stamp
		res.Skipped++
		return
	case err != nil:
		c.logf("%s: %v", key, err)
		res.Failed++
		return
	}
	out, err := w.Commit()
	if err != nil {
		c.logf("%s: save: %v", key, err)
		res.Failed++
		return
	}
	prev, err := c.Store.ArtifactChecksum(ctx, editor, nativeID)
	if err != nil {
		c.logf("%s: %v", key, err)
		res.Failed++
		return
	}
	if prev == out.Checksum {
		if err := c.Store.TouchArtifactStamp(ctx, editor, nativeID, stamp); err != nil {
			c.logf("%s: %v", key, err)
			res.Failed++
			return
		}
		res.Unchanged++
		return
	}
	upload := model.UploadEligible
	switch {
	case len(sink.cats) > 0:
		upload = model.UploadBlocked
	case decision.Outcome == policy.LocalOnly:
		upload = model.UploadLocalOnly
	}
	proj := decision.Project
	projectID := ""
	if proj.Known() {
		projectID = proj.ID
		if err := c.Store.PutProject(ctx, store.Project{ID: proj.ID, Name: proj.Name, Repo: proj.Repo, Source: proj.Source}); err != nil {
			c.logf("%s: %v", key, err)
			res.Failed++
			return
		}
	}
	replaced, err := c.Store.PutArtifact(ctx, store.ArtifactRow{
		Editor: editor, NativeID: nativeID, FormatVersion: meta.FormatVersion, Supported: meta.Supported,
		Title: meta.Title, Workspace: meta.Workspace, ProjectID: projectID, SourceStamp: stamp, Checksum: out.Checksum, Size: out.Size,
		UploadState: upload, ScanCategories: sink.cats, SourceUpdatedAt: meta.UpdatedAt, CapturedAt: c.now(),
	})
	if err != nil {
		c.logf("%s: %v", key, err)
		res.Failed++
		return
	}
	if replaced != "" {
		if inUse, err := c.Store.ChecksumInUse(ctx, replaced); err == nil && !inUse {
			_ = artifact.Remove(c.Dir, replaced)
		}
	}
	if !meta.Supported {
		c.logf("%s: format %s is untested; archived but will not be restored", key, meta.FormatVersion)
	}
	res.Captured++
}

func (c *Capturer) logf(format string, args ...any) {
	if c.Log != nil {
		fmt.Fprintln(c.Log, "capture: "+strings.TrimSpace(fmt.Sprintf(format, args...)))
	}
}
