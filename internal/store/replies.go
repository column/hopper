package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/column/hopper/internal/ids"
)

const EventReplyCreated EventType = "reply.created"

// Reply is the last assistant message of one of a chat agent's turns.
type Reply struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	SessionID string    `json:"session_id"`
	Turn      int       `json:"turn"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

const replyColumns = `id, task_id, session_id, turn, body, created_at`

// CreateReply records r in tx.
func (tx Tx) CreateReply(ctx context.Context, r Reply) (*Reply, error) {
	if r.TaskID == "" || r.SessionID == "" {
		return nil, errors.New("create reply: missing task or session ID")
	}
	if _, err := getTask(ctx, tx.tx, r.TaskID); err != nil {
		return nil, fmt.Errorf("create reply: %w", err)
	}
	r.ID = ids.New(ids.Reply)
	r.CreatedAt = storedTime(tx.now)
	_, err := tx.tx.ExecContext(ctx, `
INSERT INTO reply (`+replyColumns+`)
VALUES (?, ?, ?, ?, ?, ?)`, r.ID, r.TaskID, r.SessionID, r.Turn, r.Body, formatTime(r.CreatedAt))
	if err != nil {
		return nil, fmt.Errorf("insert reply: %w", err)
	}
	payload, err := json.Marshal(&r)
	if err != nil {
		return nil, fmt.Errorf("encode reply %s: %w", r.ID, err)
	}
	if _, err := appendEvent(ctx, tx.tx, tx.now, Event{TaskID: r.TaskID, Type: EventReplyCreated, Payload: payload}); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListReplies lists the task's replies, oldest first.
func (s *Store) ListReplies(ctx context.Context, taskID string) ([]Reply, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+replyColumns+`
FROM reply
WHERE task_id = ?
ORDER BY created_at, rowid`, taskID)
	if err != nil {
		return nil, fmt.Errorf("query replies: %w", err)
	}
	defer rows.Close()

	var replies []Reply
	for rows.Next() {
		r, err := scanReply(rows)
		if err != nil {
			return nil, err
		}
		replies = append(replies, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read replies: %w", err)
	}
	return replies, nil
}

func scanReply(row rowScanner) (*Reply, error) {
	var (
		r         Reply
		createdAt string
	)
	err := row.Scan(&r.ID, &r.TaskID, &r.SessionID, &r.Turn, &r.Body, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan reply: %w", err)
	}
	if r.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("reply %s created_at: %w", r.ID, err)
	}
	return &r, nil
}
