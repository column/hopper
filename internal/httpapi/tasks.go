package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

const (
	kindQuickTask = "task"
	kindChat      = "chat"
	kindPlan      = "plan"
)

// createTask files a quick task, starts a chat, or starts a plan: its title,
// its prompt as text, and the tracked parent or project its ticket goes
// under as parent. A chat with no spare to
// claim makes its worktree first, which outlasts a request's usual timeout,
// and carries on if the caller hangs up.
func (srv *Server) createTask(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Kind   string `json:"kind"`
		Title  string `json:"title"`
		Text   string `json:"text"`
		Parent string `json:"parent"`
		Repo   string `json:"repo"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	var (
		t   *store.Task
		err error
	)
	switch body.Kind {
	case kindChat:
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), api.ChatStartTimeout)
		defer cancel()
		t, err = srv.flow.NewChat(ctx, body.Repo)
	case kindPlan:
		t, err = srv.flow.CreatePlan(ctx, workflow.NewPlan{Title: body.Title, Prompt: body.Text, Under: body.Parent, Repo: body.Repo})
	case kindQuickTask, "":
		t, err = srv.flow.CreateQuickTask(ctx, workflow.QuickTask{Title: body.Title, Text: body.Text, Parent: body.Parent, Repo: body.Repo})
	default:
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "kind must be task, chat or plan, not " + body.Kind}
	}
	if err != nil {
		return nil, err
	}
	return srv.row(ctx, *t)
}

const (
	actionPromote = "promote"
	actionSay     = "say"
	actionPlan    = "plan"
)

func (srv *Server) taskAction(ctx context.Context, r *http.Request) (any, error) {
	var (
		t   *store.Task
		err error
	)
	switch name := r.PathValue("name"); name {
	case actionPromote:
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), api.PromoteTimeout)
		defer cancel()
		t, err = srv.promote(ctx, r)
	case actionSay:
		t, err = srv.say(ctx, r)
	case actionPlan:
		t, err = srv.makePlan(ctx, r)
	default:
		return nil, &api.Error{Code: api.CodeNotFound, Message: "no task action " + name}
	}
	if err != nil {
		return nil, err
	}
	return srv.row(ctx, *t)
}

func (srv *Server) promote(ctx context.Context, r *http.Request) (*store.Task, error) {
	var body struct {
		Title   string `json:"title"`
		Parent  string `json:"parent"`
		Project string `json:"project"`
		Repo    string `json:"repo"`
		Plan    bool   `json:"plan"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.Promote(ctx, workflow.Promotion{
		TaskID: r.PathValue("id"), Title: body.Title, Parent: body.Parent, Project: body.Project, Repo: body.Repo, Plan: body.Plan,
	})
}

func (srv *Server) makePlan(ctx context.Context, r *http.Request) (*store.Task, error) {
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.MakePlan(ctx, r.PathValue("id"), body.Note)
}

func (srv *Server) say(ctx context.Context, r *http.Request) (*store.Task, error) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.Say(ctx, r.PathValue("id"), body.Text)
}
