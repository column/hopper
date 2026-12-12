package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/checks"
)

func (srv *Server) checkAdd(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		What      string `json:"what"`
		At        string `json:"at"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	for _, f := range [][2]string{{"session_id", p.SessionID}, {"what", p.What}} {
		if err := required(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	offset, err := checks.ParseAt(p.At)
	if err != nil {
		return nil, invalidf("--at %v", err)
	}
	return srv.flow.AddCheck(ctx, p.SessionID, p.What, offset)
}

func (srv *Server) checkReport(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		ID        string `json:"id"`
		Passed    *bool  `json:"passed"`
		Evidence  string `json:"evidence"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	for _, f := range [][2]string{{"session_id", p.SessionID}, {"id", p.ID}, {"evidence", p.Evidence}} {
		if err := required(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	if p.Passed == nil {
		return nil, invalidf("passed is required")
	}
	return srv.flow.ReportCheck(ctx, p.SessionID, p.ID, *p.Passed, p.Evidence)
}

func (srv *Server) checkList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.SessionChecks(ctx, p.SessionID)
}
