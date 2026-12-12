package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	EventPlanCreated EventType = "plan.created"
	EventPlanUpdated EventType = "plan.updated"
	// EventPlanLooked is the plan page showing Ben a newer snapshot of the
	// plan.
	EventPlanLooked EventType = "plan.looked"
)

// Plan is what a task of kind plan holds beside the task: Ben's prompt, the
// plan doc and the ticket file its agent last put on a card, the tickets
// filing made, and why the last filing failed.
type Plan struct {
	TaskID string `json:"task_id"`
	Prompt string `json:"prompt"`
	// DocID is the plan doc on the latest slicing card.
	DocID string `json:"doc_id,omitempty"`
	// Tickets is the ticket file (YAML) on the latest filing card, and
	// TicketsDocID the doc that shows it to Ben.
	Tickets      string `json:"tickets,omitempty"`
	TicketsDocID string `json:"tickets_doc_id,omitempty"`
	// Filed are the tickets the last filing that went through made.
	Filed []PlanTicket `json:"filed"`
	// FilingError is why the last filing failed; the plans loop files again
	// only once it is cleared.
	FilingError string `json:"filing_error,omitempty"`
	// Suggestions are what the plan's children proposed, decided or not.
	Suggestions []PlanSuggestion `json:"suggestions"`
	// Pauses are the pauses of children the planner asked Ben for.
	Pauses []PlanPause `json:"pauses"`
	// Heard are the tickets under the plan whose landing or drop its agent
	// was told of.
	Heard []string `json:"heard"`
	// RetroAsked is set once the agent was asked for the retro, every ticket
	// having landed or been dropped; RetroDocID is the retro it wrote.
	RetroAsked bool `json:"retro_asked,omitempty"`
	// Auto is Ben's auto mode: its agent decides suggestions itself, and
	// brings him only what changes a recorded decision.
	Auto       bool      `json:"auto,omitempty"`
	RetroDocID string    `json:"retro_doc_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	// LookedSeq is the event sequence of the last snapshot the plan page
	// showed Ben, and LookedAt when it did; only MarkPlanLooked sets them.
	LookedSeq int64     `json:"looked_seq,omitempty"`
	LookedAt  time.Time `json:"looked_at,omitzero"`
}

// PlanTicket is a ticket a plan filed: its ID in the plan, its identifier in
// Linear, and the identifiers it is blocked by.
type PlanTicket struct {
	ID         string   `json:"id"`
	Identifier string   `json:"identifier"`
	Title      string   `json:"title"`
	Repo       string   `json:"repo,omitempty"`
	URL        string   `json:"url,omitempty"`
	BlockedBy  []string `json:"blocked_by,omitempty"`
	Hold       bool     `json:"hold,omitempty"`
	// StartAfter is the plan's start_after as written: the ticket waited in
	// Backlog on a to_todo timer until then.
	StartAfter string `json:"start_after,omitempty"`
	// Finished is Linear's state type, completed or canceled, when the
	// ticket was last read finished there.
	Finished string `json:"finished,omitempty"`
}

type SuggestionKind string

const (
	// SuggestTicket proposes a new ticket, SuggestChange a change to a ticket
	// that has not started, and SuggestDesign a correction to the plan.
	SuggestTicket SuggestionKind = "ticket"
	SuggestChange SuggestionKind = "change"
	SuggestDesign SuggestionKind = "design"
)

// PlanSuggestion is one child's proposal to the plan. RequestID is the
// revision card that decides it, and Decided is set when that card was
// approved: by Ben, or in auto mode by the plan's agent (DecidedBy).
// Verdict and Reason are what the revision makes of it.
type PlanSuggestion struct {
	ID         string         `json:"id"`
	Kind       SuggestionKind `json:"kind"`
	FromTask   string         `json:"from_task"`
	FromTicket string         `json:"from_ticket,omitempty"`
	// Ticket is the ticket a change is to.
	Ticket    string    `json:"ticket,omitempty"`
	What      string    `json:"what"`
	Why       string    `json:"why"`
	At        time.Time `json:"at"`
	RequestID string    `json:"request_id,omitempty"`
	Verdict   Verdict   `json:"verdict,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Decided   bool      `json:"decided,omitempty"`
	DecidedBy string    `json:"decided_by,omitempty"`
	// DecidedAt is zero on one decided before it was recorded.
	DecidedAt time.Time `json:"decided_at,omitzero"`
	// WokenAt is when the planner was woken for it; zero while it waits for
	// the next wake.
	WokenAt time.Time `json:"woken_at,omitzero"`
}

