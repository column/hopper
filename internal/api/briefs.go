package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/brief"
)

func (srv *Server) briefSet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		brief.Fields
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.SetBrief(ctx, p.SessionID, p.Fields)
}

// briefGet finds the task from session_id when task_id is not given, so an
// agent can read its own brief.
func (srv *Server) briefGet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID    string `json:"task_id"`
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.TaskID == "" && p.SessionID == "" {
		return nil, invalidf("give task_id or session_id")
	}
	if p.TaskID == "" {
		sess, err := srv.store.GetSession(ctx, p.SessionID)
		if err != nil {
			return nil, err
		}
		p.TaskID = sess.TaskID
	}
	return srv.store.GetBrief(ctx, p.TaskID)
}
