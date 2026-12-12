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

const (
	EventLaterFiled   EventType = "later.filed"
	EventLaterWoken   EventType = "later.woken"
	EventLaterDropped EventType = "later.dropped"
)

type LaterState string

const (
	// LaterWaiting is a ticket in Backlog until its time.
	LaterWaiting LaterState = "waiting"
	// LaterWoken is a ticket hopper moved to Todo, or found already taken.
	LaterWoken LaterState = "woken"
	// LaterDropped is one Ben dropped; its ticket stays where it is.
	LaterDropped LaterState = "dropped"
)

// Later is a ticket a task filed in Backlog for work that cannot happen now,
// such as a check a week after a deploy. Its to_todo timer moves it to Todo;
// WakeAt is that timer's due time.
type Later struct {
	ID string `json:"id"`
	// TaskID is the task that filed it, and owns its timer.
	TaskID   string     `json:"task_id"`
	Ticket   string     `json:"ticket"`
	Title    string     `json:"title"`
	URL      string     `json:"url,omitempty"`
	ParentID string     `json:"parent_id"`
	WakeAt   time.Time  `json:"wake_at"`
	State    LaterState `json:"state"`
	// Note is how it ended: moved to Todo, already taken, or dropped.
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const laterColumns = `id, task_id, ticket, title, url, parent_id, state, note, created_at, updated_at`

// laterSelect reads a later with the due time of its ticket's newest to_todo
// timer of the task that filed it.
const laterSelect = `
SELECT
    l.id, l.task_id, l.ticket, l.title, l.url, l.parent_id, l.state, l.note, l.created_at, l.updated_at,
    (
        SELECT t.due_at
        FROM timer t
        WHERE
            t.owner_id = l.task_id
            AND t.kind = 'to_todo'
            AND json_extract(t.payload, '$.ticket') = l.ticket
        ORDER BY t.rowid DESC
        LIMIT 1
    ) AS wake_at
FROM later l`

// CreateLater records a filed ticket as waiting, with the to_todo timer that
// moves it to Todo at WakeAt.
func (s *Store) CreateLater(ctx context.Context, l Later) (*Later, error) {
	if l.TaskID == "" || l.Ticket == "" || l.Title == "" || l.ParentID == "" || l.WakeAt.IsZero() {
		return nil, errors.New("create later: missing task, ticket, title, parent or wake time")
	}
	var created *Later
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		task, err := getTask(ctx, tx, l.TaskID)
		if err != nil {
			return fmt.Errorf("create later: %w", err)
		}
		now := s.now()
		l.ID = ids.New(ids.Later)
		l.State = LaterWaiting
		l.CreatedAt = storedTime(now)
		l.UpdatedAt = l.CreatedAt
		if _, err := tx.ExecContext(ctx, `
INSERT INTO later (`+laterColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			l.ID, l.TaskID, l.Ticket, l.Title, l.URL, l.ParentID, l.State, l.Note,
			formatTime(l.CreatedAt), formatTime(l.UpdatedAt)); err != nil {
			return fmt.Errorf("insert later: %w", err)
		}
		payload, err := json.Marshal(TicketTimer{Ticket: l.Ticket})
		if err != nil {
			return fmt.Errorf("encode later timer: %w", err)
		}
		owner := TimerOwnerTask
		if task.Kind == TaskKindPlan {
			owner = TimerOwnerPlan
		}
		timer, err := createTimer(ctx, tx, now, Timer{
			OwnerKind: owner, OwnerID: l.TaskID, Kind: TimerToTodo, DueAt: l.WakeAt, Payload: payload, Reason: "Move " + l.Ticket + " to Todo",
		})
		if err != nil {
			return err
		}
		l.WakeAt = timer.DueAt
		created = &l
		return appendLaterEvent(ctx, tx, now, EventLaterFiled, &l)
	})
	return created, err
}

// EndLater moves a waiting later to state with note. It reports
// ErrLaterEnded when the later is no longer waiting. Its timer is the
// caller's to fire or cancel.
func (s *Store) EndLater(ctx context.Context, id string, state LaterState, note string) (*Later, error) {
	var ended *Later
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		ended, err = endLater(ctx, tx, s.now(), id, state, note)
		return err
	})
	return ended, err
}

