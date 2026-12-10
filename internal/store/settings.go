package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// A task's settings are its setting.changed events folded over the daemon's
// defaults: there is no table. checkpoint.auto records a step hopper took
// itself because its checkpoint was off.
const (
	EventSettingChanged EventType = "setting.changed"
	EventCheckpointAuto EventType = "checkpoint.auto"
	EventTaskReady      EventType = "task.ready"
)

// Ready is the payload of a task.ready event: the coder said the task is
// ready for Stage, and RequestID is the card that raised, if any.
type Ready struct {
	Stage     string `json:"stage"`
	Summary   string `json:"summary,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// RecordReady records the coder saying its task is ready for a stage.
func (tx Tx) RecordReady(ctx context.Context, taskID string, r Ready) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventTaskReady, r)
}

// SettingChange is the payload of a setting.changed event. By is who changed
// it: "ben", or the session that ran the command.
type SettingChange struct {
	Setting string `json:"setting"`
	On      bool   `json:"on"`
	By      string `json:"by,omitempty"`
	// Seq is the change's event, read back: it orders the change among the
	// task's other events.
	Seq int64 `json:"-"`
}

// CheckpointAuto is the payload of a checkpoint.auto event.
type CheckpointAuto struct {
	Checkpoint string `json:"checkpoint"`
	Did        string `json:"did"`
	RequestID  string `json:"request_id,omitempty"`
}

// ChangeSetting records a change to one of the task's settings.
func (tx Tx) ChangeSetting(ctx context.Context, taskID string, c SettingChange) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventSettingChanged, c)
}

// RecordAutoCheckpoint records a step hopper took without asking Ben.
func (tx Tx) RecordAutoCheckpoint(ctx context.Context, taskID string, c CheckpointAuto) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventCheckpointAuto, c)
}

// LastAnswerSeq is the event of the task's last answer to a request of typ,
// or 0 with none.
func (tx Tx) LastAnswerSeq(ctx context.Context, taskID string, typ RequestType) (int64, error) {
	var seq sql.NullInt64
	err := tx.tx.QueryRowContext(ctx, `
SELECT MAX(seq)
FROM event
WHERE
    task_id = ?
    AND type = ?
    AND json_extract(payload, '$.type') = ?`, taskID, EventRequestAnswered, typ).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("last answer to a %s request of %s: %w", typ, taskID, err)
	}
	return seq.Int64, nil
}

// SettingChanges returns the task's setting changes, oldest first.
func (s *Store) SettingChanges(ctx context.Context, taskID string) ([]SettingChange, error) {
	return settingChanges(ctx, s.db, taskID)
}

func (tx Tx) SettingChanges(ctx context.Context, taskID string) ([]SettingChange, error) {
	return settingChanges(ctx, tx.tx, taskID)
}

func settingChanges(ctx context.Context, q querier, taskID string) ([]SettingChange, error) {
	rows, err := q.QueryContext(ctx, `
SELECT seq, payload
FROM event
WHERE
    task_id = ?
    AND type = ?
ORDER BY seq`, taskID, EventSettingChanged)
	if err != nil {
		return nil, fmt.Errorf("query setting events for %s: %w", taskID, err)
	}
	defer rows.Close()

	var changes []SettingChange
	for rows.Next() {
		var (
			seq     int64
			payload []byte
		)
		if err := rows.Scan(&seq, &payload); err != nil {
			return nil, fmt.Errorf("scan setting event: %w", err)
		}
		var c SettingChange
		if err := json.Unmarshal(payload, &c); err != nil {
			return nil, fmt.Errorf("decode setting event for %s: %w", taskID, err)
		}
		c.Seq = seq
		changes = append(changes, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read setting events for %s: %w", taskID, err)
	}
	return changes, nil
}
