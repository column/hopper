package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/run"
)

func (srv *Server) runRaise(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		run.Request
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.RaiseRun(ctx, p.SessionID, p.Request)
}
