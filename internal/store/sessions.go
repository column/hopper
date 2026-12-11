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

type SessionRole string

const (
	SessionRoleMain   SessionRole = "main"
	SessionRoleReview SessionRole = "review"
)

type TurnState string

const (
	TurnIdle    TurnState = "idle"
	TurnRunning TurnState = "running"
)

const (
	EventSessionCreated             EventType = "session.created"
	EventSessionLaunched            EventType = "session.launched"
	EventSessionStarted             EventType = "session.started"
	EventSessionTurnStarted         EventType = "session.turn_started"
	EventSessionTurnEnded           EventType = "session.turn_ended"
	EventSessionPermissionRequested EventType = "session.permission_requested"
	EventSessionEnded               EventType = "session.ended"
)

type Session struct {
	ID          string      `json:"id"`
	TaskID      string      `json:"task_id"`
	Role        SessionRole `json:"role"`
	Harness     string      `json:"harness"`
	TmuxName    string      `json:"tmux_name,omitempty"`
	NativeID    string      `json:"native_id,omitempty"`
	Turn        int         `json:"turn"`
	TurnState   TurnState   `json:"turn_state"`
	LastEventAt time.Time   `json:"last_event_at,omitzero"`
	CreatedAt   time.Time   `json:"created_at"`
	EndedAt     time.Time   `json:"ended_at,omitzero"`
	Model       string      `json:"model,omitempty"`
	// ResumedFrom is the session this one resumed the conversation of.
	ResumedFrom string `json:"resumed_from,omitempty"`
}

func (s *Session) Ended() bool {
	return !s.EndedAt.IsZero()
}

type SessionFilter struct {
	TaskID       string
	IncludeEnded bool
}

const sessionColumns = `id, task_id, role, harness, tmux_name, native_id, turn, turn_state,
last_event_at, created_at, ended_at, model, resumed_from`

func (s *Store) CreateSession(ctx context.Context, sess Session) (*Session, error) {
	if sess.TaskID == "" {
		return nil, errors.New("create session: missing task ID")
	}
	if sess.Role == "" {
		sess.Role = SessionRoleMain
	}
	if sess.TurnState == "" {
		sess.TurnState = TurnIdle
	}
	now := s.now()
	sess.ID = ids.New(ids.Session)
	sess.CreatedAt = now
	normalizeSessionTimes(&sess)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := getTask(ctx, tx, sess.TaskID); err != nil {
			return fmt.Errorf("create session: %w", err)
		}
		_, err := tx.ExecContext(ctx, `
INSERT INTO session (`+sessionColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, sessionValues(&sess)...)
		if err != nil {
			return fmt.Errorf("insert session: %w", err)
		}
		return appendSessionEvent(ctx, tx, now, EventSessionCreated, &sess)
	})
	if err != nil {
		return nil, err
	}
	return &sess, nil
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	return getSession(ctx, s.db, id)
}

func (s *Store) ListSessions(ctx context.Context, filter SessionFilter) ([]Session, error) {
	return listSessions(ctx, s.db, filter)
}

func listSessions(ctx context.Context, q querier, filter SessionFilter) ([]Session, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+sessionColumns+`
FROM session
WHERE
    (? = '' OR task_id = ?)
    AND (? OR ended_at = '')
ORDER BY created_at, rowid`, filter.TaskID, filter.TaskID, filter.IncludeEnded)
	if err != nil {
		return nil, fmt.Errorf("query sessions: %w", err)
	}
	defer rows.Close()

	var sessions []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, *sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read sessions: %w", err)
	}
	return sessions, nil
}

// UpdateSession records the change under eventType, so the event log says what
// happened to the session rather than only that it changed.
func (s *Store) UpdateSession(
	ctx context.Context,
	id string,
	eventType EventType,
	update func(*Session) error,
) (*Session, error) {
	var updated *Session
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		sess, err := getSession(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := update(sess); err != nil {
			return err
		}
		if sess.ID != id {
			return fmt.Errorf("update session %s: the ID cannot change", id)
		}
		normalizeSessionTimes(sess)
		values := sessionValues(sess)
		_, err = tx.ExecContext(ctx, `
UPDATE session
SET
    task_id = ?,
    role = ?,
    harness = ?,
    tmux_name = ?,
    native_id = ?,
    turn = ?,
    turn_state = ?,
    last_event_at = ?,
    created_at = ?,
    ended_at = ?,
    model = ?,
    resumed_from = ?
WHERE id = ?`, append(values[1:], id)...)
		if err != nil {
			return fmt.Errorf("update session %s: %w", id, err)
		}
		updated = sess
		return appendSessionEvent(ctx, tx, s.now(), eventType, sess)
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func getSession(
	ctx context.Context,
	q querier,
	id string,
) (*Session, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+sessionColumns+`
FROM session
WHERE id = ?`, id)
	sess, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return sess, nil
}

func scanSession(row rowScanner) (*Session, error) {
	var (
		sess                            Session
		lastEventAt, createdAt, endedAt string
	)
	err := row.Scan(
		&sess.ID, &sess.TaskID, &sess.Role, &sess.Harness, &sess.TmuxName, &sess.NativeID, &sess.Turn, &sess.TurnState,
		&lastEventAt, &createdAt, &endedAt, &sess.Model, &sess.ResumedFrom,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan session: %w", err)
	}
	if sess.LastEventAt, err = parseTime(lastEventAt); err != nil {
		return nil, fmt.Errorf("session %s last_event_at: %w", sess.ID, err)
	}
	if sess.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("session %s created_at: %w", sess.ID, err)
	}
	if sess.EndedAt, err = parseTime(endedAt); err != nil {
		return nil, fmt.Errorf("session %s ended_at: %w", sess.ID, err)
	}
	return &sess, nil
}

func normalizeSessionTimes(sess *Session) {
	sess.LastEventAt = storedTime(sess.LastEventAt)
	sess.CreatedAt = storedTime(sess.CreatedAt)
	sess.EndedAt = storedTime(sess.EndedAt)
}

func sessionValues(sess *Session) []any {
	return []any{
		sess.ID, sess.TaskID, sess.Role, sess.Harness, sess.TmuxName, sess.NativeID, sess.Turn, sess.TurnState,
		formatTime(sess.LastEventAt), formatTime(sess.CreatedAt), formatTime(sess.EndedAt), sess.Model, sess.ResumedFrom,
	}
}

func appendSessionEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	sess *Session,
) error {
	payload, err := json.Marshal(sess)
	if err != nil {
		return fmt.Errorf("encode session %s: %w", sess.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: sess.TaskID, Type: eventType, Payload: payload})
	return err
}
