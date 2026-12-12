package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

const (
	// A read the page makes is shown or replaced within seconds, so one held
	// up by an unreachable daemon (the laptop on another tailnet) gives up
	// rather than leaving the page waiting.
	readTimeout   = 5 * time.Second
	lateRelay     = 2 * time.Second
	writeTimeout  = 30 * time.Second
	uploadTimeout = 60 * time.Second
	answerTimeout = 30 * time.Minute
	// closeTimeout covers stopping the sessions, removing the worktree and
	// moving the ticket.
	closeTimeout      = 2 * time.Minute
	readHeaderTimeout = 10 * time.Second
	shutdownGrace     = 3 * time.Second
	heartbeatInterval = 15 * time.Second
	maxBodyBytes      = 64 << 10

	codeRefused     api.ErrorCode = "refused"
	codeUnavailable api.ErrorCode = "unavailable"
)

// xterm.js sets its colors and cell sizes with <style> elements and style
// attributes, so styles may be inline; scripts may not.
const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; frame-src http://localhost:*; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// appFiles are what Chrome fetches to install the page as the hopper app,
// with their types. Chrome fetches the manifest and its icons without the
// page's cookie, so like the page itself they need none.
var appFiles = map[string]string{
	"manifest.webmanifest":  "application/manifest+json",
	"sw.js":                 "text/javascript; charset=utf-8",
	"icon-192.png":          "image/png",
	"icon-512.png":          "image/png",
	"icon-maskable-512.png": "image/png",
	"favicon-32.png":        "image/png",
}

type RelayFunc func(ctx context.Context, method, path string, body []byte) (client.Reply, error)

// Server serves the page on 127.0.0.1 and relays its calls to the daemon.
// The page's assets come only from this binary.
type Server struct {
	guard         *guard
	relay         RelayFunc
	runs          Runs
	dial          DialFunc
	bastion       Bastion
	boxes         Boxes
	hub           *Hub
	assets        fs.FS
	heartbeat     time.Duration
	termKeepAlive time.Duration
	outputTicks   func() (<-chan time.Time, func())
	readTimeout   time.Duration
	lateRelay     time.Duration
}

// New makes the server for the page at host, the listener's 127.0.0.1:port,
// opened with key (see NewKey).
func New(
	host, key string,
	relay RelayFunc,
	runs Runs,
	dial DialFunc,
	bastion Bastion,
	boxes Boxes,
	hub *Hub,
	assets fs.FS,
) (*Server, error) {
	g, err := newGuard(host, key)
	if err != nil {
		return nil, err
	}
	return &Server{
		guard:         g,
		relay:         relay,
		runs:          runs,
		dial:          dial,
		bastion:       bastion,
		boxes:         boxes,
		hub:           hub,
		assets:        assets,
		heartbeat:     heartbeatInterval,
		termKeepAlive: termKeepAlive,
		outputTicks:   pollEvery(outputPoll),
		readTimeout:   readTimeout,
		lateRelay:     lateRelay,
	}, nil
}

// LaunchURL opens the page and hands it this run's secret.
func (s *Server) LaunchURL() string { return s.guard.launchURL() }

