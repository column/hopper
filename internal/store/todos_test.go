package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestTodosAreTheBriefsListsOnceATaskHasAny(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "todos"})
	if err != nil {
		t.Fatal(err)
	}
	// Before any todo, the brief keeps the lists its agent wrote.
	if _, err := s.UpdateBrief(ctx, task.ID, EventBriefUpdated, func(b *Brief) error {
		b.Goal, b.Todo, b.Done = "g", []string{"old step"}, []string{"old done"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b, err := s.GetBrief(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Todo, []string{"old step"}) || !slices.Equal(b.Done, []string{"old done"}) {
		t.Fatalf("brief before todos = %+v", b)
	}

	var made []*Todo
	err = s.InTx(ctx, func(tx Tx) error {
		for i, text := range []string{"Write the store", "Write the CLI", "Try a thing", "Show the list on the page"} {
			state := TodoState("")
			if i == 3 {
				state = TodoInProgress
			}
			td, err := tx.CreateTodo(ctx, Todo{TaskID: task.ID, Text: text, By: TodoByAgent, State: state})
			if err != nil {
				return err
			}
			made = append(made, td)
		}
		if _, err := tx.UpdateTodo(ctx, made[0].ID, EventTodoDone, func(td *Todo) error {
			td.State, td.Note = TodoDone, "tests pass"
			return nil
		}); err != nil {
			return err
		}
		_, err := tx.UpdateTodo(ctx, made[2].ID, EventTodoDropped, func(td *Todo) error {
			td.State, td.Note = TodoDropped, "not needed"
			return nil
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if made[1].By != TodoByAgent || made[1].State != TodoNotStarted || made[3].State != TodoInProgress {
		t.Errorf("made = %+v", made)
	}
	todos, err := s.ListTodos(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(todos) != 4 || todos[0].Note != "tests pass" || todos[2].State != TodoDropped {
		t.Errorf("todos = %+v", todos)
	}
	b, err = s.GetBrief(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Todo, []string{"Show the list on the page", "Write the CLI"}) || !slices.Equal(b.Done, []string{"Write the store"}) {
		t.Errorf("brief = todo %q done %q, want the open todos, in progress first, and the done ones", b.Todo, b.Done)
	}

	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		if e.TaskID == task.ID && (e.Type == EventTodoAdded || e.Type == EventTodoDone || e.Type == EventTodoDropped) {
			types = append(types, e.Type)
		}
	}
	if !slices.Equal(types, []EventType{EventTodoAdded, EventTodoAdded, EventTodoAdded, EventTodoAdded, EventTodoDone, EventTodoDropped}) {
		t.Errorf("todo events = %v", types)
	}
}

func TestATodoNeedsAKnownTask(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	err := s.InTx(ctx, func(tx Tx) error {
		_, err := tx.CreateTodo(ctx, Todo{TaskID: "task_missing", Text: "x", By: TodoByAgent})
		return err
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("create under a missing task = %v, want not found", err)
	}
	if _, err := s.GetTodo(ctx, "todo_missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get a missing todo = %v, want not found", err)
	}
}
