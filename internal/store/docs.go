package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/column/hopper/internal/ids"
)

type DocKind string

const (
	DocMarkdown DocKind = "markdown"
	DocImage    DocKind = "image"
	DocDiff     DocKind = "diff"
)

const (
	EventDocAdded  EventType = "doc.added"
	EventDocHidden EventType = "doc.hidden"
	EventDocShown  EventType = "doc.shown"
)

// ServedType is what a doc's file is served as. Only the image types hopper
// show accepts are served as images; anything else is plain text, which the
// page renders without markup.
func ServedType(kind DocKind, data []byte) string {
	if kind == DocImage {
		switch ct := http.DetectContentType(data); ct {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			return ct
		}
	}
	return "text/plain; charset=utf-8"
}

// Doc is a file the daemon keeps for a task under <home>/docs/<task>/. A diff
// is a snapshot, so what Ben comments on does not move. Round is the review
// round it was taken for; 0 is one taken on request.
type Doc struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	Kind      DocKind   `json:"kind"`
	Title     string    `json:"title"`
	Path      string    `json:"path"`
	Round     int       `json:"round"`
	CreatedAt time.Time `json:"created_at"`
	// HiddenAt is when Ben or an agent put the doc away; the page lists it
	// only when asked, and it no longer counts toward what a task shows.
	HiddenAt time.Time `json:"hidden_at,omitzero"`
}

const docColumns = `id, task_id, kind, title, path, round, created_at, hidden_at`

// NewDocID is the ID a doc's file is named after before the row exists.
func NewDocID() string { return ids.New(ids.Doc) }

// CreateDoc records d. An empty ID gets a new one.
func (tx Tx) CreateDoc(ctx context.Context, d Doc) (*Doc, error) {
	switch {
	case d.TaskID == "":
		return nil, errors.New("create doc: missing task ID")
	case d.Path == "":
		return nil, fmt.Errorf("create doc for %s: missing path", d.TaskID)
	case d.Kind != DocMarkdown && d.Kind != DocImage && d.Kind != DocDiff:
		return nil, fmt.Errorf("create doc for %s: unknown kind %q", d.TaskID, d.Kind)
	}
	if d.ID == "" {
		d.ID = NewDocID()
	}
	d.CreatedAt = storedTime(tx.now)
	_, err := tx.tx.ExecContext(ctx, `
INSERT INTO doc (`+docColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, '')`, d.ID, d.TaskID, d.Kind, d.Title, d.Path, d.Round, formatTime(d.CreatedAt))
	if err != nil {
		return nil, fmt.Errorf("create doc for %s: %w", d.TaskID, err)
	}
	if err := appendJSONEvent(ctx, tx.tx, tx.now, d.TaskID, EventDocAdded, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Store) GetDoc(ctx context.Context, id string) (*Doc, error) {
	return getDoc(ctx, s.db, id)
}

func getDoc(ctx context.Context, q querier, id string) (*Doc, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+docColumns+`
FROM doc
WHERE id = ?`, id)
	d, err := scanDoc(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("doc %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read doc %s: %w", id, err)
	}
	return d, nil
}

// ListDocs returns the task's docs, oldest first.
func (s *Store) ListDocs(ctx context.Context, taskID string) ([]Doc, error) {
	return listDocs(ctx, s.db, taskID)
}

func (tx Tx) ListDocs(ctx context.Context, taskID string) ([]Doc, error) {
	return listDocs(ctx, tx.tx, taskID)
}

func (tx Tx) GetDoc(ctx context.Context, id string) (*Doc, error) {
	return getDoc(ctx, tx.tx, id)
}

func listDocs(ctx context.Context, q querier, taskID string) ([]Doc, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+docColumns+`
FROM doc
WHERE task_id = ?
ORDER BY created_at, rowid`, taskID)
	if err != nil {
		return nil, fmt.Errorf("query docs for %s: %w", taskID, err)
	}
	defer rows.Close()

	docs := []Doc{}
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, fmt.Errorf("scan doc: %w", err)
		}
		docs = append(docs, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read docs for %s: %w", taskID, err)
	}
	return docs, nil
}

func scanDoc(row rowScanner) (*Doc, error) {
	var (
		d         Doc
		createdAt string
		hiddenAt  string
	)
	if err := row.Scan(&d.ID, &d.TaskID, &d.Kind, &d.Title, &d.Path, &d.Round, &createdAt, &hiddenAt); err != nil {
		return nil, err
	}
	var err error
	if d.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("doc %s created_at: %w", d.ID, err)
	}
	if d.HiddenAt, err = parseTime(hiddenAt); err != nil {
		return nil, fmt.Errorf("doc %s hidden_at: %w", d.ID, err)
	}
	return &d, nil
}

// SetDocHidden hides the doc or shows it again, with its event. Hiding a doc
// already hidden, or showing one already shown, changes nothing.
func (tx Tx) SetDocHidden(ctx context.Context, id string, hidden bool) (*Doc, error) {
	d, err := getDoc(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	if hidden == !d.HiddenAt.IsZero() {
		return d, nil
	}
	event := EventDocShown
	d.HiddenAt = time.Time{}
	if hidden {
		event = EventDocHidden
		d.HiddenAt = storedTime(tx.now)
	}
	if _, err := tx.tx.ExecContext(ctx, `
UPDATE doc
SET hidden_at = ?
WHERE id = ?`, formatTime(d.HiddenAt), id); err != nil {
		return nil, fmt.Errorf("hide doc %s: %w", id, err)
	}
	if err := appendJSONEvent(ctx, tx.tx, tx.now, d.TaskID, event, d); err != nil {
		return nil, err
	}
	return d, nil
}
