package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/workflow"
)

// ReadyResult is what task.ready returns: the card raised for Ben, if any.
type ReadyResult struct {
	RequestID string `json:"request_id,omitempty"`
}

func (srv *Server) taskReady(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string             `json:"session_id"`
		Stage     request.ReadyStage `json:"stage"`
		Summary   string             `json:"summary"`
		Options   []request.Option   `json:"options"`
		DocID     string             `json:"doc_id"`
		Tickets   string             `json:"tickets"`
		Answers   []string           `json:"answers"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("stage", string(p.Stage)); err != nil {
		return nil, err
	}
	id, err := srv.flow.ReadyFor(ctx, workflow.ReadyCall{SessionID: p.SessionID, Stage: p.Stage, Summary: p.Summary, Options: p.Options, DocID: p.DocID, Tickets: p.Tickets, Answers: p.Answers})
	if err != nil {
		return nil, err
	}
	return ReadyResult{RequestID: id}, nil
}
