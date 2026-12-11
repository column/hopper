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

// CommentState is where a comment is: Ben's draft, being pasted into an
// agent's session, sent to the coder, answered by a reply of the coder's
// since, or a thread Ben resolved. The coder's replies are sent when written.
type CommentState string

const (
	CommentDraft    CommentState = "draft"
	CommentSending  CommentState = "sending"
	CommentSent     CommentState = "sent"
	CommentAnswered CommentState = "answered"
	CommentResolved CommentState = "resolved"
)

type CommentAuthor string

const (
	AuthorBen   CommentAuthor = "ben"
	AuthorCoder CommentAuthor = "coder"
)

const (
	EventCommentCreated EventType = "comment.created"
	EventCommentUpdated EventType = "comment.updated"
	EventCommentDeleted EventType = "comment.deleted"
)

// Anchor is the lines a thread is on: From to To of the doc, or of File on
// Side ("old" or "new") of a diff. Replies have none.
type Anchor struct {
	File string `json:"file,omitempty"`
	Side string `json:"side,omitempty"`
	From int    `json:"from,omitempty"`
	To   int    `json:"to,omitempty"`
}

// Comment is one comment in a thread on a doc. The first comment of a thread
// is Ben's and carries the anchor and quote; its ID is the thread's ID. Round
// is the round of Ben's review the thread was made in.
type Comment struct {
	ID        string        `json:"id"`
	TaskID    string        `json:"task_id"`
	DocID     string        `json:"doc_id"`
	ThreadID  string        `json:"thread_id"`
	Anchor    Anchor        `json:"anchor"`
	Quote     string        `json:"quote"`
	Body      string        `json:"body"`
	Author    CommentAuthor `json:"author"`
	State     CommentState  `json:"state"`
	Round     int           `json:"round"`
	CreatedAt time.Time     `json:"created_at"`
}

// Root reports whether c starts its thread.
func (c Comment) Root() bool { return c.ID == c.ThreadID }

const commentColumns = `id, task_id, doc_id, thread_id, anchor, quote, body, author, state, round, created_at`

