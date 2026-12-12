package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/column/hopper/internal/brief"
)

const (
	EventBriefUpdated     EventType = "brief.updated"
	EventBriefStopBlocked EventType = "brief.stop_blocked"
	EventBriefStale       EventType = "brief.stale"
)

type Brief struct {
	TaskID string `json:"task_id"`
	Goal   string `json:"goal"`
	Status string `json:"status"`
	// Live is what a ticket has deployed, in Ben's words; Next its next
	// step, or a plan's.
	Live string `json:"live"`
	Next string `json:"next"`
	// Where and Decisions are a plan's: where it stands and its decisions
	// so far.
	Where     string           `json:"where"`
	Decisions []brief.Decision `json:"decisions"`
	Todo      []string         `json:"todo"`
	Done      []string         `json:"done"`
	SessionID string           `json:"session_id,omitempty"`
	Turn      int              `json:"turn"`
	Stale     bool             `json:"stale"`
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

const briefColumns = `task_id, goal, status, todo, done, session_id, turn, stale,
stop_blocked_session, stop_blocked_turn, updated_at, live, next, where_stands, decisions`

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
		var err error
		updated, err = updateBrief(ctx, tx, s.now(), taskID, eventType, update)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// UpdateBrief changes the task's brief in tx, creating it on its first write.
func (tx Tx) UpdateBrief(
	ctx context.Context,
	taskID string,
	eventType EventType,
	update func(*Brief) error,
) (*Brief, error) {
	return updateBrief(ctx, tx.tx, tx.now, taskID, eventType, update)
}

func updateBrief(
	ctx context.Context,
	tx *sql.Tx,
	now time.Time,
	taskID string,
	eventType EventType,
	update func(*Brief) error,
) (*Brief, error) {
	if _, err := getTask(ctx, tx, taskID); err != nil {
		return nil, fmt.Errorf("update brief: %w", err)
	}
	b, err := getBrief(ctx, tx, taskID)
	if errors.Is(err, ErrNotFound) {
		b = &Brief{TaskID: taskID}
	} else if err != nil {
		return nil, err
	}
	if err := update(b); err != nil {
		return nil, err
	}
	if b.TaskID != taskID {
		return nil, fmt.Errorf("update brief %s: the task ID cannot change", taskID)
	}
	b.UpdatedAt = storedTime(b.UpdatedAt)
	values, err := briefValues(b)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO brief (`+briefColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (task_id) DO UPDATE SET
    goal = excluded.goal,
    status = excluded.status,
    todo = excluded.todo,
    done = excluded.done,
    session_id = excluded.session_id,
    turn = excluded.turn,
    stale = excluded.stale,
    stop_blocked_session = excluded.stop_blocked_session,
    stop_blocked_turn = excluded.stop_blocked_turn,
    updated_at = excluded.updated_at,
    live = excluded.live,
    next = excluded.next,
    where_stands = excluded.where_stands,
    decisions = excluded.decisions`, values...)
	if err != nil {
		return nil, fmt.Errorf("write brief %s: %w", taskID, err)
	}
	if err := appendBriefEvent(ctx, tx, now, eventType, b); err != nil {
		return nil, err
	}
	return b, nil
}

func getBrief(
	ctx context.Context,
	q querier,
	taskID string,
) (*Brief, error) {
	var (
		b          Brief
		todo, done string
		updatedAt  string
		decisions  string
	)
	err := q.QueryRowContext(ctx, `
SELECT `+briefColumns+`
FROM brief
WHERE task_id = ?`, taskID).Scan(
		&b.TaskID, &b.Goal, &b.Status, &todo, &done, &b.SessionID, &b.Turn, &b.Stale,
		&b.StopBlockedSession, &b.StopBlockedTurn, &updatedAt,
		&b.Live, &b.Next, &b.Where, &decisions,
	)
	if errors.Is(err, sql.ErrNoRows) {
		// A task whose agent added todos before writing a goal has a brief
		// of just its todos.
		open, finished, ok, listErr := briefLists(ctx, q, taskID)
		if listErr != nil {
			return nil, listErr
		}
		if ok {
			return &Brief{TaskID: taskID, Todo: open, Done: finished}, nil
		}
		return nil, fmt.Errorf("brief for task %s: %w", taskID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("scan brief: %w", err)
	}
	for _, list := range []struct {
		raw  string
		dest any
	}{{todo, &b.Todo}, {done, &b.Done}, {decisions, &b.Decisions}} {
		if err := json.Unmarshal([]byte(list.raw), list.dest); err != nil {
			return nil, fmt.Errorf("decode brief for task %s: %w", taskID, err)
		}
	}
	if b.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("brief for task %s updated_at: %w", taskID, err)
	}
	open, finished, ok, err := briefLists(ctx, q, taskID)
	if err != nil {
		return nil, err
	}
	if ok {
		b.Todo, b.Done = open, finished
	}
	return &b, nil
}

func briefValues(b *Brief) ([]any, error) {
	lists := make([]string, 0, 2)
	for _, items := range [][]string{b.Todo, b.Done} {
		if items == nil {
			items = []string{}
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return nil, fmt.Errorf("encode brief for task %s: %w", b.TaskID, err)
		}
		lists = append(lists, string(raw))
	}
	decisions := b.Decisions
	if decisions == nil {
		decisions = []brief.Decision{}
	}
	rawDecisions, err := json.Marshal(decisions)
	if err != nil {
		return nil, fmt.Errorf("encode brief decisions for task %s: %w", b.TaskID, err)
	}
	return []any{
		b.TaskID, b.Goal, b.Status, lists[0], lists[1], b.SessionID, b.Turn, b.Stale,
		b.StopBlockedSession, b.StopBlockedTurn, formatTime(b.UpdatedAt),
		b.Live, b.Next, b.Where, string(rawDecisions),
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

// BriefChange is what has happened to a task since its brief was last
// written.
type BriefChange struct {
	// WrittenAt is when the brief was last written, zero when never.
	WrittenAt time.Time
	// Changed is whether an event of one of the given types came after.
	Changed bool
}

// ChangeSinceBrief looks for an event of one of types after the task's
// brief was last written. A brief never written has nothing after it. A
// request the daemon raised is not a change: it is made from the brief, or
// from an event that is one. Nor is a timer's event unless it is a wait's,
// the one kind that holds its owner.
func (s *Store) ChangeSinceBrief(
	ctx context.Context,
	taskID string,
	types ...EventType,
) (BriefChange, error) {
	var (
		seq int64
		at  string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT seq, at
FROM event
WHERE
    task_id = ?
    AND type = ?
ORDER BY seq DESC
LIMIT 1`, taskID, EventBriefUpdated).Scan(&seq, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return BriefChange{}, nil
	}
	if err != nil {
		return BriefChange{}, fmt.Errorf("find when the brief for task %s was written: %w", taskID, err)
	}
	var change BriefChange
	if change.WrittenAt, err = parseTime(at); err != nil {
		return BriefChange{}, fmt.Errorf("brief for task %s written at: %w", taskID, err)
	}
	if len(types) == 0 {
		return change, nil
	}
	args := []any{taskID, seq}
	for _, t := range types {
		args = append(args, t)
	}
	err = s.db.QueryRowContext(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM event
    WHERE
        task_id = ?
        AND seq > ?
        AND type IN (?`+strings.Repeat(", ?", len(types)-1)+`)
        AND NOT (
            type = ?
            AND json_extract(payload, '$.raised_by') = ?
        )
        AND NOT (
            type IN (?, ?, ?, ?)
            AND json_extract(payload, '$.kind') <> ?
        )
)`, append(args, EventRequestRaised, RaisedByDaemon,
		EventTimerCreated, EventTimerFired, EventTimerCancelled, EventTimerUpdated, TimerWait)...).Scan(&change.Changed)
	if err != nil {
		return BriefChange{}, fmt.Errorf("look for changes to task %s since its brief: %w", taskID, err)
	}
	return change, nil
}