// EndLater is Store.EndLater in tx.
func (tx Tx) EndLater(ctx context.Context, id string, state LaterState, note string) (*Later, error) {
	return endLater(ctx, tx.tx, tx.now, id, state, note)
}

func endLater(
	ctx context.Context,
	q querier,
	now time.Time,
	id string,
	state LaterState,
	note string,
) (*Later, error) {
	var event EventType
	switch state {
	case LaterWoken:
		event = EventLaterWoken
	case LaterDropped:
		event = EventLaterDropped
	default:
		return nil, fmt.Errorf("end later %s: unknown state %q", id, state)
	}
	l, err := getLater(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if l.State != LaterWaiting {
		return nil, fmt.Errorf("later %s is %s: %w", id, l.State, ErrLaterEnded)
	}
	l.State, l.Note, l.UpdatedAt = state, note, storedTime(now)
	if _, err := q.ExecContext(ctx, `
UPDATE later SET state = ?, note = ?, updated_at = ? WHERE id = ?`,
		l.State, l.Note, formatTime(l.UpdatedAt), id); err != nil {
		return nil, fmt.Errorf("update later %s: %w", id, err)
	}
	return l, appendLaterEvent(ctx, q, now, event, l)
}

// ErrLaterEnded is a later already woken or dropped.
var ErrLaterEnded = errors.New("later already ended")

func (s *Store) GetLater(ctx context.Context, id string) (*Later, error) {
	return getLater(ctx, s.db, id)
}

type LaterFilter struct {
	// State, when set, lists only laters in it.
	State LaterState
	// TaskID, when set, lists only the laters that task filed.
	TaskID string
	// Ticket, when set, lists only the laters of that ticket.
	Ticket string
}

// ListLaters lists laters soonest to wake first.
func (s *Store) ListLaters(ctx context.Context, f LaterFilter) ([]Later, error) {
	return listLaters(ctx, s.db, f)
}

// ListLaters is Store.ListLaters in tx.
func (tx Tx) ListLaters(ctx context.Context, f LaterFilter) ([]Later, error) {
	return listLaters(ctx, tx.tx, f)
}

func listLaters(ctx context.Context, q querier, f LaterFilter) ([]Later, error) {
	rows, err := q.QueryContext(ctx, laterSelect+`
WHERE
    (? = '' OR l.state = ?)
    AND (? = '' OR l.task_id = ?)
    AND (? = '' OR l.ticket = ?)
ORDER BY wake_at IS NULL, wake_at, l.rowid`, f.State, f.State, f.TaskID, f.TaskID, f.Ticket, f.Ticket)
	if err != nil {
		return nil, fmt.Errorf("query laters: %w", err)
	}
	defer rows.Close()
	laters := []Later{}
	for rows.Next() {
		l, err := scanLater(rows)
		if err != nil {
			return nil, err
		}
		laters = append(laters, *l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read laters: %w", err)
	}
	return laters, nil
}

func getLater(ctx context.Context, q querier, id string) (*Later, error) {
	l, err := scanLater(q.QueryRowContext(ctx, laterSelect+`
WHERE l.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("later %s: %w", id, ErrNotFound)
	}
	return l, err
}

func scanLater(row rowScanner) (*Later, error) {
	var (
		l                    Later
		createdAt, updatedAt string
		wakeAt               sql.NullString
	)
	if err := row.Scan(&l.ID, &l.TaskID, &l.Ticket, &l.Title, &l.URL, &l.ParentID, &l.State, &l.Note, &createdAt, &updatedAt, &wakeAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, fmt.Errorf("scan later: %w", err)
	}
	for _, f := range []struct {
		name string
		s    string
		t    *time.Time
	}{{"wake_at", wakeAt.String, &l.WakeAt}, {"created_at", createdAt, &l.CreatedAt}, {"updated_at", updatedAt, &l.UpdatedAt}} {
		t, err := parseTime(f.s)
		if err != nil {
			return nil, fmt.Errorf("later %s %s: %w", l.ID, f.name, err)
		}
		*f.t = t
	}
	return &l, nil
}

func appendLaterEvent(ctx context.Context, q querier, now time.Time, eventType EventType, l *Later) error {
	payload, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode later %s: %w", l.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: l.TaskID, Type: eventType, Payload: payload})
	return err
}
