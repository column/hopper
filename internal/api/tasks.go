package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

const maxTitleLength = 200

func (srv *Server) taskCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Title string `json:"title"`
		Dir   string `json:"dir"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("title", p.Title); err != nil {
		return nil, err
	}
	if n := utf8.RuneCountInString(p.Title); n > maxTitleLength {
		return nil, invalidf("title is %d characters; the limit is %d", n, maxTitleLength)
	}
	if err := required("dir", p.Dir); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p.Dir) {
		return nil, invalidf("dir must be an absolute path, got %q", p.Dir)
	}
	info, err := os.Stat(p.Dir)
	if err != nil || !info.IsDir() {
		return nil, invalidf("dir %s is not a directory on the daemon's machine", p.Dir)
	}
	task, err := srv.store.CreateTask(ctx, store.Task{
		Kind:     store.TaskKindTask,
		Title:    p.Title,
		Stage:    store.StageCoding,
		Worktree: filepath.Clean(p.Dir),
	})
	if err != nil {
		return nil, err
	}
	sess, err := srv.sessions.StartForTask(ctx, task.ID)
	if err != nil {
		return nil, fmt.Errorf("task %s was created but its session did not start: %w", task.ID, err)
	}
	return TaskCreated{Task: task, Session: sess}, nil
}

type TaskCreated struct {
	Task    *store.Task    `json:"task"`
	Session *store.Session `json:"session"`
}

func (srv *Server) taskList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		All bool `json:"all"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	tasks, err := srv.store.ListTasks(ctx, store.TaskFilter{IncludeClosed: p.All})
	if err != nil {
		return nil, err
	}
	views := make([]workflow.TaskView, 0, len(tasks))
	for _, t := range tasks {
		view, err := srv.flow.TaskView(ctx, t)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}
