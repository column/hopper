package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MarkPlanLooked records that the plan page showed Ben the snapshot at seq,
// a sequence no later than the last event. The mark only moves forward, so a
// stale tab or a retry never moves it back; moved says whether it did.
func (s *Store) MarkPlanLooked(ctx context.Context, taskID string, seq int64) (moved bool, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		p, err := getPlan(ctx, tx, taskID)
		if err != nil {
			return err
		}
		var last int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM event").Scan(&last); err != nil {
			return fmt.Errorf("read last event seq: %w", err)
		}
		seq = min(seq, last)
		if seq <= p.LookedSeq {
			return nil
		}
		now := s.now()
		if _, err := tx.ExecContext(ctx, `
UPDATE plan
SET
    looked_seq = ?,
    looked_at = ?
WHERE task_id = ?`, seq, formatTime(storedTime(now)), taskID); err != nil {
			return fmt.Errorf("mark plan %s looked: %w", taskID, err)
		}
		payload, err := json.Marshal(struct {
			Seq int64 `json:"seq"`
		}{seq})
		if err != nil {
			return fmt.Errorf("encode plan %s looked: %w", taskID, err)
		}
		if _, err := appendEvent(ctx, tx, now, Event{TaskID: taskID, Type: EventPlanLooked, Payload: payload}); err != nil {
			return err
		}
		moved = true
		return nil
	})
	return moved, err
}

// Outcome is an event of a ticket that says how its work turned out: a
// deploy recorded, a check that changed state, or the task closing. Prev is
// the stage the task had before a task update.
type Outcome struct {
	Event
	Prev Stage
}

// ListOutcomes is the outcomes of the tasks since a time, newest first: their
// deploys, their checks' changes, and each task update that closed a task
// that was open.
func (s *Store) ListOutcomes(ctx context.Context, taskIDs []string, since time.Time) ([]Outcome, error) {
	if len(taskIDs) == 0 {
		return []Outcome{}, nil
	}
	args := make([]any, 0, len(taskIDs)+8)
	for _, id := range taskIDs {
		args = append(args, id)
	}
	args = append(args, EventDeployRecorded, EventCheckUpdated, EventTaskUpdated, formatTime(since), EventTaskUpdated, StageClosed, StageClosed)
	rows, err := s.db.QueryContext(ctx, `
SELECT
    seq,
    task_id,
    type,
    payload,
    at,
    COALESCE(prev, '')
FROM (
    SELECT
        seq,
        task_id,
        type,
        payload,
        at,
        LAG(json_extract(payload, '$.stage')) OVER (PARTITION BY task_id, type ORDER BY seq) AS prev
    FROM event
    WHERE
        task_id IN (?`+strings.Repeat(", ?", len(taskIDs)-1)+`)
        AND type IN (?, ?, ?)
)
WHERE
    at >= ?
    AND (type != ? OR (json_extract(payload, '$.stage') = ? AND COALESCE(prev, '') != ?))
ORDER BY seq DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("query ticket outcomes: %w", err)
	}
	defer rows.Close()
	out := []Outcome{}
	for rows.Next() {
		var (
			o       Outcome
			payload string
			at      string
		)
		if err := rows.Scan(&o.Seq, &o.TaskID, &o.Type, &payload, &at, &o.Prev); err != nil {
			return nil, fmt.Errorf("scan ticket outcome: %w", err)
		}
		o.Payload = json.RawMessage(payload)
		if o.At, err = parseTime(at); err != nil {
			return nil, fmt.Errorf("ticket outcome %d at: %w", o.Seq, err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read ticket outcomes: %w", err)
	}
	return out, nil
}

// DecisionSeqs is the event sequence each decision was recorded at, so the
// plan page can tell decisions after its last look by the same cursor as the
// rest: each request of the tasks by when it was first answered, and each
// suggestion of the plan by the first plan update that has it decided.
func (s *Store) DecisionSeqs(ctx context.Context, planID string, taskIDs []string) (requests, suggestions map[string]int64, err error) {
	requests, suggestions = map[string]int64{}, map[string]int64{}
	if len(taskIDs) > 0 {
		args := make([]any, 0, len(taskIDs)+1)
		for _, id := range taskIDs {
			args = append(args, id)
		}
		args = append(args, EventRequestAnswered)
		if err := scanSeqs(ctx, s.db, requests, `
SELECT
    json_extract(payload, '$.id'),
    MIN(seq)
FROM event
WHERE
    task_id IN (?`+strings.Repeat(", ?", len(taskIDs)-1)+`)
    AND type = ?
GROUP BY json_extract(payload, '$.id')`, args...); err != nil {
			return nil, nil, fmt.Errorf("query when requests were answered: %w", err)
		}
	}
	if err := scanSeqs(ctx, s.db, suggestions, `
SELECT
    json_extract(sg.value, '$.id'),
    MIN(e.seq)
FROM event e, json_each(e.payload, '$.suggestions') sg
WHERE
    e.task_id = ?
    AND e.type = ?
    AND json_extract(sg.value, '$.decided') = 1
GROUP BY json_extract(sg.value, '$.id')`, planID, EventPlanUpdated); err != nil {
		return nil, nil, fmt.Errorf("query when plan %s's suggestions were decided: %w", planID, err)
	}
	return requests, suggestions, nil
}

func scanSeqs(ctx context.Context, q querier, into map[string]int64, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id  string
			seq int64
		)
		if err := rows.Scan(&id, &seq); err != nil {
			return err
		}
		into[id] = seq
	}
	return rows.Err()
}
