package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// briefHarness is a harness whose task has a brief written in turn 1 and a
// worktree whose changes the test sets.
func briefHarness(t *testing.T) (*harness, *bool) {
	t.Helper()
	h := newHarness(t)
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Worktree = "/nonexistent/worktree"
		return nil
	}); err != nil {
		t.Fatalf("set worktree: %v", err)
	}
	changed := new(bool)
	h.flow.worktreeChanged = func(_ context.Context, dir string, since time.Time) (bool, error) {
		if dir != "/nonexistent/worktree" || since.IsZero() {
			t.Errorf("worktreeChanged(%q, %v); want the task's worktree since the brief", dir, since)
		}
		return *changed, nil
	}
	h.startTurn(h.sess.ID)
	h.setBrief(brief.Fields{Goal: "g", Status: "s"})
	if block := h.beforeTurnEnd(); block != "" {
		t.Fatalf("brief written this turn, but blocked: %q", block)
	}
	return h, changed
}

func (h *harness) heldTo(want bool) {
	h.t.Helper()
	block := h.beforeTurnEnd()
	if held := block != ""; held != want {
		h.t.Errorf("held = %v (%q), want %v", held, block, want)
	}
	sess, err := h.store.GetSession(h.ctx, h.sess.ID)
	if err != nil {
		h.t.Fatalf("get session: %v", err)
	}
	if blocked := h.brief().StopBlockedIn(sess.ID, sess.Turn); blocked != want {
		h.t.Errorf("recorded as blocked = %v, want %v", blocked, want)
	}
}

func TestATurnThatChangedNothingSinceTheBriefIsNotHeld(t *testing.T) {
	t.Parallel()
	h, _ := briefHarness(t)
	h.startTurn(h.sess.ID)
	h.heldTo(false)
	if h.brief().Stale {
		t.Error("a turn let go marked the brief stale")
	}
}

func TestAWorktreeChangeSinceTheBriefHoldsTheTurn(t *testing.T) {
	t.Parallel()
	h, changed := briefHarness(t)
	*changed = true
	h.startTurn(h.sess.ID)
	h.heldTo(true)
}

func TestAWorktreeGitCannotReadHoldsTheTurn(t *testing.T) {
	t.Parallel()
	h, _ := briefHarness(t)
	h.flow.worktreeChanged = func(context.Context, string, time.Time) (bool, error) {
		return false, errors.New("not a git repository")
	}
	h.startTurn(h.sess.ID)
	h.heldTo(true)
}

func TestBensAnswerSinceTheBriefHoldsTheTurn(t *testing.T) {
	t.Parallel()
	h, _ := briefHarness(t)
	asked, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs or spaces?", Options: []string{"Tabs", "Spaces"}})
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	h.started(h.sess.ID)
	if _, _, err := h.flow.Answer(h.ctx, asked.ID, request.Answer{Option: 2}); err != nil {
		t.Fatalf("answer: %v", err)
	}
	h.startTurn(h.sess.ID)
	h.heldTo(true)
}

func TestATurnWithAMessageWaitingIsNotHeld(t *testing.T) {
	t.Parallel()
	h, changed := briefHarness(t)
	*changed = true
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)
	h.queue(store.SessionRoleMain, "the run finished")
	h.heldTo(false)

	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	h.startTurn(h.sess.ID)
	h.heldTo(true)
}

func TestATaskWithNoBriefIsHeldEvenWithNothingChanged(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.flow.worktreeChanged = func(context.Context, string, time.Time) (bool, error) {
		t.Error("looked at the worktree for a task with no brief")
		return false, nil
	}
	h.startTurn(h.sess.ID)
	h.heldTo(true)
}

func TestAWaitSinceTheBriefHoldsTheTurn(t *testing.T) {
	t.Parallel()
	h, _ := briefHarness(t)
	h.startTurn(h.sess.ID)
	if _, err := h.flow.WaitUntil(h.ctx, h.sess.ID, h.flow.now().Add(time.Hour), "check again"); err != nil {
		t.Fatalf("wait: %v", err)
	}
	h.heldTo(true)
}

// TestALaterOrPlanWakeTimerNeitherHoldsTheTurnNorStopsItsReview: a pending
// to_todo or plan_wake timer is not a wait, so it is no change to the brief
// and the turn ends with its review as if it were not there.
func TestALaterOrPlanWakeTimerNeitherHoldsTheTurnNorStopsItsReview(t *testing.T) {
	t.Parallel()
	h, _ := briefHarness(t)
	h.startTurn(h.sess.ID)
	for _, kind := range []store.TimerKind{store.TimerToTodo, store.TimerPlanWake} {
		if _, err := h.store.CreateTimer(h.ctx, store.Timer{
			OwnerKind: store.TimerOwnerTask, OwnerID: h.task.ID, Kind: kind, DueAt: h.flow.now().Add(time.Hour), Payload: []byte(`{"ticket":"ENG-9"}`), Reason: "not a hold",
		}); err != nil {
			t.Fatal(err)
		}
	}
	h.heldTo(false)
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Errorf("open = %+v; want the review the turn raises", open)
	}
}
