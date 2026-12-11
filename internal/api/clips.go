package api

import (
	"context"
	"encoding/json"
)

func (srv *Server) clipSet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Label     string `json:"label"`
		Text      string `json:"text"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.SetClip(ctx, p.SessionID, p.Label, p.Text)
}

func (srv *Server) clipRemove(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Label     string `json:"label"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return struct{}{}, srv.flow.RemoveClip(ctx, p.SessionID, p.Label)
}

func (srv *Server) clipList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.SessionClips(ctx, p.SessionID)
}
