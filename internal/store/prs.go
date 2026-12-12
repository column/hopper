package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

type PRState string

const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

const (
	EventPRUpdated EventType = "pr.updated"
	// EventPRForgotten is a task's merged PR set aside, as its next ship
	// attempt opens one of its own.
	EventPRForgotten EventType = "pr.forgotten"
)

// PRReview is a reviewer's last approving or change-requesting review of a
// PR; State is GitHub's, APPROVED or CHANGES_REQUESTED.
type PRReview struct {
	Login string `json:"login"`
	State string `json:"state"`
}

// PR is the last the watcher read of a task's pull request. Review is
// GitHub's reviewDecision; Reviewers are who was asked or has reviewed;
// Reviews are each reviewer's standing verdict; Failing are the failing
// required checks' names.
type PR struct {
	TaskID          string          `json:"task_id"`
	Number          int             `json:"number"`
	URL             string          `json:"url"`
	HeadSHA         string          `json:"head_sha"`
	State           PRState         `json:"state"`
	CI              string          `json:"ci"`
	Mergeable       string          `json:"mergeable"`
	Review          string          `json:"review"`
	Reviewers       []string        `json:"reviewers"`
	Reviews         []PRReview      `json:"reviews"`
	Failing         []string        `json:"failing"`
	RebaseHead      string          `json:"rebase_head,omitempty"`
	ReviewbotRounds ReviewbotRounds `json:"reviewbot_rounds,omitzero"`
	// MergeSHA and MergedAt are the merge commit and time of a merged PR.
	MergeSHA  string    `json:"merge_sha,omitempty"`
	MergedAt  time.Time `json:"merged_at,omitzero"`
	CheckedAt time.Time `json:"checked_at"`
}

// ReviewbotRounds are the heads reviewbot requested changes on since it last
// approved, and when that approval was.
type ReviewbotRounds struct {
	Heads []string  `json:"heads,omitempty"`
	Since time.Time `json:"since,omitzero"`
}

func (r ReviewbotRounds) equal(o ReviewbotRounds) bool {
	return slices.Equal(r.Heads, o.Heads) && r.Since.Equal(o.Since)
}

// same reports whether p and o differ only in when they were read.
func (p PR) same(o PR) bool {
	return p.Number == o.Number && p.URL == o.URL && p.HeadSHA == o.HeadSHA && p.State == o.State && p.CI == o.CI &&
		p.Mergeable == o.Mergeable && p.Review == o.Review && slices.Equal(p.Reviewers, o.Reviewers) && slices.Equal(p.Reviews, o.Reviews) &&
		slices.Equal(p.Failing, o.Failing) && p.RebaseHead == o.RebaseHead && p.ReviewbotRounds.equal(o.ReviewbotRounds) &&
		p.MergeSHA == o.MergeSHA && p.MergedAt.Equal(o.MergedAt)
}

const prColumns = `task_id, number, url, head_sha, state, ci, mergeable, review, reviewers, reviews, failing, rebase_head, checked_at, reviewbot_rounds, merge_sha, merged_at`

func (s *Store) GetPR(ctx context.Context, taskID string) (*PR, error) {
	return getPR(ctx, s.db, taskID)
}

func (tx Tx) GetPR(ctx context.Context, taskID string) (*PR, error) {
	return getPR(ctx, tx.tx, taskID)
}

// ListPRs returns every PR hopper has read, by task.
func (s *Store) ListPRs(ctx context.Context) ([]PR, error) {
	return listPRs(ctx, s.db)
}

