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

// NoteSource is where a note came from. Each producer adds its own.
type NoteSource string

const NoteLinear NoteSource = "linear"

type NoteState string

const (
	NoteNew       NoteState = "new"
	NoteSent      NoteState = "sent"
	NoteDismissed NoteState = "dismissed"
	// NoteNudged is a Linear comment the agent was told to read in its
	// ticket. It is kept so a comment is acted on once, however it is read.
	NoteNudged NoteState = "nudged"
	// NoteInfo is shown to Ben and asks nothing of him, such as a bot's
	// review that found nothing.
	NoteInfo NoteState = "info"
)

const (
	EventNoteCreated EventType = "note.created"
	EventNoteUpdated EventType = "note.updated"
)

// Note is something from outside hopper shown on a task, which reaches the
// agent only if Ben sends it. ExternalID is its ID at the source, so the same
// thing seen twice is one note.
type Note struct {
	ID         string     `json:"id"`
	TaskID     string     `json:"task_id"`
	Source     NoteSource `json:"source"`
	ExternalID string     `json:"external_id"`
	Author     string     `json:"author,omitempty"`
	Body       string     `json:"body"`
	URL        string     `json:"url,omitempty"`
	State      NoteState  `json:"state"`
	CreatedAt  time.Time  `json:"created_at"`
}

type NoteFilter struct {
	TaskID string
	State  NoteState
}

const noteColumns = `id, task_id, source, external_id, author, body, url, state, created_at`

// CreateNote records n in tx, as new unless its state says otherwise. A note
// already recorded from the same source and external ID is returned as it
// is, with created false.
func (tx Tx) CreateNote(ctx context.Context, n Note) (note *Note, created bool, err error) {
	switch {
	case n.TaskID == "":
		return nil, false, errors.New("create note: missing task ID")
	case n.Source == "" || n.ExternalID == "":
		return nil, false, errors.New("create note: missing source or external ID")
	}
	existing, err := scanNote(tx.tx.QueryRowContext(ctx, `
SELECT `+noteColumns+`
FROM note
WHERE source = ? AND external_id = ?`, n.Source, n.ExternalID))
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if _, err := getTask(ctx, tx.tx, n.TaskID); err != nil {
		return nil, false, fmt.Errorf("create note: %w", err)
	}
	n.ID = ids.New(ids.Note)
	if n.State == "" {
		n.State = NoteNew
	}
	n.CreatedAt = storedTime(tx.now)
	_, err = tx.tx.ExecContext(ctx, `
INSERT INTO note (`+noteColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, noteValues(&n)...)
	if err != nil {
		return nil, false, fmt.Errorf("insert note: %w", err)
	}
	if err := appendNoteEvent(ctx, tx.tx, tx.now, EventNoteCreated, &n); err != nil {
		return nil, false, err
	}
	return &n, true, nil
}

// UpdateNote changes a note in tx.
func (tx Tx) UpdateNote(ctx context.Context, id string, update func(*Note) error) (*Note, error) {
	n, err := getNote(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	if err := update(n); err != nil {
		return nil, err
	}
	if n.ID != id {
		return nil, fmt.Errorf("update note %s: the ID cannot change", id)
	}
	n.CreatedAt = storedTime(n.CreatedAt)
	values := noteValues(n)
	_, err = tx.tx.ExecContext(ctx, `
UPDATE note
SET
    task_id = ?,
    source = ?,
    external_id = ?,
    author = ?,
    body = ?,
    url = ?,
    state = ?,
    created_at = ?
WHERE id = ?`, append(values[1:], id)...)
	if err != nil {
		return nil, fmt.Errorf("update note %s: %w", id, err)
	}
	return n, appendNoteEvent(ctx, tx.tx, tx.now, EventNoteUpdated, n)
}

func (s *Store) GetNote(ctx context.Context, id string) (*Note, error) {
	return getNote(ctx, s.db, id)
}

// GetNoteByExternalID finds the note recorded for a thing at its source.
func (s *Store) GetNoteByExternalID(ctx context.Context, source NoteSource, externalID string) (*Note, error) {
	n, err := scanNote(s.db.QueryRowContext(ctx, `
SELECT `+noteColumns+`
FROM note
WHERE source = ? AND external_id = ?`, source, externalID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("note %s %s: %w", source, externalID, ErrNotFound)
	}
	return n, err
}

// ListNotes returns notes oldest first.
func (s *Store) ListNotes(ctx context.Context, filter NoteFilter) ([]Note, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+noteColumns+`
FROM note
WHERE
    (? = '' OR task_id = ?)
    AND (? = '' OR state = ?)
ORDER BY created_at, rowid`, filter.TaskID, filter.TaskID, filter.State, filter.State)
	if err != nil {
		return nil, fmt.Errorf("query notes: %w", err)
	}
	defer rows.Close()

	var notes []Note
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, *n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read notes: %w", err)
	}
	return notes, nil
}

func getNote(ctx context.Context, q querier, id string) (*Note, error) {
	n, err := scanNote(q.QueryRowContext(ctx, `
SELECT `+noteColumns+`
FROM note
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("note %s: %w", id, ErrNotFound)
	}
	return n, err
}

func scanNote(row rowScanner) (*Note, error) {
	var (
		n         Note
		createdAt string
	)
	err := row.Scan(&n.ID, &n.TaskID, &n.Source, &n.ExternalID, &n.Author, &n.Body, &n.URL, &n.State, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan note: %w", err)
	}
	if n.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("note %s created_at: %w", n.ID, err)
	}
	return &n, nil
}

func noteValues(n *Note) []any {
	return []any{n.ID, n.TaskID, n.Source, n.ExternalID, n.Author, n.Body, n.URL, n.State, formatTime(n.CreatedAt)}
}

func appendNoteEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	n *Note,
) error {
	payload, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("encode note %s: %w", n.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: n.TaskID, Type: eventType, Payload: payload})
	return err
}
