package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/workflow"
)

// commentPost posts a comment on a ticket for the session's task.
func (srv *Server) commentPost(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Ticket    string `json:"ticket"`
		Text      string `json:"text"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("ticket", p.Ticket); err != nil {
		return nil, err
	}
	return srv.flow.PostComment(ctx, workflow.CommentPost{SessionID: p.SessionID, Ticket: p.Ticket, Text: p.Text})
}

// ticketState moves a ticket, the session's task's by default, to a state
// the config lets agents set.
func (srv *Server) ticketState(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Ticket    string `json:"ticket"`
		State     string `json:"state"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("state", p.State); err != nil {
		return nil, err
	}
	return srv.flow.SetTicketState(ctx, workflow.TicketStateMove{SessionID: p.SessionID, Ticket: p.Ticket, State: p.State})
}
