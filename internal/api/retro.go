package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) retroAdd(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string             `json:"session_id"`
		Kind      workflow.RetroKind `json:"kind"`
		Title     string             `json:"title"`
		Detail    string             `json:"detail"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("title", p.Title); err != nil {
		return nil, err
	}
	return srv.flow.AddRetroItem(ctx, workflow.RetroItem{SessionID: p.SessionID, Kind: p.Kind, Title: p.Title, Detail: p.Detail})
}
