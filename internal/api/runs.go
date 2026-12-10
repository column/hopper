package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/column/hopper/internal/run"
)

// MaxRunWait bounds `hopper run --wait`: long blocking calls are fragile on
// both harnesses, so a longer run's result arrives as a message instead.
const MaxRunWait = 10 * time.Minute

type RunWaitResult struct {
	Done    bool   `json:"done"`
	Message string `json:"message,omitempty"`
}

func (srv *Server) runRaise(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		run.Request
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.RaiseRun(ctx, p.SessionID, p.Request)
}

func (srv *Server) runWait(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		RequestID string        `json:"request_id"`
		Timeout   time.Duration `json:"timeout"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("request_id", p.RequestID); err != nil {
		return nil, err
	}
	if p.Timeout <= 0 || p.Timeout > MaxRunWait {
		return nil, invalidf("timeout must be more than 0 and at most %s", MaxRunWait)
	}
	msg, done, err := srv.flow.WaitRun(ctx, p.RequestID, p.Timeout)
	if err != nil {
		return nil, err
	}
	return RunWaitResult{Done: done, Message: msg}, nil
}

func (srv *Server) runAck(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		RequestID string `json:"request_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("request_id", p.RequestID); err != nil {
		return nil, err
	}
	return struct{}{}, srv.flow.AckRun(ctx, p.RequestID)
}

// runWithdraw is an agent taking back a run of its task that Ben has not
// decided.
func (srv *Server) runWithdraw(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("request_id", p.RequestID); err != nil {
		return nil, err
	}
	return srv.flow.WithdrawRun(ctx, p.SessionID, p.RequestID)
}

func (srv *Server) runList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string    `json:"task_id"`
		Since  time.Time `json:"since"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	return srv.flow.ListRuns(ctx, p.TaskID, p.Since)
}

func (srv *Server) runShow(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("id", p.ID); err != nil {
		return nil, err
	}
	return srv.flow.GetRun(ctx, p.ID)
}
