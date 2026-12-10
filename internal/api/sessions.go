package api

import (
	"context"
	"encoding/json"
	"strings"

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
	attempts, err := srv.flow.Send(ctx, p.SessionID, p.Text)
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
		After  int64   `json:"after"`
		Limit  int     `json:"limit"`
		Newest bool    `json:"newest"`
		Task   *string `json:"task"`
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
	var taskID string
	if p.Task != nil {
		if taskID = strings.TrimSpace(*p.Task); taskID == "" {
			return nil, invalidf("task must not be blank; omit it to list every task's events")
		}
		if _, err := srv.store.GetTask(ctx, taskID); err != nil {
			return nil, err
		}
	}
	events, err := srv.listEvents(ctx, taskID, p.Newest, p.After, p.Limit)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []store.Event{}
	}
	return events, nil
}

func (srv *Server) listEvents(
	ctx context.Context,
	taskID string,
	newest bool,
	after int64,
	limit int,
) ([]store.Event, error) {
	switch {
	case taskID != "" && newest:
		return srv.store.LatestTaskEvents(ctx, taskID, limit)
	case taskID != "":
		return srv.store.TaskEventsAfter(ctx, taskID, after, limit)
	case newest:
		return srv.store.LatestEvents(ctx, limit)
	default:
		return srv.store.EventsAfter(ctx, after, limit)
	}
}
