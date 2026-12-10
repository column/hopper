package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/api"
)

const (
	codeUnreachable api.ErrorCode = "unreachable"
	boxDialTimeout                = 5 * time.Second
)

// boxPort carries one TCP connection to a server on this machine over a
// websocket, so hopper up can forward a laptop port to a dev server that
// binds only localhost here. The port must be one the task's agents linked;
// the connection ends once the link is gone or the task closes.
func (srv *Server) boxPort(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil {
		writeError(w, &api.Error{Code: api.CodeInvalidParams, Message: fmt.Sprintf("port %q is not a number", r.PathValue("port"))})
		return
	}
	checkCtx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	err = srv.flow.CheckBoxPort(checkCtx, taskID, port)
	cancel()
	if err != nil {
		writeError(w, err)
		return
	}
	target, err := srv.dialBox(r.Context(), port)
	if err != nil {
		writeError(w, &api.Error{Code: codeUnreachable, Message: fmt.Sprintf("nothing answers on box:%d: %v", port, err)})
		return
	}
	defer target.Close()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		slog.Warn("box port upgrade failed", "remote", r.RemoteAddr, "err", err)
		return
	}
	token, _ := bearerToken(r)
	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	tunnel := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	defer tunnel.Close()

	ended := make(chan string, 3)
	var wg sync.WaitGroup
	wg.Go(func() { ended <- copyUntilEOF(target, tunnel, "the laptop hung up") })
	wg.Go(func() { ended <- copyUntilEOF(tunnel, target, "the server hung up") })
	wg.Go(func() { ended <- srv.watchBoxPort(ctx, taskID, port, token) })
	reason := <-ended
	stop()
	target.Close()
	wg.Wait()
	slog.Debug("box port connection ended", "task", taskID, "port", port, "reason", reason)
}

func (srv *Server) dialBox(ctx context.Context, port int) (net.Conn, error) {
	d := net.Dialer{Timeout: boxDialTimeout}
	return d.DialContext(ctx, "tcp", net.JoinHostPort("localhost", strconv.Itoa(port)))
}

func copyUntilEOF(dst io.Writer, src io.Reader, why string) string {
	if _, err := io.Copy(dst, src); err != nil && !errors.Is(err, net.ErrClosed) {
		return why + ": " + err.Error()
	}
	return why
}

// watchBoxPort ends a connection whose link was removed, whose task closed or
// whose pairing token was revoked.
func (srv *Server) watchBoxPort(
	ctx context.Context,
	taskID string,
	port int,
	token string,
) string {
	ticker := time.NewTicker(srv.termKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "the daemon is stopping"
		case <-ticker.C:
		}
		if err := srv.auth.stillPaired(ctx, token); err != nil {
			return err.Error()
		}
		checkCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		err := srv.flow.CheckBoxPort(checkCtx, taskID, port)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Info("closing a box port connection", "task", taskID, "port", port, "reason", err)
			return err.Error()
		}
	}
}
