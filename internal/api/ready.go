package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) taskReady(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID        string                       `json:"session_id"`
		Stage            request.ReadyStage           `json:"stage"`
		Summary          string                       `json:"summary"`
		Options          []request.Option             `json:"options"`
		DocID            string                       `json:"doc_id"`
		Tickets          string                       `json:"tickets"`
		Answers          []string                     `json:"answers"`
		Verdicts         []workflow.SuggestionVerdict `json:"verdicts"`
		ChangesDecisions []string                     `json:"changes_decisions"`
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
	return srv.flow.ReadyOutcome(ctx, workflow.ReadyCall{
		SessionID: p.SessionID, Stage: p.Stage, Summary: p.Summary, Options: p.Options, DocID: p.DocID, Tickets: p.Tickets,
		Answers: p.Answers, Verdicts: p.Verdicts, ChangesDecisions: p.ChangesDecisions,
	})
}
