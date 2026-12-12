package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailscale"
	"github.com/column/hopper/internal/tmux"
	"github.com/column/hopper/internal/workflow"
)

const (
	requestTimeout    = 30 * time.Second
	answerTimeout     = 30 * time.Minute
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 2 * time.Minute
	shutdownGrace     = 5 * time.Second
	maxBodyBytes      = 64 << 10
	// slowRead is how long a GET may take before it is logged: reads come
	// from the store, in about a millisecond on real data.
	slowRead = 250 * time.Millisecond
)

const (
	CodeUnauthorized api.ErrorCode = "unauthorized"
	CodeForbidden    api.ErrorCode = "forbidden"
)

type Config struct {
	// Dev skips the tailnet identity check; the token is still required.
	Dev bool
	// Owner is the tailnet login allowed to call the daemon.
	Owner string
	// Build is the daemon's own version, which GET /v1/version reports.
	Build api.Build
	// LaptopBuild is the darwin/arm64 build of the same commit, with the
	// page, which GET /v1/laptop-build serves to hopper up to update itself.
	LaptopBuild string
}

type Server struct {
	store         *store.Store
	flow          *workflow.Service
	tmux          *tmux.Tmux
	auth          *auth
	heartbeat     time.Duration
	termKeepAlive time.Duration
	crit          Critic
	build         api.Build
	laptopBuild   string
}

func New(
	st *store.Store,
	flow *workflow.Service,
	tm *tmux.Tmux,
	cfg Config,
) (*Server, error) {
	if !cfg.Dev && cfg.Owner == "" {
		return nil, errors.New("the HTTP API needs an owner (a tailnet login) unless it runs in dev mode")
	}
	return &Server{
		store:         st,
		flow:          flow,
		tmux:          tm,
		auth:          newAuth(st, cfg, tailscale.New().WhoIs),
		heartbeat:     heartbeatInterval,
		termKeepAlive: termKeepAlive,
		build:         cfg.Build,
		laptopBuild:   cfg.LaptopBuild,
	}, nil
}

func (srv *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/view", serveJSON(srv.view))
	mux.HandleFunc("GET /v1/version", serveJSON(func(context.Context, *http.Request) (any, error) { return srv.build, nil }))
	mux.HandleFunc("GET /v1/laptop-build", srv.serveLaptopBuild)
	mux.HandleFunc("GET /v1/tasks/{id}", serveJSON(srv.taskDetail))
	mux.HandleFunc("POST /v1/tasks", serveJSON(srv.createTask))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/{name}", serveJSON(srv.taskAction))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/agent", serveJSON(srv.switchAgent))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/restart", serveJSON(srv.restartTask))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/todo", serveJSON(srv.addTodo))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/resume", serveJSON(srv.resumeTask))
	mux.HandleFunc("POST /v1/tasks/{id}/plan/auto", serveJSON(srv.setPlanAuto))
	mux.HandleFunc("POST /v1/plans/{id}/looked", serveJSON(srv.planLooked))
	mux.HandleFunc("POST /v1/requests/{id}/answer", serveJSON(srv.answer))
	mux.HandleFunc("POST /v1/tasks/{id}/settings", serveJSON(srv.setSetting))
	mux.HandleFunc("GET /v1/settings", serveJSON(srv.configSettings))
	mux.HandleFunc("POST /v1/page-notes", serveJSON(srv.pageNote))
	mux.HandleFunc("POST /v1/settings", serveJSON(srv.setConfigSetting))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/diff", serveJSON(srv.snapshotDiff))
	mux.HandleFunc("POST /v1/tasks/{id}/actions/close", serveJSON(srv.closeTask))
	mux.HandleFunc("GET /v1/tasks/{id}/unpushed", serveJSON(srv.unpushed))
	mux.HandleFunc("POST /v1/chats/{id}/close", serveJSON(srv.closeChat))
	mux.HandleFunc("GET /v1/docs/{id}/raw", srv.docRaw)
	mux.HandleFunc("POST /v1/docs/{id}/hidden", serveJSON(srv.setDocHidden))
	mux.HandleFunc("POST /v1/tasks/{id}/links/remove", serveJSON(srv.removeLink))
	mux.HandleFunc("POST /v1/tasks/{id}/clips/remove", serveJSON(srv.removeClip))
	mux.HandleFunc("POST /v1/tasks/{id}/pr-comments", serveJSON(srv.settlePRComments))
	mux.HandleFunc("POST /v1/comments", serveJSON(srv.draftComment))
	mux.HandleFunc("PATCH /v1/comments/{id}", serveJSON(srv.changeComment))
	mux.HandleFunc("DELETE /v1/comments/{id}", serveJSON(srv.deleteComment))
	mux.HandleFunc("POST /v1/tasks/{id}/comments/send", serveJSON(srv.sendComments))
	mux.HandleFunc("GET /v1/runs/unfinished", serveJSON(srv.unfinishedRuns))
	mux.HandleFunc("POST /v1/runs/{id}/approval", serveJSON(srv.runApproval))
	mux.HandleFunc("POST /v1/runs/{id}/output", serveJSON(srv.runOutput))
	mux.HandleFunc("POST /v1/runs/{id}/result", serveJSON(srv.runResult))
	mux.HandleFunc("PUT /v1/runs/{id}/files/{kind}", serveJSON(srv.saveRunFile))
	mux.HandleFunc("GET /v1/runs/{id}/steps/{step}/plan", srv.planFile)
	mux.HandleFunc("GET /v1/runs/{id}/steps/{step}/output", srv.stepOutputFile)
	mux.HandleFunc("PUT /v1/asks", serveJSON(srv.setAsks))
	mux.HandleFunc("GET /v1/parents", serveJSON(srv.listParents))
	mux.HandleFunc("GET /v1/repos", serveJSON(func(context.Context, *http.Request) (any, error) { return srv.flow.ChatRepos(), nil }))
	mux.HandleFunc("POST /v1/parents", serveJSON(srv.trackParent))
	mux.HandleFunc("POST /v1/parents/create", serveJSON(srv.createParent))
	mux.HandleFunc("DELETE /v1/parents/{id}", serveJSON(srv.untrackParent))
	mux.HandleFunc("POST /v1/parents/{id}/repo", serveJSON(srv.setParentRepo))
	mux.HandleFunc("POST /v1/laters/{id}/wake", serveJSON(srv.wakeLater))
	mux.HandleFunc("POST /v1/laters/{id}/drop", serveJSON(srv.dropLater))
	mux.HandleFunc("GET /v1/grants/open", serveJSON(srv.openGrants))
	mux.HandleFunc("POST /v1/grants/{id}/decision", serveJSON(srv.grantDecision))
	mux.HandleFunc("GET /v1/events", srv.events)
	mux.HandleFunc("GET /v1/term/{session}", srv.term)
	mux.HandleFunc("POST /v1/sessions/{id}/uploads", serveJSON(srv.saveUpload))
	mux.HandleFunc("GET /v1/tasks/{id}/ports/{port}", srv.boxPort)
	mux.HandleFunc("POST /v1/tasks/{id}/crit", serveJSON(srv.openCrit))
	return srv.auth.wrap(mux)
}

