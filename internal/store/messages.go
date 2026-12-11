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

type MessageState string

const (
	MessagePending   MessageState = "pending"
	MessageDelivered MessageState = "delivered"
	MessageFailed    MessageState = "failed"
)

// MessageKind says what a message is for. Each producer adds its own.
type MessageKind string

// MessageKickoff is a session's first message, which is never put on its command line.
const MessageKickoff MessageKind = "kickoff"

const (
	EventMessageQueued     EventType = "message.queued"
	EventMessageDelivered  EventType = "message.delivered"
	EventMessageSendFailed EventType = "message.send_failed"
	EventMessageDropped    EventType = "message.dropped"
)

// Message is one entry in the outbox: text for whichever session holds a
// role on a task, delivered when that session is idle.
type Message struct {
	ID          string       `json:"id"`
	TaskID      string       `json:"task_id"`
	Role        SessionRole  `json:"role"`
	Kind        MessageKind  `json:"kind"`
	Body        string       `json:"body"`
	State       MessageState `json:"state"`
	Attempts    int          `json:"attempts"`
	LastError   string       `json:"last_error,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	DeliveredAt time.Time    `json:"delivered_at,omitzero"`
}

type MessageFilter struct {
	TaskID string
	Role   SessionRole
	State  MessageState
	Kind   MessageKind
	// Since keeps messages queued at or after it; zero keeps all.
	Since time.Time
}

const messageColumns = `id, task_id, role, kind, body, state, attempts, last_error, created_at, delivered_at`

// Tx is a transaction several writes share, so that a message is recorded
// together with whatever caused it.
type Tx struct {
	s   *Store
	tx  *sql.Tx
	now time.Time
}

// InTx runs fn in one transaction. The store has one connection, so fn must
// use only tx and never the store's own methods.
func (s *Store) InTx(ctx context.Context, fn func(Tx) error) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		return fn(Tx{s: s, tx: tx, now: s.now()})
	})
}

// CreateMessage queues m as pending in tx.
func (tx Tx) CreateMessage(ctx context.Context, m Message) (*Message, error) {
	switch {
	case m.TaskID == "":
		return nil, errors.New("create message: missing task ID")
	case m.Role == "":
		return nil, errors.New("create message: missing role")
	case m.Kind == "":
		return nil, errors.New("create message: missing kind")
	case m.Body == "":
		return nil, errors.New("create message: empty body")
	}
	if _, err := getTask(ctx, tx.tx, m.TaskID); err != nil {
		return nil, fmt.Errorf("create message: %w", err)
	}
	m.ID = ids.New(ids.Message)
	m.State = MessagePending
	m.Attempts = 0
	m.LastError = ""
	m.CreatedAt = tx.now
	m.DeliveredAt = time.Time{}
	normalizeMessageTimes(&m)
	_, err := tx.tx.ExecContext(ctx, `
INSERT INTO message (`+messageColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, messageValues(&m)...)
	if err != nil {
		return nil, fmt.Errorf("insert message: %w", err)
	}
	if err := appendMessageEvent(ctx, tx.tx, tx.now, EventMessageQueued, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// DropPending marks the task's pending messages for role, of kinds if any are
// given, failed with why, so nothing delivers them, and returns how many it
// dropped.
func (tx Tx) DropPending(ctx context.Context, taskID string, role SessionRole, why string, kinds ...MessageKind) (int, error) {
	rows, err := tx.tx.QueryContext(ctx, `
SELECT `+messageColumns+`
FROM message
WHERE
    task_id = ?
    AND role = ?
    AND state = ?
ORDER BY created_at, rowid`, taskID, role, MessagePending)
	if err != nil {
		return 0, fmt.Errorf("query pending messages for %s: %w", taskID, err)
	}
	var pending []*Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		if len(kinds) == 0 || slices.Contains(kinds, m.Kind) {
			pending = append(pending, m)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, fmt.Errorf("read pending messages for %s: %w", taskID, err)
	}
	for _, m := range pending {
		m.State, m.LastError = MessageFailed, why
		if _, err := tx.tx.ExecContext(ctx, `
UPDATE message
SET
    state = ?,
    last_error = ?
WHERE id = ?`, m.State, m.LastError, m.ID); err != nil {
			return 0, fmt.Errorf("drop message %s: %w", m.ID, err)
		}
		if err := appendMessageEvent(ctx, tx.tx, tx.now, EventMessageDropped, m); err != nil {
			return 0, err
		}
	}
	return len(pending), nil
}

func (s *Store) GetMessage(ctx context.Context, id string) (*Message, error) {
	return getMessage(ctx, s.db, id)
}

// ListMessages returns messages oldest first, the order they are delivered in.
func (s *Store) ListMessages(ctx context.Context, filter MessageFilter) ([]Message, error) {
	return listMessages(ctx, s.db, filter)
}

func listMessages(ctx context.Context, q querier, filter MessageFilter) ([]Message, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+messageColumns+`
FROM message
WHERE
    (? = '' OR task_id = ?)
    AND (? = '' OR role = ?)
    AND (? = '' OR state = ?)
    AND (? = '' OR kind = ?)
    AND (? = '' OR created_at >= ?)
ORDER BY created_at, rowid`,
		filter.TaskID, filter.TaskID, filter.Role, filter.Role, filter.State, filter.State,
		filter.Kind, filter.Kind, formatTime(filter.Since), formatTime(filter.Since))
	if err != nil {
		return nil, fmt.Errorf("query messages: %w", err)
	}
	defer rows.Close()

	var messages []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read messages: %w", err)
	}
	return messages, nil
}

func (s *Store) UpdateMessage(
	ctx context.Context,
	id string,
	eventType EventType,
	update func(*Message) error,
) (*Message, error) {
	var updated *Message
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		m, err := getMessage(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := update(m); err != nil {
			return err
		}
		if m.ID != id {
			return fmt.Errorf("update message %s: the ID cannot change", id)
		}
		normalizeMessageTimes(m)
		values := messageValues(m)
		_, err = tx.ExecContext(ctx, `
UPDATE message
SET
    task_id = ?,
    role = ?,
    kind = ?,
    body = ?,
    state = ?,
    attempts = ?,
    last_error = ?,
    created_at = ?,
    delivered_at = ?
WHERE id = ?`, append(values[1:], id)...)
		if err != nil {
			return fmt.Errorf("update message %s: %w", id, err)
		}
		updated = m
		return appendMessageEvent(ctx, tx, s.now(), eventType, m)
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func getMessage(
	ctx context.Context,
	q querier,
	id string,
) (*Message, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+messageColumns+`
FROM message
WHERE id = ?`, id)
	m, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("message %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

func scanMessage(row rowScanner) (*Message, error) {
	var (
		m                      Message
		createdAt, deliveredAt string
	)
	err := row.Scan(&m.ID, &m.TaskID, &m.Role, &m.Kind, &m.Body, &m.State, &m.Attempts, &m.LastError, &createdAt, &deliveredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan message: %w", err)
	}
	if m.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("message %s created_at: %w", m.ID, err)
	}
	if m.DeliveredAt, err = parseTime(deliveredAt); err != nil {
		return nil, fmt.Errorf("message %s delivered_at: %w", m.ID, err)
	}
	return &m, nil
}

func normalizeMessageTimes(m *Message) {
	m.CreatedAt = storedTime(m.CreatedAt)
	m.DeliveredAt = storedTime(m.DeliveredAt)
}

func messageValues(m *Message) []any {
	return []any{
		m.ID, m.TaskID, m.Role, m.Kind, m.Body, m.State, m.Attempts, m.LastError,
		formatTime(m.CreatedAt), formatTime(m.DeliveredAt),
	}
}

func appendMessageEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	m *Message,
) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode message %s: %w", m.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: m.TaskID, Type: eventType, Payload: payload})
	return err
}
