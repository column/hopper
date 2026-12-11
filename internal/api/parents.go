package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) parentTrack(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Ref  string `json:"ref"`
		Repo string `json:"repo"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("ref", p.Ref); err != nil {
		return nil, err
	}
	return srv.flow.TrackParent(ctx, p.Ref, p.Repo)
}

func (srv *Server) parentSetRepo(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Ref  string `json:"ref"`
		Repo string `json:"repo"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("ref", p.Ref); err != nil {
		return nil, err
	}
	return srv.flow.SetParentRepo(ctx, p.Ref, p.Repo)
}

func (srv *Server) parentCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		Project     string `json:"project"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("title", p.Title); err != nil {
		return nil, err
	}
	if err := required("project", p.Project); err != nil {
		return nil, err
	}
	return srv.flow.CreateParent(ctx, workflow.NewParent{Title: p.Title, Description: p.Description, Project: p.Project})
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
