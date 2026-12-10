package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type RunState string

const (
	RunPending RunState = "pending"
	// RunApproved is a step Ben approved that has not started yet.
	RunApproved  RunState = "approved"
	RunRunning   RunState = "running"
	RunSucceeded RunState = "succeeded"
	RunFailed    RunState = "failed"
	RunDenied    RunState = "denied"
	RunSkipped   RunState = "skipped"
	// RunOmitted is a step Ben left out when he approved the rest: it never
	// runs, and the steps after it run as if it had succeeded.
	RunOmitted RunState = "omitted"
	// RunUnknown is a step that was interrupted, so whether it took effect
	// is not known. It is never run again automatically.
	RunUnknown RunState = "unknown"
)

func (s RunState) Final() bool {
	switch s {
	case RunSucceeded, RunFailed, RunDenied, RunSkipped, RunUnknown, RunOmitted:
		return true
	}
	return false
}

// Passed is whether the run goes on after a step in this state: it
// succeeded, or Ben left it out.
func (s RunState) Passed() bool {
	return s == RunSucceeded || s == RunOmitted
}

const (
	EventRunCreated EventType = "run.created"
	EventRunUpdated EventType = "run.updated"
)

// Run is one step of a run request: the command the daemon composed from it.
// The laptop composes the step again itself before it executes anything.
type Run struct {
	ID        string          `json:"id"`
	RequestID string          `json:"request_id"`
	Step      int             `json:"step"`
	Site      string          `json:"site"`
	Tool      string          `json:"tool"`
	Target    json.RawMessage `json:"target"`
	Argv      []string        `json:"argv"`
	State     RunState        `json:"state"`
	StartedAt time.Time       `json:"started_at,omitzero"`
	EndedAt   time.Time       `json:"ended_at,omitzero"`
	ExitCode  *int            `json:"exit_code,omitempty"`
	Summary   string          `json:"summary,omitempty"`
	OutputRef string          `json:"output_ref,omitempty"`
	// RunGrantID is the grant that approved the step, if one did.
	RunGrantID string `json:"run_grant_id,omitempty"`
}

const runColumns = `id, request_id, step, site, tool, target, argv, state, started_at, ended_at, exit_code, summary, output_ref,
run_grant_id`

