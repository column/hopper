package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const EventCommentPosted EventType = "comment.posted"

// Posted is a Linear comment hopper wrote for a task. Its Linear ID is how a
// comment read back from Linear is known as hopper's own, and whose.
type Posted struct {
	LinearCommentID string    `json:"linear_comment_id"`
	TaskID          string    `json:"task_id"`
	Ticket          string    `json:"ticket"`
	CreatedAt       time.Time `json:"created_at"`
}

const postedColumns = `linear_comment_id, task_id, ticket, created_at`

func (s *Store) CreatePosted(ctx context.Context, p Posted) (*Posted, error) {
	switch {
	case p.LinearCommentID == "":
		return nil, errors.New("create posted: missing linear_comment_id")
	case p.TaskID == "":
		return nil, errors.New("create posted: missing task ID")
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := getTask(ctx, tx, p.TaskID); err != nil {
			return fmt.Errorf("create posted: %w", err)
		}
		now := s.now()
		p.CreatedAt = storedTime(now)
		_, err := tx.ExecContext(ctx, `
INSERT INTO posted (`+postedColumns+`)
VALUES (?, ?, ?, ?)`, p.LinearCommentID, p.TaskID, p.Ticket, formatTime(p.CreatedAt))
		if err != nil {
			return fmt.Errorf("insert posted %s: %w", p.LinearCommentID, err)
		}
		payload, err := json.Marshal(p)
		if err != nil {
			return fmt.Errorf("encode posted %s: %w", p.LinearCommentID, err)
		}
		_, err = appendEvent(ctx, tx, now, Event{TaskID: p.TaskID, Type: EventCommentPosted, Payload: payload})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetPosted(ctx context.Context, linearCommentID string) (*Posted, error) {
	var (
		p         Posted
		createdAt string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT `+postedColumns+`
FROM posted
WHERE linear_comment_id = ?`, linearCommentID).Scan(&p.LinearCommentID, &p.TaskID, &p.Ticket, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("posted comment %s: %w", linearCommentID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get posted comment %s: %w", linearCommentID, err)
	}
	if p.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("posted comment %s created_at: %w", linearCommentID, err)
	}
	return &p, nil
}
