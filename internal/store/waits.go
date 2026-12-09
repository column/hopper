package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type WaitKind string

// WaitRun is held while a run executes or its result waits to reach the
// agent; its key is the run request's ID.
const WaitRun WaitKind = "run"

// The key of WaitBlockedBy is the blocking ticket; of the others, the PR number.
const (
	WaitBlockedBy WaitKind = "blocked-by"
	WaitCI        WaitKind = "ci"
	WaitReviewers WaitKind = "reviewers"
	WaitMerge     WaitKind = "merge"
)

const (
	EventWaitCreated EventType = "wait.created"
	EventWaitEnded   EventType = "wait.ended"
)

// Wait is something other than Ben or an agent that the task waits on. Each
// kind has one thing that ends it.
type Wait struct {
	TaskID    string    `json:"task_id"`
	Kind      WaitKind  `json:"kind"`
	Key       string    `json:"key"`
	Until     time.Time `json:"until,omitzero"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

type WaitFilter struct {
	TaskID string
	Kind   WaitKind
}

const waitColumns = `task_id, kind, key, until, reason, created_at`

func (s *Store) ListWaits(ctx context.Context, filter WaitFilter) ([]Wait, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+waitColumns+`
FROM wait
WHERE
    (? = '' OR task_id = ?)
    AND (? = '' OR kind = ?)
ORDER BY created_at, rowid`, filter.TaskID, filter.TaskID, filter.Kind, filter.Kind)
	if err != nil {
		return nil, fmt.Errorf("query waits: %w", err)
	}
	defer rows.Close()

	var waits []Wait
	for rows.Next() {
		w, err := scanWait(rows)
		if err != nil {
			return nil, err
		}
		waits = append(waits, *w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read waits: %w", err)
	}
	return waits, nil
}

func getWait(
	ctx context.Context,
	q querier,
	taskID string,
	kind WaitKind,
	key string,
) (*Wait, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+waitColumns+`
FROM wait
WHERE
    task_id = ?
    AND kind = ?
    AND key = ?`, taskID, kind, key)
	w, err := scanWait(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func insertWait(
	ctx context.Context,
	q querier,
	now time.Time,
	w *Wait,
) error {
	w.CreatedAt = storedTime(now)
	w.Until = storedTime(w.Until)
	_, err := q.ExecContext(ctx, `
INSERT INTO wait (`+waitColumns+`)
VALUES (?, ?, ?, ?, ?, ?)`, w.TaskID, w.Kind, w.Key, formatTime(w.Until), w.Reason, formatTime(w.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert %s wait %s: %w", w.Kind, w.Key, err)
	}
	return appendWaitEvent(ctx, q, now, EventWaitCreated, w)
}

func deleteWait(
	ctx context.Context,
	q querier,
	now time.Time,
	w *Wait,
) error {
	_, err := q.ExecContext(ctx, `
DELETE FROM wait
WHERE
    task_id = ?
    AND kind = ?
    AND key = ?`, w.TaskID, w.Kind, w.Key)
	if err != nil {
		return fmt.Errorf("delete %s wait %s: %w", w.Kind, w.Key, err)
	}
	return appendWaitEvent(ctx, q, now, EventWaitEnded, w)
}

func appendWaitEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	w *Wait,
) error {
	payload, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("encode %s wait %s: %w", w.Kind, w.Key, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: w.TaskID, Type: eventType, Payload: payload})
	return err
}

func scanWait(row rowScanner) (*Wait, error) {
	var (
		w                Wait
		until, createdAt string
	)
	err := row.Scan(&w.TaskID, &w.Kind, &w.Key, &until, &w.Reason, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan wait: %w", err)
	}
	if w.Until, err = parseTime(until); err != nil {
		return nil, fmt.Errorf("wait %s until: %w", w.Key, err)
	}
	if w.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("wait %s created_at: %w", w.Key, err)
	}
	return &w, nil
}
