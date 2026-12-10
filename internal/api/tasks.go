package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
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

// taskNew queues a task in a worktree of a configured repo; the daemon starts
// it when the concurrency cap allows.
func (srv *Server) taskNew(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Title  string `json:"title"`
		Ticket string `json:"ticket"`
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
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
	task, err := srv.flow.CreateTask(ctx, workflow.NewTask{Title: p.Title, Ticket: p.Ticket, Repo: p.Repo, Branch: p.Branch})
	if err != nil {
		return nil, err
	}
	return TaskQueued{Task: task}, nil
}

type TaskQueued struct {
	Task *store.Task `json:"task"`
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
	tasks, err := srv.flow.ListTasks(ctx, store.TaskFilter{IncludeClosed: p.All})
	if err != nil {
		return nil, err
	}
	return srv.flow.TaskViews(ctx, tasks)
}

// taskClose closes a task by hand, as its close card would.
func (srv *Server) taskClose(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
		workflow.CloseOptions
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("id", p.ID); err != nil {
		return nil, err
	}
	return srv.flow.CloseTask(ctx, p.ID, p.CloseOptions)
}

// taskSet changes one of a task's settings: the task named by id, or else
// the session's.
func (srv *Server) taskSet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
		Setting   string `json:"setting"`
		On        *bool  `json:"on"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.ID == "" && p.SessionID == "" {
		return nil, invalidf("name the task, or run this in a hopper session")
	}
	if p.On == nil {
		return nil, invalidf("missing on")
	}
	setting, err := task.ParseSetting(p.Setting)
	if err != nil {
		return nil, invalidf("%v", err)
	}
	return srv.flow.SetSetting(ctx, workflow.SettingChange{TaskID: p.ID, SessionID: p.SessionID, Setting: setting, On: *p.On})
}
