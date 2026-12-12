package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/ids"
)

const (
	EventCheckAdded EventType = "check.added"
	// EventCheckUpdated is a check that changed state: it ran, or was
	// reported, answered or cancelled.
	EventCheckUpdated EventType = "check.updated"
)

// Check is something that proves a task's work once it is live, which its
// coder runs when its timer comes due, Offset after the deploy. DueAt is
// its timer's, zero until the deploy dates it.
type Check struct {
	ID        string        `json:"id"`
	TaskID    string        `json:"task_id"`
	TimerID   string        `json:"timer_id"`
	What      string        `json:"what"`
	Offset    time.Duration `json:"offset"`
	State     checks.State  `json:"state"`
	Evidence  string        `json:"evidence,omitempty"`
	DeployID  string        `json:"deploy_id,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
	DecidedAt time.Time     `json:"decided_at,omitzero"`
	DueAt     time.Time     `json:"due_at,omitzero"`
}

// CheckTimer is the payload of a check timer.
type CheckTimer struct {
	CheckID string `json:"check_id"`
}

type CheckFilter struct {
	// TaskID, when set, lists only that task's checks.
	TaskID string
	// States, when set, lists only checks in one of them.
	States []checks.State
}

const checkColumns = `c.id, c.task_id, c.timer_id, c.what, c.offset_s, c.state, c.evidence, c.deploy_id, c.created_at, c.decided_at, t.due_at`

// CreateCheck records c as waiting with the timer that sends it to the
// coder: due at timer.DueAt, counted from deploy c.DeployID, or c.Offset
// after the task's next deploy, which DateChecks records.
func (tx Tx) CreateCheck(ctx context.Context, c Check, timer Timer) (*Check, error) {
	c.What = strings.TrimSpace(c.What)
	if c.TaskID == "" || c.What == "" {
		return nil, errors.New("create check: missing task or what it checks")
	}
	c.ID = ids.New(ids.Check)
	payload, err := json.Marshal(CheckTimer{CheckID: c.ID})
	if err != nil {
		return nil, fmt.Errorf("encode check timer: %w", err)
	}
	timer.OwnerKind, timer.OwnerID, timer.Kind, timer.Payload = TimerOwnerTask, c.TaskID, TimerCheck, payload
	if timer.DueAt.IsZero() {
		timer.AfterOffset = c.Offset
	}
	created, err := createTimer(ctx, tx.tx, tx.now, timer)
	if err != nil {
		return nil, err
	}
	c.TimerID, c.DueAt = created.ID, created.DueAt
	c.State = checks.Waiting
	c.CreatedAt = storedTime(tx.now)
	c.Evidence, c.DecidedAt = "", time.Time{}
	if _, err := tx.tx.ExecContext(ctx, `
INSERT INTO checks (id, task_id, timer_id, what, offset_s, state, evidence, deploy_id, created_at, decided_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TaskID, c.TimerID, c.What, int64(c.Offset/time.Second), c.State, c.Evidence, c.DeployID,
		formatTime(c.CreatedAt), formatTime(c.DecidedAt)); err != nil {
		return nil, fmt.Errorf("insert check of %s: %w", c.TaskID, err)
	}
	return &c, appendJSONEvent(ctx, tx.tx, tx.now, c.TaskID, EventCheckAdded, &c)
}

// GetCheck reads check id, or ErrNotFound.
func (s *Store) GetCheck(ctx context.Context, id string) (*Check, error) {
	return getCheck(ctx, s.db, id)
}

// GetCheck is Store.GetCheck in tx.
func (tx Tx) GetCheck(ctx context.Context, id string) (*Check, error) {
	return getCheck(ctx, tx.tx, id)
}

// ListChecks lists checks oldest first.
func (s *Store) ListChecks(ctx context.Context, f CheckFilter) ([]Check, error) {
	return listChecks(ctx, s.db, f)
}

// ListChecks is Store.ListChecks in tx.
func (tx Tx) ListChecks(ctx context.Context, f CheckFilter) ([]Check, error) {
	return listChecks(ctx, tx.tx, f)
}

