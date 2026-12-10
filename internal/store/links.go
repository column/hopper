package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// A task's links are its link.set and link.removed events, folded in order:
// there is no table.
const (
	EventLinkSet     EventType = "link.set"
	EventLinkRemoved EventType = "link.removed"
)

// LinkChange is the payload of a link event.
type LinkChange struct {
	URL       string `json:"url"`
	Label     string `json:"label,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// SetLink records that the task has the link, with its label.
func (tx Tx) SetLink(ctx context.Context, taskID string, c LinkChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventLinkSet, c)
}

// RemoveLink records that the task no longer has the link.
func (tx Tx) RemoveLink(ctx context.Context, taskID string, c LinkChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventLinkRemoved, c)
}

// LinkEvent is one link event of a task.
type LinkEvent struct {
	Type   EventType
	Change LinkChange
}

// LinkEvents returns the task's link events, oldest first.
func (s *Store) LinkEvents(ctx context.Context, taskID string) ([]LinkEvent, error) {
	return linkEvents(ctx, s.db, taskID)
}

func (tx Tx) LinkEvents(ctx context.Context, taskID string) ([]LinkEvent, error) {
	return linkEvents(ctx, tx.tx, taskID)
}

func linkEvents(
	ctx context.Context,
	q querier,
	taskID string,
) ([]LinkEvent, error) {
	rows, err := q.QueryContext(ctx, `
SELECT type, payload
FROM event
WHERE
    task_id = ?
    AND type IN (?, ?)
ORDER BY seq`, taskID, EventLinkSet, EventLinkRemoved)
	if err != nil {
		return nil, fmt.Errorf("query link events for %s: %w", taskID, err)
	}
	defer rows.Close()

	var events []LinkEvent
	for rows.Next() {
		var (
			e       LinkEvent
			payload []byte
		)
		if err := rows.Scan(&e.Type, &payload); err != nil {
			return nil, fmt.Errorf("scan link event: %w", err)
		}
		if err := json.Unmarshal(payload, &e.Change); err != nil {
			return nil, fmt.Errorf("decode link event for %s: %w", taskID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read link events for %s: %w", taskID, err)
	}
	return events, nil
}
