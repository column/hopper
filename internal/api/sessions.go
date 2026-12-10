package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/store"
)

const (
	defaultEventLimit = 200
	maxEventLimit     = 1000
)

func (srv *Server) sessionEvent(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string          `json:"session_id"`
		Event     string          `json:"event"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("event", p.Event); err != nil {
		return nil, err
	}
	output, err := srv.sessions.Hook(ctx, p.SessionID, p.Event, p.Payload)
	if err != nil {
		return nil, err
	}
	return HookResult{Output: output}, nil
}

// HookResult carries what the hook prints for its harness: a stop block,
// already in that harness's format, when the turn must keep going.
type HookResult struct {
	Output string `json:"output,omitempty"`
}

type SendResult struct {
	Attempts int `json:"attempts"`
}

func (srv *Server) sessionSend(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Text      string `json:"text"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("text", p.Text); err != nil {
		return nil, err
	}
	attempts, err := srv.sessions.Send(ctx, p.SessionID, p.Text)
	if err != nil {
		return nil, err
	}
	return SendResult{Attempts: attempts}, nil
}

func (srv *Server) sessionList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string `json:"task_id"`
		All    bool   `json:"all"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	sessions, err := srv.store.ListSessions(ctx, store.SessionFilter{TaskID: p.TaskID, IncludeEnded: p.All})
	if err != nil {
		return nil, err
	}
	if sessions == nil {
		sessions = []store.Session{}
	}
	return sessions, nil
}

func (srv *Server) eventList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		After  int64 `json:"after"`
		Limit  int   `json:"limit"`
		Newest bool  `json:"newest"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.Limit == 0 {
		p.Limit = defaultEventLimit
	}
	if p.Limit < 0 || p.Limit > maxEventLimit {
		return nil, invalidf("limit must be between 1 and %d, got %d", maxEventLimit, p.Limit)
	}
	if p.Newest && p.After != 0 {
		return nil, invalidf("newest and after cannot be used together")
	}
	var (
		events []store.Event
		err    error
	)
	if p.Newest {
		events, err = srv.store.LatestEvents(ctx, p.Limit)
	} else {
		events, err = srv.store.EventsAfter(ctx, p.After, p.Limit)
	}
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []store.Event{}
	}
	return events, nil
}