func (s *Server) Handler() http.Handler {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/view", s.relayGet(func(*http.Request) string { return "/v1/view" }))
	apiMux.HandleFunc("GET /api/tasks/{id}", s.relayGet(func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id"))
	}))
	apiMux.HandleFunc("POST /api/requests/{id}/answer", s.answer)
	apiMux.HandleFunc("GET /api/parents", s.relayGet(func(*http.Request) string { return "/v1/parents" }))
	apiMux.HandleFunc("GET /api/repos", s.relayGet(func(*http.Request) string { return "/v1/repos" }))
	apiMux.HandleFunc("POST /api/tasks", s.relayWrite(api.ChatStartTimeout, func(*http.Request) string { return "/v1/tasks" }))
	apiMux.HandleFunc("POST /api/tasks/{id}/actions/{name}", s.relayWrite(api.PromoteTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/actions/" + url.PathEscape(r.PathValue("name"))
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/plan/auto", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/plan/auto"
	}))
	apiMux.HandleFunc("POST /api/plans/{id}/looked", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/plans/" + url.PathEscape(r.PathValue("id")) + "/looked"
	}))
	apiMux.HandleFunc("POST /api/parents", s.relayWrite(writeTimeout, func(*http.Request) string { return "/v1/parents" }))
	apiMux.HandleFunc("POST /api/parents/create", s.relayWrite(writeTimeout, func(*http.Request) string { return "/v1/parents/create" }))
	apiMux.HandleFunc("DELETE /api/parents/{id}", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/parents/" + url.PathEscape(r.PathValue("id"))
	}))
	apiMux.HandleFunc("POST /api/parents/{id}/repo", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/parents/" + url.PathEscape(r.PathValue("id")) + "/repo"
	}))
	apiMux.HandleFunc("POST /api/laters/{id}/{action}", s.relayWrite(api.PromoteTimeout, func(r *http.Request) string {
		return "/v1/laters/" + url.PathEscape(r.PathValue("id")) + "/" + url.PathEscape(r.PathValue("action"))
	}))
	apiMux.HandleFunc("POST /api/page-notes", s.relayWrite(writeTimeout, func(*http.Request) string { return "/v1/page-notes" }))
	apiMux.HandleFunc("GET /api/settings", s.relayGet(func(*http.Request) string { return "/v1/settings" }))
	apiMux.HandleFunc("POST /api/settings", s.relayWrite(writeTimeout, func(*http.Request) string { return "/v1/settings" }))
	apiMux.HandleFunc("POST /api/tasks/{id}/settings", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/settings"
	}))
	apiMux.HandleFunc("GET /api/tasks/{id}/unpushed", s.relayGet(func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/unpushed"
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/actions/close", s.relayWrite(closeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/actions/close"
	}))
	apiMux.HandleFunc("POST /api/chats/{id}/close", s.relayWrite(closeTimeout, func(r *http.Request) string {
		return "/v1/chats/" + url.PathEscape(r.PathValue("id")) + "/close"
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/actions/diff", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/actions/diff"
	}))
	apiMux.HandleFunc("GET /api/docs/{id}/raw", s.docRaw)
	apiMux.HandleFunc("POST /api/docs/{id}/hidden", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/docs/" + url.PathEscape(r.PathValue("id")) + "/hidden"
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/links/remove", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/links/remove"
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/clips/remove", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/clips/remove"
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/pr-comments", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/tasks/" + url.PathEscape(r.PathValue("id")) + "/pr-comments"
	}))
	apiMux.HandleFunc("POST /api/sessions/{id}/uploads", s.upload)
	apiMux.HandleFunc("POST /api/comments", s.relayWrite(writeTimeout, func(*http.Request) string { return "/v1/comments" }))
	apiMux.HandleFunc("PATCH /api/comments/{id}", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/comments/" + url.PathEscape(r.PathValue("id"))
	}))
	apiMux.HandleFunc("DELETE /api/comments/{id}", s.relayWrite(writeTimeout, func(r *http.Request) string {
		return "/v1/comments/" + url.PathEscape(r.PathValue("id"))
	}))
	apiMux.HandleFunc("POST /api/tasks/{id}/comments/send", s.sendComments)
	apiMux.HandleFunc("GET /api/tasks/{id}/open", s.openLink)
	apiMux.HandleFunc("POST /api/tasks/{id}/crit", s.openCrit)
	apiMux.HandleFunc("GET /api/events", s.events)
	apiMux.HandleFunc("GET /api/runs", s.listRuns)
	apiMux.HandleFunc("GET /api/runs/{id}", s.getRun)
	apiMux.HandleFunc("POST /api/runs/{id}/approve", s.approveRun)
	apiMux.HandleFunc("POST /api/runs/{id}/deny", s.denyRun)
	apiMux.HandleFunc("GET /api/runs/{id}/steps/{step}/output", s.runOutput)
	apiMux.HandleFunc("GET /api/tasks/{id}/runs", s.taskRuns)
	apiMux.HandleFunc("GET /api/term/{session}", s.term)
	apiMux.HandleFunc("GET /api/bastion", s.bastionStatus)
	apiMux.HandleFunc("POST /api/bastion/start", s.startBastion)
	apiMux.HandleFunc("POST /api/bastion/stop", s.stopBastion)
	apiMux.HandleFunc("POST /api/bastion/decline", s.declineBastion)
	apiMux.HandleFunc("POST /api/bastion/pin", s.enterPIN)
	apiMux.HandleFunc("GET /api/tailnet", s.getTailnet)
	apiMux.HandleFunc("POST /api/tailnet/switch", s.confirmSwitch)
	apiMux.HandleFunc("POST /api/tailnet/mode", s.setSwitchMode)
	apiMux.HandleFunc("POST /api/tailnet/release-held", s.releaseHeld)
	apiMux.HandleFunc("GET /api/grants", s.listGrants)
	apiMux.HandleFunc("POST /api/grants/requests/{id}/approve", s.approveGrant)
	apiMux.HandleFunc("POST /api/grants/requests/{id}/deny", s.denyGrant)
	apiMux.HandleFunc("POST /api/grants/{id}/revoke", s.revokeGrant)

	mux := http.NewServeMux()
	mux.Handle("/api/", s.guard.requireSession(apiMux))
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /tasks/{id}", s.index)
	mux.HandleFunc("GET /tasks/{id}/docs/{doc}", s.index)
	mux.HandleFunc("GET /tasks/{id}/review", s.index)
	mux.HandleFunc("GET /plans/{id}", s.index)
	mux.HandleFunc("GET /plans/{id}/docs/{doc}", s.index)
	mux.Handle("GET /assets/", immutable(http.FileServerFS(s.assets)))
	for name, contentType := range appFiles {
		mux.HandleFunc("GET /"+name, s.appFile(name, contentType))
	}
	return securityHeaders(s.guard.wrap(mux))
}

