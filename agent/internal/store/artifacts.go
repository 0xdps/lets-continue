package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// ArtifactRow is the index entry for one captured native chat. The payload lives in a file named
// by Checksum under the artifacts directory.
type ArtifactRow struct {
	Editor          string
	NativeID        string
	FormatVersion   string
	Supported       bool
	Title           string
	Workspace       string
	ProjectID       string
	ProjectName     string // read only, from the projects table
	SourceStamp     string
	Checksum        string
	Size            int
	UploadState     string
	ScanCategories  []string
	SourceUpdatedAt time.Time
	CapturedAt      time.Time
}

// ArtifactStamp returns the source stamp recorded at the last capture, or "" if never captured.
func (s *Store) ArtifactStamp(ctx context.Context, editor, nativeID string) (string, error) {
	var stamp string
	err := s.db.QueryRowContext(ctx, `SELECT source_stamp FROM artifacts WHERE editor = ? AND native_id = ?`, editor, nativeID).Scan(&stamp)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return stamp, err
}

// PutArtifact records a capture and returns the checksum it replaced ("" if none or unchanged),
// so the caller can delete a payload file nothing refers to any more.
func (s *Store) PutArtifact(ctx context.Context, r ArtifactRow) (replaced string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var old string
	err = tx.QueryRowContext(ctx, `SELECT checksum FROM artifacts WHERE editor = ? AND native_id = ?`, r.Editor, r.NativeID).Scan(&old)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	cats, err := json.Marshal(r.ScanCategories)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO artifacts(editor, native_id, format_version, supported, title, workspace, project_id, source_stamp, checksum, size, upload_state, scan_json, source_updated_at, captured_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(editor, native_id) DO UPDATE SET
  format_version = excluded.format_version, supported = excluded.supported, title = excluded.title,
  workspace = excluded.workspace, project_id = excluded.project_id, source_stamp = excluded.source_stamp, checksum = excluded.checksum,
  size = excluded.size, upload_state = excluded.upload_state, scan_json = excluded.scan_json,
  source_updated_at = excluded.source_updated_at, captured_at = excluded.captured_at`,
		r.Editor, r.NativeID, r.FormatVersion, boolInt(r.Supported), r.Title, r.Workspace, r.ProjectID, r.SourceStamp, r.Checksum, r.Size,
		r.UploadState, string(cats), r.SourceUpdatedAt.UTC().Format(time.RFC3339Nano), r.CapturedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return "", err
	}
	if old != r.Checksum {
		if err := noteChange(ctx, tx, r.Editor, r.NativeID, s.deviceID); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if old != r.Checksum {
		return old, nil
	}
	return "", nil
}

// TouchArtifactStamp records a new source stamp when the content turned out unchanged.
func (s *Store) TouchArtifactStamp(ctx context.Context, editor, nativeID, stamp string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE artifacts SET source_stamp = ? WHERE editor = ? AND native_id = ?`, stamp, editor, nativeID)
	return err
}

// ArtifactChecksum returns the stored checksum, or "" if the chat was never captured.
func (s *Store) ArtifactChecksum(ctx context.Context, editor, nativeID string) (string, error) {
	var sum string
	err := s.db.QueryRowContext(ctx, `SELECT checksum FROM artifacts WHERE editor = ? AND native_id = ?`, editor, nativeID).Scan(&sum)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return sum, err
}

// ChecksumInUse reports whether any artifact row still points at this payload.
func (s *Store) ChecksumInUse(ctx context.Context, checksum string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifacts WHERE checksum = ?`, checksum).Scan(&n)
	return n > 0, err
}

// Artifacts lists captured chats, most recently updated first.
func (s *Store) Artifacts(ctx context.Context, limit int) ([]ArtifactRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT a.editor, a.native_id, a.format_version, a.supported, a.title, a.workspace, a.project_id, COALESCE(p.name,''), a.source_stamp, a.checksum, a.size, a.upload_state, a.scan_json, COALESCE(a.source_updated_at,''), a.captured_at
FROM artifacts a LEFT JOIN projects p ON p.project_id = a.project_id
ORDER BY a.source_updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArtifactRow
	for rows.Next() {
		var r ArtifactRow
		var supported int
		var cats, updated, captured string
		if err := rows.Scan(&r.Editor, &r.NativeID, &r.FormatVersion, &supported, &r.Title, &r.Workspace, &r.ProjectID, &r.ProjectName, &r.SourceStamp, &r.Checksum, &r.Size, &r.UploadState, &cats, &updated, &captured); err != nil {
			return nil, err
		}
		r.Supported = supported == 1
		_ = json.Unmarshal([]byte(cats), &r.ScanCategories)
		r.SourceUpdatedAt = parseTime(updated)
		r.CapturedAt = parseTime(captured)
		out = append(out, r)
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ArtifactSummary counts captured chats by policy outcome.
type ArtifactSummary struct {
	Total       int
	Unsupported int
	Blocked     int
	LocalOnly   int
}

func (s *Store) ArtifactSummary(ctx context.Context, blocked, localOnly string) (ArtifactSummary, error) {
	var out ArtifactSummary
	err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*),
  COALESCE(SUM(CASE WHEN supported = 0 THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN upload_state = ? THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN upload_state = ? THEN 1 ELSE 0 END), 0)
FROM artifacts`, blocked, localOnly).Scan(&out.Total, &out.Unsupported, &out.Blocked, &out.LocalOnly)
	return out, err
}

// FindArtifacts matches a chat by native id, unique id prefix, or "editor/native-id".
func (s *Store) FindArtifacts(ctx context.Context, ref string) ([]ArtifactRow, error) {
	if ref == "" || strings.ContainsAny(ref, "%_") {
		return nil, nil
	}
	rows, err := s.Artifacts(ctx, 100000)
	if err != nil {
		return nil, err
	}
	var out []ArtifactRow
	for _, r := range rows {
		if r.NativeID == ref || r.Editor+"/"+r.NativeID == ref {
			return []ArtifactRow{r}, nil
		}
		if strings.HasPrefix(r.NativeID, ref) {
			out = append(out, r)
		}
	}
	return out, nil
}

// ProjectFolders lists folders where a project has been seen on this machine, most recent first.
func (s *Store) ProjectFolders(ctx context.Context, projectID string) ([]string, error) {
	if projectID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT workspace FROM (
  SELECT workspace, MAX(COALESCE(last_event_at, created_at)) AS at FROM sessions WHERE project_id = ?1 AND workspace != '' GROUP BY workspace
  UNION ALL
  SELECT workspace, MAX(COALESCE(source_updated_at, captured_at)) AS at FROM artifacts WHERE project_id = ?1 AND workspace != '' GROUP BY workspace
) GROUP BY workspace ORDER BY MAX(at) DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
