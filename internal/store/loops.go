package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/column/hopper/internal/ids"
)

// LoopPhase is who reviews the task's work: the reviewer agent, or Ben.
type LoopPhase string

const (
	LoopPhaseAgent LoopPhase = "agent"
	LoopPhaseBen   LoopPhase = "ben"
)

// LoopParty is whose move it is in a review loop.
type LoopParty string

const (
	WaitingOnCoder    LoopParty = "coder"
	WaitingOnReviewer LoopParty = "reviewer"
	WaitingOnBen      LoopParty = "ben"
)

type LoopEventType string

const (
	LoopFeedback LoopEventType = "feedback"
	LoopApprove  LoopEventType = "approve"
	LoopReady    LoopEventType = "ready"
	LoopRereview LoopEventType = "rereview"
	// LoopRebase opens a loop that reviews what rebasing approved work onto
	// main changed in it.
	LoopRebase LoopEventType = "rebase"
	// LoopReset marks where a reset loop ended. The events before it are
	// history; the loop that follows starts again from round one.
	LoopReset LoopEventType = "reset"
)

const (
	EventLoopUpdated EventType = "loop.updated"
	// EventLoopReset records a loop removed so the task's next finished turn
	// starts a new one. Its payload is the loop as it was.
	EventLoopReset EventType = "loop.reset"
	// EventLoopVerdictBlocked records that a reviewer's turn was kept going
	// once for want of a verdict.
	EventLoopVerdictBlocked EventType = "loop.verdict_blocked"
)

// Loop is a task's review loop. WaitingOn is what makes a turn end mean one
// thing: the same hook means "send for re-review" or "raise Ben's next round"
// depending on it. Round is the round in progress, from 1; each verdict ends
// one. Extended counts the rounds Ben allowed past the cap.
type Loop struct {
	TaskID    string    `json:"task_id"`
	Round     int       `json:"round"`
	Phase     LoopPhase `json:"phase"`
	WaitingOn LoopParty `json:"waiting_on"`
	Extended  int       `json:"extended"`
	UpdatedAt time.Time `json:"updated_at"`
}

type LoopEvent struct {
	ID        string        `json:"id"`
	TaskID    string        `json:"task_id"`
	Round     int           `json:"round"`
	Type      LoopEventType `json:"type"`
	Body      string        `json:"body"`
	SessionID string        `json:"session_id,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
}

const (
	loopColumns      = `task_id, round, phase, waiting_on, extended, updated_at`
	loopEventColumns = `id, task_id, round, type, body, session_id, created_at`
)

func (s *Store) GetLoop(ctx context.Context, taskID string) (*Loop, error) {
	return getLoop(ctx, s.db, taskID)
}

func (tx Tx) GetLoop(ctx context.Context, taskID string) (*Loop, error) {
	return getLoop(ctx, tx.tx, taskID)
}

// SaveLoop writes the task's loop, creating it the first time.
func (tx Tx) SaveLoop(ctx context.Context, l *Loop) error {
	switch {
	case l.TaskID == "":
		return errors.New("save loop: missing task ID")
	case l.Phase != LoopPhaseAgent && l.Phase != LoopPhaseBen:
		return fmt.Errorf("save loop for %s: unknown phase %q", l.TaskID, l.Phase)
	case l.WaitingOn != WaitingOnCoder && l.WaitingOn != WaitingOnReviewer && l.WaitingOn != WaitingOnBen:
		return fmt.Errorf("save loop for %s: unknown party %q", l.TaskID, l.WaitingOn)
	}
	if _, err := getTask(ctx, tx.tx, l.TaskID); err != nil {
		return fmt.Errorf("save loop: %w", err)
	}
	l.UpdatedAt = storedTime(tx.now)
	_, err := tx.tx.ExecContext(ctx, `
INSERT INTO loop (`+loopColumns+`)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (task_id) DO UPDATE SET
    round = excluded.round,
    phase = excluded.phase,
    waiting_on = excluded.waiting_on,
    extended = excluded.extended,
    updated_at = excluded.updated_at`,
		l.TaskID, l.Round, l.Phase, l.WaitingOn, l.Extended, formatTime(l.UpdatedAt))
	if err != nil {
		return fmt.Errorf("save loop for %s: %w", l.TaskID, err)
	}
	return appendJSONEvent(ctx, tx.tx, tx.now, l.TaskID, EventLoopUpdated, l)
}

// ResetLoop removes the task's loop, so its next finished coding turn starts
// a new agent review from round one. The loop's events are kept as history
// behind a reset event, which CurrentLoopEvents stops at.
func (tx Tx) ResetLoop(ctx context.Context, taskID string) error {
	l, err := getLoop(ctx, tx.tx, taskID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.tx.ExecContext(ctx, `DELETE FROM loop WHERE task_id = ?`, taskID); err != nil {
		return fmt.Errorf("reset loop for %s: %w", taskID, err)
	}
	_, err = tx.tx.ExecContext(ctx, `
INSERT INTO loop_event (`+loopEventColumns+`)
VALUES (?, ?, ?, ?, '', '', ?)`, ids.New(ids.Loop), taskID, l.Round, LoopReset, formatTime(storedTime(tx.now)))
	if err != nil {
		return fmt.Errorf("reset loop for %s: %w", taskID, err)
	}
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventLoopReset, l)
}

// LastLoopReset is when the task's loop was last reset, or zero if never.
func (s *Store) LastLoopReset(ctx context.Context, taskID string) (time.Time, error) {
	var at sql.NullString
	err := s.db.QueryRowContext(ctx, `
SELECT MAX(created_at)
FROM loop_event
WHERE
    task_id = ?
    AND type = ?`, taskID, LoopReset).Scan(&at)
	if err != nil {
		return time.Time{}, fmt.Errorf("last loop reset of %s: %w", taskID, err)
	}
	return parseTime(at.String)
}

// AddLoopEvent records what happened in the loop, with an event of type
// loop.<type>.
func (tx Tx) AddLoopEvent(ctx context.Context, e LoopEvent) (*LoopEvent, error) {
	switch e.Type {
	case LoopFeedback, LoopApprove, LoopReady, LoopRereview, LoopRebase:
	default:
		return nil, fmt.Errorf("add loop event for %s: unknown type %q", e.TaskID, e.Type)
	}
	e.ID = ids.New(ids.Loop)
	e.CreatedAt = storedTime(tx.now)
	_, err := tx.tx.ExecContext(ctx, `
INSERT INTO loop_event (`+loopEventColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?)`, e.ID, e.TaskID, e.Round, e.Type, e.Body, e.SessionID, formatTime(e.CreatedAt))
	if err != nil {
		return nil, fmt.Errorf("add loop event for %s: %w", e.TaskID, err)
	}
	if err := appendJSONEvent(ctx, tx.tx, tx.now, e.TaskID, EventType("loop."+string(e.Type)), &e); err != nil {
		return nil, err
	}
	return &e, nil
}

