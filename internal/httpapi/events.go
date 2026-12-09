package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
)

const (
	heartbeatInterval  = 15 * time.Second
	streamWriteTimeout = 10 * time.Second
	replayBatch        = 500
	reconnectDelay     = time.Second
)

// events streams the event log as server-sent events: everything after the
// starting sequence number, then each new event as it commits. The event ID is
// the sequence number, so a client reconnects with after=<last id>, or with
// the Last-Event-ID header an EventSource sends.
func (srv *Server) events(w http.ResponseWriter, r *http.Request) {
	after, err := streamStart(r)
	if err != nil {
		writeError(w, err)
		return
	}
	// Watch before the first read, so an event committed in between wakes the loop.
	wake, stop := srv.store.WatchEvents()
	defer stop()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	out := &sseWriter{w: w, rc: http.NewResponseController(w)}
	if err := out.send(fmt.Sprintf("retry: %d\n\n", reconnectDelay.Milliseconds())); err != nil {
		return
	}

	ctx := r.Context()
	heartbeat := time.NewTicker(srv.heartbeat)
	defer heartbeat.Stop()
	token, _ := bearerToken(r)
	for {
		if after, err = srv.sendEventsAfter(ctx, out, token, after); err != nil {
			slog.Debug("event stream ended", "remote", r.RemoteAddr, "after", after, "err", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-heartbeat.C:
			if err := out.send(": heartbeat\n\n"); err != nil {
				return
			}
		}
	}
}

// sendEventsAfter checks the token after each read and before sending it.
// Writes commit in sequence order, so if the token still matches, every event
// read was committed before any rotation: a revoked stream sends nothing new.
func (srv *Server) sendEventsAfter(
	ctx context.Context,
	out *sseWriter,
	token string,
	after int64,
) (int64, error) {
	for {
		events, err := srv.store.EventsAfter(ctx, after, replayBatch)
		if err != nil {
			return after, err
		}
		if err := srv.auth.stillPaired(ctx, token); err != nil {
			return after, err
		}
		for _, e := range events {
			if err := out.event(e); err != nil {
				return after, err
			}
			after = e.Seq
		}
		if err := out.flush(); err != nil {
			return after, err
		}
		if len(events) < replayBatch {
			return after, nil
		}
	}
}

func streamStart(r *http.Request) (int64, error) {
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("after")
	}
	if raw == "" {
		return 0, nil
	}
	seq, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seq < 0 {
		return 0, &api.Error{Code: api.CodeInvalidParams, Message: fmt.Sprintf("after must be a sequence number, got %q", raw)}
	}
	return seq, nil
}

type sseWriter struct {
	w  io.Writer
	rc *http.ResponseController
}

func (s *sseWriter) event(e store.Event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode event %d: %w", e.Seq, err)
	}
	return s.write(fmt.Sprintf("id: %d\ndata: %s\n\n", e.Seq, data))
}

func (s *sseWriter) send(frame string) error {
	if err := s.write(frame); err != nil {
		return err
	}
	return s.flush()
}

func (s *sseWriter) write(frame string) error {
	if err := s.rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil {
		return fmt.Errorf("set write deadline: %w", err)
	}
	if _, err := io.WriteString(s.w, frame); err != nil {
		return fmt.Errorf("write event stream: %w", err)
	}
	return nil
}

func (s *sseWriter) flush() error {
	if err := s.rc.Flush(); err != nil {
		return fmt.Errorf("flush event stream: %w", err)
	}
	return nil
}