// Serve returns once ctx is done and open requests have finished, or after a
// grace period. Event streams end with ctx.
func (srv *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	shutdownDone := make(chan struct{})
	stopShutdown := context.AfterFunc(ctx, func() {
		defer close(shutdownDone)
		graceCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := hs.Shutdown(graceCtx); err != nil {
			slog.Warn("http requests still open after shutdown grace period", "err", err)
			closeServer(hs)
		}
	})
	err := hs.Serve(ln)
	if !errors.Is(err, http.ErrServerClosed) {
		if stopShutdown() {
			closeServer(hs)
		}
		return fmt.Errorf("serve http: %w", err)
	}
	<-shutdownDone
	return nil
}

func closeServer(hs *http.Server) {
	if err := hs.Close(); err != nil {
		slog.Warn("close http server", "err", err)
	}
}

type jsonHandler func(ctx context.Context, r *http.Request) (any, error)

func serveJSON(h jsonHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		start := time.Now()
		result, err := h(ctx, r)
		took := time.Since(start)
		slog.Debug("http request", "method", r.Method, "path", r.URL.Path, "duration", took, "err", err)
		// A write may wait on a session or on git; a read never should.
		if r.Method == http.MethodGet && took > slowRead {
			slog.Warn("slow read", "path", r.URL.Path, "duration", took)
		}
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: " + err.Error()}
	}
	return nil
}

func writeJSON(
	w http.ResponseWriter,
	status int,
	v any,
) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write http response", "err", err)
	}
}

func writeError(w http.ResponseWriter, err error) {
	var apiErr *api.Error
	if !errors.As(err, &apiErr) {
		apiErr = &api.Error{Code: api.CodeOf(err), Message: err.Error()}
	}
	if apiErr.Code == CodeUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	writeJSON(w, httpStatus(apiErr.Code), apiErr)
}

func httpStatus(code api.ErrorCode) int {
	switch code {
	case api.CodeInvalidParams:
		return http.StatusBadRequest
	case api.CodeNotFound:
		return http.StatusNotFound
	case CodeUnauthorized:
		return http.StatusUnauthorized
	case CodeForbidden:
		return http.StatusForbidden
	case codeUnreachable:
		return http.StatusBadGateway
	case codeNoCrit:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func (srv *Server) serveLaptopBuild(w http.ResponseWriter, r *http.Request) {
	if srv.laptopBuild == "" {
		http.Error(w, "this daemon keeps no laptop build", http.StatusNotFound)
		return
	}
	if _, err := os.Stat(srv.laptopBuild); err != nil {
		http.Error(w, "no laptop build at "+srv.laptopBuild+": deploy again", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, srv.laptopBuild)
}
