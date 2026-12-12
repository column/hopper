package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/column/hopper/internal/ids"
)

type TaskKind string

const (
	TaskKindTask TaskKind = "task"
	TaskKindChat TaskKind = "chat"
	// TaskKindPlan is a plan: its agent shapes the work with Ben, slices it
	// into tickets that hopper files under the plan's own ticket, and the
	// plan follows them until every one has landed or been dropped.
	TaskKindPlan TaskKind = "plan"
)

type Stage string

const (
	StageQueued Stage = "queued"
	StageCoding Stage = "coding"
	StageReview Stage = "review"
	StagePR     Stage = "pr"
	// StageRollout is a merged PR with work left to apply or verify; the
	// coder's hopper done ends it.
	StageRollout Stage = "rollout"
	StageLanding Stage = "landing"
	StageLanded  Stage = "landed"
	StageClosed  Stage = "closed"
	// StageChecking is a closed ticket reopened to run a later check that
	// came due: a coder in a scratch worktree runs it, and the task closes
	// again quietly once its checks pass.
	StageChecking Stage = "checking"

	// A plan's stages, in order; a plan closed by hand is StageClosed.
	StageShaping      Stage = "shaping"
	StageSlicing      Stage = "slicing"
	StageFiling       Stage = "filing"
	StageImplementing Stage = "implementing"
	StageDone         Stage = "done"
)

type Task struct {
	ID        string    `json:"id"`
	Kind      TaskKind  `json:"kind"`
	Ticket    string    `json:"ticket,omitempty"`
	Title     string    `json:"title"`
	Repo      string    `json:"repo,omitempty"`
	ParentID  string    `json:"parent_id,omitempty"`
	Branch    string    `json:"branch,omitempty"`
	Worktree  string    `json:"worktree,omitempty"`
	Stage     Stage     `json:"stage,omitempty"`
	Autonomy  string    `json:"autonomy,omitempty"`
	PRURL     string    `json:"pr_url,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ClosedAt  time.Time `json:"closed_at,omitzero"`
	// StartError is why the last start failed; StartAttempts counts them.
	StartError    string `json:"start_error,omitempty"`
	StartAttempts int    `json:"start_attempts,omitempty"`
	// LandedSHA is the commit on main a land: main repo's task landed as, and
	// DeployedAt when the coder deployed it.
	LandedSHA  string    `json:"landed_sha,omitempty"`
	DeployedAt time.Time `json:"deployed_at,omitzero"`
	// ApprovalAction is the step Ben's answer on the diff approved: land, pr,
	// or any when he answered in words. ApprovalPatch is the stable patch ID
	// of the diff he saw, so the approval lapses when the diff changes.
	ApprovalAction string `json:"approval_action,omitempty"`
	ApprovalPatch  string `json:"approval_patch,omitempty"`
	// PausedAt is when the task was paused, and PauseReason why: a paused
	// task stops at the end of its turn, keeps its worktree, and is sent
	// nothing and started by nothing until it is resumed.
	PausedAt    time.Time `json:"paused_at,omitzero"`
	PauseReason string    `json:"pause_reason,omitempty"`
	// Retro is where the task's retro stands. HeldClose is the close card
	// held back while it runs, as its JSON payload.
	Retro     RetroState `json:"retro,omitempty"`
	HeldClose string     `json:"held_close,omitempty"`
	// ShipAttempt counts the times the task's work set out to ship: a fix
	// to work that shipped is the next attempt, with a deploy of its own.
	ShipAttempt int `json:"ship_attempt"`
}

// RetroState is where a task's retro stands: none asked yet, asked of the
// coder, or over.
type RetroState string

const (
	RetroAsked RetroState = "asked"
	RetroDone  RetroState = "done"
)

// Paused reports whether the task is paused.
func (t Task) Paused() bool { return !t.PausedAt.IsZero() }

type TaskFilter struct {
	IncludeClosed bool
}

const taskColumns = `id, kind, ticket, title, repo, parent_id, branch, worktree, stage, autonomy,
pr_url, created_at, closed_at, start_error, start_attempts, landed_sha, deployed_at, approval_action, approval_patch,
paused_at, pause_reason, retro, held_close, ship_attempt`

// CreateTask creates the task and the waits it starts with, which may leave
// TaskID empty.
// ErrTicketTaken is CreateTask's answer, as a *TicketTakenError, for a ticket
// that already has a task.
var ErrTicketTaken = errors.New("the ticket already has a task")

type TicketTakenError struct {
	Ticket string
	TaskID string
}

func (e *TicketTakenError) Error() string {
	return e.Ticket + " already has task " + e.TaskID
}

func (e *TicketTakenError) Is(target error) bool {
	return target == ErrTicketTaken
}

func (s *Store) CreateTask(ctx context.Context, t Task, waits ...Wait) (*Task, error) {
	var created *Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		if created, err = s.createTaskTx(ctx, tx, t); err != nil {
			return err
		}
		for _, w := range waits {
			w.TaskID = created.ID
			if err := insertWait(ctx, tx, s.now(), &w); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && t.Ticket != "" {
		// A ticket has one task (index task_ticket). The failed insert is read
		// again after the rollback, so a task another writer made first is
		// seen whatever the driver called the failure.
		var id string
		lookErr := s.db.QueryRowContext(ctx, `SELECT id FROM task WHERE ticket = ?`, t.Ticket).Scan(&id)
		if lookErr == nil {
			return nil, &TicketTakenError{Ticket: t.Ticket, TaskID: id}
		}
		if !errors.Is(lookErr, sql.ErrNoRows) {
			return nil, errors.Join(err, fmt.Errorf("look for the task of %s: %w", t.Ticket, lookErr))
		}
	}
	if err != nil {
		return nil, err
	}
	return created, nil
}

// createTaskTx gives t its ID, creation time and the stage its kind starts
// in, and inserts it.
func (s *Store) createTaskTx(ctx context.Context, tx *sql.Tx, t Task) (*Task, error) {
	if t.Kind == "" {
		t.Kind = TaskKindTask
	}
	switch {
	case t.Kind != TaskKindTask && t.Kind != TaskKindChat && t.Kind != TaskKindPlan:
		return nil, fmt.Errorf("create task: unknown kind %q", t.Kind)
	case t.Kind == TaskKindTask && t.Stage == "":
		t.Stage = StageQueued
	case t.Kind == TaskKindPlan && t.Stage == "":
		t.Stage = StageShaping
	}
	now := s.now()
	t.ID = ids.New(ids.Task)
	t.ShipAttempt = max(t.ShipAttempt, 1)
	t.CreatedAt = now
	normalizeTimes(&t)
	if err := insertTask(ctx, tx, now, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func insertTask(ctx context.Context, tx *sql.Tx, now time.Time, t *Task) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO task (`+taskColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, taskValues(t)...)
	if err != nil {
		return fmt.Errorf("insert task: %w", err)
	}
	return appendTaskEvent(ctx, tx, now, EventTaskCreated, t)
}

