package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) unfinishedRuns(ctx context.Context, _ *http.Request) (any, error) {
	return srv.flow.UnfinishedRuns(ctx)
}

// runApproval is the laptop saying Ben approved a step that has not started,
// with why it waits, if it does.
func (srv *Server) runApproval(ctx context.Context, r *http.Request) (any, error) {
	var rep workflow.StepReport
	if err := decodeBody(r, &rep); err != nil {
		return nil, err
	}
	if rep.State != "" && rep.State != store.RunApproved {
		return nil, validate.Errorf("an approval is for a step that has not started; report it as output or a result")
	}
	return srv.flow.ReportRunStep(ctx, r.PathValue("id"), workflow.StepReport{State: store.RunApproved, Summary: rep.Summary, RunGrantID: rep.RunGrantID})
}

// runOutput is the laptop saying a step is running, with its output so far.
func (srv *Server) runOutput(ctx context.Context, r *http.Request) (any, error) {
	var rep workflow.StepReport
	if err := decodeBody(r, &rep); err != nil {
		return nil, err
	}
	if rep.State != "" && rep.State != store.RunRunning {
		return nil, validate.Errorf("output is for a running step; report how it ended as a result")
	}
	rep.State = store.RunRunning
	return srv.flow.ReportRunStep(ctx, r.PathValue("id"), rep)
}

func (srv *Server) runResult(ctx context.Context, r *http.Request) (any, error) {
	var rep workflow.StepReport
	if err := decodeBody(r, &rep); err != nil {
		return nil, err
	}
	if !rep.State.Final() {
		return nil, validate.Errorf("a result needs the state the step ended in, not %q", rep.State)
	}
	return srv.flow.ReportRunStep(ctx, r.PathValue("id"), rep)
}

// setAsks is hopper up reporting everything its runs wait on Ben for at the
// laptop; it replaces what it reported before.
func (srv *Server) setAsks(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Asks []workflow.Ask `json:"asks"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if err := srv.flow.SetAsks(ctx, body.Asks); err != nil {
		return nil, err
	}
	return map[string]int{"asks": len(body.Asks)}, nil
}