func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	stop := context.AfterFunc(ctx, func() {
		graceCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := hs.Shutdown(graceCtx); err != nil {
			slog.Warn("page requests still open after shutdown grace period", "err", err)
			if err := hs.Close(); err != nil {
				slog.Warn("close page server", "err", err)
			}
		}
	})
	defer stop()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve page: %w", err)
	}
	return nil
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if s.guard.launch(w, r) {
		return
	}
	if s.guard.hasSession(r) {
		s.guard.setCookie(w)
	}
	page, err := fs.ReadFile(s.assets, "index.html")
	if err != nil {
		http.Error(w, "The page is not in this build of hopper. Run `make install` in the hopper repo, which builds it first.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(page); err != nil {
		slog.Debug("write page", "err", err)
	}
}

// immutable lets the browser keep an asset for good: Vite puts a hash of its
// content in its name, so a new build asks for new names. The embedded files
// carry no modification time, so without this every load fetched them again.
func immutable(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		h.ServeHTTP(w, r)
	})
}

// appFile serves one of appFiles. It is never cached, so the worker and the
// manifest change with the binary.
func (s *Server) appFile(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(s.assets, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-cache")
		if _, err := w.Write(data); err != nil {
			slog.Debug("write app file", "file", name, "err", err)
		}
	}
}

func (s *Server) relayGet(path func(*http.Request) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.readTimeout)
		defer cancel()
		s.forward(ctx, w, http.MethodGet, path(r), nil, s.lateRelay)
	}
}

// relayWrite forwards a write with its body, if it has one, under the same
// method. A new chat with no spare to claim waits for its worktree, so its
// timeout is the daemon's.
func (s *Server) relayWrite(timeout time.Duration, path func(*http.Request) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			writeError(w, http.StatusBadRequest, api.CodeInvalidParams, "read body: "+err.Error())
			return
		}
		if len(body) == 0 {
			body = nil
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		s.forward(ctx, w, r.Method, path(r), body, 0)
	}
}