func (s *Store) GetTask(ctx context.Context, id string) (*Task, error) {
	return getTask(ctx, s.db, id)
}

func (s *Store) ListTasks(ctx context.Context, filter TaskFilter) ([]Task, error) {
	return listTasks(ctx, s.db, filter)
}

func listTasks(ctx context.Context, q querier, filter TaskFilter) ([]Task, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+taskColumns+`
FROM task
WHERE ? OR closed_at = ''
ORDER BY created_at, rowid`, filter.IncludeClosed)
	if err != nil {
		return nil, fmt.Errorf("query tasks: %w", err)
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, *t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read tasks: %w", err)
	}
	return tasks, nil
}

func (s *Store) UpdateTask(
	ctx context.Context,
	id string,
	update func(*Task) error,
) (*Task, error) {
	var updated *Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = updateTask(ctx, tx, s.now(), id, update)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// ErrHeld is ClaimTask's answer for a task that has a wait or an open
// request.
var ErrHeld = errors.New("the task is held")

// ErrSessionLive is a checker's start's answer when the task's coder already
// runs: starting another would put two agents in one worktree.
var ErrSessionLive = errors.New("the role already has a live session")

// ClaimTask updates the task as UpdateTask does, but only while it has no
// wait and no open request that holds it, checked in the same transaction: a
// hold that lands after the caller looked still stops the update.
func (s *Store) ClaimTask(
	ctx context.Context,
	id string,
	holds func(Request) bool,
	update func(*Task) error,
) (*Task, error) {
	var updated *Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var waiting bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM wait WHERE task_id = ?)`, id).Scan(&waiting)
		if err != nil {
			return fmt.Errorf("look for waits on task %s: %w", id, err)
		}
		open, err := listRequests(ctx, tx, RequestFilter{TaskID: id})
		if err != nil {
			return err
		}
		if waiting || slices.ContainsFunc(open, holds) {
			return fmt.Errorf("claim task %s: %w", id, ErrHeld)
		}
		updated, err = updateTask(ctx, tx, s.now(), id, update)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// UpdateTaskRaising updates the task and, when update returns a request,
// raises it for the task in the same transaction, so neither is seen without
// the other.
func (s *Store) UpdateTaskRaising(
	ctx context.Context,
	id string,
	update func(*Task) (*Request, error),
) (*Task, *Request, error) {
	var (
		updated *Task
		raised  *Request
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = updateTask(ctx, tx, s.now(), id, func(t *Task) error {
			raised, err = update(t)
			return err
		})
		if err != nil || raised == nil {
			return err
		}
		raised.TaskID = id
		return insertRequest(ctx, tx, s.now(), raised, nil)
	})
	if err != nil {
		return nil, nil, err
	}
	return updated, raised, nil
}

func updateTask(
	ctx context.Context,
	tx *sql.Tx,
	now time.Time,
	id string,
	update func(*Task) error,
) (*Task, error) {
	t, err := getTask(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := update(t); err != nil {
		return nil, err
	}
	if t.ID != id {
		return nil, fmt.Errorf("update task %s: the ID cannot change", id)
	}
	normalizeTimes(t)
	values := taskValues(t)
	_, err = tx.ExecContext(ctx, `
UPDATE task
SET
    kind = ?,
    ticket = ?,
    title = ?,
    repo = ?,
    parent_id = ?,
    branch = ?,
    worktree = ?,
    stage = ?,
    autonomy = ?,
    pr_url = ?,
    created_at = ?,
    closed_at = ?,
    start_error = ?,
    start_attempts = ?,
    landed_sha = ?,
    deployed_at = ?,
    approval_action = ?,
    approval_patch = ?,
    paused_at = ?,
    pause_reason = ?,
    retro = ?,
    held_close = ?,
    ship_attempt = ?
WHERE id = ?`, append(values[1:], id)...)
	if err != nil {
		return nil, fmt.Errorf("update task %s: %w", id, err)
	}
	if err := appendTaskEvent(ctx, tx, now, EventTaskUpdated, t); err != nil {
		return nil, err
	}
	return t, nil
}

func getTask(
	ctx context.Context,
	q querier,
	id string,
) (*Task, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+taskColumns+`
FROM task
WHERE id = ?`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("task %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(row rowScanner) (*Task, error) {
	var (
		t                    Task
		createdAt, closedAt  string
		deployedAt, pausedAt string
	)
	err := row.Scan(
		&t.ID, &t.Kind, &t.Ticket, &t.Title, &t.Repo, &t.ParentID, &t.Branch, &t.Worktree, &t.Stage, &t.Autonomy,
		&t.PRURL, &createdAt, &closedAt, &t.StartError, &t.StartAttempts,
		&t.LandedSHA, &deployedAt, &t.ApprovalAction, &t.ApprovalPatch,
		&pausedAt, &t.PauseReason, &t.Retro, &t.HeldClose, &t.ShipAttempt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan task: %w", err)
	}
	if t.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("task %s created_at: %w", t.ID, err)
	}
	if t.ClosedAt, err = parseTime(closedAt); err != nil {
		return nil, fmt.Errorf("task %s closed_at: %w", t.ID, err)
	}
	if t.DeployedAt, err = parseTime(deployedAt); err != nil {
		return nil, fmt.Errorf("task %s deployed_at: %w", t.ID, err)
	}
	if t.PausedAt, err = parseTime(pausedAt); err != nil {
		return nil, fmt.Errorf("task %s paused_at: %w", t.ID, err)
	}
	return &t, nil
}

func normalizeTimes(t *Task) {
	t.CreatedAt = storedTime(t.CreatedAt)
	t.ClosedAt = storedTime(t.ClosedAt)
	t.DeployedAt = storedTime(t.DeployedAt)
	t.PausedAt = storedTime(t.PausedAt)
}

func taskValues(t *Task) []any {
	return []any{
		t.ID, t.Kind, t.Ticket, t.Title, t.Repo, t.ParentID, t.Branch, t.Worktree, t.Stage, t.Autonomy,
		t.PRURL, formatTime(t.CreatedAt), formatTime(t.ClosedAt),
		t.StartError, t.StartAttempts, t.LandedSHA, formatTime(t.DeployedAt),
		t.ApprovalAction, t.ApprovalPatch,
		formatTime(t.PausedAt), t.PauseReason, t.Retro, t.HeldClose, t.ShipAttempt,
	}
}

// LastInStage is when the task was last recorded in stage: its last create
// or update while it was there. It is zero when the task was never in the
// stage.
func (s *Store) LastInStage(ctx context.Context, taskID string, stage Stage) (time.Time, error) {
	var at string
	err := s.db.QueryRowContext(ctx, `
SELECT at
FROM event
WHERE
    task_id = ?1
    AND type IN (?2, ?3)
    AND json_extract(payload, '$.stage') = ?4
ORDER BY seq DESC
LIMIT 1`, taskID, EventTaskCreated, EventTaskUpdated, stage).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read when %s was last in %s: %w", taskID, stage, err)
	}
	return parseTime(at)
}

// StageSince is when the task last moved into stage: its first create or
// update in the stage after the last one in another. It is zero when the task
// was never in the stage.
func (s *Store) StageSince(ctx context.Context, taskID string, stage Stage) (time.Time, error) {
	var at string
	err := s.db.QueryRowContext(ctx, `
SELECT at
FROM event
WHERE
    task_id = ?1
    AND type IN (?2, ?3)
    AND json_extract(payload, '$.stage') = ?4
    AND seq > COALESCE((
        SELECT MAX(seq)
        FROM event
        WHERE task_id = ?1 AND type IN (?2, ?3) AND json_extract(payload, '$.stage') != ?4
    ), 0)
ORDER BY seq
LIMIT 1`, taskID, EventTaskCreated, EventTaskUpdated, stage).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read when %s moved to %s: %w", taskID, stage, err)
	}
	return parseTime(at)
}
