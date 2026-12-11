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
