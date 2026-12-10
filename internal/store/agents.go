package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	EventAgentSet     EventType = "agent.set"
	EventAgentUpdated EventType = "agent.updated"
)

// Agent is who holds a role on a task: the coder (role main) or the
// reviewer (role review). The task's sessions in that role run its harness
// and model.
type Agent struct {
	TaskID  string      `json:"task_id"`
	Role    SessionRole `json:"role"`
	Harness string      `json:"harness"`
	Model   string      `json:"model,omitempty"`
	// FailCount is the supervisor's count of failed starts in a row.
	FailCount int       `json:"fail_count"`
	UpdatedAt time.Time `json:"updated_at"`
}

const agentColumns = `task_id, role, harness, model, fail_count, updated_at`

// SetAgentsIfAbsent writes each agent whose task and role have no row yet,
// in one transaction, and leaves rows that exist as they are, so a retried
// start keeps a switch made since. It returns the rows as they then stand,
// in the order given.
func (s *Store) SetAgentsIfAbsent(ctx context.Context, agents []Agent) ([]Agent, error) {
	for _, a := range agents {
		if err := validAgent(a); err != nil {
			return nil, err
		}
	}
	stored := make([]Agent, 0, len(agents))
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		stored = stored[:0]
		now := s.now()
		for _, a := range agents {
			if _, err := getTask(ctx, tx, a.TaskID); err != nil {
				return fmt.Errorf("set agent: %w", err)
			}
			a.FailCount = 0
			a.UpdatedAt = storedTime(now)
			res, err := tx.ExecContext(ctx, `
INSERT INTO agent (`+agentColumns+`)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (task_id, role) DO NOTHING`, a.TaskID, a.Role, a.Harness, a.Model, a.FailCount, formatTime(a.UpdatedAt))
			if err != nil {
				return fmt.Errorf("insert agent %s/%s: %w", a.TaskID, a.Role, err)
			}
			inserted, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("insert agent %s/%s: %w", a.TaskID, a.Role, err)
			}
			if inserted == 1 {
				if err := appendAgentEvent(ctx, tx, now, EventAgentSet, &a); err != nil {
					return err
				}
			}
			got, err := getAgent(ctx, tx, a.TaskID, a.Role)
			if err != nil {
				return err
			}
			stored = append(stored, *got)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// GetAgent returns who holds role on the task, or ErrNotFound.
func (s *Store) GetAgent(ctx context.Context, taskID string, role SessionRole) (*Agent, error) {
	return getAgent(ctx, s.db, taskID, role)
}

// ListAgents returns the task's agents, coder first.
func (s *Store) ListAgents(ctx context.Context, taskID string) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+agentColumns+`
FROM agent
WHERE task_id = ?
ORDER BY role = 'main' DESC, role`, taskID)
	if err != nil {
		return nil, fmt.Errorf("query agents: %w", err)
	}
	defer rows.Close()

	var agents []Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		agents = append(agents, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read agents: %w", err)
	}
	return agents, nil
}

func validAgent(a Agent) error {
	switch {
	case a.TaskID == "":
		return errors.New("set agent: missing task ID")
	case a.Role != SessionRoleMain && a.Role != SessionRoleReview:
		return fmt.Errorf("set agent: role is main or review, got %q", a.Role)
	case a.Harness == "":
		return errors.New("set agent: missing harness")
	}
	return nil
}

func getAgent(
	ctx context.Context,
	q querier,
	taskID string,
	role SessionRole,
) (*Agent, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+agentColumns+`
FROM agent
WHERE task_id = ? AND role = ?`, taskID, role)
	a, err := scanAgent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("agent %s/%s: %w", taskID, role, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

func scanAgent(row rowScanner) (*Agent, error) {
	var (
		a         Agent
		updatedAt string
	)
	err := row.Scan(&a.TaskID, &a.Role, &a.Harness, &a.Model, &a.FailCount, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan agent: %w", err)
	}
	if a.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("agent %s/%s updated_at: %w", a.TaskID, a.Role, err)
	}
	return &a, nil
}

func appendAgentEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	a *Agent,
) error {
	payload, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode agent %s/%s: %w", a.TaskID, a.Role, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: a.TaskID, Type: eventType, Payload: payload})
	return err
}

// UpdateAgent reads and writes the task's role in one transaction.
func (s *Store) UpdateAgent(
	ctx context.Context,
	taskID string,
	role SessionRole,
	update func(*Agent) error,
) (*Agent, error) {
	a, _, err := s.UpdateAgentRaising(ctx, taskID, role, func(a *Agent) (*Request, error) {
		return nil, update(a)
	})
	return a, err
}

// UpdateAgentRaising is UpdateAgent that may also raise a request, in the
// same transaction, when update returns one.
func (s *Store) UpdateAgentRaising(
	ctx context.Context,
	taskID string,
	role SessionRole,
	update func(*Agent) (*Request, error),
) (*Agent, *Request, error) {
	var (
		updated *Agent
		raised  *Request
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		a, err := getAgent(ctx, tx, taskID, role)
		if err != nil {
			return err
		}
		if raised, err = update(a); err != nil {
			return err
		}
		if a.TaskID != taskID || a.Role != role {
			return fmt.Errorf("update agent %s/%s: the task and role cannot change", taskID, role)
		}
		if err := validAgent(*a); err != nil {
			return err
		}
		now := s.now()
		a.UpdatedAt = storedTime(now)
		_, err = tx.ExecContext(ctx, `
UPDATE agent
SET
    harness = ?,
    model = ?,
    fail_count = ?,
    updated_at = ?
WHERE task_id = ? AND role = ?`, a.Harness, a.Model, a.FailCount, formatTime(a.UpdatedAt), taskID, role)
		if err != nil {
			return fmt.Errorf("update agent %s/%s: %w", taskID, role, err)
		}
		if err := appendAgentEvent(ctx, tx, now, EventAgentUpdated, a); err != nil {
			return err
		}
		updated = a
		if raised == nil {
			return nil
		}
		raised.TaskID = taskID
		return insertRequest(ctx, tx, now, raised, nil)
	})
	if err != nil {
		return nil, nil, err
	}
	return updated, raised, nil
}

// InAgentReview reports whether the task's review loop is in its agent
// phase, when the reviewer session works.
func (s *Store) InAgentReview(ctx context.Context, taskID string) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM loop
    WHERE task_id = ? AND phase = 'agent'
)`, taskID).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("read the review loop of %s: %w", taskID, err)
	}
	return found, nil
}
