package workflow

import (
	"errors"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func TestCardsWaitOutTheAgentsTurnExceptARun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startTurn(h.sess.ID)
	if _, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Rename the flag?", Options: []string{"Yes", "No"}}); err != nil {
		t.Fatal(err)
	}
	view, err := h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.Working || len(view.Requests) != 0 {
		t.Fatalf("mid-turn with a question open: %s %+v, want working with no card", view.State, view.Requests)
	}

	raised, err := h.flow.RaiseRun(h.ctx, h.sess.ID, run.Request{
		Site: run.SiteBastion, Summary: "Read the pods",
		Steps: []run.Step{{Title: "List pods", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "default"}, Args: run.Args{"get", "pods"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	view, err = h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.NeedsYou || len(view.Requests) != 1 || view.Requests[0].ID != raised.ID {
		t.Fatalf("mid-turn with a run open: %s %+v, want only the run, needing Ben", view.State, view.Requests)
	}

	h.setTurn(h.sess.ID, store.TurnIdle)
	view, err = h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Requests) != 2 {
		t.Errorf("turn over: %+v, want the question and the run", view.Requests)
	}
}

func TestAnAgentWithdrawsItsOwnCardsAndTheTurnEndReviewOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	open := h.open()
	if len(open) != 1 || !isTurnEndReview(open[0]) {
		t.Fatalf("open = %+v, want the turn-end review", open)
	}
	if _, err := h.flow.WithdrawCard(h.ctx, h.sess.ID, open[0].ID, "landed already"); err != nil {
		t.Fatalf("withdraw the turn-end review: %v", err)
	}

	asked, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Rename the flag?", Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.WithdrawCard(h.ctx, h.sess.ID, asked.ID, ""); err != nil {
		t.Fatalf("withdraw its question: %v", err)
	}
	if _, err := h.flow.WithdrawCard(h.ctx, h.sess.ID, asked.ID, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("withdraw it again: %v, want invalid", err)
	}

	var daemons store.Request
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		if _, err := raiseOnce(h.ctx, tx, h.task.ID, loopCapQuestion(Ticket{}, 3, "")); err != nil {
			return err
		}
		open, err := tx.ListRequests(h.ctx, store.RequestFilter{TaskID: h.task.ID})
		if len(open) == 1 {
			daemons = open[0]
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.WithdrawCard(h.ctx, h.sess.ID, daemons.ID, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("withdraw hopper's loop-cap question: %v, want invalid", err)
	}

	elsewhere, err := h.store.CreateTask(h.ctx, store.Task{Title: "other", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.store.CreateSession(h.ctx, store.Session{TaskID: elsewhere.ID, Role: store.SessionRoleMain, Harness: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.WithdrawCard(h.ctx, other.ID, daemons.ID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("withdraw another task's card: %v, want not found", err)
	}
}

func TestATurnEndingWithEveryTodoFinishedRaisesNoCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)
	h.setBrief(brief.Fields{Goal: "g", Done: []string{"Land it"}})
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want nothing to approve", open)
	}
	view, err := h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.NeedsYou || view.Reason != task.ReasonFinished {
		t.Errorf("view = %s %q, want finished", view.State, view.Reason)
	}
}
