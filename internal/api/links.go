package api

import (
	"context"
	"encoding/json"
)

func (srv *Server) linkSet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		URL       string `json:"url"`
		Label     string `json:"label"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.SetLink(ctx, p.SessionID, p.URL, p.Label)
}

func (srv *Server) linkRemove(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		URL       string `json:"url"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return struct{}{}, srv.flow.RemoveLink(ctx, p.SessionID, p.URL)
}