// upload relays an image dropped or pasted into a terminal, as its bytes,
// past the cap on other writes.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, workflow.MaxUploadBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.CodeInvalidParams, "read the upload (at most 20 MB): "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), uploadTimeout)
	defer cancel()
	s.forward(ctx, w, http.MethodPost, "/v1/sessions/"+url.PathEscape(r.PathValue("id"))+"/uploads", body, 0)
}

// docRaw relays a doc's file: an image as itself, anything else as text. A
// daemon error stays JSON.
func (s *Server) docRaw(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	path := "/v1/docs/" + url.PathEscape(r.PathValue("id")) + "/raw"
	reply, err := s.relay(ctx, http.MethodGet, path, nil)
	if err != nil {
		slog.Warn("relay to daemon failed", "method", http.MethodGet, "path", path, "err", err)
		writeError(w, http.StatusBadGateway, codeUnavailable, err.Error())
		return
	}
	if reply.Status == http.StatusOK {
		w.Header().Set("Content-Type", store.ServedType(store.DocImage, reply.Body))
		w.Header().Set("X-Content-Type-Options", "nosniff")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(reply.Status)
	if _, err := w.Write(reply.Body); err != nil {
		slog.Debug("write relayed doc", "err", err)
	}
}

// sendComments waits as long as answering does: comments on a review an
// agent raised wait for its session's turn to end.
func (s *Server) sendComments(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), answerTimeout)
	defer cancel()
	s.forward(ctx, w, http.MethodPost, "/v1/tasks/"+url.PathEscape(r.PathValue("id"))+"/comments/send", nil, 0)
}

// answer waits as long as the daemon does: delivery waits for the session's
// turn to end.
func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.CodeInvalidParams, "read answer: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), answerTimeout)
	defer cancel()
	s.forward(ctx, w, http.MethodPost, "/v1/requests/"+url.PathEscape(r.PathValue("id"))+"/answer", body, 0)
}

// forward logs a reply that took late or longer; zero never logs one.
func (s *Server) forward(
	ctx context.Context,
	w http.ResponseWriter,
	method, path string,
	body []byte,
	late time.Duration,
) {
	start := time.Now()
	reply, err := s.relay(ctx, method, path, body)
	elapsed := time.Since(start)
	if err != nil {
		slog.Warn("relay to daemon failed", "method", method, "path", path, "elapsed", elapsed, "err", err)
		writeError(w, http.StatusBadGateway, codeUnavailable, err.Error())
		return
	}
	if late > 0 && elapsed >= late {
		slog.Warn("daemon answered a relayed call late", "method", method, "path", path, "elapsed", elapsed, "status", reply.Status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.Status)
	if _, err := w.Write(reply.Body); err != nil {
		slog.Debug("write relayed reply", "err", err)
	}
}

// events streams to the page: the daemon link and the tailnet first, then a
// change for every daemon event the client applies and the tailnet whenever
// it changes.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ch, first, unsubscribe := s.hub.Subscribe()
	defer unsubscribe()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	send := func(e PageEvent) error {
		data, err := json.Marshal(e.Data)
		if err != nil {
			return fmt.Errorf("encode %s event: %w", e.Type, err)
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data); err != nil {
			return fmt.Errorf("write page event: %w", err)
		}
		return rc.Flush()
	}
	for _, e := range first {
		if err := send(e); err != nil {
			return
		}
	}
	heartbeat := time.NewTicker(s.heartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if err := send(e); err != nil {
				slog.Debug("page event stream ended", "err", err)
				return
			}
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func writeError(
	w http.ResponseWriter,
	status int,
	code api.ErrorCode,
	message string,
) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(api.Error{Code: code, Message: message}); err != nil {
		slog.Debug("write page error", "err", err)
	}
}
