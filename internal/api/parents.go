package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) parentTrack(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Ref string `json:"ref"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("ref", p.Ref); err != nil {
		return nil, err
	}
	return srv.flow.TrackParent(ctx, p.Ref)
}

func (srv *Server) parentUntrack(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Ref string `json:"ref"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("ref", p.Ref); err != nil {
		return nil, err
	}
	return srv.flow.UntrackParent(ctx, p.Ref)
}

func (srv *Server) parentList(ctx context.Context, _ json.RawMessage) (any, error) {
	return srv.flow.ParentViews(ctx)
}

// ticketShow reads a ticket, or the ticket of the session's task.
func (srv *Server) ticketShow(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Ticket    string `json:"ticket"`
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	return srv.flow.Ticket(ctx, workflow.TicketRef{Ticket: p.Ticket, SessionID: p.SessionID})
}
