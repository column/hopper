package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/column/hopper/internal/ids"
)

const (
	EventTimerCreated   EventType = "timer.created"
	EventTimerFired     EventType = "timer.fired"
	EventTimerCancelled EventType = "timer.cancelled"
	// EventTimerUpdated is a pending timer changed, such as given its due
	// time when the event it waited for happened.
	EventTimerUpdated EventType = "timer.updated"
)

// TimerOwnerKind is what a timer belongs to; its owner ID is that task's or
// plan's ID.
type TimerOwnerKind string

const (
	TimerOwnerTask TimerOwnerKind = "task"
	TimerOwnerPlan TimerOwnerKind = "plan"
)

// TimerKind says what firing a timer does.
type TimerKind string

const (
	// TimerWait wakes its task's main session with "Wait over" (hopper wait).
	TimerWait TimerKind = "wait"
	// TimerToTodo moves its payload's ticket from Backlog to Todo, where
	// ingest makes it a task: a later's, or a plan ticket's start_after.
	TimerToTodo TimerKind = "to_todo"
	// TimerPlanWake wakes a plan's agent for the suggestions its children
	// made since its last wake.
	TimerPlanWake TimerKind = "plan_wake"
	// TimerCheck sends its payload's check to the coder: it comes due at
	// an offset after the task's deploy.
	TimerCheck TimerKind = "check"
)

// TicketTimer is the payload of a to_todo timer. StartAfter is the plan
// file's start_after as written, so filing the plan again keeps the timer
// it made unless the text changed.
type TicketTimer struct {
	Ticket     string `json:"ticket"`
	StartAfter string `json:"start_after,omitempty"`
}

type TimerState string

const (
	TimerPending   TimerState = "pending"
	TimerFired     TimerState = "fired"
	TimerCancelled TimerState = "cancelled"
)

// Timer is something hopper does at a time: at DueAt, or AfterOffset after
// its owner's AfterEvent happens, which then sets DueAt.
type Timer struct {
	ID        string         `json:"id"`
	OwnerKind TimerOwnerKind `json:"owner_kind"`
	OwnerID   string         `json:"owner_id"`
	Kind      TimerKind      `json:"kind"`
	DueAt     time.Time      `json:"due_at,omitzero"`
	// AfterEvent, with no DueAt, is the event the timer waits for, such as
	// deploy.
	AfterEvent  string          `json:"after_event,omitempty"`
	AfterOffset time.Duration   `json:"after_offset,omitempty"`
	State       TimerState      `json:"state"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Reason      string          `json:"reason"`
	CreatedAt   time.Time       `json:"created_at"`
	FiredAt     time.Time       `json:"fired_at,omitzero"`
}

type TimerFilter struct {
	OwnerID string
	Kind    TimerKind
	State   TimerState
	// Ticket, when set, lists only timers whose payload names that ticket.
	Ticket string
	// DueBy, when set, lists only timers due at or before it.
	DueBy time.Time
}

const timerColumns = `id, owner_kind, owner_id, kind, due_at, after_event, after_offset, state, payload, reason, created_at, fired_at`

// CreateTimer records t as pending.
func (s *Store) CreateTimer(ctx context.Context, t Timer) (*Timer, error) {
	var created *Timer
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		created, err = createTimer(ctx, tx, s.now(), t)
		return err
	})
	return created, err
}

// CreateTimer is Store.CreateTimer in tx.
func (tx Tx) CreateTimer(ctx context.Context, t Timer) (*Timer, error) {
	return createTimer(ctx, tx.tx, tx.now, t)
}

func createTimer(ctx context.Context, q querier, now time.Time, t Timer) (*Timer, error) {
	switch {
	case t.OwnerID == "" || t.Kind == "":
		return nil, errors.New("create timer: missing owner or kind")
	case t.OwnerKind != TimerOwnerTask && t.OwnerKind != TimerOwnerPlan:
		return nil, fmt.Errorf("create timer: unknown owner kind %q", t.OwnerKind)
	case t.DueAt.IsZero() == (t.AfterEvent == ""):
		return nil, errors.New("create timer: give a due time or an event to wait for, not both")
	}
	if _, err := getTask(ctx, q, t.OwnerID); err != nil {
		return nil, fmt.Errorf("create timer: %w", err)
	}
	t.ID = ids.New(ids.Timer)
	t.State = TimerPending
	t.DueAt = storedTime(t.DueAt)
	t.CreatedAt = storedTime(now)
	t.FiredAt = time.Time{}
	if len(t.Payload) == 0 {
		t.Payload = json.RawMessage("{}")
	}
	_, err := q.ExecContext(ctx, `
INSERT INTO timer (`+timerColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.OwnerKind, t.OwnerID, t.Kind, nullTime(t.DueAt), nullString(t.AfterEvent), int64(t.AfterOffset/time.Second),
		t.State, string(t.Payload), t.Reason, formatTime(t.CreatedAt), nullTime(t.FiredAt))
	if err != nil {
		return nil, fmt.Errorf("insert %s timer of %s: %w", t.Kind, t.OwnerID, err)
	}
	return &t, appendTimerEvent(ctx, q, now, EventTimerCreated, &t)
}

func (s *Store) GetTimer(ctx context.Context, id string) (*Timer, error) {
	return getTimer(ctx, s.db, id)
}

// ListTimers lists timers soonest due first, those with no due time last.
func (s *Store) ListTimers(ctx context.Context, f TimerFilter) ([]Timer, error) {
	return listTimers(ctx, s.db, f)
}

// ListTimers is Store.ListTimers in tx.
func (tx Tx) ListTimers(ctx context.Context, f TimerFilter) ([]Timer, error) {
	return listTimers(ctx, tx.tx, f)
}

// UpdateTimer changes timer id with fn in one transaction, appending the
// event for what changed: fired, cancelled or updated. Only a pending timer
// changes.
func (s *Store) UpdateTimer(ctx context.Context, id string, fn func(*Timer) error) (*Timer, error) {
	var updated *Timer
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = updateTimer(ctx, tx, s.now(), id, fn)
		return err
	})
	return updated, err
}

// UpdateTimer is Store.UpdateTimer in tx.
func (tx Tx) UpdateTimer(ctx context.Context, id string, fn func(*Timer) error) (*Timer, error) {
	return updateTimer(ctx, tx.tx, tx.now, id, fn)
}

// ErrTimerEnded is a timer already fired or cancelled.
var ErrTimerEnded = errors.New("timer already ended")

func updateTimer(
	ctx context.Context,
	q querier,
	now time.Time,
	id string,
	fn func(*Timer) error,
) (*Timer, error) {
	t, err := getTimer(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if t.State != TimerPending {
		return nil, fmt.Errorf("timer %s is %s: %w", id, t.State, ErrTimerEnded)
	}
	next := *t
	if err := fn(&next); err != nil {
		return nil, err
	}
	next.ID, next.OwnerKind, next.OwnerID, next.Kind, next.CreatedAt = t.ID, t.OwnerKind, t.OwnerID, t.Kind, t.CreatedAt
	next.DueAt = storedTime(next.DueAt)
	var event EventType
	switch next.State {
	case TimerFired:
		event = EventTimerFired
		if next.FiredAt.IsZero() {
			next.FiredAt = now
		}
	case TimerCancelled:
		event = EventTimerCancelled
	case TimerPending:
		event = EventTimerUpdated
	default:
		return nil, fmt.Errorf("update timer %s: unknown state %q", id, next.State)
	}
	next.FiredAt = storedTime(next.FiredAt)
	if len(next.Payload) == 0 {
		next.Payload = json.RawMessage("{}")
	}
	if _, err := q.ExecContext(ctx, `
UPDATE timer
SET
    due_at = ?,
    after_event = ?,
    after_offset = ?,
    state = ?,
    payload = ?,
    reason = ?,
    fired_at = ?
WHERE id = ?`,
		nullTime(next.DueAt), nullString(next.AfterEvent), int64(next.AfterOffset/time.Second), next.State,
		string(next.Payload), next.Reason, nullTime(next.FiredAt), id); err != nil {
		return nil, fmt.Errorf("update timer %s: %w", id, err)
	}
	return &next, appendTimerEvent(ctx, q, now, event, &next)
}

func getTimer(ctx context.Context, q querier, id string) (*Timer, error) {
	t, err := scanTimer(q.QueryRowContext(ctx, `
SELECT `+timerColumns+`
FROM timer
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("timer %s: %w", id, ErrNotFound)
	}
	return t, err
}

