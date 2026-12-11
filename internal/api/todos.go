package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/store"
)

type todoParams struct {
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
	Text      string `json:"text"`
	State     string `json:"state"`
	Note      string `json:"note"`
}

func decodeTodo(params json.RawMessage, fields ...string) (todoParams, error) {
	var p todoParams
	if err := decode(params, &p); err != nil {
		return p, err
	}
	values := map[string]string{"session_id": p.SessionID, "id": p.ID, "text": p.Text}
	for _, f := range append([]string{"session_id"}, fields...) {
		if err := required(f, values[f]); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (srv *Server) todoAdd(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := decodeTodo(params, "text")
	if err != nil {
		return nil, err
	}
	return srv.flow.AddTodo(ctx, p.SessionID, p.Text, store.TodoState(p.State))
}

func (srv *Server) todoStart(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := decodeTodo(params, "id")
	if err != nil {
		return nil, err
	}
	return srv.flow.StartTodo(ctx, p.SessionID, p.ID)
}

func (srv *Server) todoDone(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := decodeTodo(params, "id")
	if err != nil {
		return nil, err
	}
	return srv.flow.FinishTodo(ctx, p.SessionID, p.ID, p.Note)
}

func (srv *Server) todoDrop(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := decodeTodo(params, "id")
	if err != nil {
		return nil, err
	}
	return srv.flow.DropTodo(ctx, p.SessionID, p.ID, p.Note)
}

func (srv *Server) todoList(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := decodeTodo(params)
	if err != nil {
		return nil, err
	}
	return srv.flow.SessionTodos(ctx, p.SessionID)
}

func (srv *Server) taskDone(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Summary   string `json:"summary"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.Done(ctx, p.SessionID, p.Summary)
}
