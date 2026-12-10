package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/validate"
)

const (
	runTimeout                 = 30 * time.Second
	codeConflict api.ErrorCode = "conflict"
)

// Runs is the laptop's side of a run: what it holds, and Ben's decisions,
// and of a grant.
type Runs interface {
	List(ctx context.Context) ([]approve.RunStatus, error)
	Get(ctx context.Context, id string) (approve.RunStatus, error)
	Approve(ctx context.Context, id, digest string, steps []int) (approve.RunStatus, error)
	Deny(ctx context.Context, id, reason string) (approve.RunStatus, error)
	StepOutput(ctx context.Context, id string, step int) (approve.StepOutput, error)
	History(ctx context.Context, taskID string) ([]approve.RunStatus, error)
	Tailnet() approve.TailnetView
	ConfirmSwitch(to tailnet.Name) (approve.TailnetView, error)
	SetSwitchMode(mode tailnet.Mode) (approve.TailnetView, error)
	ReleaseHeld() (approve.TailnetView, error)
	Grants(ctx context.Context) (approve.GrantsView, error)
	ApproveGrant(ctx context.Context, requestID, digest, duration string, maxRuns int) (approve.GrantStatus, error)
	DenyGrant(ctx context.Context, requestID, reason string) error
	RevokeGrant(ctx context.Context, id string) (approve.GrantStatus, error)
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(ctx context.Context) (any, error) { return s.runs.List(ctx) })
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(ctx context.Context) (any, error) { return s.runs.Get(ctx, r.PathValue("id")) })
}

// approveRun takes the digest of the run as the caller showed it, so what
// runs is what Ben saw, and the steps he chose to run.
func (s *Server) approveRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Digest string `json:"digest"`
		Steps  []int  `json:"steps"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	if body.Steps == nil {
		writeError(w, http.StatusBadRequest, api.CodeInvalidParams, "steps is required: the steps Ben selected to run")
		return
	}
	s.serveRun(w, r, func(ctx context.Context) (any, error) {
		return s.runs.Approve(ctx, r.PathValue("id"), body.Digest, body.Steps)
	})
}

func (s *Server) denyRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	s.serveRun(w, r, func(ctx context.Context) (any, error) {
		return s.runs.Deny(ctx, r.PathValue("id"), body.Reason)
	})
}

func (s *Server) getTailnet(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(context.Context) (any, error) { return s.runs.Tailnet(), nil })
}

// confirmSwitch is Ben's click to switch away from the main tailnet for the
// runs waiting on another.
func (s *Server) confirmSwitch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tailnet tailnet.Name `json:"tailnet"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	s.serveRun(w, r, func(context.Context) (any, error) { return s.runs.ConfirmSwitch(body.Tailnet) })
}

// releaseHeld is Ben's key for the reads with no card held for the PCI
// tailnet. It is a page route only: no socket method or daemon route
// reaches it.
func (s *Server) releaseHeld(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(context.Context) (any, error) { return s.runs.ReleaseHeld() })
}

func (s *Server) setSwitchMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode tailnet.Mode `json:"mode"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	s.serveRun(w, r, func(context.Context) (any, error) { return s.runs.SetSwitchMode(body.Mode) })
}

func (s *Server) serveRun(
	w http.ResponseWriter,
	r *http.Request,
	call func(context.Context) (any, error),
) {
	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	result, err := call(ctx)
	if err != nil {
		status, code := runErrorStatus(err)
		if status == http.StatusInternalServerError {
			slog.Error("run call failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		writeError(w, status, code, err.Error())
		return
	}
	writeJSON(w, result)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write reply", "err", err)
	}
}

func runErrorStatus(err error) (int, api.ErrorCode) {
	switch {
	case errors.Is(err, approve.ErrNotFound):
		return http.StatusNotFound, api.CodeNotFound
	case errors.Is(err, approve.ErrRefused):
		return http.StatusConflict, codeConflict
	case errors.Is(err, validate.ErrInvalid):
		return http.StatusBadRequest, api.CodeInvalidParams
	}
	return http.StatusInternalServerError, api.CodeInternal
}

func decodeRequest(
	w http.ResponseWriter,
	r *http.Request,
	v any,
) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, api.CodeInvalidParams, "invalid request body: "+err.Error())
		return false
	}
	return true
}