// ListLoopEvents returns the task's loop events, oldest first.
func (s *Store) ListLoopEvents(ctx context.Context, taskID string) ([]LoopEvent, error) {
	return listLoopEvents(ctx, s.db, taskID)
}

// CurrentLoopEvents returns the events of the task's current loop, oldest
// first: those after the last reset.
func (s *Store) CurrentLoopEvents(ctx context.Context, taskID string) ([]LoopEvent, error) {
	events, err := listLoopEvents(ctx, s.db, taskID)
	return afterReset(events), err
}

func (tx Tx) CurrentLoopEvents(ctx context.Context, taskID string) ([]LoopEvent, error) {
	events, err := listLoopEvents(ctx, tx.tx, taskID)
	return afterReset(events), err
}

func afterReset(events []LoopEvent) []LoopEvent {
	for i, e := range slices.Backward(events) {
		if e.Type == LoopReset {
			return events[i+1:]
		}
	}
	return events
}

type verdictBlock struct {
	SessionID string `json:"session_id"`
	Turn      int    `json:"turn"`
}

// MarkVerdictBlocked records that the reviewer's turn was kept going once
// for want of a verdict.
func (tx Tx) MarkVerdictBlocked(
	ctx context.Context,
	taskID, sessionID string,
	turn int,
) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventLoopVerdictBlocked, verdictBlock{SessionID: sessionID, Turn: turn})
}

// VerdictBlockedIn reports whether the reviewer's turn was already kept
// going once for want of a verdict.
func (tx Tx) VerdictBlockedIn(
	ctx context.Context,
	taskID, sessionID string,
	turn int,
) (bool, error) {
	var blocked bool
	err := tx.tx.QueryRowContext(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM event
    WHERE
        task_id = ?
        AND type = ?
        AND json_extract(payload, '$.session_id') = ?
        AND json_extract(payload, '$.turn') = ?
)`, taskID, EventLoopVerdictBlocked, sessionID, turn).Scan(&blocked)
	if err != nil {
		return false, fmt.Errorf("look for a blocked verdict in %s: %w", sessionID, err)
	}
	return blocked, nil
}

func getLoop(
	ctx context.Context,
	q querier,
	taskID string,
) (*Loop, error) {
	var (
		l         Loop
		updatedAt string
	)
	err := q.QueryRowContext(ctx, `
SELECT `+loopColumns+`
FROM loop
WHERE task_id = ?`, taskID).Scan(&l.TaskID, &l.Round, &l.Phase, &l.WaitingOn, &l.Extended, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("loop for %s: %w", taskID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read loop for %s: %w", taskID, err)
	}
	if l.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("loop for %s updated_at: %w", taskID, err)
	}
	return &l, nil
}

func listLoopEvents(
	ctx context.Context,
	q querier,
	taskID string,
) ([]LoopEvent, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+loopEventColumns+`
FROM loop_event
WHERE task_id = ?
ORDER BY created_at, rowid`, taskID)
	if err != nil {
		return nil, fmt.Errorf("query loop events for %s: %w", taskID, err)
	}
	defer rows.Close()

	var events []LoopEvent
	for rows.Next() {
		var (
			e         LoopEvent
			createdAt string
		)
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Round, &e.Type, &e.Body, &e.SessionID, &createdAt); err != nil {
			return nil, fmt.Errorf("scan loop event: %w", err)
		}
		if e.CreatedAt, err = parseTime(createdAt); err != nil {
			return nil, fmt.Errorf("loop event %s created_at: %w", e.ID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read loop events for %s: %w", taskID, err)
	}
	return events, nil
}

func appendJSONEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	taskID string,
	eventType EventType,
	v any,
) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", eventType, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: taskID, Type: eventType, Payload: payload})
	return err
}
