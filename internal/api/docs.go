package api

import (
	"context"
	"encoding/json"
)

func (srv *Server) docShow(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
		Title     string `json:"title"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("path", p.Path); err != nil {
		return nil, err
	}
	return srv.flow.Show(ctx, p.SessionID, p.Path, p.Title)
}

// docHide is an agent putting away one of its task's docs.
func (srv *Server) docHide(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		DocID     string `json:"doc_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("doc_id", p.DocID); err != nil {
		return nil, err
	}
	return srv.flow.HideDoc(ctx, p.SessionID, p.DocID)
}

func (srv *Server) threadReply(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		ThreadID  string `json:"thread_id"`
		Body      string `json:"body"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("thread_id", p.ThreadID); err != nil {
		return nil, err
	}
	return srv.flow.ReplyThread(ctx, p.SessionID, p.ThreadID, p.Body)
}

func (srv *Server) imageAttach(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
		Label     string `json:"label"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("path", p.Path); err != nil {
		return nil, err
	}
	return srv.flow.AttachImage(ctx, p.SessionID, p.Path, p.Label)
}

func (srv *Server) imageList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	return srv.flow.Images(ctx, p.SessionID)
}
