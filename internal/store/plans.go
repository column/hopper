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
	FilingError string    `json:"filing_error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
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
	// Finished is Linear's state type, completed or canceled, when the
	// ticket was last read finished there.
	Finished string `json:"finished,omitempty"`
}

// PlanChange is a line of a plan's changelog.
type PlanChange struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

const planColumns = `task_id, prompt, doc_id, tickets, tickets_doc_id, filed, filing_error, created_at, updated_at`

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
	filed, err := json.Marshal(nonNilTickets(p.Filed))
	if err != nil {
		return fmt.Errorf("encode filed tickets: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO plan (`+planColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.TaskID, p.Prompt, p.DocID, p.Tickets, p.TicketsDocID, string(filed), p.FilingError,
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
	filed, err := json.Marshal(nonNilTickets(p.Filed))
	if err != nil {
		return nil, fmt.Errorf("encode filed tickets: %w", err)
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
    updated_at = ?
WHERE task_id = ?`, p.Prompt, p.DocID, p.Tickets, p.TicketsDocID, string(filed), p.FilingError, formatTime(p.UpdatedAt), taskID)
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
		p                    Plan
		filed                string
		createdAt, updatedAt string
	)
	err := q.QueryRowContext(ctx, `
SELECT `+planColumns+`
FROM plan
WHERE task_id = ?`, taskID).Scan(&p.TaskID, &p.Prompt, &p.DocID, &p.Tickets, &p.TicketsDocID, &filed, &p.FilingError, &createdAt, &updatedAt)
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
	if p.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("plan %s created_at: %w", taskID, err)
	}
	if p.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("plan %s updated_at: %w", taskID, err)
	}
	return &p, nil
}

func nonNilTickets(t []PlanTicket) []PlanTicket {
	if t == nil {
		return []PlanTicket{}
	}
	return t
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
