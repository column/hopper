package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

type RunState string

const RunPending RunState = "pending"

const EventRunCreated EventType = "run.created"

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
}

const runColumns = `id, request_id, step, site, tool, target, argv, state, started_at, ended_at, exit_code, summary, output_ref`

func (s *Store) ListRuns(ctx context.Context, requestID string) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `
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
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.RequestID, r.Step, r.Site, r.Tool, string(r.Target), string(argv), r.State,
		formatTime(r.StartedAt), formatTime(r.EndedAt), exitCode, r.Summary, r.OutputRef,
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

func scanRun(row rowScanner) (*Run, error) {
	var (
		r                  Run
		target, argv       string
		startedAt, endedAt string
		exitCode           sql.NullInt64
	)
	err := row.Scan(
		&r.ID, &r.RequestID, &r.Step, &r.Site, &r.Tool, &target, &argv, &r.State,
		&startedAt, &endedAt, &exitCode, &r.Summary, &r.OutputRef,
	)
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
