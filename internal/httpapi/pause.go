package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/workflow"
)

// resumeTask is Ben resuming a plan's paused ticket from the page.
func (srv *Server) resumeTask(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	t, err := srv.store.GetTask(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return srv.flow.ResumeChild(ctx, workflow.PauseCall{Ticket: t.Ticket, Reason: body.Note})
}

// setPlanAuto is Ben turning a plan's auto mode on or off from its page.
// Only the page sets it: no socket method does, so no agent can.
func (srv *Server) setPlanAuto(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		On *bool `json:"on"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.On == nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: missing on"}
	}
	return srv.flow.SetPlanAuto(ctx, r.PathValue("id"), *body.On)
}
