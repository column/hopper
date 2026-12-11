package api

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

func (srv *Server) requestAsk(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		request.Question
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.Ask(ctx, p.SessionID, p.Question)
}

func (srv *Server) requestReview(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		request.Review
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.Review(ctx, p.SessionID, p.Review)
}

type AnswerResult struct {
	Request  *store.Request `json:"request"`
	Attempts int            `json:"attempts"`
}

func (srv *Server) requestAnswer(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		RequestID string `json:"request_id"`
		request.Answer
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("request_id", p.RequestID); err != nil {
		return nil, err
	}
	answered, attempts, err := srv.flow.Answer(ctx, p.RequestID, p.Answer)
	if err != nil {
		return nil, err
	}
	return AnswerResult{Request: answered, Attempts: attempts}, nil
}

func (srv *Server) requestList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID    string `json:"task_id"`
		SessionID string `json:"session_id"`
		All       bool   `json:"all"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.TaskID == "" && p.SessionID != "" {
		sess, err := srv.store.GetSession(ctx, p.SessionID)
		if err != nil {
			return nil, fmt.Errorf("get session %s: %w", p.SessionID, err)
		}
		p.TaskID = sess.TaskID
	}
	requests, err := srv.store.ListRequests(ctx, store.RequestFilter{TaskID: p.TaskID, IncludeClosed: p.All})
	if err != nil {
		return nil, err
	}
	views := make([]workflow.RequestView, 0, len(requests))
	for _, r := range requests {
		views = append(views, workflow.ViewRequest(r))
	}
	return views, nil
}

func (srv *Server) requestWithdraw(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
		Reason    string `json:"reason"`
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
	return srv.flow.WithdrawCard(ctx, p.SessionID, p.RequestID, p.Reason)
}
