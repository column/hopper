package httpapi

import (
	"context"
	"net/http"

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
