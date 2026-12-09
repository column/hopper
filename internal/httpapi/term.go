package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/creack/pty"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/tmux"
)

const (
	termReadLimit   = 1 << 20
	termOutputChunk = 32 << 10
	termKeepAlive   = 15 * time.Second
	termWriteWait   = 10 * time.Second
	termStopWait    = 2 * time.Second
	defaultTermCols = 80
	defaultTermRows = 24
	maxTermSize     = 1000
	maxCloseReason  = 120
)

// TermResize is the one control message: a text frame. Binary frames carry
// terminal data both ways.
type TermResize struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

const termResizeType = "resize"

type termEnd struct {
	status websocket.StatusCode
	reason string
}

// term attaches a tmux client on a pty to the session and carries it over a
// websocket. Hanging up detaches the client; it never ends the session.
// ?shell=1 attaches the task's shell session instead, made on first use in the
// task's directory. A window in the agent's session would not do: tmux targets
// the session's current window, so a shell window would take the agent's
// pastes.
func (srv *Server) term(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	size, err := termSize(query)
	if err != nil {
		writeError(w, err)
		return
	}
	lookupCtx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	name, err := srv.termSession(lookupCtx, r.PathValue("session"), query.Get("shell") == "1")
	cancel()
	if err != nil {
		writeError(w, err)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		slog.Warn("terminal upgrade failed", "remote", r.RemoteAddr, "err", err)
		return
	}
	conn.SetReadLimit(termReadLimit)
	token, _ := bearerToken(r)
	slog.Info("terminal attached", "tmux_session", name, "remote", r.RemoteAddr)
	end := srv.runTerm(r.Context(), conn, srv.tmux.AttachCommand(r.Context(), name), size, token)
	slog.Info("terminal detached", "tmux_session", name, "status", end.status, "reason", end.reason)
}

func (srv *Server) termSession(
	ctx context.Context,
	sessionID string,
	shell bool,
) (string, error) {
	sess, err := srv.store.GetSession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if !shell {
		if sess.Ended() || sess.TmuxName == "" {
			return "", &api.Error{Code: api.CodeInvalidParams, Message: fmt.Sprintf("session %s has no terminal: it has ended or never launched", sess.ID)}
		}
		return sess.TmuxName, nil
	}
	t, err := srv.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return "", err
	}
	if t.Worktree == "" {
		return "", &api.Error{Code: api.CodeInvalidParams, Message: fmt.Sprintf("task %s has no directory for a shell", t.ID)}
	}
	if info, err := os.Stat(t.Worktree); err != nil || !info.IsDir() {
		return "", &api.Error{Code: api.CodeInvalidParams, Message: fmt.Sprintf("task %s's directory %s is missing", t.ID, t.Worktree)}
	}
	name := t.ID + "-shell"
	if err := srv.tmux.EnsureSession(ctx, tmux.Session{Name: name, Dir: t.Worktree}); err != nil {
		return "", fmt.Errorf("open the shell for task %s: %w", t.ID, err)
	}
	if err := srv.tmux.SetSessionOption(ctx, name, "mouse", "on"); err != nil {
		slog.Warn("turn on the mouse in the shell", "tmux_session", name, "err", err)
	}
	return name, nil
}

func termSize(q url.Values) (*pty.Winsize, error) {
	cols, err := termDimension(q, "cols", defaultTermCols)
	if err != nil {
		return nil, err
	}
	rows, err := termDimension(q, "rows", defaultTermRows)
	if err != nil {
		return nil, err
	}
	return &pty.Winsize{Cols: cols, Rows: rows}, nil
}

func termDimension(
	q url.Values,
	key string,
	fallback uint16,
) (uint16, error) {
	raw := q.Get(key)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxTermSize {
		return 0, &api.Error{Code: api.CodeInvalidParams, Message: fmt.Sprintf("%s must be a number from 1 to %d, got %q", key, maxTermSize, raw)}
	}
	return uint16(n), nil
}

