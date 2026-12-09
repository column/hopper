// Package runlog is the laptop's record of every step it ran or was told not
// to run. It is the log of record: the daemon keeps summaries, and the full
// output stays in the files each entry names.
package runlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/column/hopper/internal/store"
)

var ErrNotFound = errors.New("no run log entry")

const schema = `
CREATE TABLE IF NOT EXISTS runlog (
    run_id           TEXT PRIMARY KEY,
    request_id       TEXT NOT NULL,
    task_id          TEXT NOT NULL,
    step             INTEGER NOT NULL,
    site             TEXT NOT NULL,
    argv             TEXT NOT NULL,
    target           TEXT NOT NULL,
    digest           TEXT NOT NULL,
    state            TEXT NOT NULL,
    started_at       TEXT NOT NULL DEFAULT '',
    ended_at         TEXT NOT NULL DEFAULT '',
    exit_code        INTEGER,
    stdout_path      TEXT NOT NULL DEFAULT '',
    stderr_path      TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    version          INTEGER NOT NULL DEFAULT 1,
    reported_version INTEGER NOT NULL DEFAULT 0,
    UNIQUE (request_id, step)
);`

// Entry is one step. Version counts its changes; the reporter records the
// version the daemon last accepted, so a change made while a report is in
// flight is reported again.
type Entry struct {
	RunID           string          `json:"run_id"`
	RequestID       string          `json:"request_id"`
	TaskID          string          `json:"task_id"`
	Step            int             `json:"step"`
	Site            string          `json:"site"`
	Argv            []string        `json:"argv"`
	Target          json.RawMessage `json:"target"`
	Digest          string          `json:"digest"`
	State           store.RunState  `json:"state"`
	StartedAt       time.Time       `json:"started_at,omitzero"`
	EndedAt         time.Time       `json:"ended_at,omitzero"`
	ExitCode        *int            `json:"exit_code,omitempty"`
	StdoutPath      string          `json:"stdout_path,omitempty"`
	StderrPath      string          `json:"stderr_path,omitempty"`
	Summary         string          `json:"summary,omitempty"`
	Version         int             `json:"version"`
	ReportedVersion int             `json:"reported_version"`
}

type Log struct {
	db *sql.DB
}

func Open(ctx context.Context, db *sql.DB) (*Log, error) {
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, fmt.Errorf("create runlog table: %w", err)
	}
	return &Log{db: db}, nil
}

const columns = `run_id, request_id, task_id, step, site, argv, target, digest, state, started_at, ended_at,
exit_code, stdout_path, stderr_path, summary, version, reported_version`

func (l *Log) Create(ctx context.Context, e Entry) error {
	return create(ctx, l.db, e)
}

