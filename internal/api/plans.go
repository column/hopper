package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) planFile(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		File      plan.File `json:"file"`
		DryRun    bool      `json:"dry_run"`
		SessionID string    `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	return srv.flow.FilePlan(ctx, workflow.PlanFiling{File: p.File, DryRun: p.DryRun, SessionID: p.SessionID})
}

func (srv *Server) planCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Title  string `json:"title"`
		Prompt string `json:"prompt"`
		Under  string `json:"under"`
		Repo   string `json:"repo"`
		Auto   bool   `json:"auto"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("title", p.Title); err != nil {
		return nil, err
	}
	if err := required("prompt", p.Prompt); err != nil {
		return nil, err
	}
	if err := required("under", p.Under); err != nil {
		return nil, err
	}
	return srv.flow.CreatePlan(ctx, workflow.NewPlan{Title: p.Title, Prompt: p.Prompt, Under: p.Under, Repo: p.Repo, Auto: p.Auto})
}

func (srv *Server) taskPlan(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string `json:"task_id"`
		Note   string `json:"note"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("task_id", p.TaskID); err != nil {
		return nil, err
	}
	return srv.flow.MakePlan(ctx, p.TaskID, p.Note)
}

func (srv *Server) planSuggest(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string               `json:"session_id"`
		Kind      store.SuggestionKind `json:"kind"`
		Ticket    string               `json:"ticket"`
		What      string               `json:"what"`
		Why       string               `json:"why"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.Suggest(ctx, workflow.Suggestion{SessionID: p.SessionID, Kind: p.Kind, Ticket: p.Ticket, What: p.What, Why: p.Why})
}

func (srv *Server) planSuggestions(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.OpenSuggestions(ctx, p.SessionID)
}

type pauseParams struct {
	SessionID string `json:"session_id"`
	Ticket    string `json:"ticket"`
	Reason    string `json:"reason"`
}

func (p pauseParams) call() workflow.PauseCall {
	return workflow.PauseCall{SessionID: p.SessionID, Ticket: p.Ticket, Reason: p.Reason}
}

func (srv *Server) planPause(ctx context.Context, params json.RawMessage) (any, error) {
	var p pauseParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("ticket", p.Ticket); err != nil {
		return nil, err
	}
	if err := required("reason", p.Reason); err != nil {
		return nil, err
	}
	return srv.flow.PauseChild(ctx, p.call())
}

func (srv *Server) planRedirect(ctx context.Context, params json.RawMessage) (any, error) {
	var p pauseParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("ticket", p.Ticket); err != nil {
		return nil, err
	}
	if err := required("reason", p.Reason); err != nil {
		return nil, err
	}
	return srv.flow.RedirectChild(ctx, p.call())
}

func (srv *Server) planResume(ctx context.Context, params json.RawMessage) (any, error) {
	var p pauseParams
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("ticket", p.Ticket); err != nil {
		return nil, err
	}
	return srv.flow.ResumeChild(ctx, p.call())
}

func (srv *Server) planRetro(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		DocID     string `json:"doc_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("doc_id", p.DocID); err != nil {
		return nil, err
	}
	return srv.flow.PlanRetro(ctx, p.SessionID, p.DocID)
}

func (srv *Server) planDecided(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string    `json:"session_id"`
		Plan      string    `json:"plan"`
		Since     time.Time `json:"since"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.Plan == "" && p.SessionID == "" {
		return nil, invalidf("name the plan with --plan, by its ticket or task ID")
	}
	return srv.flow.PlanDecided(ctx, workflow.DecidedCall{SessionID: p.SessionID, Plan: p.Plan, Since: p.Since})
}
