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
	EventChatCreated EventType = "chat.created"
	EventChatClaimed EventType = "chat.claimed"
	EventChatDeleted EventType = "chat.deleted"
)

// Chat is what a task of kind chat has besides the task. A spare is a chat
// kept ready for Ben and hidden until he claims it.
type Chat struct {
	TaskID    string    `json:"task_id"`
	Repo      string    `json:"repo"`
	Spare     bool      `json:"spare"`
	ClaimedAt time.Time `json:"claimed_at,omitzero"`
	SeenTurn  int       `json:"seen_turn"`
	// KeepWorktree is set when Ben closed the chat keeping its worktree, so
	// clearing the chat away leaves it.
	KeepWorktree bool `json:"keep_worktree,omitempty"`
}

type ChatFilter struct {
	// Spare lists only the spares; otherwise every chat is listed.
	Spare bool
	// Closed lists the chats whose task is closed but whose row is left, as
	// it is until their session and worktree are gone, instead of open ones.
	Closed bool
}

const chatColumns = `task_id, repo, spare, claimed_at, seen_turn, keep_worktree`

// CreateChat creates a task of kind chat and its chat row in one
// transaction, before any worktree exists, so a crash leaves a row to clean
// up rather than a worktree nothing knows about.
func (s *Store) CreateChat(ctx context.Context, t Task, spare bool) (*Task, *Chat, error) {
	now := s.now()
	t.ID = ids.New(ids.Task)
	t.Kind = TaskKindChat
	t.Stage = ""
	t.CreatedAt = now
	normalizeTimes(&t)
	c := Chat{TaskID: t.ID, Repo: t.Repo, Spare: spare}
	if !spare {
		c.ClaimedAt = storedTime(now)
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := insertTask(ctx, tx, now, &t); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
INSERT INTO chat (`+chatColumns+`)
VALUES (?, ?, ?, ?, ?, ?)`, chatValues(&c)...)
		if err != nil {
			return fmt.Errorf("insert chat: %w", err)
		}
		return appendChatEvent(ctx, tx, now, EventChatCreated, &c)
	})
	if err != nil {
		return nil, nil, err
	}
	return &t, &c, nil
}

// ClaimSpare makes the newest ready spare of repo Ben's, in one UPDATE: a
// spare whose worktree is made and whose session launched and has not ended.
// It is ErrNotFound when there is none.
func (s *Store) ClaimSpare(ctx context.Context, repo string) (*Task, error) {
	now := s.now()
	var claimed *Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `
UPDATE chat
SET spare = 0, claimed_at = ?
WHERE task_id = (
    SELECT c.task_id
    FROM chat c
    JOIN task t ON t.id = c.task_id
    WHERE c.spare = 1 AND c.repo = ? AND t.closed_at = '' AND t.worktree != ''
      AND EXISTS (SELECT 1 FROM session s WHERE s.task_id = c.task_id AND s.tmux_name != '' AND s.ended_at = '')
    ORDER BY t.created_at DESC, t.rowid DESC
    LIMIT 1
)
RETURNING task_id`, formatTime(storedTime(now)), repo).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("a ready spare chat of %s: %w", repo, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("claim a spare chat: %w", err)
		}
		c, err := getChat(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := appendChatEvent(ctx, tx, now, EventChatClaimed, c); err != nil {
			return err
		}
		claimed, err = getTask(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// CloseChat closes a chat's task and keeps its chat row, so what the chat
// left behind can still be found until DeleteChat. With spareOnly it does so
// only while the chat is an unclaimed spare, and is ErrNotFound once Ben has
// claimed it.
func (s *Store) CloseChat(ctx context.Context, taskID string, spareOnly bool) (*Task, error) {
	return s.closeChat(ctx, taskID, spareOnly, false)
}

// CloseChatKeepingWorktree closes a chat as CloseChat does and records, in
// the same transaction, that clearing it away leaves its worktree.
func (s *Store) CloseChatKeepingWorktree(ctx context.Context, taskID string) (*Task, error) {
	return s.closeChat(ctx, taskID, false, true)
}

func (s *Store) closeChat(ctx context.Context, taskID string, spareOnly, keepWorktree bool) (*Task, error) {
	now := s.now()
	var closed *Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		c, err := getChat(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if spareOnly && !c.Spare {
			return fmt.Errorf("spare chat %s: %w", taskID, ErrNotFound)
		}
		if keepWorktree {
			if _, err := tx.ExecContext(ctx, `UPDATE chat SET keep_worktree = 1 WHERE task_id = ?`, taskID); err != nil {
				return fmt.Errorf("keep the worktree of chat %s: %w", taskID, err)
			}
		}
		closed, err = updateTask(ctx, tx, now, taskID, func(t *Task) error {
			if spareOnly && !t.ClosedAt.IsZero() {
				return fmt.Errorf("open spare chat %s: %w", taskID, ErrNotFound)
			}
			if t.ClosedAt.IsZero() {
				t.ClosedAt = now
			}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return closed, nil
}

// DeleteChat deletes a closed chat's row once its session and worktree are
// gone.
func (s *Store) DeleteChat(ctx context.Context, taskID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		c, err := getChat(ctx, tx, taskID)
		if err != nil {
			return err
		}
		return deleteChat(ctx, tx, s.now(), c)
	})
}

func (s *Store) GetChat(ctx context.Context, taskID string) (*Chat, error) {
	return getChat(ctx, s.db, taskID)
}

// ListChats lists the chats of open tasks, or with Closed of closed ones,
// oldest first.
func (s *Store) ListChats(ctx context.Context, filter ChatFilter) ([]Chat, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT c.task_id, c.repo, c.spare, c.claimed_at, c.seen_turn, c.keep_worktree
FROM chat c
JOIN task t ON t.id = c.task_id
WHERE (t.closed_at = '') = (NOT ?) AND (NOT ? OR c.spare = 1)
ORDER BY t.created_at, t.rowid`, filter.Closed, filter.Spare)
	if err != nil {
		return nil, fmt.Errorf("query chats: %w", err)
	}
	defer rows.Close()
	var chats []Chat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		chats = append(chats, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read chats: %w", err)
	}
	return chats, nil
}

