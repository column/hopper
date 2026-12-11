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
// such as a check a week after a deploy, and when hopper moves it to Todo.
type Later struct {
	ID string `json:"id"`
	// TaskID is the task that filed it.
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

const laterColumns = `id, task_id, ticket, title, url, parent_id, wake_at, state, note, created_at, updated_at`

// CreateLater records a filed ticket as waiting for its time.
func (s *Store) CreateLater(ctx context.Context, l Later) (*Later, error) {
	if l.TaskID == "" || l.Ticket == "" || l.Title == "" || l.ParentID == "" || l.WakeAt.IsZero() {
		return nil, errors.New("create later: missing task, ticket, title, parent or wake time")
	}
	var created *Later
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := getTask(ctx, tx, l.TaskID); err != nil {
			return fmt.Errorf("create later: %w", err)
		}
		now := s.now()
		l.ID = ids.New(ids.Later)
		l.State = LaterWaiting
		l.WakeAt = storedTime(l.WakeAt)
		l.CreatedAt = storedTime(now)
		l.UpdatedAt = l.CreatedAt
		_, err := tx.ExecContext(ctx, `
INSERT INTO later (`+laterColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			l.ID, l.TaskID, l.Ticket, l.Title, l.URL, l.ParentID, formatTime(l.WakeAt), l.State, l.Note,
			formatTime(l.CreatedAt), formatTime(l.UpdatedAt))
		if err != nil {
			return fmt.Errorf("insert later: %w", err)
		}
		created = &l
		return appendLaterEvent(ctx, tx, now, EventLaterFiled, &l)
	})
	return created, err
}

// EndLater moves a waiting later to state with note. It reports
// ErrLaterEnded when the later is no longer waiting.
func (s *Store) EndLater(ctx context.Context, id string, state LaterState, note string) (*Later, error) {
	var event EventType
	switch state {
	case LaterWoken:
		event = EventLaterWoken
	case LaterDropped:
		event = EventLaterDropped
	default:
		return nil, fmt.Errorf("end later %s: unknown state %q", id, state)
	}
	var ended *Later
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		l, err := getLater(ctx, tx, id)
		if err != nil {
			return err
		}
		if l.State != LaterWaiting {
			return fmt.Errorf("later %s is %s: %w", id, l.State, ErrLaterEnded)
		}
		now := s.now()
		l.State, l.Note, l.UpdatedAt = state, note, storedTime(now)
		if _, err := tx.ExecContext(ctx, `
UPDATE later SET state = ?, note = ?, updated_at = ? WHERE id = ?`,
			l.State, l.Note, formatTime(l.UpdatedAt), id); err != nil {
			return fmt.Errorf("update later %s: %w", id, err)
		}
		ended = l
		return appendLaterEvent(ctx, tx, now, event, l)
	})
	return ended, err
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
}

// ListLaters lists laters soonest to wake first.
func (s *Store) ListLaters(ctx context.Context, f LaterFilter) ([]Later, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+laterColumns+`
FROM later
WHERE (? = '' OR state = ?) AND (? = '' OR task_id = ?)
ORDER BY wake_at, rowid`, f.State, f.State, f.TaskID, f.TaskID)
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
	l, err := scanLater(q.QueryRowContext(ctx, `
SELECT `+laterColumns+`
FROM later
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("later %s: %w", id, ErrNotFound)
	}
	return l, err
}

func scanLater(row rowScanner) (*Later, error) {
	var (
		l                            Later
		wakeAt, createdAt, updatedAt string
	)
	if err := row.Scan(&l.ID, &l.TaskID, &l.Ticket, &l.Title, &l.URL, &l.ParentID, &wakeAt, &l.State, &l.Note, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, fmt.Errorf("scan later: %w", err)
	}
	for _, f := range []struct {
		name string
		s    string
		t    *time.Time
	}{{"wake_at", wakeAt, &l.WakeAt}, {"created_at", createdAt, &l.CreatedAt}, {"updated_at", updatedAt, &l.UpdatedAt}} {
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