type Verdict string

const (
	VerdictAccepted Verdict = "accepted"
	VerdictRejected Verdict = "rejected"
)

// PlanPause is a pause of a child the planner asked Ben for, on the
// question RequestID.
type PlanPause struct {
	TaskID    string `json:"task_id"`
	Ticket    string `json:"ticket"`
	Reason    string `json:"reason"`
	RequestID string `json:"request_id"`
}

// PlanChange is a line of a plan's changelog.
type PlanChange struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

const planColumns = `task_id, prompt, doc_id, tickets, tickets_doc_id, filed, filing_error,
suggestions, pauses, heard, retro_asked, retro_doc_id, auto, created_at, updated_at`

// CreatePlanTask creates a task of kind plan and its plan row in one
// transaction.
func (s *Store) CreatePlanTask(ctx context.Context, t Task, prompt string) (*Task, error) {
	t.Kind = TaskKindPlan
	var created *Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		created, err = s.createTaskTx(ctx, tx, t)
		if err != nil {
			return err
		}
		return createPlan(ctx, tx, s.now(), created.ID, prompt, "Plan started")
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// CreatePlan adds the plan row of a task that became a plan; note is the
// first line of its changelog.
func (tx Tx) CreatePlan(ctx context.Context, taskID, prompt, note string) error {
	return createPlan(ctx, tx.tx, tx.now, taskID, prompt, note)
}

func createPlan(ctx context.Context, tx *sql.Tx, now time.Time, taskID, prompt, note string) error {
	p := Plan{TaskID: taskID, Prompt: prompt, CreatedAt: storedTime(now), UpdatedAt: storedTime(now)}
	lists, err := encodePlanLists(&p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO plan (`+planColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.TaskID, p.Prompt, p.DocID, p.Tickets, p.TicketsDocID, lists.filed, p.FilingError,
		lists.suggestions, lists.pauses, lists.heard, p.RetroAsked, p.RetroDocID, p.Auto,
		formatTime(p.CreatedAt), formatTime(p.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert plan: %w", err)
	}
	return appendPlanEvent(ctx, tx, now, EventPlanCreated, &p, note)
}

func (s *Store) GetPlan(ctx context.Context, taskID string) (*Plan, error) {
	return getPlan(ctx, s.db, taskID)
}

func (tx Tx) GetPlan(ctx context.Context, taskID string) (*Plan, error) {
	return getPlan(ctx, tx.tx, taskID)
}

// UpdatePlan changes the task's plan row; note, when not empty, is the line
// the change adds to the plan's changelog.
func (s *Store) UpdatePlan(ctx context.Context, taskID, note string, update func(*Plan) error) (*Plan, error) {
	var updated *Plan
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = updatePlan(ctx, tx, s.now(), taskID, note, update)
		return err
	})
	return updated, err
}

func (tx Tx) UpdatePlan(ctx context.Context, taskID, note string, update func(*Plan) error) (*Plan, error) {
	return updatePlan(ctx, tx.tx, tx.now, taskID, note, update)
}

func updatePlan(ctx context.Context, tx *sql.Tx, now time.Time, taskID, note string, update func(*Plan) error) (*Plan, error) {
	p, err := getPlan(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if err := update(p); err != nil {
		return nil, err
	}
	p.TaskID = taskID
	p.UpdatedAt = storedTime(now)
	lists, err := encodePlanLists(p)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `
UPDATE plan
SET
    prompt = ?,
    doc_id = ?,
    tickets = ?,
    tickets_doc_id = ?,
    filed = ?,
    filing_error = ?,
    suggestions = ?,
    pauses = ?,
    heard = ?,
    retro_asked = ?,
    retro_doc_id = ?,
    auto = ?,
    updated_at = ?
WHERE task_id = ?`, p.Prompt, p.DocID, p.Tickets, p.TicketsDocID, lists.filed, p.FilingError,
		lists.suggestions, lists.pauses, lists.heard, p.RetroAsked, p.RetroDocID, p.Auto, formatTime(p.UpdatedAt), taskID)
	if err != nil {
		return nil, fmt.Errorf("update plan %s: %w", taskID, err)
	}
	if err := appendPlanEvent(ctx, tx, now, EventPlanUpdated, p, note); err != nil {
		return nil, err
	}
	return p, nil
}

// ListPlanChanges is the plan's changelog, oldest first: the note of each
// change that had one.
func (s *Store) ListPlanChanges(ctx context.Context, taskID string) ([]PlanChange, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
    json_extract(payload, '$.note'),
    at
FROM event
WHERE
    task_id = ?
    AND type IN (?, ?)
    AND COALESCE(json_extract(payload, '$.note'), '') != ''
ORDER BY seq`, taskID, EventPlanCreated, EventPlanUpdated)
	if err != nil {
		return nil, fmt.Errorf("query the changes of plan %s: %w", taskID, err)
	}
	defer rows.Close()
	changes := []PlanChange{}
	for rows.Next() {
		var (
			c  PlanChange
			at string
		)
		if err := rows.Scan(&c.Note, &at); err != nil {
			return nil, fmt.Errorf("scan plan change: %w", err)
		}
		if c.At, err = parseTime(at); err != nil {
			return nil, fmt.Errorf("plan %s change at: %w", taskID, err)
		}
		changes = append(changes, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the changes of plan %s: %w", taskID, err)
	}
	return changes, nil
}

func getPlan(ctx context.Context, q querier, taskID string) (*Plan, error) {
	var (
		p                                 Plan
		filed, suggestions, pauses, heard string
		createdAt, updatedAt, lookedAt    string
	)
	err := q.QueryRowContext(ctx, `
SELECT `+planColumns+`, looked_seq, looked_at
FROM plan
WHERE task_id = ?`, taskID).Scan(&p.TaskID, &p.Prompt, &p.DocID, &p.Tickets, &p.TicketsDocID, &filed, &p.FilingError,
		&suggestions, &pauses, &heard, &p.RetroAsked, &p.RetroDocID, &p.Auto, &createdAt, &updatedAt, &p.LookedSeq, &lookedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("plan %s: %w", taskID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("read plan %s: %w", taskID, err)
	}
	if err := json.Unmarshal([]byte(filed), &p.Filed); err != nil {
		return nil, fmt.Errorf("plan %s filed tickets: %w", taskID, err)
	}
	p.Filed = nonNilTickets(p.Filed)
	for col, dst := range map[string]any{suggestions: &p.Suggestions, pauses: &p.Pauses, heard: &p.Heard} {
		if err := json.Unmarshal([]byte(col), dst); err != nil {
			return nil, fmt.Errorf("plan %s: %w", taskID, err)
		}
	}
	p.Suggestions, p.Pauses, p.Heard = nonNil(p.Suggestions), nonNil(p.Pauses), nonNil(p.Heard)
	if p.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("plan %s created_at: %w", taskID, err)
	}
	if p.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("plan %s updated_at: %w", taskID, err)
	}
	if p.LookedAt, err = parseTime(lookedAt); err != nil {
		return nil, fmt.Errorf("plan %s looked_at: %w", taskID, err)
	}
	return &p, nil
}

func nonNilTickets(t []PlanTicket) []PlanTicket { return nonNil(t) }

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

type planLists struct {
	filed, suggestions, pauses, heard string
}

func encodePlanLists(p *Plan) (planLists, error) {
	var out planLists
	for dst, v := range map[*string]any{
		&out.filed: nonNil(p.Filed), &out.suggestions: nonNil(p.Suggestions), &out.pauses: nonNil(p.Pauses), &out.heard: nonNil(p.Heard),
	} {
		b, err := json.Marshal(v)
		if err != nil {
			return planLists{}, fmt.Errorf("encode plan %s: %w", p.TaskID, err)
		}
		*dst = string(b)
	}
	return out, nil
}

func appendPlanEvent(ctx context.Context, q querier, now time.Time, eventType EventType, p *Plan, note string) error {
	payload, err := json.Marshal(struct {
		*Plan
		Note string `json:"note,omitempty"`
	}{p, strings.TrimSpace(note)})
	if err != nil {
		return fmt.Errorf("encode plan %s: %w", p.TaskID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: p.TaskID, Type: eventType, Payload: payload})
	return err
}

// TaskPlan is the open plan a ticket's task runs under: its ID, stage and
// whether Ben runs it in auto mode.
type TaskPlan struct {
	ID    string
	Stage Stage
	Auto  bool
}

// PlanOfTicket is the open plan whose ticket is the task's parent, or the
// zero TaskPlan when the task is not a ticket of an open plan. A plan's own
// task is not one of its tickets.
func (s *Store) PlanOfTicket(ctx context.Context, taskID string) (TaskPlan, error) {
	var p TaskPlan
	err := s.db.QueryRowContext(ctx, `
SELECT
    p.id,
    p.stage,
    pl.auto
FROM task t
JOIN parent par ON par.id = t.parent_id AND par.kind = 'issue' AND par.ticket <> ''
JOIN task p ON p.kind = 'plan' AND p.closed_at = '' AND p.stage <> 'done' AND p.ticket = par.ticket
JOIN plan pl ON pl.task_id = p.id
WHERE
    t.id = ?
    AND t.kind = 'task'
LIMIT 1`, taskID).Scan(&p.ID, &p.Stage, &p.Auto)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskPlan{}, nil
	}
	if err != nil {
		return TaskPlan{}, fmt.Errorf("read the plan of ticket task %s: %w", taskID, err)
	}
	return p, nil
}

// AutoPlan is the open plan in auto mode that runs the task: the plan itself,
// or the plan whose ticket is the task's parent. It is "" when the task is
// under no plan, or its plan is closed or not in auto mode.
func (s *Store) AutoPlan(ctx context.Context, taskID string) (string, error) {
	return planFor(ctx, s.db, taskID, true)
}

func (tx Tx) AutoPlan(ctx context.Context, taskID string) (string, error) {
	return planFor(ctx, tx.tx, taskID, true)
}

// PlanFor is the open plan that runs the task, in auto mode or not: the plan
// itself, or the plan whose ticket is the task's parent. It is "" when the
// task is under no plan, or its plan is closed.
func (s *Store) PlanFor(ctx context.Context, taskID string) (string, error) {
	return planFor(ctx, s.db, taskID, false)
}

func (tx Tx) PlanFor(ctx context.Context, taskID string) (string, error) {
	return planFor(ctx, tx.tx, taskID, false)
}

func planFor(ctx context.Context, q querier, taskID string, autoOnly bool) (string, error) {
	var planID string
	err := q.QueryRowContext(ctx, `
SELECT p.id
FROM task t
LEFT JOIN parent par ON par.id = t.parent_id AND par.kind = 'issue' AND par.ticket <> ''
JOIN task p ON p.kind = 'plan' AND p.closed_at = '' AND p.stage <> 'done'
  AND (p.id = t.id OR (t.kind = 'task' AND p.ticket = par.ticket))
JOIN plan pl ON pl.task_id = p.id AND (pl.auto OR NOT ?)
WHERE t.id = ?
LIMIT 1`, autoOnly, taskID).Scan(&planID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the plan of %s: %w", taskID, err)
	}
	return planID, nil
}

// SuggestionsDecidedAt is when each of the plan's suggestions was first
// recorded decided, by its ID, read from the plan's events: the time a
// suggestion decided before DecidedAt was kept has.
func (s *Store) SuggestionsDecidedAt(ctx context.Context, taskID string) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT
    json_extract(sg.value, '$.id'),
    MIN(e.at)
FROM event e, json_each(e.payload, '$.suggestions') sg
WHERE
    e.task_id = ?
    AND e.type = ?
    AND json_extract(sg.value, '$.decided') = 1
GROUP BY json_extract(sg.value, '$.id')`, taskID, EventPlanUpdated)
	if err != nil {
		return nil, fmt.Errorf("query when plan %s's suggestions were decided: %w", taskID, err)
	}
	defer rows.Close()
	decided := map[string]time.Time{}
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("scan a suggestion's decision: %w", err)
		}
		if decided[id], err = parseTime(at); err != nil {
			return nil, fmt.Errorf("plan %s suggestion %s decided at: %w", taskID, id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read when plan %s's suggestions were decided: %w", taskID, err)
	}
	return decided, nil
}
