package workflow

import (
	"context"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// MessageTodoAdded tells a task's agent that Ben added a todo from the page.
const MessageTodoAdded store.MessageKind = "todo_added"

const (
	// NoteLimit is the length of what finishing a todo showed, or why it was
	// dropped.
	NoteLimit = 300
	// MaxOpenTodos keeps a task's list product-level, one a reader takes in
	// at a glance.
	MaxOpenTodos = 10
)

// AddTodo adds a todo to the task of the agent's session: not started, in
// progress, or done for a step it has already finished.
func (s *Service) AddTodo(ctx context.Context, sessionID, text string, state store.TodoState) (*store.Todo, error) {
	sess, err := s.mainSession(ctx, sessionID, "adds todos")
	if err != nil {
		return nil, err
	}
	switch state {
	case "":
		state = store.TodoNotStarted
	case store.TodoNotStarted, store.TodoInProgress, store.TodoDone:
	default:
		return nil, validate.Errorf("a new todo is not started, in progress or done, not %q", state)
	}
	return s.addTodo(ctx, sess.TaskID, text, store.TodoByAgent, state)
}

// AddBensTodo adds a todo Ben wrote on the page, and tells the task's agent,
// so it starts on it when it is idle.
func (s *Service) AddBensTodo(ctx context.Context, taskID, text string) (*store.Todo, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !t.ClosedAt.IsZero() {
		return nil, validate.Errorf("task %s is closed", t.ID)
	}
	return s.addTodo(ctx, taskID, text, store.TodoByBen, store.TodoNotStarted)
}

func (s *Service) addTodo(ctx context.Context, taskID, text string, by store.TodoBy, state store.TodoState) (*store.Todo, error) {
	text = strings.TrimSpace(text)
	if err := oneLine("todo", text, 0); err != nil {
		return nil, err
	}
	var added *store.Todo
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		todos, err := tx.ListTodos(ctx, taskID)
		if err != nil {
			return err
		}
		if n := openTodos(todos); n >= MaxOpenTodos && state != store.TodoDone {
			return validate.Errorf("task %s has %d open todos, the most it can have; finish or drop one first", taskID, n)
		}
		added, err = tx.CreateTodo(ctx, store.Todo{TaskID: taskID, Text: text, By: by, State: state})
		if err != nil || by != store.TodoByBen {
			return err
		}
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageTodoAdded, Body: bensTodo(*added)})
	})
	if err != nil {
		return nil, err
	}
	if by == store.TodoByBen {
		s.wakeOutbox()
	}
	slog.Info("todo added", "task", taskID, "todo", added.ID, "by", by)
	return added, nil
}

// StartTodo marks one of the session's task's todos in progress.
func (s *Service) StartTodo(ctx context.Context, sessionID, todoID string) (*store.Todo, error) {
	return s.moveTodo(ctx, sessionID, todoID, "", store.TodoInProgress, store.EventTodoStarted)
}

// FinishTodo marks one of the session's task's open todos done, with an
// optional note on what finishing it showed.
func (s *Service) FinishTodo(ctx context.Context, sessionID, todoID, note string) (*store.Todo, error) {
	note = strings.TrimSpace(note)
	if err := validate.OptionalText("note", note, NoteLimit); err != nil {
		return nil, err
	}
	return s.moveTodo(ctx, sessionID, todoID, note, store.TodoDone, store.EventTodoDone)
}

// DropTodo closes one of the session's task's open todos without doing it.
func (s *Service) DropTodo(ctx context.Context, sessionID, todoID, reason string) (*store.Todo, error) {
	reason = strings.TrimSpace(reason)
	if err := validate.Text("reason", reason, NoteLimit); err != nil {
		return nil, err
	}
	return s.moveTodo(ctx, sessionID, todoID, reason, store.TodoDropped, store.EventTodoDropped)
}

// moveTodo moves one of the session's task's open todos to state.
func (s *Service) moveTodo(
	ctx context.Context,
	sessionID, todoID, note string,
	state store.TodoState,
	event store.EventType,
) (*store.Todo, error) {
	sess, err := s.mainSession(ctx, sessionID, "changes todos")
	if err != nil {
		return nil, err
	}
	var moved *store.Todo
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		moved, err = tx.UpdateTodo(ctx, strings.TrimSpace(todoID), event, func(t *store.Todo) error {
			if t.TaskID != sess.TaskID {
				return validate.Errorf("todo %s is another task's", t.ID)
			}
			if !t.Open() || t.State == state {
				return validate.Errorf("todo %s is already %s", t.ID, strings.ReplaceAll(string(t.State), "_", " "))
			}
			t.State, t.Note = state, note
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("todo moved", "task", moved.TaskID, "todo", moved.ID, "state", moved.State)
	return moved, nil
}

// ListTodos lists a task's todos, oldest first.
func (s *Service) ListTodos(ctx context.Context, taskID string) ([]store.Todo, error) {
	return s.store.ListTodos(ctx, taskID)
}

// SessionTodos lists the todos of the session's task.
func (s *Service) SessionTodos(ctx context.Context, sessionID string) ([]store.Todo, error) {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return s.store.ListTodos(ctx, sess.TaskID)
}

func (s *Service) mainSession(ctx context.Context, id, does string) (*store.Session, error) {
	sess, err := s.liveSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if sess.Role != store.SessionRoleMain {
		return nil, validate.Errorf("only the main session %s; %s is a %s session", does, sess.ID, sess.Role)
	}
	return sess, nil
}

func openTodos(todos []store.Todo) int {
	n := 0
	for _, t := range todos {
		if t.Open() {
			n++
		}
	}
	return n
}

// oneLine checks value is set and on one line, and within limit characters
// when limit is above 0.
func oneLine(name, value string, limit int) error {
	if strings.TrimSpace(value) == "" {
		return validate.Errorf("%s is required", name)
	}
	if limit > 0 {
		if err := validate.OptionalText(name, value, limit); err != nil {
			return err
		}
	}
	if strings.ContainsAny(value, "\r\n") {
		return validate.Errorf("%s is one line; put detail in the brief's status", name)
	}
	return nil
}

// todoSummary says what a brief's todos do, for a card when the brief has no
// status: "Done: a; b. Next: c."
func todoSummary(b *store.Brief) string {
	var parts []string
	if len(b.Done) > 0 {
		parts = append(parts, "Done: "+strings.Join(b.Done, "; ")+".")
	}
	if len(b.Todo) > 0 {
		parts = append(parts, "Next: "+strings.Join(b.Todo, "; ")+".")
	}
	return strings.Join(parts, " ")
}