// CreateComment records c. An empty ID gets a new one, and an empty thread ID
// makes c the start of its own thread.
func (tx Tx) CreateComment(ctx context.Context, c Comment) (*Comment, error) {
	switch {
	case c.TaskID == "":
		return nil, errors.New("create comment: missing task ID")
	case c.DocID == "":
		return nil, fmt.Errorf("create comment for %s: missing doc ID", c.TaskID)
	case strings.TrimSpace(c.Body) == "":
		return nil, fmt.Errorf("create comment for %s: empty body", c.TaskID)
	case c.Author != AuthorBen && c.Author != AuthorCoder:
		return nil, fmt.Errorf("create comment for %s: unknown author %q", c.TaskID, c.Author)
	case c.State != CommentDraft && c.State != CommentSent:
		return nil, fmt.Errorf("create comment for %s: a new comment is a draft or sent, not %q", c.TaskID, c.State)
	}
	if c.ID == "" {
		c.ID = ids.New(ids.Comment)
	}
	if c.ThreadID == "" {
		c.ThreadID = c.ID
	}
	anchor, err := json.Marshal(c.Anchor)
	if err != nil {
		return nil, fmt.Errorf("encode anchor: %w", err)
	}
	c.CreatedAt = storedTime(tx.now)
	_, err = tx.tx.ExecContext(ctx, `
INSERT INTO comment (`+commentColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TaskID, c.DocID, c.ThreadID, string(anchor), c.Quote, c.Body, c.Author, c.State, c.Round, formatTime(c.CreatedAt))
	if err != nil {
		return nil, fmt.Errorf("create comment for %s: %w", c.TaskID, err)
	}
	if err := appendJSONEvent(ctx, tx.tx, tx.now, c.TaskID, EventCommentCreated, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateComment changes a comment's body, state or round.
func (tx Tx) UpdateComment(
	ctx context.Context,
	id string,
	update func(*Comment) error,
) (*Comment, error) {
	c, err := getComment(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	if err := update(c); err != nil {
		return nil, err
	}
	_, err = tx.tx.ExecContext(ctx, `
UPDATE comment
SET body = ?, state = ?, round = ?
WHERE id = ?`, c.Body, c.State, c.Round, id)
	if err != nil {
		return nil, fmt.Errorf("update comment %s: %w", id, err)
	}
	if err := appendJSONEvent(ctx, tx.tx, tx.now, c.TaskID, EventCommentUpdated, c); err != nil {
		return nil, err
	}
	return c, nil
}

// DeleteComment removes a comment; its event keeps what it was.
func (tx Tx) DeleteComment(ctx context.Context, id string) (*Comment, error) {
	c, err := getComment(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	if _, err := tx.tx.ExecContext(ctx, `DELETE FROM comment WHERE id = ?`, id); err != nil {
		return nil, fmt.Errorf("delete comment %s: %w", id, err)
	}
	if err := appendJSONEvent(ctx, tx.tx, tx.now, c.TaskID, EventCommentDeleted, c); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Store) GetComment(ctx context.Context, id string) (*Comment, error) {
	return getComment(ctx, s.db, id)
}

func (tx Tx) GetComment(ctx context.Context, id string) (*Comment, error) {
	return getComment(ctx, tx.tx, id)
}

// CommentFilter narrows ListComments; zero fields match everything.
type CommentFilter struct {
	TaskID   string
	ThreadID string
	State    CommentState
}

// ListComments returns comments oldest first.
func (s *Store) ListComments(ctx context.Context, f CommentFilter) ([]Comment, error) {
	return listComments(ctx, s.db, f)
}

func (tx Tx) ListComments(ctx context.Context, f CommentFilter) ([]Comment, error) {
	return listComments(ctx, tx.tx, f)
}

func getComment(ctx context.Context, q querier, id string) (*Comment, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+commentColumns+`
FROM comment
WHERE id = ?`, id)
	c, err := scanComment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("comment %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read comment %s: %w", id, err)
	}
	return c, nil
}

func listComments(ctx context.Context, q querier, f CommentFilter) ([]Comment, error) {
	var (
		where []string
		args  []any
	)
	if f.TaskID != "" {
		where, args = append(where, "task_id = ?"), append(args, f.TaskID)
	}
	if f.ThreadID != "" {
		where, args = append(where, "thread_id = ?"), append(args, f.ThreadID)
	}
	if f.State != "" {
		where, args = append(where, "state = ?"), append(args, f.State)
	}
	query := `
SELECT ` + commentColumns + `
FROM comment`
	if len(where) > 0 {
		query += "\nWHERE " + strings.Join(where, " AND ")
	}
	query += "\nORDER BY created_at, rowid"
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query comments: %w", err)
	}
	defer rows.Close()

	comments := []Comment{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan comment: %w", err)
		}
		comments = append(comments, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read comments: %w", err)
	}
	return comments, nil
}

func scanComment(row rowScanner) (*Comment, error) {
	var (
		c         Comment
		anchor    string
		createdAt string
	)
	err := row.Scan(&c.ID, &c.TaskID, &c.DocID, &c.ThreadID, &anchor, &c.Quote, &c.Body, &c.Author, &c.State, &c.Round, &createdAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(anchor), &c.Anchor); err != nil {
		return nil, fmt.Errorf("comment %s anchor: %w", c.ID, err)
	}
	if c.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("comment %s created_at: %w", c.ID, err)
	}
	return &c, nil
}

// EventThreadsBlocked records that a coder's turn was kept going once for
// Ben's unanswered threads.
const EventThreadsBlocked EventType = "loop.threads_blocked"

// MarkThreadsBlocked records that the coder's turn was kept going once for
// Ben's comments that had no reply.
func (tx Tx) MarkThreadsBlocked(
	ctx context.Context,
	taskID, sessionID string,
	turn int,
	threads, comments []string,
) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventThreadsBlocked, threadsBlock{
		SessionID: sessionID, Turn: turn, Threads: threads, Comments: comments,
	})
}

// BlockedComments is the task's comments a coder's turn was already kept
// going for.
func (tx Tx) BlockedComments(ctx context.Context, taskID string) (map[string]bool, error) {
	rows, err := tx.tx.QueryContext(ctx, `
SELECT payload
FROM event
WHERE
    task_id = ?
    AND type = ?`, taskID, EventThreadsBlocked)
	if err != nil {
		return nil, fmt.Errorf("list blocked comments of %s: %w", taskID, err)
	}
	defer rows.Close()
	blocked := map[string]bool{}
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("scan blocked comments: %w", err)
		}
		var b threadsBlock
		if err := json.Unmarshal([]byte(payload), &b); err != nil {
			return nil, fmt.Errorf("decode blocked comments: %w", err)
		}
		for _, id := range b.Comments {
			blocked[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list blocked comments of %s: %w", taskID, err)
	}
	return blocked, nil
}

type threadsBlock struct {
	SessionID string   `json:"session_id"`
	Turn      int      `json:"turn"`
	Threads   []string `json:"threads"`
	Comments  []string `json:"comments"`
}
