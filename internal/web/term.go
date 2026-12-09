package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/client"
)

const (
	termReadLimit  = 1 << 20
	termKeepAlive  = 15 * time.Second
	maxCloseReason = 120
	// A daemon refusal reaches the page as 4000 plus its HTTP status, which
	// the page does not retry.
	closeRefusedBase = 4000
)

type DialFunc func(ctx context.Context, path string) (*websocket.Conn, error)

type side string

const (
	sidePage   side = "page"
	sideDaemon side = "daemon"
)

type relayEnd struct {
	side side
	err  error
}

// term relays a terminal between the page and the daemon. Frames pass through
// as they are; the daemon's close status and reason reach the page.
func (s *Server) term(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.guard.origin {
		s.guard.refuse(w, r, http.StatusForbidden, "terminals open only from the hopper page")
		return
	}
	page, err := websocket.Accept(w, r, nil)
	if err != nil {
		slog.Warn("terminal upgrade failed", "err", err)
		return
	}
	page.SetReadLimit(termReadLimit)
	ctx := r.Context()
	daemon, err := s.dial(ctx, daemonTermPath(r))
	if err != nil {
		slog.Warn("open terminal on the daemon", "session", r.PathValue("session"), "err", err)
		closeConn(page, refusalStatus(err), err.Error())
		return
	}
	daemon.SetReadLimit(termReadLimit)
	end := s.relayTerm(ctx, page, daemon)
	slog.Info("terminal relay ended", "session", r.PathValue("session"), "side", end.side, "err", end.err)
}

func daemonTermPath(r *http.Request) string {
	in := r.URL.Query()
	out := url.Values{}
	for _, key := range []string{"shell", "cols", "rows"} {
		if v := in.Get(key); v != "" {
			out.Set(key, v)
		}
	}
	path := "/v1/term/" + url.PathEscape(r.PathValue("session"))
	if len(out) > 0 {
		path += "?" + out.Encode()
	}
	return path
}

func refusalStatus(err error) websocket.StatusCode {
	var refused *client.RefusedError
	if errors.As(err, &refused) && refused.Status >= 400 && refused.Status < 500 {
		return websocket.StatusCode(closeRefusedBase + refused.Status)
	}
	return websocket.StatusBadGateway
}

func (s *Server) relayTerm(
	ctx context.Context,
	page, daemon *websocket.Conn,
) relayEnd {
	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	ends := make(chan relayEnd, 3)
	go func() { ends <- pipe(ctx, daemon, sideDaemon, page, sidePage) }()
	go func() { ends <- pipe(ctx, page, sidePage, daemon, sideDaemon) }()
	go func() { ends <- s.pingDaemon(stopCtx, daemon) }()

	end := <-ends
	var closed websocket.CloseError
	switch {
	case end.side == sidePage:
		closeConn(daemon, websocket.StatusNormalClosure, "the page closed the terminal")
		closeConn(page, websocket.StatusNormalClosure, "")
	case errors.As(end.err, &closed):
		status := closed.Code
		if status == websocket.StatusNoStatusRcvd {
			status = websocket.StatusNormalClosure
		}
		closeConn(page, status, closed.Reason)
		closeConn(daemon, websocket.StatusNormalClosure, "")
	default:
		closeConn(page, websocket.StatusBadGateway, "lost the daemon: "+end.err.Error())
		if err := daemon.CloseNow(); err != nil {
			slog.Debug("drop the daemon terminal", "err", err)
		}
	}
	return end
}

// pipe copies messages from src to dst and reports the side that failed.
func pipe(
	ctx context.Context,
	dst *websocket.Conn,
	dstSide side,
	src *websocket.Conn,
	srcSide side,
) relayEnd {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			return relayEnd{side: srcSide, err: err}
		}
		if err := dst.Write(ctx, typ, data); err != nil {
			return relayEnd{side: dstSide, err: err}
		}
	}
}

// pingDaemon notices a dead link to the daemon, as after the laptop sleeps,
// so the page can reconnect instead of showing a frozen terminal.
func (s *Server) pingDaemon(ctx context.Context, daemon *websocket.Conn) relayEnd {
	ticker := time.NewTicker(s.termKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return relayEnd{side: sidePage, err: ctx.Err()}
		case <-ticker.C:
		}
		pingCtx, cancel := context.WithTimeout(ctx, s.termKeepAlive)
		err := daemon.Ping(pingCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			return relayEnd{side: sideDaemon, err: fmt.Errorf("the daemon stopped answering: %w", err)}
		}
	}
}

func closeConn(
	conn *websocket.Conn,
	status websocket.StatusCode,
	reason string,
) {
	if err := conn.Close(status, truncateReason(reason)); err != nil {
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