// DeleteChat deletes the chat row of a chat that became a task.
func (tx Tx) DeleteChat(ctx context.Context, taskID string) error {
	c, err := getChat(ctx, tx.tx, taskID)
	if err != nil {
		return err
	}
	return deleteChat(ctx, tx.tx, tx.now, c)
}

func deleteChat(ctx context.Context, tx *sql.Tx, now time.Time, c *Chat) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM chat WHERE task_id = ?`, c.TaskID); err != nil {
		return fmt.Errorf("delete chat %s: %w", c.TaskID, err)
	}
	return appendChatEvent(ctx, tx, now, EventChatDeleted, c)
}

func getChat(ctx context.Context, q querier, taskID string) (*Chat, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+chatColumns+`
FROM chat
WHERE task_id = ?`, taskID)
	c, err := scanChat(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("chat %s: %w", taskID, ErrNotFound)
	}
	return c, err
}

func scanChat(row rowScanner) (*Chat, error) {
	var (
		c         Chat
		claimedAt string
	)
	err := row.Scan(&c.TaskID, &c.Repo, &c.Spare, &claimedAt, &c.SeenTurn, &c.KeepWorktree)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan chat: %w", err)
	}
	if c.ClaimedAt, err = parseTime(claimedAt); err != nil {
		return nil, fmt.Errorf("chat %s claimed_at: %w", c.TaskID, err)
	}
	return &c, nil
}

func chatValues(c *Chat) []any {
	return []any{c.TaskID, c.Repo, c.Spare, formatTime(c.ClaimedAt), c.SeenTurn, c.KeepWorktree}
}

func appendChatEvent(ctx context.Context, q querier, now time.Time, eventType EventType, c *Chat) error {
	payload, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode chat %s: %w", c.TaskID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: c.TaskID, Type: eventType, Payload: payload})
	return err
}
