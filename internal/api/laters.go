package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) laterFile(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string    `json:"session_id"`
		Title     string    `json:"title"`
		Context   string    `json:"context"`
		At        time.Time `json:"at"`
		Parent    string    `json:"parent"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	for _, f := range [][2]string{{"session_id", p.SessionID}, {"title", p.Title}, {"context", p.Context}} {
		if err := required(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	if p.At.IsZero() {
		return nil, invalidf("at is required")
	}
	return srv.flow.FileLater(ctx, workflow.LaterFiling{
		SessionID: p.SessionID, Title: p.Title, Context: p.Context, At: p.At, Parent: p.Parent,
	})
}

func (srv *Server) laterList(ctx context.Context, _ json.RawMessage) (any, error) {
	return srv.flow.ListLaters(ctx)
}
