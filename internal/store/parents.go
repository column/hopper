package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/column/hopper/internal/ids"
)

type ParentKind string

const (
	ParentIssue   ParentKind = "issue"
	ParentProject ParentKind = "project"
)

const (
	EventParentTracked   EventType = "parent.tracked"
	EventParentUntracked EventType = "parent.untracked"
	EventParentUpdated   EventType = "parent.updated"
)

// Parent is a Linear issue or project Ben tracks: ingest makes tasks of its
// Todo tickets. Untracking keeps the row, so its tasks keep their group.
type Parent struct {
	ID            string     `json:"id"`
	LinearID      string     `json:"linear_id"`
	Ticket        string     `json:"ticket,omitempty"`
	Title         string     `json:"title"`
	Kind          ParentKind `json:"kind"`
	CommentCursor string     `json:"comment_cursor,omitempty"`
	// Repo is where its tickets' tasks run unless a ticket's repo:<name>
	// label says otherwise; empty is the config's default_repo.
	Repo        string    `json:"repo,omitempty"`
	TrackedAt   time.Time `json:"tracked_at"`
	UntrackedAt time.Time `json:"untracked_at,omitzero"`
}

func (p *Parent) Tracked() bool {
	return p.UntrackedAt.IsZero()
}

type ParentFilter struct {
	IncludeUntracked bool
}

const parentColumns = `id, linear_id, ticket, title, kind, comment_cursor, repo, tracked_at, untracked_at`

// TrackParent tracks p. A parent tracked before under the same Linear ID is
// tracked again, keeping its ID and its tasks; one tracked now is returned as
// it is.
func (s *Store) TrackParent(ctx context.Context, p Parent) (*Parent, error) {
	if p.Kind != ParentIssue && p.Kind != ParentProject {
		return nil, fmt.Errorf("track parent: unknown kind %q", p.Kind)
	}
	if p.LinearID == "" {
		return nil, errors.New("track parent: missing linear_id")
	}
	var tracked *Parent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		existing, err := scanParent(tx.QueryRowContext(ctx, `
SELECT `+parentColumns+`
FROM parent
WHERE linear_id = ?
ORDER BY tracked_at DESC
LIMIT 1`, p.LinearID))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			p.ID = ids.New(ids.Parent)
			p.TrackedAt = storedTime(now)
			p.UntrackedAt = time.Time{}
			if err := writeParent(ctx, tx, &p, true); err != nil {
				return err
			}
			tracked = &p
		case err != nil:
			return err
		case existing.Tracked():
			tracked = existing
			return nil
		default:
			existing.Ticket, existing.Title = p.Ticket, p.Title
			existing.Repo = cmp.Or(p.Repo, existing.Repo)
			existing.TrackedAt = storedTime(now)
			existing.UntrackedAt = time.Time{}
			if err := writeParent(ctx, tx, existing, false); err != nil {
				return err
			}
			tracked = existing
		}
		return appendParentEvent(ctx, tx, now, EventParentTracked, tracked)
	})
	if err != nil {
		return nil, err
	}
	return tracked, nil
}

func (s *Store) GetParent(ctx context.Context, id string) (*Parent, error) {
	p, err := scanParent(s.db.QueryRowContext(ctx, `
SELECT `+parentColumns+`
FROM parent
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("parent %s: %w", id, ErrNotFound)
	}
	return p, err
}

// ListParents lists parents oldest first.
func (s *Store) ListParents(ctx context.Context, filter ParentFilter) ([]Parent, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+parentColumns+`
FROM parent
WHERE ? OR untracked_at = ''
ORDER BY tracked_at, rowid`, filter.IncludeUntracked)
	if err != nil {
		return nil, fmt.Errorf("query parents: %w", err)
	}
	defer rows.Close()

	var parents []Parent
	for rows.Next() {
		p, err := scanParent(rows)
		if err != nil {
			return nil, err
		}
		parents = append(parents, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read parents: %w", err)
	}
	return parents, nil
}

func (s *Store) UpdateParent(
	ctx context.Context,
	id string,
	eventType EventType,
	update func(*Parent) error,
) (*Parent, error) {
	var updated *Parent
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = updateParent(ctx, tx, s.now(), id, eventType, update)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func updateParent(
	ctx context.Context,
	tx *sql.Tx,
	now time.Time,
	id string,
	eventType EventType,
	update func(*Parent) error,
) (*Parent, error) {
	p, err := scanParent(tx.QueryRowContext(ctx, `
SELECT `+parentColumns+`
FROM parent
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("parent %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if err := update(p); err != nil {
		return nil, err
	}
	if p.ID != id {
		return nil, fmt.Errorf("update parent %s: the ID cannot change", id)
	}
	p.TrackedAt, p.UntrackedAt = storedTime(p.TrackedAt), storedTime(p.UntrackedAt)
	if err := writeParent(ctx, tx, p, false); err != nil {
		return nil, err
	}
	return p, appendParentEvent(ctx, tx, now, eventType, p)
}

// UpdateParent changes a parent in tx.
func (tx Tx) UpdateParent(
	ctx context.Context,
	id string,
	eventType EventType,
	update func(*Parent) error,
) (*Parent, error) {
	return updateParent(ctx, tx.tx, tx.now, id, eventType, update)
}

func writeParent(
	ctx context.Context,
	tx *sql.Tx,
	p *Parent,
	insert bool,
) error {
	values := []any{p.ID, p.LinearID, p.Ticket, p.Title, p.Kind, p.CommentCursor, p.Repo, formatTime(p.TrackedAt), formatTime(p.UntrackedAt)}
	var err error
	if insert {
		_, err = tx.ExecContext(ctx, `
INSERT INTO parent (`+parentColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, values...)
	} else {
		_, err = tx.ExecContext(ctx, `
UPDATE parent
SET
    linear_id = ?,
    ticket = ?,
    title = ?,
    kind = ?,
    comment_cursor = ?,
    repo = ?,
    tracked_at = ?,
    untracked_at = ?
WHERE id = ?`, append(values[1:], p.ID)...)
	}
	if err != nil {
		return fmt.Errorf("write parent %s: %w", p.ID, err)
	}
	return nil
}

func appendParentEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	p *Parent,
) error {
	payload, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode parent %s: %w", p.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{Type: eventType, Payload: payload})
	return err
}

func scanParent(row rowScanner) (*Parent, error) {
	var (
		p                  Parent
		tracked, untracked string
	)
	err := row.Scan(&p.ID, &p.LinearID, &p.Ticket, &p.Title, &p.Kind, &p.CommentCursor, &p.Repo, &tracked, &untracked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan parent: %w", err)
	}
	if p.TrackedAt, err = parseTime(tracked); err != nil {
		return nil, fmt.Errorf("parent %s tracked_at: %w", p.ID, err)
	}
	if p.UntrackedAt, err = parseTime(untracked); err != nil {
		return nil, fmt.Errorf("parent %s untracked_at: %w", p.ID, err)
	}
	return &p, nil
}