// ListTasksWithPRs reads the tasks filter lists and every task's PR, by task
// ID, at one moment: a PR's merge and the stage it moves its task to are
// written together, so one is never seen without the other.
func (s *Store) ListTasksWithPRs(ctx context.Context, filter TaskFilter) ([]Task, map[string]PR, error) {
	var (
		tasks []Task
		prs   []PR
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		if tasks, err = listTasks(ctx, tx, filter); err != nil {
			return err
		}
		prs, err = listPRs(ctx, tx)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	byTask := make(map[string]PR, len(prs))
	for _, p := range prs {
		byTask[p.TaskID] = p
	}
	return tasks, byTask, nil
}

func listPRs(ctx context.Context, q querier) ([]PR, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+prColumns+`
FROM pr
ORDER BY task_id`)
	if err != nil {
		return nil, fmt.Errorf("query prs: %w", err)
	}
	defer rows.Close()
	prs := []PR{}
	for rows.Next() {
		p, err := scanPR(rows)
		if err != nil {
			return nil, err
		}
		prs = append(prs, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read prs: %w", err)
	}
	return prs, nil
}

// SavePR records p as the task's PR, read at tx's time. A change other than
// the time it was read adds a pr.updated event. It reports whether anything
// but the time changed.
func (tx Tx) SavePR(ctx context.Context, p PR) (bool, error) {
	switch p.State {
	case PROpen, PRMerged, PRClosed:
	default:
		return false, fmt.Errorf("save pr of %s: unknown state %q", p.TaskID, p.State)
	}
	if p.Reviewers == nil {
		p.Reviewers = []string{}
	}
	if p.Reviews == nil {
		p.Reviews = []PRReview{}
	}
	if p.Failing == nil {
		p.Failing = []string{}
	}
	p.CheckedAt = storedTime(tx.now)
	p.MergedAt = storedTime(p.MergedAt)
	prev, err := tx.GetPR(ctx, p.TaskID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	reviewers, err := json.Marshal(p.Reviewers)
	if err != nil {
		return false, fmt.Errorf("encode reviewers: %w", err)
	}
	reviews, err := json.Marshal(p.Reviews)
	if err != nil {
		return false, fmt.Errorf("encode reviews: %w", err)
	}
	failing, err := json.Marshal(p.Failing)
	if err != nil {
		return false, fmt.Errorf("encode failing checks: %w", err)
	}
	rounds, err := json.Marshal(p.ReviewbotRounds)
	if err != nil {
		return false, fmt.Errorf("encode reviewbot rounds: %w", err)
	}
	_, err = tx.tx.ExecContext(ctx, `
INSERT INTO pr (`+prColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (task_id) DO UPDATE SET
    number = excluded.number,
    url = excluded.url,
    head_sha = excluded.head_sha,
    state = excluded.state,
    ci = excluded.ci,
    mergeable = excluded.mergeable,
    review = excluded.review,
    reviewers = excluded.reviewers,
    reviews = excluded.reviews,
    failing = excluded.failing,
    rebase_head = excluded.rebase_head,
    checked_at = excluded.checked_at,
    reviewbot_rounds = excluded.reviewbot_rounds,
    merge_sha = excluded.merge_sha,
    merged_at = excluded.merged_at`,
		p.TaskID, p.Number, p.URL, p.HeadSHA, p.State, p.CI, p.Mergeable, p.Review, string(reviewers), string(reviews), string(failing),
		p.RebaseHead, formatTime(p.CheckedAt), string(rounds), p.MergeSHA, formatTime(p.MergedAt))
	if err != nil {
		return false, fmt.Errorf("save pr of %s: %w", p.TaskID, err)
	}
	if prev != nil && prev.same(p) {
		return false, nil
	}
	return true, appendJSONEvent(ctx, tx.tx, tx.now, p.TaskID, EventPRUpdated, &p)
}

// ForgetPR removes the task's PR record, with a pr.forgotten event naming
// it, so the watcher looks for its next PR.
func (tx Tx) ForgetPR(ctx context.Context, taskID string) error {
	p, err := tx.GetPR(ctx, taskID)
	if err != nil {
		return err
	}
	if _, err := tx.tx.ExecContext(ctx, `DELETE FROM pr WHERE task_id = ?`, taskID); err != nil {
		return fmt.Errorf("forget pr of %s: %w", taskID, err)
	}
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventPRForgotten, p)
}

func getPR(ctx context.Context, q querier, taskID string) (*PR, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+prColumns+`
FROM pr
WHERE task_id = ?`, taskID)
	p, err := scanPR(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("pr of %s: %w", taskID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read pr of %s: %w", taskID, err)
	}
	return p, nil
}

func scanPR(row rowScanner) (*PR, error) {
	var (
		p                                              PR
		reviewers, reviews, failing, checkedAt, rounds string
		mergedAt                                       string
	)
	err := row.Scan(&p.TaskID, &p.Number, &p.URL, &p.HeadSHA, &p.State, &p.CI, &p.Mergeable, &p.Review,
		&reviewers, &reviews, &failing, &p.RebaseHead, &checkedAt, &rounds, &p.MergeSHA, &mergedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan pr: %w", err)
	}
	if err := json.Unmarshal([]byte(reviewers), &p.Reviewers); err != nil {
		return nil, fmt.Errorf("pr of %s reviewers: %w", p.TaskID, err)
	}
	if err := json.Unmarshal([]byte(reviews), &p.Reviews); err != nil {
		return nil, fmt.Errorf("pr of %s reviews: %w", p.TaskID, err)
	}
	if err := json.Unmarshal([]byte(failing), &p.Failing); err != nil {
		return nil, fmt.Errorf("pr of %s failing: %w", p.TaskID, err)
	}
	if err := json.Unmarshal([]byte(rounds), &p.ReviewbotRounds); err != nil {
		return nil, fmt.Errorf("pr of %s reviewbot rounds: %w", p.TaskID, err)
	}
	if p.CheckedAt, err = parseTime(checkedAt); err != nil {
		return nil, fmt.Errorf("pr of %s checked_at: %w", p.TaskID, err)
	}
	if p.MergedAt, err = parseTime(mergedAt); err != nil {
		return nil, fmt.Errorf("pr of %s merged_at: %w", p.TaskID, err)
	}
	return &p, nil
}

// UpdateWaits is Store.UpdateWaits in tx.
func (tx Tx) UpdateWaits(ctx context.Context, taskID string, want map[WaitKind][]Wait) (bool, error) {
	kinds := make([]WaitKind, 0, len(want))
	for k := range want {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	changed := false
	for _, kind := range kinds {
		c, err := updateWaits(ctx, tx.tx, tx.now, taskID, kind, want[kind])
		if err != nil {
			return false, err
		}
		changed = changed || c
	}
	return changed, nil
}
