package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/column/hopper/internal/ids"
)

const EventDeployRecorded EventType = "deploy.recorded"

// DeployKind is what ended a ticket's shipping.
type DeployKind string

const (
	// DeployDeploy is the coder's hopper deployed after landing on main.
	DeployDeploy DeployKind = "deploy"
	// DeployLand is a land on main in a repo with no deploy command.
	DeployLand DeployKind = "land"
	// DeployMerge is a PR's merge with nothing left to roll out.
	DeployMerge DeployKind = "merge"
	// DeployRelease is a prod-live deploy the deploy bot reported.
	DeployRelease DeployKind = "release"
	// DeployRollout is the coder's hopper done after a merged PR's rollout.
	DeployRollout DeployKind = "rollout"
)

// Deploy is where a ship attempt of a task ended: what went live in which
// repo, the commit (SHA), what says so (Ref: a PR, commit or comment URL),
// and when.
type Deploy struct {
	ID      string     `json:"id"`
	TaskID  string     `json:"task_id"`
	Attempt int        `json:"attempt"`
	Repo    string     `json:"repo,omitempty"`
	Kind    DeployKind `json:"kind"`
	SHA     string     `json:"sha,omitempty"`
	Ref     string     `json:"ref,omitempty"`
	At      time.Time  `json:"at"`
	Note    string     `json:"note,omitempty"`
	// PR is the merged PR's URL, for a deploy that shipped one.
	PR string `json:"pr,omitempty"`
}

const deployColumns = `id, task_id, attempt, repo, kind, sha, ref, at, note, pr`

// RecordDeploy records d as the deploy of its task's current ship attempt,
// at d.At or tx's time. It returns the attempt's deploy and whether this
// call made it: an attempt that has one keeps it.
func (tx Tx) RecordDeploy(ctx context.Context, d Deploy) (*Deploy, bool, error) {
	if d.TaskID == "" || d.Kind == "" {
		return nil, false, errors.New("record deploy: missing task or kind")
	}
	t, err := getTask(ctx, tx.tx, d.TaskID)
	if err != nil {
		return nil, false, fmt.Errorf("record deploy: %w", err)
	}
	if had, err := deployOf(ctx, tx.tx, d.TaskID, t.ShipAttempt); err == nil {
		return had, false, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}
	d.ID = ids.New(ids.Deploy)
	d.Attempt = t.ShipAttempt
	if d.At.IsZero() {
		d.At = tx.now
	}
	d.At = storedTime(d.At)
	if _, err := tx.tx.ExecContext(ctx, `
INSERT INTO deploy (`+deployColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.TaskID, d.Attempt, d.Repo, d.Kind, d.SHA, d.Ref, formatTime(d.At), d.Note, d.PR); err != nil {
		return nil, false, fmt.Errorf("insert deploy of %s: %w", d.TaskID, err)
	}
	return &d, true, appendJSONEvent(ctx, tx.tx, tx.now, d.TaskID, EventDeployRecorded, &d)
}

// CurrentDeploy is the deploy of the task's current ship attempt, or
// ErrNotFound.
func (s *Store) CurrentDeploy(ctx context.Context, t Task) (*Deploy, error) {
	return deployOf(ctx, s.db, t.ID, t.ShipAttempt)
}

// CurrentDeploy is Store.CurrentDeploy in tx.
func (tx Tx) CurrentDeploy(ctx context.Context, t Task) (*Deploy, error) {
	return deployOf(ctx, tx.tx, t.ID, t.ShipAttempt)
}

// ListDeploys lists the task's deploys, oldest first, or every task's when
// taskID is empty.
func (s *Store) ListDeploys(ctx context.Context, taskID string) ([]Deploy, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+deployColumns+`
FROM deploy
WHERE ? = '' OR task_id = ?
ORDER BY task_id, attempt`, taskID, taskID)
	if err != nil {
		return nil, fmt.Errorf("query deploys: %w", err)
	}
	defer rows.Close()
	deploys := []Deploy{}
	for rows.Next() {
		d, err := scanDeploy(rows)
		if err != nil {
			return nil, err
		}
		deploys = append(deploys, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read deploys: %w", err)
	}
	return deploys, nil
}

// GetDeploy reads deploy id, or ErrNotFound.
func (tx Tx) GetDeploy(ctx context.Context, id string) (*Deploy, error) {
	d, err := scanDeploy(tx.tx.QueryRowContext(ctx, `
SELECT `+deployColumns+`
FROM deploy
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("deploy %s: %w", id, ErrNotFound)
	}
	return d, err
}

func deployOf(ctx context.Context, q querier, taskID string, attempt int) (*Deploy, error) {
	d, err := scanDeploy(q.QueryRowContext(ctx, `
SELECT `+deployColumns+`
FROM deploy
WHERE
    task_id = ?
    AND attempt = ?`, taskID, attempt))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("deploy of %s attempt %d: %w", taskID, attempt, ErrNotFound)
	}
	return d, err
}

func scanDeploy(row rowScanner) (*Deploy, error) {
	var (
		d  Deploy
		at string
	)
	err := row.Scan(&d.ID, &d.TaskID, &d.Attempt, &d.Repo, &d.Kind, &d.SHA, &d.Ref, &at, &d.Note, &d.PR)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan deploy: %w", err)
	}
	if d.At, err = parseTime(at); err != nil {
		return nil, fmt.Errorf("deploy %s at: %w", d.ID, err)
	}
	return &d, nil
}

// UpgradePending reports whether the one-off upgrade name, which a migration
// asked for, is still to do.
func (s *Store) UpgradePending(ctx context.Context, name string) (bool, error) {
	var doneAt string
	err := s.db.QueryRowContext(ctx, `SELECT done_at FROM upgrade WHERE name = ?`, name).Scan(&doneAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read upgrade %s: %w", name, err)
	}
	return doneAt == "", nil
}

// FinishUpgrade records the upgrade name as done.
func (tx Tx) FinishUpgrade(ctx context.Context, name string) error {
	if _, err := tx.tx.ExecContext(ctx, `UPDATE upgrade SET done_at = ? WHERE name = ?`, formatTime(tx.now), name); err != nil {
		return fmt.Errorf("finish upgrade %s: %w", name, err)
	}
	return nil
}
