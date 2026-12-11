package workflow

import (
	"testing"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

func TestBenTypingToTheAgentClosesTheQuestionsItLeftOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ask := func(text string) *store.Request {
		t.Helper()
		req, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: text, Options: []string{"Yes", "No"}})
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	first, second := ask("Rename the flag?"), ask("Drop the old column?")

	// Ben answers the first on its card: the turn that answer starts is
	// hopper's, so the second stays open.
	h.duringSend = func() {
		if err := h.flow.AfterTurnStart(h.ctx, h.sess.ID); err != nil {
			t.Error(err)
		}
	}
	if _, _, err := h.flow.Answer(h.ctx, first.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	h.duringSend = nil
	if open := h.open(); len(open) != 1 || open[0].ID != second.ID {
		t.Fatalf("open after answering %s on its card = %+v, want only %s", first.ID, open, second.ID)
	}

	// Ben types in the agent's terminal instead of answering the second.
	if err := h.flow.AfterTurnStart(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 0 {
		t.Fatalf("open after Ben typed to the agent = %+v", open)
	}
	got, err := h.store.GetRequest(h.ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestCancelled {
		t.Errorf("%s is %s, want cancelled", second.ID, got.State)
	}
	if _, _, err := h.flow.Answer(h.ctx, second.ID, request.Answer{Option: 1}); err == nil {
		t.Errorf("answering the closed question later succeeded")
	}
}

func TestBenTypingToTheAgentClosesTheDaemonsTurnEndReviewOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("after turn end: %v", err)
	}
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview || open[0].RaisedBy != store.RaisedByDaemon {
		t.Fatalf("open after an idle turn end = %+v, want the daemon's review", open)
	}
	turnEnd := open[0]

	ready, err := h.flow.Review(h.ctx, h.sess.ID, request.Review{Summary: "Plan written", Stage: request.StageBen})
	if err != nil {
		t.Fatal(err)
	}

	// Ben types in the agent's terminal.
	if err := h.flow.AfterTurnStart(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	got, err := h.store.GetRequest(h.ctx, turnEnd.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestCancelled {
		t.Errorf("turn-end review %s is %s, want cancelled", turnEnd.ID, got.State)
	}
	if open := h.open(); len(open) != 1 || open[0].ID != ready.ID {
		t.Errorf("open after Ben typed = %+v, want only the agent's card %s", open, ready.ID)
	}
}
