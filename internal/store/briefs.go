package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	EventBriefUpdated     EventType = "brief.updated"
	EventBriefStopBlocked EventType = "brief.stop_blocked"
	EventBriefStale       EventType = "brief.stale"
)

type Brief struct {
	TaskID    string   `json:"task_id"`
	Goal      string   `json:"goal"`
	Status    string   `json:"status"`
	Done      []string `json:"done"`
	Next      []string `json:"next"`
	Decided   []string `json:"decided"`
	SessionID string   `json:"session_id,omitempty"`
	Turn      int      `json:"turn"`
	Stale     bool     `json:"stale"`
	// The session turn whose end was blocked because the brief was not rewritten.
	StopBlockedSession string    `json:"stop_blocked_session,omitempty"`
	StopBlockedTurn    int       `json:"stop_blocked_turn,omitempty"`
	UpdatedAt          time.Time `json:"updated_at,omitzero"`
}

func (b *Brief) WrittenIn(sessionID string, turn int) bool {
	return b.SessionID == sessionID && b.Turn == turn && !b.UpdatedAt.IsZero()
}

func (b *Brief) StopBlockedIn(sessionID string, turn int) bool {
	return b.StopBlockedSession == sessionID && b.StopBlockedTurn == turn
}

const briefColumns = `task_id, goal, status, done, next, decided, session_id, turn, stale,
stop_blocked_session, stop_blocked_turn, updated_at`

func (s *Store) GetBrief(ctx context.Context, taskID string) (*Brief, error) {
	return getBrief(ctx, s.db, taskID)
}

// UpdateBrief creates the task's brief on its first write.
func (s *Store) UpdateBrief(
	ctx context.Context,
	taskID string,
	eventType EventType,
	update func(*Brief) error,
) (*Brief, error) {
	var updated *Brief
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := getTask(ctx, tx, taskID); err != nil {
			return fmt.Errorf("update brief: %w", err)
		}
		b, err := getBrief(ctx, tx, taskID)
		if errors.Is(err, ErrNotFound) {
			b = &Brief{TaskID: taskID}
		} else if err != nil {
			return err
		}
		if err := update(b); err != nil {
			return err
		}
		if b.TaskID != taskID {
			return fmt.Errorf("update brief %s: the task ID cannot change", taskID)
		}
		b.UpdatedAt = storedTime(b.UpdatedAt)
		values, err := briefValues(b)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO brief (`+briefColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (task_id) DO UPDATE SET
    goal = excluded.goal,
    status = excluded.status,
    done = excluded.done,
    next = excluded.next,
    decided = excluded.decided,
    session_id = excluded.session_id,
    turn = excluded.turn,
    stale = excluded.stale,
    stop_blocked_session = excluded.stop_blocked_session,
    stop_blocked_turn = excluded.stop_blocked_turn,
    updated_at = excluded.updated_at`, values...)
		if err != nil {
			return fmt.Errorf("write brief %s: %w", taskID, err)
		}
		updated = b
		return appendBriefEvent(ctx, tx, s.now(), eventType, b)
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func getBrief(
	ctx context.Context,
	q querier,
	taskID string,
) (*Brief, error) {
	var (
		b                   Brief
		done, next, decided string
		updatedAt           string
	)
	err := q.QueryRowContext(ctx, `
SELECT `+briefColumns+`
FROM brief
WHERE task_id = ?`, taskID).Scan(
		&b.TaskID, &b.Goal, &b.Status, &done, &next, &decided, &b.SessionID, &b.Turn, &b.Stale,
		&b.StopBlockedSession, &b.StopBlockedTurn, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("brief for task %s: %w", taskID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("scan brief: %w", err)
	}
	for _, list := range []struct {
		raw  string
		dest *[]string
	}{{done, &b.Done}, {next, &b.Next}, {decided, &b.Decided}} {
		if err := json.Unmarshal([]byte(list.raw), list.dest); err != nil {
			return nil, fmt.Errorf("decode brief for task %s: %w", taskID, err)
		}
	}
	if b.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("brief for task %s updated_at: %w", taskID, err)
	}
	return &b, nil
}

func briefValues(b *Brief) ([]any, error) {
	lists := make([]string, 0, 3)
	for _, items := range [][]string{b.Done, b.Next, b.Decided} {
		if items == nil {
			items = []string{}
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return nil, fmt.Errorf("encode brief for task %s: %w", b.TaskID, err)
		}
		lists = append(lists, string(raw))
	}
	return []any{
		b.TaskID, b.Goal, b.Status, lists[0], lists[1], lists[2], b.SessionID, b.Turn, b.Stale,
		b.StopBlockedSession, b.StopBlockedTurn, formatTime(b.UpdatedAt),
	}, nil
}

func appendBriefEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	b *Brief,
) error {
	payload, err := json.Marshal(b)
	if err != nil {
		return fmt.Errorf("encode brief for task %s: %w", b.TaskID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: b.TaskID, Type: eventType, Payload: payload})
	return err
}
