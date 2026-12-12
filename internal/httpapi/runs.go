package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/column/hopper/internal/api"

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
	return srv.flow.ReportRunStep(ctx, r.PathValue("id"), workflow.StepReport{
		State: store.RunApproved, Summary: rep.Summary, RunGrantID: rep.RunGrantID, By: rep.By,
	})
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

// saveRunFile is the laptop sending a step's full output or a terraform
// plan's plan file for the devbox to keep.
func (srv *Server) saveRunFile(ctx context.Context, r *http.Request) (any, error) {
	kind := workflow.RunFileKind(r.PathValue("kind"))
	limit := int64(workflow.RunFileLimit(kind))
	data, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, limit))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "the file is over " + strconv.FormatInt(limit, 10) + " bytes"}
	}
	if err != nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "read the file: " + err.Error()}
	}
	return srv.flow.SaveRunFile(ctx, r.PathValue("id"), kind, data)
}

// planFile serves a terraform plan step's sealed plan file to the laptop,
// to open and send to the bastion with an apply.
func (srv *Server) planFile(w http.ResponseWriter, r *http.Request) {
	srv.serveRunFile(w, r, srv.flow.PlanFile)
}

// stepOutputFile serves a step's full output to the laptop, for the card of an
// apply to show the plan it applies.
func (srv *Server) stepOutputFile(w http.ResponseWriter, r *http.Request) {
	srv.serveRunFile(w, r, srv.flow.RunOutput)
}

func (srv *Server) serveRunFile(
	w http.ResponseWriter,
	r *http.Request,
	read func(ctx context.Context, requestID string, step int) ([]byte, error),
) {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	step, err := strconv.Atoi(r.PathValue("step"))
	if err != nil {
		writeError(w, validate.Errorf("step %q is not a number", r.PathValue("step")))
		return
	}
	data, err := read(ctx, r.PathValue("id"), step)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if _, err := w.Write(data); err != nil {
		slog.Debug("write a run file", "request", r.PathValue("id"), "path", r.URL.Path, "err", err)
	}
}
