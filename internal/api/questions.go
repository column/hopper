package api

import (
	"context"
	"encoding/json"
)

func (srv *Server) answerRecord(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID  string `json:"session_id"`
		QuestionID string `json:"question_id"`
		Text       string `json:"text"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("session_id", p.SessionID); err != nil {
		return nil, err
	}
	if err := required("question_id", p.QuestionID); err != nil {
		return nil, err
	}
	return srv.flow.AnswerQuestion(ctx, p.SessionID, p.QuestionID, p.Text)
}
