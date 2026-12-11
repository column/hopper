package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

const (
	requestTimeout = 30 * time.Second
	writeTimeout   = 5 * time.Second
	shutdownGrace  = 5 * time.Second
	maxLineBytes   = 16 << 20
)

// A send waits for the session's current turn to end, which can take minutes.
// A chat with no spare to claim waits for a fetch and a vendor run.
var methodTimeouts = map[string]time.Duration{
	"session.send":   30 * time.Minute,
	"request.answer": 30 * time.Minute,
	"run.wait":       MaxRunWait + time.Minute,
	"chat.new":       ChatStartTimeout,
	"task.promote":   PromoteTimeout,
	"chat.close":     ChatCloseTimeout,
	"plan.file":      PlanFileTimeout,
}

const (
	// ChatStartTimeout is how long a chat that is not a claimed spare has to
	// start.
	ChatStartTimeout = 15 * time.Minute
	// ChatCloseTimeout covers stopping a chat's sessions and removing its
	// worktree.
	ChatCloseTimeout = 2 * time.Minute
	// PromoteTimeout covers a promotion's Linear calls and branch checkout.
	PromoteTimeout = 2 * time.Minute
	// PlanFileTimeout covers filing the largest plan the file allows: about
	// six Linear calls a ticket, each with its own 30-second limit.
	PlanFileTimeout = 15 * time.Minute
)

type Request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (e *Error) Error() string {
	return e.Message
}

type Server struct {
	store    *store.Store
	sessions Sessions
	flow     *workflow.Service
	methods  map[string]Handler
	status   DaemonStatus
}

type Sessions interface {
	StartForTask(ctx context.Context, taskID string) (*store.Session, error)
	Hook(ctx context.Context, id, event string, payload json.RawMessage) (string, error)
}

func New(
	st *store.Store,
	sessions Sessions,
	flow *workflow.Service,
) *Server {
	srv := &Server{store: st, sessions: sessions, flow: flow}
	srv.methods = srv.registerMethods()
	return srv
}

func (srv *Server) Serve(ctx context.Context, socketPath string) error {
	if err := clearStaleSocket(socketPath); err != nil {
		return err
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", socketPath, err)
	}
	defer os.Remove(socketPath)
	if err := os.Chmod(socketPath, 0o600); err != nil {
		ln.Close()
		return fmt.Errorf("chmod %s: %w", socketPath, err)
	}
	stopListening := context.AfterFunc(ctx, func() { ln.Close() })
	defer stopListening()

	var conns sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			slog.Warn("accept connection", "err", err)
			continue
		}
		conns.Go(func() { srv.handleConn(ctx, conn) })
	}
	waitWithGrace(&conns, shutdownGrace)
	return nil
}

func clearStaleSocket(path string) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	conn, err := net.DialTimeout("unix", path, 300*time.Millisecond)
	if err == nil {
		conn.Close()
		return fmt.Errorf("another hopper daemon is already serving %s", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	return nil
}

func (srv *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	// Shutdown interrupts a connection waiting for its next request; a request already running finishes.
	stopReading := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer stopReading()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), maxLineBytes)
	enc := json.NewEncoder(conn)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		resp := srv.handleLine(ctx, line)
		conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := enc.Encode(resp); err != nil {
			slog.Debug("write response", "err", err)
			return
		}
	}
}

func (srv *Server) handleLine(ctx context.Context, line []byte) Response {
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return Response{Error: &Error{Code: CodeInvalidParams, Message: "invalid request: " + err.Error()}}
	}
	handler, ok := srv.methods[req.Method]
	if !ok {
		return Response{ID: req.ID, Error: &Error{Code: CodeUnknownMethod, Message: fmt.Sprintf("unknown method %q", req.Method)}}
	}

	timeout := requestTimeout
	if t, ok := methodTimeouts[req.Method]; ok {
		timeout = t
	}
	reqCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	start := time.Now()
	result, err := handler(reqCtx, req.Params)
	var raw json.RawMessage
	if err == nil {
		raw, err = encodeResult(result)
	}
	slog.Debug("request", "method", req.Method, "duration", time.Since(start), "err", err)
	if err != nil {
		return Response{ID: req.ID, Error: &Error{Code: CodeOf(err), Message: err.Error()}}
	}
	return Response{ID: req.ID, Result: raw}
}

func encodeResult(result any) (json.RawMessage, error) {
	if result == nil {
		result = map[string]bool{"ok": true}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("encode result: %w", err)
	}
	return raw, nil
}

func waitWithGrace(wg *sync.WaitGroup, grace time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(grace):
		slog.Warn("connections still open after shutdown grace period", "grace", grace)
	}
}