// UpdateCheck changes check id with fn and records the change. Its ID, task,
// timer, text and offset stay; a check that leaves an unresolved state is
// decided now.
func (tx Tx) UpdateCheck(ctx context.Context, id string, fn func(*Check) error) (*Check, error) {
	c, err := getCheck(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	next := *c
	if err := fn(&next); err != nil {
		return nil, err
	}
	if !next.State.Valid() {
		return nil, fmt.Errorf("update check %s: unknown state %q", id, next.State)
	}
	next.ID, next.TaskID, next.TimerID, next.What, next.Offset, next.CreatedAt = c.ID, c.TaskID, c.TimerID, c.What, c.Offset, c.CreatedAt
	if c.State.Unresolved() && !next.State.Unresolved() && next.DecidedAt.IsZero() {
		next.DecidedAt = tx.now
	}
	next.DecidedAt = storedTime(next.DecidedAt)
	if _, err := tx.tx.ExecContext(ctx, `
UPDATE checks
SET
    state = ?,
    evidence = ?,
    deploy_id = ?,
    decided_at = ?
WHERE id = ?`, next.State, next.Evidence, next.DeployID, formatTime(next.DecidedAt), id); err != nil {
		return nil, fmt.Errorf("update check %s: %w", id, err)
	}
	return &next, appendJSONEvent(ctx, tx.tx, tx.now, next.TaskID, EventCheckUpdated, &next)
}

// RearmCheck puts running check id back to waiting with a new timer: it
// was sent to a coder that was then stopped, so it runs again. A timer with
// DueAt runs it then, counted from the same deploy; one without waits
// c.Offset after the task's next deploy, which DateChecks records.
func (tx Tx) RearmCheck(ctx context.Context, id string, timer Timer) (*Check, error) {
	c, err := getCheck(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	if c.State != checks.Running {
		return nil, fmt.Errorf("rearm check %s: it is %s, not running", id, c.State)
	}
	payload, err := json.Marshal(CheckTimer{CheckID: c.ID})
	if err != nil {
		return nil, fmt.Errorf("encode check timer: %w", err)
	}
	timer.OwnerKind, timer.OwnerID, timer.Kind, timer.Payload, timer.Reason = TimerOwnerTask, c.TaskID, TimerCheck, payload, c.What
	if timer.DueAt.IsZero() {
		timer.AfterOffset = c.Offset
		c.DeployID = ""
	}
	created, err := createTimer(ctx, tx.tx, tx.now, timer)
	if err != nil {
		return nil, err
	}
	if _, err := tx.tx.ExecContext(ctx, `
UPDATE checks
SET
    state = ?,
    timer_id = ?,
    deploy_id = ?
WHERE id = ?`, checks.Waiting, created.ID, c.DeployID, id); err != nil {
		return nil, fmt.Errorf("rearm check %s: %w", id, err)
	}
	c.State, c.TimerID, c.DueAt = checks.Waiting, created.ID, created.DueAt
	return c, appendJSONEvent(ctx, tx.tx, tx.now, c.TaskID, EventCheckUpdated, c)
}

// DateChecks records deployID as the deploy the task's waiting checks that
// had none count from: the deploy that just dated their timers.
func (tx Tx) DateChecks(ctx context.Context, taskID, deployID string) error {
	waiting, err := listChecks(ctx, tx.tx, CheckFilter{TaskID: taskID, States: []checks.State{checks.Waiting}})
	if err != nil {
		return err
	}
	for _, c := range waiting {
		if c.DeployID != "" {
			continue
		}
		if _, err := tx.UpdateCheck(ctx, c.ID, func(c *Check) error {
			c.DeployID = deployID
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func getCheck(ctx context.Context, q querier, id string) (*Check, error) {
	c, err := scanCheck(q.QueryRowContext(ctx, `
SELECT `+checkColumns+`
FROM checks c
LEFT JOIN timer t ON t.id = c.timer_id
WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check %s: %w", id, ErrNotFound)
	}
	return c, err
}

func listChecks(ctx context.Context, q querier, f CheckFilter) ([]Check, error) {
	preds, args := []string{"(? = '' OR c.task_id = ?)"}, []any{f.TaskID, f.TaskID}
	if len(f.States) > 0 {
		preds = append(preds, "c.state IN (?"+strings.Repeat(", ?", len(f.States)-1)+")")
		for _, st := range f.States {
			args = append(args, st)
		}
	}
	rows, err := q.QueryContext(ctx, `
SELECT `+checkColumns+`
FROM checks c
LEFT JOIN timer t ON t.id = c.timer_id
WHERE `+strings.Join(preds, "\n    AND ")+`
ORDER BY c.task_id, c.rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("query checks: %w", err)
	}
	defer rows.Close()
	out := []Check{}
	for rows.Next() {
		c, err := scanCheck(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read checks: %w", err)
	}
	return out, nil
}

func scanCheck(row rowScanner) (*Check, error) {
	var (
		c                    Check
		offset               int64
		createdAt, decidedAt string
		dueAt                sql.NullString
	)
	err := row.Scan(&c.ID, &c.TaskID, &c.TimerID, &c.What, &offset, &c.State, &c.Evidence, &c.DeployID, &createdAt, &decidedAt, &dueAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan check: %w", err)
	}
	c.Offset = time.Duration(offset) * time.Second
	for _, f := range []struct {
		name string
		s    string
		t    *time.Time
	}{{"created_at", createdAt, &c.CreatedAt}, {"decided_at", decidedAt, &c.DecidedAt}, {"due_at", dueAt.String, &c.DueAt}} {
		at, err := parseTime(f.s)
		if err != nil {
			return nil, fmt.Errorf("check %s %s: %w", c.ID, f.name, err)
		}
		*f.t = at
	}
	return &c, nil
}
