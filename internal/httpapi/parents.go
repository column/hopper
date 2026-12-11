package httpapi

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) listParents(ctx context.Context, _ *http.Request) (any, error) {
	return srv.flow.ParentViews(ctx)
}

func (srv *Server) trackParent(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Ref string `json:"ref"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.TrackParent(ctx, body.Ref, "")
}

func (srv *Server) createParent(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Project     string `json:"project"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.CreateParent(ctx, workflow.NewParent{Title: body.Title, Description: body.Description, Project: body.Project})
}

func (srv *Server) untrackParent(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.UntrackParent(ctx, r.PathValue("id"))
}

// setParentRepo sets the repo a parent's unlabelled tickets run in; an empty
// repo is the default.
func (srv *Server) setParentRepo(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Repo string `json:"repo"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.SetParentRepo(ctx, r.PathValue("id"), body.Repo)
}

// Group is the tasks under one parent, most urgent first. Parent is nil for
// the tasks under none.
type Group struct {
	Parent *store.Parent `json:"parent"`
	Tasks  []string      `json:"tasks"`
}

// groups files the rows, already in queue order, under their parents. Tracked
// parents come first, in the order they were tracked and with or without
// tasks, then untracked ones that still have tasks, then the tasks under no
// parent.
func (srv *Server) groups(ctx context.Context, rows []Row) ([]Group, error) {
	parents, err := srv.store.ListParents(ctx, store.ParentFilter{IncludeUntracked: true})
	if err != nil {
		return nil, err
	}
	tasks := map[string][]string{}
	for _, r := range rows {
		tasks[r.ParentID] = append(tasks[r.ParentID], r.ID)
	}
	slices.SortStableFunc(parents, func(a, b store.Parent) int {
		return cmp.Compare(trackedOrder(a), trackedOrder(b))
	})
	groups := []Group{}
	for _, p := range parents {
		ids := tasks[p.ID]
		delete(tasks, p.ID)
		if !p.Tracked() && len(ids) == 0 {
			continue
		}
		groups = append(groups, Group{Parent: &p, Tasks: nonNil(ids)})
	}
	// A task whose parent row is gone is shown with the tasks under none.
	var loose []string
	for _, r := range rows {
		if _, ok := tasks[r.ParentID]; ok {
			loose = append(loose, r.ID)
		}
	}
	if len(loose) > 0 {
		groups = append(groups, Group{Tasks: loose})
	}
	return groups, nil
}

func trackedOrder(p store.Parent) int {
	if p.Tracked() {
		return 0
	}
	return 1
}

func nonNil(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}
