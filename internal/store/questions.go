package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// A task's questions are its question events, folded in order: there is no
// table. Ben asks from the page, the coder answers with hopper answer, and a
// turn that ends with a question it was given unanswered is reminded once.
const (
	EventQuestionAsked    EventType = "question.asked"
	EventQuestionAnswered EventType = "question.answered"
	EventQuestionReminded EventType = "question.reminded"
)

// NewQuestionID is a new question's ID, which the message that carries the
// question names before the question is recorded.
func NewQuestionID() string { return newID("q-") }

// QuestionChange is the payload of a question event. Text is the question
// when asked and the answer when answered. MessageID is the outbox message
// that carries the question; SessionID and Turn are the session that
// answered, or the turn that was reminded.
type QuestionChange struct {
	ID        string `json:"id"`
	Text      string `json:"text,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Turn      int    `json:"turn,omitempty"`
}

// QuestionEvent is one question event of a task.
type QuestionEvent struct {
	Type   EventType
	At     time.Time
	Change QuestionChange
}

func (tx Tx) AskQuestion(ctx context.Context, taskID string, c QuestionChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventQuestionAsked, c)
}

func (tx Tx) AnswerQuestion(ctx context.Context, taskID string, c QuestionChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventQuestionAnswered, c)
}

func (tx Tx) RemindQuestion(ctx context.Context, taskID string, c QuestionChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventQuestionReminded, c)
}

// QuestionEvents returns the task's question events, oldest first.
func (s *Store) QuestionEvents(ctx context.Context, taskID string) ([]QuestionEvent, error) {
	return questionEvents(ctx, s.db, taskID)
}

func (tx Tx) QuestionEvents(ctx context.Context, taskID string) ([]QuestionEvent, error) {
	return questionEvents(ctx, tx.tx, taskID)
}

func questionEvents(
	ctx context.Context,
	q querier,
	taskID string,
) ([]QuestionEvent, error) {
	rows, err := q.QueryContext(ctx, `
SELECT type, payload, at
FROM event
WHERE
    task_id = ?
    AND type IN (?, ?, ?)
ORDER BY seq`, taskID, EventQuestionAsked, EventQuestionAnswered, EventQuestionReminded)
	if err != nil {
		return nil, fmt.Errorf("query question events for %s: %w", taskID, err)
	}
	defer rows.Close()

	var events []QuestionEvent
	for rows.Next() {
		var (
			e       QuestionEvent
			payload []byte
			at      string
		)
		if err := rows.Scan(&e.Type, &payload, &at); err != nil {
			return nil, fmt.Errorf("scan question event: %w", err)
		}
		if err := json.Unmarshal(payload, &e.Change); err != nil {
			return nil, fmt.Errorf("decode question event for %s: %w", taskID, err)
		}
		if e.At, err = parseTime(at); err != nil {
			return nil, fmt.Errorf("question event for %s: %w", taskID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read question events for %s: %w", taskID, err)
	}
	return events, nil
}
