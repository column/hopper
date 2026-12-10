package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) openGrants(ctx context.Context, _ *http.Request) (any, error) {
	return srv.flow.OpenGrants(ctx)
}

// grantDecision is the laptop reporting Ben's decision on a grant request.
// Delivering it waits for the session's turn to end, as an answer does.
func (srv *Server) grantDecision(ctx context.Context, r *http.Request) (any, error) {
	var d workflow.GrantDecision
	if err := decodeBody(r, &d); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerTimeout)
	defer cancel()
	return srv.flow.DecideGrant(ctx, r.PathValue("id"), d)
}
