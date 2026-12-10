package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) chatNew(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Repo string `json:"repo"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	return srv.flow.NewChat(ctx, p.Repo)
}

func (srv *Server) chatTitle(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Title     string `json:"title"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.TitleChat(ctx, p.SessionID, p.Title)
}

// chatClose closes a chat by hand: its sessions stop, and its worktree and
// row go.
func (srv *Server) chatClose(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
		workflow.WorktreeChoice
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("id", p.ID); err != nil {
		return nil, err
	}
	return srv.flow.CloseChat(ctx, p.ID, p.WorktreeChoice)
}

// taskPromote makes a chat a ticket, named by task_id or by a session of it.
func (srv *Server) taskPromote(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID    string `json:"task_id"`
		SessionID string `json:"session_id"`
		Title     string `json:"title"`
		Parent    string `json:"parent"`
		Project   string `json:"project"`
		Repo      string `json:"repo"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if (p.TaskID == "") == (p.SessionID == "") {
		return nil, invalidf("give task_id or session_id")
	}
	return srv.flow.Promote(ctx, workflow.Promotion{
		TaskID: p.TaskID, SessionID: p.SessionID, Title: p.Title, Parent: p.Parent, Project: p.Project, Repo: p.Repo,
	})
}

func (srv *Server) taskSay(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string `json:"task_id"`
		Text   string `json:"text"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("task_id", p.TaskID); err != nil {
		return nil, err
	}
	return srv.flow.Say(ctx, p.TaskID, p.Text)
}