func (s *Store) GetRun(ctx context.Context, id string) (*Run, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT `+runColumns+`
FROM run
WHERE id = ?`, id)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("run %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Store) ListRuns(ctx context.Context, requestID string) ([]Run, error) {
	return listRuns(ctx, s.db, requestID)
}

// RunRecord is a run request, its steps in order, and the wait its task holds
// for it, if any.
type RunRecord struct {
	Request Request
	Steps   []Run
	Wait    *Wait
}

func (s *Store) GetRunRecord(ctx context.Context, requestID string) (*RunRecord, error) {
	return readRunRecord(ctx, s.db, requestID)
}

// UpdateRunRequest reads a run request with its steps and wait, lets update
// change them, and writes back what changed in one transaction, with an event
// for each record. The only changes allowed to the request are answering it
// and cancelling it, as its agent does when it withdraws the run. A
// wait set where there was none is created for the request; one removed is
// ended.
func (s *Store) UpdateRunRequest(
	ctx context.Context,
	requestID string,
	update func(*RunRecord) error,
) (*RunRecord, error) {
	var updated *RunRecord
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		before, err := readRunRecord(ctx, tx, requestID)
		if err != nil {
			return err
		}
		rec, err := readRunRecord(ctx, tx, requestID)
		if err != nil {
			return err
		}
		if err := update(rec); err != nil {
			return err
		}
		now := s.now()
		if err := writeRunRequest(ctx, tx, now, &before.Request, &rec.Request); err != nil {
			return err
		}
		if err := writeRunSteps(ctx, tx, now, before.Steps, rec.Steps, rec.Request.TaskID); err != nil {
			return err
		}
		if err := writeRunWait(ctx, tx, now, before, rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func readRunRecord(
	ctx context.Context,
	q querier,
	requestID string,
) (*RunRecord, error) {
	req, err := getRequest(ctx, q, requestID)
	if err != nil {
		return nil, err
	}
	if req.Type != RequestRun {
		return nil, fmt.Errorf("request %s is a %s, not a run", requestID, req.Type)
	}
	steps, err := listRuns(ctx, q, requestID)
	if err != nil {
		return nil, err
	}
	wait, err := getWait(ctx, q, req.TaskID, WaitRun, requestID)
	if err != nil {
		return nil, err
	}
	return &RunRecord{Request: *req, Steps: steps, Wait: wait}, nil
}

func writeRunRequest(
	ctx context.Context,
	q querier,
	now time.Time,
	before, after *Request,
) error {
	normalizeRequestTimes(after)
	if same(before, after) {
		return nil
	}
	open := before.State == RequestOpen
	event := EventRequestAnswered
	if after.State == RequestCancelled {
		event = EventRequestCancelled
	}
	closing := open && (after.State == RequestAnswered || after.State == RequestCancelled)
	unchanged := after.ID == before.ID && after.TaskID == before.TaskID && after.Type == before.Type &&
		bytes.Equal(after.Payload, before.Payload) && after.SessionID == before.SessionID
	if !closing || !unchanged {
		return fmt.Errorf("update run request %s: only answering or cancelling an open request is allowed", before.ID)
	}
	if err := writeRequest(ctx, q, after); err != nil {
		return err
	}
	return appendRequestEvent(ctx, q, now, event, after)
}

func writeRunSteps(
	ctx context.Context,
	q querier,
	now time.Time,
	before, after []Run,
	taskID string,
) error {
	if len(after) != len(before) {
		return fmt.Errorf("update run steps: %d steps became %d", len(before), len(after))
	}
	for i := range after {
		r := &after[i]
		if r.ID != before[i].ID || r.RequestID != before[i].RequestID || r.Step != before[i].Step {
			return fmt.Errorf("update run %s: its ID, request and step cannot change", before[i].ID)
		}
		r.StartedAt, r.EndedAt = storedTime(r.StartedAt), storedTime(r.EndedAt)
		if same(&before[i], r) {
			continue
		}
		if err := updateRun(ctx, q, now, taskID, r); err != nil {
			return err
		}
	}
	return nil
}

func writeRunWait(
	ctx context.Context,
	q querier,
	now time.Time,
	before, after *RunRecord,
) error {
	switch {
	case before.Wait == nil && after.Wait != nil:
		after.Wait.TaskID, after.Wait.Kind, after.Wait.Key = after.Request.TaskID, WaitRun, after.Request.ID
		return insertWait(ctx, q, now, after.Wait)
	case before.Wait != nil && after.Wait == nil:
		return deleteWait(ctx, q, now, before.Wait)
	}
	return nil
}

func same(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

func listRuns(
	ctx context.Context,
	q querier,
	requestID string,
) ([]Run, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+runColumns+`
FROM run
WHERE request_id = ?
ORDER BY step`, requestID)
	if err != nil {
		return nil, fmt.Errorf("query runs of %s: %w", requestID, err)
	}
	defer rows.Close()

	var runs []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read runs of %s: %w", requestID, err)
	}
	return runs, nil
}

func insertRun(
	ctx context.Context,
	q querier,
	now time.Time,
	taskID string,
	r *Run,
) error {
	if !json.Valid(r.Target) {
		return fmt.Errorf("create run step %d: target is not valid JSON", r.Step)
	}
	argv, err := json.Marshal(r.Argv)
	if err != nil {
		return fmt.Errorf("encode run step %d argv: %w", r.Step, err)
	}
	var exitCode sql.NullInt64
	if r.ExitCode != nil {
		exitCode = sql.NullInt64{Int64: int64(*r.ExitCode), Valid: true}
	}
	_, err = q.ExecContext(ctx, `
INSERT INTO run (`+runColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.RequestID, r.Step, r.Site, r.Tool, string(r.Target), string(argv), r.State,
		formatTime(r.StartedAt), formatTime(r.EndedAt), exitCode, r.Summary, r.OutputRef, r.RunGrantID,
	)
	if err != nil {
		return fmt.Errorf("insert run step %d: %w", r.Step, err)
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode run %s: %w", r.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: taskID, Type: EventRunCreated, Payload: payload})
	return err
}

func updateRun(
	ctx context.Context,
	q querier,
	now time.Time,
	taskID string,
	r *Run,
) error {
	var exitCode sql.NullInt64
	if r.ExitCode != nil {
		exitCode = sql.NullInt64{Int64: int64(*r.ExitCode), Valid: true}
	}
	_, err := q.ExecContext(ctx, `
UPDATE run
SET
    state = ?,
    started_at = ?,
    ended_at = ?,
    exit_code = ?,
    summary = ?,
    output_ref = ?,
    run_grant_id = ?
WHERE id = ?`, r.State, formatTime(r.StartedAt), formatTime(r.EndedAt), exitCode, r.Summary, r.OutputRef, r.RunGrantID, r.ID)
	if err != nil {
		return fmt.Errorf("update run %s: %w", r.ID, err)
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode run %s: %w", r.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: taskID, Type: EventRunUpdated, Payload: payload})
	return err
}

func scanRun(row rowScanner) (*Run, error) {
	var (
		r                  Run
		target, argv       string
		startedAt, endedAt string
		exitCode           sql.NullInt64
	)
	err := row.Scan(
		&r.ID, &r.RequestID, &r.Step, &r.Site, &r.Tool, &target, &argv, &r.State,
		&startedAt, &endedAt, &exitCode, &r.Summary, &r.OutputRef, &r.RunGrantID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan run: %w", err)
	}
	r.Target = json.RawMessage(target)
	if err := json.Unmarshal([]byte(argv), &r.Argv); err != nil {
		return nil, fmt.Errorf("run %s argv: %w", r.ID, err)
	}
	if exitCode.Valid {
		code := int(exitCode.Int64)
		r.ExitCode = &code
	}
	if r.StartedAt, err = parseTime(startedAt); err != nil {
		return nil, fmt.Errorf("run %s started_at: %w", r.ID, err)
	}
	if r.EndedAt, err = parseTime(endedAt); err != nil {
		return nil, fmt.Errorf("run %s ended_at: %w", r.ID, err)
	}
	return &r, nil
}
