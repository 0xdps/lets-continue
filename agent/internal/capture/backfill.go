package capture

import (
	"context"

	"github.com/0xdps/lets-continue/agent/internal/project"
	"github.com/0xdps/lets-continue/agent/internal/store"
)

// AssignProjects gives a project to sessions and chats captured before projects existed, or
// whose workspace could not be identified at the time. It returns how many workspaces it resolved.
func AssignProjects(ctx context.Context, st *store.Store, r *project.Resolver) (int, error) {
	workspaces, err := st.UnassignedWorkspaces(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, w := range workspaces {
		p := r.Resolve(ctx, w)
		if !p.Known() {
			continue
		}
		if err := st.PutProject(ctx, store.Project{ID: p.ID, Name: p.Name, Repo: p.Repo, Source: p.Source}); err != nil {
			return n, err
		}
		if err := st.AssignProject(ctx, w, p.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
