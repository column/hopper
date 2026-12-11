package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) planFile(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		File   plan.File `json:"file"`
		DryRun bool      `json:"dry_run"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	return srv.flow.FilePlan(ctx, workflow.PlanFiling{File: p.File, DryRun: p.DryRun})
}

func (srv *Server) planCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Title  string `json:"title"`
		Prompt string `json:"prompt"`
		Under  string `json:"under"`
		Repo   string `json:"repo"`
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
	return srv.flow.CreatePlan(ctx, workflow.NewPlan{Title: p.Title, Prompt: p.Prompt, Under: p.Under, Repo: p.Repo})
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