func (srv *Server) runTerm(
	ctx context.Context,
	conn *websocket.Conn,
	cmd *exec.Cmd,
	size *pty.Winsize,
	token string,
) termEnd {
	ptmx, err := pty.StartWithSize(cmd, size)
	if err != nil {
		end := termEnd{websocket.StatusInternalError, "start the tmux client: " + err.Error()}
		closeTerm(conn, end)
		return end
	}
	stopCtx, stop := context.WithCancel(ctx)
	ends := make(chan termEnd, 3)
	var wg sync.WaitGroup
	wg.Go(func() { ends <- copyTermOutput(ctx, conn, ptmx) })
	wg.Go(func() { ends <- copyTermInput(ctx, conn, ptmx) })
	wg.Go(func() { ends <- srv.keepTermAlive(stopCtx, conn, token) })

	var end termEnd
	select {
	case end = <-ends:
	case <-ctx.Done():
		end = termEnd{websocket.StatusGoingAway, "the daemon is stopping"}
	}
	stop()
	closeTerm(conn, end)
	if err := ptmx.Close(); err != nil {
		slog.Debug("close terminal pty", "err", err)
	}
	stopTmuxClient(cmd)
	wg.Wait()
	return end
}

// stopTmuxClient detaches the client. Closing the pty already hangs it up.
func stopTmuxClient(cmd *exec.Cmd) {
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil && !errors.Is(err, os.ErrProcessDone) {
		slog.Debug("hang up the tmux client", "err", err)
	}
	kill := time.AfterFunc(termStopWait, func() {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			slog.Warn("kill the tmux client", "err", err)
		}
	})
	defer kill.Stop()
	if err := cmd.Wait(); err != nil {
		slog.Debug("tmux client exited", "err", err)
	}
}

func copyTermOutput(
	ctx context.Context,
	conn *websocket.Conn,
	ptmx io.Reader,
) termEnd {
	buf := make([]byte, termOutputChunk)
	for {
		n, err := ptmx.Read(buf)
		if n > 0 {
			writeCtx, cancel := context.WithTimeout(ctx, termWriteWait)
			werr := conn.Write(writeCtx, websocket.MessageBinary, buf[:n])
			cancel()
			if werr != nil {
				return termEnd{websocket.StatusGoingAway, "write the terminal: " + werr.Error()}
			}
		}
		if err != nil {
			return termEnd{websocket.StatusNormalClosure, "the tmux client exited"}
		}
	}
}

func copyTermInput(
	ctx context.Context,
	conn *websocket.Conn,
	ptmx *os.File,
) termEnd {
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return termEnd{websocket.StatusNormalClosure, ""}
		}
		if typ == websocket.MessageBinary {
			if _, err := ptmx.Write(data); err != nil {
				return termEnd{websocket.StatusInternalError, "write to the tmux client: " + err.Error()}
			}
			continue
		}
		var msg TermResize
		if err := json.Unmarshal(data, &msg); err != nil || msg.Type != termResizeType {
			return termEnd{websocket.StatusUnsupportedData, "text frames must be resize messages"}
		}
		if msg.Cols < 1 || msg.Rows < 1 || msg.Cols > maxTermSize || msg.Rows > maxTermSize {
			return termEnd{websocket.StatusUnsupportedData, fmt.Sprintf("resize to %dx%d is out of range", msg.Cols, msg.Rows)}
		}
		if err := pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(msg.Cols), Rows: uint16(msg.Rows)}); err != nil {
			return termEnd{websocket.StatusInternalError, "resize the terminal: " + err.Error()}
		}
	}
}

// keepTermAlive ends a terminal whose peer stopped answering, as after the
// laptop sleeps, and one whose pairing token was revoked.
func (srv *Server) keepTermAlive(
	ctx context.Context,
	conn *websocket.Conn,
	token string,
) termEnd {
	ticker := time.NewTicker(srv.termKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return termEnd{websocket.StatusGoingAway, ""}
		case <-ticker.C:
		}
		if err := srv.auth.stillPaired(ctx, token); err != nil {
			return termEnd{websocket.StatusPolicyViolation, err.Error()}
		}
		pingCtx, cancel := context.WithTimeout(ctx, srv.termKeepAlive)
		err := conn.Ping(pingCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			return termEnd{websocket.StatusGoingAway, "no answer to a ping"}
		}
	}
}

func closeTerm(conn *websocket.Conn, end termEnd) {
	if err := conn.Close(end.status, truncateReason(end.reason)); err != nil {
		slog.Debug("close terminal websocket", "err", err)
	}
}

func truncateReason(reason string) string {
	if len(reason) <= maxCloseReason {
		return reason
	}
	cut := maxCloseReason
	for cut > 0 && !utf8.RuneStart(reason[cut]) {
		cut--
	}
	return reason[:cut]
}
