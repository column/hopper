package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/column/hopper/internal/ids"
)

const (
	EventTodoAdded   EventType = "todo.added"
	EventTodoStarted EventType = "todo.started"
	EventTodoDone    EventType = "todo.done"
	EventTodoDropped EventType = "todo.dropped"
)

type TodoState string

const (
	TodoNotStarted TodoState = "not_started"
	TodoInProgress TodoState = "in_progress"
	TodoDone       TodoState = "done"
	TodoDropped    TodoState = "dropped"
)

// Open is whether the todo is still to finish: not started or in progress.
func (t *Todo) Open() bool {
	return t.State == TodoNotStarted || t.State == TodoInProgress
}

// TodoBy is who added a todo: the task's agent, or Ben from the page.
type TodoBy string

const (
	TodoByAgent TodoBy = "agent"
	TodoByBen   TodoBy = "ben"
)

// Todo is one product-level step of a task's or chat's work.
type Todo struct {
	ID     string    `json:"id"`
	TaskID string    `json:"task_id"`
	Text   string    `json:"text"`
	State  TodoState `json:"state"`
	By     TodoBy    `json:"by"`
	// Note is what finishing the todo showed, or why it was dropped.
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const todoColumns = `id, task_id, text, state, added_by, note, created_at, updated_at`

// CreateTodo adds a todo to its task in tx: not started unless t.State says
// in progress or done.
func (tx Tx) CreateTodo(ctx context.Context, t Todo) (*Todo, error) {
	if t.TaskID == "" || t.Text == "" {
		return nil, errors.New("create todo: missing task ID or text")
	}
	if t.By != TodoByAgent && t.By != TodoByBen {
		return nil, fmt.Errorf("create todo: unknown author %q", t.By)
	}
	if _, err := getTask(ctx, tx.tx, t.TaskID); err != nil {
		return nil, fmt.Errorf("create todo: %w", err)
	}
	t.ID = ids.New(ids.Todo)
	if t.State != TodoInProgress && t.State != TodoDone {
		t.State = TodoNotStarted
	}
	t.CreatedAt = storedTime(tx.now)
	t.UpdatedAt = t.CreatedAt
	_, err := tx.tx.ExecContext(ctx, `
INSERT INTO todo (`+todoColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.TaskID, t.Text, t.State, t.By, t.Note, formatTime(t.CreatedAt), formatTime(t.UpdatedAt))
	if err != nil {
		return nil, fmt.Errorf("insert todo: %w", err)
	}
	if err := appendTodoEvent(ctx, tx.tx, tx.now, EventTodoAdded, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// UpdateTodo changes todo id in tx and appends eventType. The todo's task
// cannot change.
func (tx Tx) UpdateTodo(ctx context.Context, id string, eventType EventType, update func(*Todo) error) (*Todo, error) {
	t, err := getTodo(ctx, tx.tx, id)
	if err != nil {
		return nil, err
	}
	taskID := t.TaskID
	if err := update(t); err != nil {
		return nil, err
	}
	if t.TaskID != taskID {
		return nil, fmt.Errorf("update todo %s: the task ID cannot change", id)
	}
	t.UpdatedAt = storedTime(tx.now)
	_, err = tx.tx.ExecContext(ctx, `
UPDATE todo
SET text = ?, state = ?, note = ?, updated_at = ?
WHERE id = ?`, t.Text, t.State, t.Note, formatTime(t.UpdatedAt), id)
	if err != nil {
		return nil, fmt.Errorf("update todo %s: %w", id, err)
	}
	if err := appendTodoEvent(ctx, tx.tx, tx.now, eventType, t); err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Store) GetTodo(ctx context.Context, id string) (*Todo, error) {
	return getTodo(ctx, s.db, id)
}

// ListTodos lists the task's todos, oldest first.
func (s *Store) ListTodos(ctx context.Context, taskID string) ([]Todo, error) {
	return listTodos(ctx, s.db, taskID)
}

// ListTodos lists the task's todos in tx, oldest first.
func (tx Tx) ListTodos(ctx context.Context, taskID string) ([]Todo, error) {
	return listTodos(ctx, tx.tx, taskID)
}

func listTodos(ctx context.Context, q querier, taskID string) ([]Todo, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+todoColumns+`
FROM todo
WHERE task_id = ?
ORDER BY created_at, rowid`, taskID)
	if err != nil {
		return nil, fmt.Errorf("query todos: %w", err)
	}
	defer rows.Close()
	todos := []Todo{}
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, err
		}
		todos = append(todos, *t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read todos: %w", err)
	}
	return todos, nil
}

func getTodo(ctx context.Context, q querier, id string) (*Todo, error) {
	t, err := scanTodo(q.QueryRowContext(ctx, `
SELECT `+todoColumns+`
FROM todo
WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("todo %s: %w", id, ErrNotFound)
	}
	return t, err
}

func scanTodo(row rowScanner) (*Todo, error) {
	var (
		t                    Todo
		createdAt, updatedAt string
	)
	if err := row.Scan(&t.ID, &t.TaskID, &t.Text, &t.State, &t.By, &t.Note, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, fmt.Errorf("scan todo: %w", err)
	}
	var err error
	if t.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("todo %s created_at: %w", t.ID, err)
	}
	if t.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("todo %s updated_at: %w", t.ID, err)
	}
	return &t, nil
}

func appendTodoEvent(ctx context.Context, q querier, now time.Time, eventType EventType, t *Todo) error {
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("encode todo %s: %w", t.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: t.TaskID, Type: eventType, Payload: payload})
	return err
}

// briefLists are a task's open todos, in progress first, and its done ones
// as the brief's lists. ok is
// false for a task with no todos, whose brief keeps the lists its agent
// wrote before todos were their own records.
func briefLists(ctx context.Context, q querier, taskID string) (todo, done []string, ok bool, err error) {
	todos, err := listTodos(ctx, q, taskID)
	if err != nil || len(todos) == 0 {
		return nil, nil, false, err
	}
	var started, waiting []string
	done = []string{}
	for _, t := range todos {
		switch t.State {
		case TodoInProgress:
			started = append(started, t.Text)
		case TodoNotStarted:
			waiting = append(waiting, t.Text)
		case TodoDone:
			done = append(done, t.Text)
		}
	}
	return append(append([]string{}, started...), waiting...), done, true, nil
}
