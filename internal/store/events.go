package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type EventType string

const (
	EventTaskCreated EventType = "task.created"
	EventTaskUpdated EventType = "task.updated"
)

type Event struct {
	Seq     int64           `json:"seq"`
	TaskID  string          `json:"task_id,omitempty"`
	Type    EventType       `json:"type"`
	Payload json.RawMessage `json:"payload"`
	At      time.Time       `json:"at"`
}

func (s *Store) AppendEvent(ctx context.Context, e Event) (*Event, error) {
	var appended *Event
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		appended, err = appendEvent(ctx, tx, s.now(), e)
		return err
	})
	if err != nil {
		return nil, err
	}
	return appended, nil
}

func (s *Store) EventsAfter(
	ctx context.Context,
	seq int64,
	limit int,
) ([]Event, error) {
	return s.eventsAfter(ctx, "", seq, limit)
}

func (s *Store) TaskEventsAfter(
	ctx context.Context,
	taskID string,
	seq int64,
	limit int,
) ([]Event, error) {
	if taskID == "" {
		return nil, errors.New("task events: missing task id")
	}
	return s.eventsAfter(ctx, taskID, seq, limit)
}

// LatestEvents returns the newest limit events, oldest first.
func (s *Store) LatestEvents(ctx context.Context, limit int) ([]Event, error) {
	return s.latestEvents(ctx, "", limit)
}

// LatestTaskEvents returns one task's newest limit events, oldest first.
func (s *Store) LatestTaskEvents(
	ctx context.Context,
	taskID string,
	limit int,
) ([]Event, error) {
	if taskID == "" {
		return nil, errors.New("latest task events: missing task id")
	}
	return s.latestEvents(ctx, taskID, limit)
}

func (s *Store) eventsAfter(
	ctx context.Context,
	taskID string,
	seq int64,
	limit int,
) ([]Event, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("events after %d: limit must be positive, got %d", seq, limit)
	}
	where, args := taskFilter(taskID, "seq > ?", seq)
	rows, err := s.db.QueryContext(ctx, `
SELECT
    seq,
    task_id,
    type,
    payload,
    at
FROM event
WHERE `+where+`
ORDER BY seq
LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("query events after %d: %w", seq, err)
	}
	events, err := scanEvents(rows)
	if err != nil {
		return nil, fmt.Errorf("read events after %d: %w", seq, err)
	}
	return events, nil
}

func (s *Store) latestEvents(
	ctx context.Context,
	taskID string,
	limit int,
) ([]Event, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("latest events: limit must be positive, got %d", limit)
	}
	where, args := taskFilter(taskID, "1 = 1")
	rows, err := s.db.QueryContext(ctx, `
SELECT
    seq,
    task_id,
    type,
    payload,
    at
FROM (
    SELECT
        seq,
        task_id,
        type,
        payload,
        at
    FROM event
    WHERE `+where+`
    ORDER BY seq DESC
    LIMIT ?
)
ORDER BY seq`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("query latest events: %w", err)
	}
	events, err := scanEvents(rows)
	if err != nil {
		return nil, fmt.Errorf("read latest events: %w", err)
	}
	return events, nil
}

// taskFilter adds the task condition as a separate clause rather than
// "? = ” OR task_id = ?", so SQLite can use the (task_id, seq) index.
func taskFilter(
	taskID, cond string,
	args ...any,
) (string, []any) {
	if taskID == "" {
		return cond, args
	}
	return cond + " AND task_id = ?", append(args, taskID)
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var (
			e       Event
			payload string
			at      string
		)
		if err := rows.Scan(&e.Seq, &e.TaskID, &e.Type, &payload, &at); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		e.Payload = json.RawMessage(payload)
		var err error
		if e.At, err = parseTime(at); err != nil {
			return nil, fmt.Errorf("event %d: %w", e.Seq, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func (s *Store) LastEventSeq(ctx context.Context) (int64, error) {
	var seq int64
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM event").Scan(&seq); err != nil {
		return 0, fmt.Errorf("read last event seq: %w", err)
	}
	return seq, nil
}

func appendEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	e Event,
) (*Event, error) {
	if e.Type == "" {
		return nil, errors.New("append event: missing type")
	}
	if len(e.Payload) == 0 {
		e.Payload = json.RawMessage("{}")
	}
	if !json.Valid(e.Payload) {
		return nil, fmt.Errorf("append event %s: payload is not valid JSON", e.Type)
	}
	e.At = storedTime(now)
	err := q.QueryRowContext(ctx, `
INSERT INTO event (task_id, type, payload, at)
VALUES (?, ?, ?, ?)
RETURNING seq`, e.TaskID, e.Type, string(e.Payload), formatTime(e.At)).Scan(&e.Seq)
	if err != nil {
		return nil, fmt.Errorf("append event %s: %w", e.Type, err)
	}
	return &e, nil
}

func appendTaskEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	t *Task,
) error {
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("encode task %s: %w", t.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: t.ID, Type: eventType, Payload: payload})
	return err
}
