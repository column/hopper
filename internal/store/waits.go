package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

type WaitKind string

// WaitRun is held while a run executes or its result waits to reach the
// agent; its key is the run request's ID.
const WaitRun WaitKind = "run"

// WaitBen is the exception to a wait being on someone other than Ben: hopper
// up reports that a task's run waits on him at the laptop, such as to start
// the bastion or enter its PIN. Its key names the run and what it needs.
const WaitBen WaitKind = "ben"

// WaitTicket holds a queued task whose ticket is not ready to start in
// Linear; its key names why.
const WaitTicket WaitKind = "ticket"

// WaitProdLive holds a merged PR whose ticket has no full prod-live deploy
// yet; its key and reason are the partial picture.
const WaitProdLive WaitKind = "prod-live"

// WaitDevServer holds a look ticket's card for Ben while its coder is asked
// for a live dev server on the box; its key is the task's ID. It does not
// hold the coder: the end of its turn with a live link raises the card.
const WaitDevServer WaitKind = "dev-server"

// The key of WaitBlockedBy is the blocking ticket; of the others, the PR number.
const (
	WaitBlockedBy WaitKind = "blocked-by"
	WaitCI        WaitKind = "ci"
	WaitReviewers WaitKind = "reviewers"
	WaitMerge     WaitKind = "merge"
)

const (
	EventWaitCreated EventType = "wait.created"
	EventWaitEnded   EventType = "wait.ended"
)

// Wait is something other than Ben or an agent that the task waits on. Each
// kind has one thing that ends it.
type Wait struct {
	TaskID    string    `json:"task_id"`
	Kind      WaitKind  `json:"kind"`
	Key       string    `json:"key"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

type WaitFilter struct {
	TaskID string
	Kind   WaitKind
}

const waitColumns = `task_id, kind, key, reason, created_at`

func (s *Store) ListWaits(ctx context.Context, filter WaitFilter) ([]Wait, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+waitColumns+`
FROM wait
WHERE
    (? = '' OR task_id = ?)
    AND (? = '' OR kind = ?)
ORDER BY created_at, rowid`, filter.TaskID, filter.TaskID, filter.Kind, filter.Kind)
	if err != nil {
		return nil, fmt.Errorf("query waits: %w", err)
	}
	defer rows.Close()

	var waits []Wait
	for rows.Next() {
		w, err := scanWait(rows)
		if err != nil {
			return nil, err
		}
		waits = append(waits, *w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read waits: %w", err)
	}
	return waits, nil
}

// UpdateWaits makes the task's waits of each kind in want the ones listed for
// it, matched by key: it ends the ones not listed and creates the ones
// missing, each with its event. Kinds not in want are left alone. All kinds
// change in one transaction, so the task is never seen between them. It
// reports whether anything changed.
func (s *Store) UpdateWaits(
	ctx context.Context,
	taskID string,
	want map[WaitKind][]Wait,
) (bool, error) {
	kinds := slices.Sorted(maps.Keys(want))
	changed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		changed = false
		if _, err := getTask(ctx, tx, taskID); err != nil {
			return fmt.Errorf("update waits: %w", err)
		}
		now := s.now()
		for _, kind := range kinds {
			c, err := updateWaits(ctx, tx, now, taskID, kind, want[kind])
			if err != nil {
				return err
			}
			changed = changed || c
		}
		return nil
	})
	return changed, err
}

func updateWaits(ctx context.Context, tx *sql.Tx, now time.Time, taskID string, kind WaitKind, want []Wait) (bool, error) {
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[w.Key] = true
	}
	rows, err := tx.QueryContext(ctx, `
SELECT `+waitColumns+`
FROM wait
WHERE
    task_id = ?
    AND kind = ?
ORDER BY created_at, rowid`, taskID, kind)
	if err != nil {
		return false, fmt.Errorf("query %s waits of %s: %w", kind, taskID, err)
	}
	var current []Wait
	for rows.Next() {
		w, err := scanWait(rows)
		if err != nil {
			rows.Close()
			return false, err
		}
		current = append(current, *w)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, fmt.Errorf("read %s waits of %s: %w", kind, taskID, err)
	}
	changed := false
	have := map[string]bool{}
	for _, w := range current {
		have[w.Key] = true
		if !wanted[w.Key] {
			if err := deleteWait(ctx, tx, now, &w); err != nil {
				return false, err
			}
			changed = true
		}
	}
	for _, w := range want {
		if have[w.Key] {
			continue
		}
		have[w.Key] = true
		w.TaskID, w.Kind = taskID, kind
		if err := insertWait(ctx, tx, now, &w); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

func getWait(
	ctx context.Context,
	q querier,
	taskID string,
	kind WaitKind,
	key string,
) (*Wait, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+waitColumns+`
FROM wait
WHERE
    task_id = ?
    AND kind = ?
    AND key = ?`, taskID, kind, key)
	w, err := scanWait(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func insertWait(
	ctx context.Context,
	q querier,
	now time.Time,
	w *Wait,
) error {
	w.CreatedAt = storedTime(now)
	_, err := q.ExecContext(ctx, `
INSERT INTO wait (`+waitColumns+`)
VALUES (?, ?, ?, ?, ?)`, w.TaskID, w.Kind, w.Key, w.Reason, formatTime(w.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert %s wait %s: %w", w.Kind, w.Key, err)
	}
	return appendWaitEvent(ctx, q, now, EventWaitCreated, w)
}

func deleteWait(
	ctx context.Context,
	q querier,
	now time.Time,
	w *Wait,
) error {
	_, err := q.ExecContext(ctx, `
DELETE FROM wait
WHERE
    task_id = ?
    AND kind = ?
    AND key = ?`, w.TaskID, w.Kind, w.Key)
	if err != nil {
		return fmt.Errorf("delete %s wait %s: %w", w.Kind, w.Key, err)
	}
	return appendWaitEvent(ctx, q, now, EventWaitEnded, w)
}

func appendWaitEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	w *Wait,
) error {
	payload, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("encode %s wait %s: %w", w.Kind, w.Key, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: w.TaskID, Type: eventType, Payload: payload})
	return err
}

func scanWait(row rowScanner) (*Wait, error) {
	var (
		w         Wait
		createdAt string
	)
	err := row.Scan(&w.TaskID, &w.Kind, &w.Key, &w.Reason, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan wait: %w", err)
	}
	if w.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("wait %s created_at: %w", w.Key, err)
	}
	return &w, nil
}
