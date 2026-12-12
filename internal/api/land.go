package api

import (
	"context"
	"encoding/json"
)

func (srv *Server) taskLanded(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Commit    string `json:"commit"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("commit", p.Commit); err != nil {
		return nil, err
	}
	t, err := srv.flow.Landed(ctx, p.SessionID, p.Commit)
	if err != nil {
		return nil, err
	}
	return srv.flow.ShippedOf(ctx, t.ID)
}

func (srv *Server) taskDeployed(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	t, err := srv.flow.Deployed(ctx, p.SessionID)
	if err != nil {
		return nil, err
	}
	return srv.flow.ShippedOf(ctx, t.ID)
}

func (srv *Server) taskLandCheck(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.LandCheck(ctx, p.SessionID)
}