func listTimers(ctx context.Context, q querier, f TimerFilter) ([]Timer, error) {
	where, args := timerWhere(f)
	rows, err := q.QueryContext(ctx, `
SELECT `+timerColumns+`
FROM timer
WHERE `+where+`
ORDER BY due_at IS NULL, due_at, rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("query timers: %w", err)
	}
	defer rows.Close()
	var timers []Timer
	for rows.Next() {
		t, err := scanTimer(rows)
		if err != nil {
			return nil, err
		}
		timers = append(timers, *t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read timers: %w", err)
	}
	return timers, nil
}

// timerWhere has a predicate for each filter given and none for the rest, so
// the due poll can use timer_due and an owner's lookup timer_owner.
func timerWhere(f TimerFilter) (string, []any) {
	var (
		preds []string
		args  []any
	)
	for _, p := range []struct {
		pred  string
		value string
	}{
		{"owner_id = ?", f.OwnerID},
		{"kind = ?", string(f.Kind)},
		{"state = ?", string(f.State)},
		{"json_extract(payload, '$.ticket') = ?", f.Ticket},
		{"due_at <= ?", formatTime(f.DueBy)},
	} {
		if p.value != "" {
			preds = append(preds, p.pred)
			args = append(args, p.value)
		}
	}
	if len(preds) == 0 {
		return "1 = 1", nil
	}
	return strings.Join(preds, "\n    AND "), args
}

func scanTimer(row rowScanner) (*Timer, error) {
	var (
		t                          Timer
		dueAt, afterEvent, firedAt sql.NullString
		offset                     int64
		payload, createdAt         string
	)
	err := row.Scan(&t.ID, &t.OwnerKind, &t.OwnerID, &t.Kind, &dueAt, &afterEvent, &offset, &t.State, &payload, &t.Reason, &createdAt, &firedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan timer: %w", err)
	}
	t.AfterEvent = afterEvent.String
	t.AfterOffset = time.Duration(offset) * time.Second
	t.Payload = json.RawMessage(payload)
	for _, f := range []struct {
		name string
		s    string
		t    *time.Time
	}{{"due_at", dueAt.String, &t.DueAt}, {"created_at", createdAt, &t.CreatedAt}, {"fired_at", firedAt.String, &t.FiredAt}} {
		at, err := parseTime(f.s)
		if err != nil {
			return nil, fmt.Errorf("timer %s %s: %w", t.ID, f.name, err)
		}
		*f.t = at
	}
	return &t, nil
}

func appendTimerEvent(ctx context.Context, q querier, now time.Time, eventType EventType, t *Timer) error {
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("encode timer %s: %w", t.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: t.OwnerID, Type: eventType, Payload: payload})
	return err
}

func nullTime(t time.Time) sql.NullString {
	return nullString(formatTime(t))
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}
