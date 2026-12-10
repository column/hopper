package store

import (
	"context"
	"fmt"
)

func (tx Tx) GetTask(ctx context.Context, id string) (*Task, error) {
	return getTask(ctx, tx.tx, id)
}

func (tx Tx) UpdateTask(
	ctx context.Context,
	id string,
	update func(*Task) error,
) (*Task, error) {
	return updateTask(ctx, tx.tx, tx.now, id, update)
}

// CreateRequest raises r in tx, with a run row per step for a run. It sets
// r's ID, state and creation time.
func (tx Tx) CreateRequest(ctx context.Context, r Request, runs ...Run) (*Request, error) {
	if r.TaskID == "" {
		return nil, fmt.Errorf("create request: missing task ID")
	}
	if err := insertRequest(ctx, tx.tx, tx.now, &r, runs); err != nil {
		return nil, err
	}
	return &r, nil
}

func (tx Tx) GetRequest(ctx context.Context, id string) (*Request, error) {
	return getRequest(ctx, tx.tx, id)
}

// UpdateRequest changes a request in tx, with an event of eventType.
func (tx Tx) UpdateRequest(
	ctx context.Context,
	id string,
	eventType EventType,
	update func(*Request) error,
) (*Request, error) {
	return updateRequest(ctx, tx.tx, tx.now, id, eventType, update)
}

func (tx Tx) ListRequests(ctx context.Context, filter RequestFilter) ([]Request, error) {
	return listRequests(ctx, tx.tx, filter)
}

func (tx Tx) ListMessages(ctx context.Context, filter MessageFilter) ([]Message, error) {
	return listMessages(ctx, tx.tx, filter)
}

func (tx Tx) ListSessions(ctx context.Context, filter SessionFilter) ([]Session, error) {
	return listSessions(ctx, tx.tx, filter)
}

// HasMessage reports whether the task has ever had a message of kind for role.
func (tx Tx) HasMessage(
	ctx context.Context,
	taskID string,
	role SessionRole,
	kind MessageKind,
) (bool, error) {
	var found bool
	err := tx.tx.QueryRowContext(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM message
    WHERE
        task_id = ?
        AND role = ?
        AND kind = ?
)`, taskID, role, kind).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("look for a %s message for %s: %w", kind, taskID, err)
	}
	return found, nil
}
