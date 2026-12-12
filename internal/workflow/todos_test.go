package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func TestAnAgentKeepsItsTodosThroughTheirStates(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	add := func(text string, state store.TodoState) *store.Todo {
		t.Helper()
		td, err := h.flow.AddTodo(h.ctx, h.sess.ID, text, state)
		if err != nil {
			t.Fatalf("add %q: %v", text, err)
		}
		return td
	}
	page := add("Show the list on the page", "")
	store_ := add("Store todos under their task", store.TodoInProgress)
	add("Read the code", store.TodoDone)
	if page.State != store.TodoNotStarted || store_.State != store.TodoInProgress {
		t.Errorf("added %s and %s", page.State, store_.State)
	}
	if _, err := h.flow.StartTodo(h.ctx, h.sess.ID, page.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.FinishTodo(h.ctx, h.sess.ID, store_.ID, "tests pass"); err != nil {
		t.Fatal(err)
	}
	b := h.brief()
	if strings.Join(b.Todo, "|") != "Show the list on the page" || strings.Join(b.Done, "|") != "Store todos under their task|Read the code" {
		t.Errorf("brief lists = todo %q done %q", b.Todo, b.Done)
	}
	if got := todoSummary(b); got != "Done: Store todos under their task; Read the code. Next: Show the list on the page." {
		t.Errorf("todoSummary = %q", got)
	}

	for name, err := range map[string]error{
		"finish a done todo":   func() error { _, err := h.flow.FinishTodo(h.ctx, h.sess.ID, store_.ID, ""); return err }(),
		"start a started todo": func() error { _, err := h.flow.StartTodo(h.ctx, h.sess.ID, page.ID); return err }(),
		"drop without reason":  func() error { _, err := h.flow.DropTodo(h.ctx, h.sess.ID, page.ID, " "); return err }(),
		"two lines":            func() error { _, err := h.flow.AddTodo(h.ctx, h.sess.ID, "a\nb", ""); return err }(),
		"empty":                func() error { _, err := h.flow.AddTodo(h.ctx, h.sess.ID, " ", ""); return err }(),
		"dropped on add":       func() error { _, err := h.flow.AddTodo(h.ctx, h.sess.ID, "x", store.TodoDropped); return err }(),
	} {
		if !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}

	long := strings.Repeat("x", 500)
	if got, err := h.flow.AddTodo(h.ctx, h.sess.ID, long, ""); err != nil || got.Text != long {
		t.Errorf("long todo: %v, want it kept whole", err)
	}

	reviewer := h.newSession(store.SessionRoleReview)
	if _, err := h.flow.AddTodo(h.ctx, reviewer.ID, "x", ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a reviewer added a todo: %v", err)
	}
	other, err := h.store.CreateTask(h.ctx, store.Task{Title: "other", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := h.flow.AddBensTodo(h.ctx, other.ID, "Theirs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.FinishTodo(h.ctx, h.sess.ID, theirs.ID, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("finished another task's todo: %v", err)
	}
}

func TestATaskHoldsAtMostTenOpenTodos(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for i := range MaxOpenTodos {
		if _, err := h.flow.AddTodo(h.ctx, h.sess.ID, "step "+string(rune('a'+i)), ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.flow.AddTodo(h.ctx, h.sess.ID, "one more", ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("an eleventh open todo: %v, want refused", err)
	}
	if _, err := h.flow.AddTodo(h.ctx, h.sess.ID, "already finished", store.TodoDone); err != nil {
		t.Errorf("a done todo past the cap: %v", err)
	}
}

func TestBensTodoIsSentToTheAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	td, err := h.flow.AddBensTodo(h.ctx, h.task.ID, "Also cover chats")
	if err != nil {
		t.Fatal(err)
	}
	if td.By != store.TodoByBen || td.State != store.TodoNotStarted {
		t.Errorf("Ben's todo = %+v", td)
	}
	msgs := h.messages()
	if len(msgs) != 1 || msgs[0].Kind != MessageTodoAdded || msgs[0].Role != store.SessionRoleMain ||
		!strings.Contains(msgs[0].Body, "Ben added a todo ("+td.ID+"): Also cover chats") {
		t.Errorf("messages = %+v", msgs)
	}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error { t.ClosedAt = h.flow.now(); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.AddBensTodo(h.ctx, h.task.ID, "Too late"); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a todo on a closed task: %v", err)
	}
}
