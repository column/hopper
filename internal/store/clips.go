package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// A task's clips are its clip.set and clip.removed events, folded in order:
// there is no table.
const (
	EventClipSet     EventType = "clip.set"
	EventClipRemoved EventType = "clip.removed"
)

// ClipChange is the payload of a clip event. A removal carries no text.
type ClipChange struct {
	Label     string `json:"label"`
	Text      string `json:"text,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// SetClip records that the task has the clip, replacing one with its label.
func (tx Tx) SetClip(ctx context.Context, taskID string, c ClipChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventClipSet, c)
}

// RemoveClip records that the task no longer has the clip with the label.
func (tx Tx) RemoveClip(ctx context.Context, taskID string, c ClipChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventClipRemoved, c)
}

// ClipEvent is one clip event of a task.
type ClipEvent struct {
	Type   EventType
	Change ClipChange
}

// ClipEvents returns the task's clip events, oldest first.
func (s *Store) ClipEvents(ctx context.Context, taskID string) ([]ClipEvent, error) {
	return clipEvents(ctx, s.db, taskID)
}

func (tx Tx) ClipEvents(ctx context.Context, taskID string) ([]ClipEvent, error) {
	return clipEvents(ctx, tx.tx, taskID)
}

func clipEvents(
	ctx context.Context,
	q querier,
	taskID string,
) ([]ClipEvent, error) {
	rows, err := q.QueryContext(ctx, `
SELECT type, payload
FROM event
WHERE
    task_id = ?
    AND type IN (?, ?)
ORDER BY seq`, taskID, EventClipSet, EventClipRemoved)
	if err != nil {
		return nil, fmt.Errorf("query clip events for %s: %w", taskID, err)
	}
	defer rows.Close()

	var events []ClipEvent
	for rows.Next() {
		var (
			e       ClipEvent
			payload []byte
		)
		if err := rows.Scan(&e.Type, &payload); err != nil {
			return nil, fmt.Errorf("scan clip event: %w", err)
		}
		if err := json.Unmarshal(payload, &e.Change); err != nil {
			return nil, fmt.Errorf("decode clip event for %s: %w", taskID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read clip events for %s: %w", taskID, err)
	}
	return events, nil
}
