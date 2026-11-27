package store

import (
	"context"
	"time"
)

// Project is a repository identity known to this machine.
type Project struct {
	ID        string
	Name      string
	Repo      string
	Source    string
	Sessions  int
	Artifacts int
}

// PutProject records a project the first time it is seen and keeps the latest name.
func (s *Store) PutProject(ctx context.Context, p Project) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO projects(project_id, name, repo, source, first_seen_at) VALUES(?, ?, ?, ?, ?)
ON CONFLICT(project_id) DO UPDATE SET name = excluded.name, repo = excluded.repo, source = excluded.source`,
		p.ID, p.Name, p.Repo, p.Source, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// Projects lists projects with how many sessions and native chats belong to each.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT p.project_id, p.name, p.repo, p.source,
  (SELECT COUNT(*) FROM sessions s WHERE s.project_id = p.project_id),
  (SELECT COUNT(*) FROM artifacts a WHERE a.project_id = p.project_id)
FROM projects p ORDER BY p.name, p.project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Repo, &p.Source, &p.Sessions, &p.Artifacts); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UnassignedWorkspaces lists workspace folders that have sessions or chats with no project yet.
func (s *Store) UnassignedWorkspaces(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT workspace FROM sessions WHERE project_id = '' AND workspace != ''
UNION
SELECT workspace FROM artifacts WHERE project_id = '' AND workspace != ''`)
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

// AssignProject sets the project on every session and chat in a workspace that has none.
func (s *Store) AssignProject(ctx context.Context, workspace, projectID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"sessions", "artifacts"} {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET project_id = ? WHERE workspace = ? AND project_id = ''`, projectID, workspace); err != nil {
			return err
		}
	}
	return tx.Commit()
}