// CreateIn records e in tx, so it commits with the decision that made it.
func (l *Log) CreateIn(
	ctx context.Context,
	tx *sql.Tx,
	e Entry,
) error {
	return create(ctx, tx, e)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func create(
	ctx context.Context,
	db execer,
	e Entry,
) error {
	if len(e.Target) == 0 {
		e.Target = json.RawMessage("{}")
	}
	argv, err := json.Marshal(e.Argv)
	if err != nil {
		return fmt.Errorf("encode argv of %s: %w", e.RunID, err)
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO runlog (`+columns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 0)`,
		e.RunID, e.RequestID, e.TaskID, e.Step, e.Site, string(argv), string(e.Target), e.Digest, e.State,
		formatTime(e.StartedAt), formatTime(e.EndedAt), exitCode(e.ExitCode), e.StdoutPath, e.StderrPath, e.Summary,
	)
	if err != nil {
		return fmt.Errorf("record %s step %d: %w", e.RequestID, e.Step, err)
	}
	return nil
}

// Update changes an entry: what it ran, where its output is and how it ended.
func (l *Log) Update(
	ctx context.Context,
	runID string,
	update func(*Entry),
) (*Entry, error) {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()
	e, err := get(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	update(e)
	e.Version++
	if len(e.Target) == 0 {
		e.Target = json.RawMessage("{}")
	}
	argv, err := json.Marshal(e.Argv)
	if err != nil {
		return nil, fmt.Errorf("encode argv of %s: %w", runID, err)
	}
	_, err = tx.ExecContext(ctx, `
UPDATE runlog
SET
    argv = ?,
    target = ?,
    state = ?,
    started_at = ?,
    ended_at = ?,
    exit_code = ?,
    stdout_path = ?,
    stderr_path = ?,
    summary = ?,
    version = ?
WHERE run_id = ?`, string(argv), string(e.Target), e.State, formatTime(e.StartedAt), formatTime(e.EndedAt),
		exitCode(e.ExitCode), e.StdoutPath, e.StderrPath, e.Summary, e.Version, runID)
	if err != nil {
		return nil, fmt.Errorf("update run log %s: %w", runID, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit run log %s: %w", runID, err)
	}
	return e, nil
}

func (l *Log) Get(ctx context.Context, runID string) (*Entry, error) {
	return get(ctx, l.db, runID)
}

func (l *Log) ListRequest(ctx context.Context, requestID string) ([]Entry, error) {
	return l.list(ctx, `WHERE request_id = ?`, requestID)
}

// ListUnreported returns entries with a change the daemon has not accepted,
// in step order within each request.
func (l *Log) ListUnreported(ctx context.Context) ([]Entry, error) {
	return l.list(ctx, `WHERE version > reported_version`)
}

func (l *Log) ListInState(ctx context.Context, state store.RunState) ([]Entry, error) {
	return l.list(ctx, `WHERE state = ?`, state)
}

func (l *Log) MarkReported(
	ctx context.Context,
	runID string,
	version int,
) error {
	_, err := l.db.ExecContext(ctx, `
UPDATE runlog
SET reported_version = ?
WHERE
    run_id = ?
    AND reported_version < ?`, version, runID, version)
	if err != nil {
		return fmt.Errorf("mark %s reported: %w", runID, err)
	}
	return nil
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func get(
	ctx context.Context,
	q querier,
	runID string,
) (*Entry, error) {
	e, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM runlog WHERE run_id = ?`, runID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%s: %w", runID, ErrNotFound)
	}
	return e, err
}

func (l *Log) list(
	ctx context.Context,
	where string,
	args ...any,
) ([]Entry, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT `+columns+` FROM runlog `+where+` ORDER BY request_id, step`, args...)
	if err != nil {
		return nil, fmt.Errorf("query run log: %w", err)
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, *e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read run log: %w", err)
	}
	return entries, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scan(row rowScanner) (*Entry, error) {
	var (
		e                  Entry
		argv, target       string
		startedAt, endedAt string
		code               sql.NullInt64
	)
	err := row.Scan(&e.RunID, &e.RequestID, &e.TaskID, &e.Step, &e.Site, &argv, &target, &e.Digest, &e.State,
		&startedAt, &endedAt, &code, &e.StdoutPath, &e.StderrPath, &e.Summary, &e.Version, &e.ReportedVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan run log: %w", err)
	}
	if err := json.Unmarshal([]byte(argv), &e.Argv); err != nil {
		return nil, fmt.Errorf("run log %s argv: %w", e.RunID, err)
	}
	e.Target = json.RawMessage(target)
	if code.Valid {
		c := int(code.Int64)
		e.ExitCode = &c
	}
	if e.StartedAt, err = parseTime(startedAt); err != nil {
		return nil, fmt.Errorf("run log %s started_at: %w", e.RunID, err)
	}
	if e.EndedAt, err = parseTime(endedAt); err != nil {
		return nil, fmt.Errorf("run log %s ended_at: %w", e.RunID, err)
	}
	return &e, nil
}

func exitCode(code *int) sql.NullInt64 {
	if code == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*code), Valid: true}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", s, err)
	}
	return t, nil
}
