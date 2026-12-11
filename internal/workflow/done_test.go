package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func TestAChatsAgentSaysItIsDoneAndBenClosesOrSaysWhatElse(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	step, err := r.flow.AddTodo(r.ctx, sess.ID, "Answer Ben's question", store.TodoInProgress)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.Done(r.ctx, sess.ID, "Answered it"); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), step.ID) {
		t.Fatalf("done with a todo open: %v, want refused naming it", err)
	}
	if _, err := r.flow.FinishTodo(r.ctx, sess.ID, step.ID, ""); err != nil {
		t.Fatal(err)
	}
	card, err := r.flow.Done(r.ctx, sess.ID, "Answered it")
	if err != nil {
		t.Fatal(err)
	}
	if card.Type != store.RequestDone || card.RaisedBy != store.RaisedByAgent {
		t.Errorf("card = %+v", card)
	}
	checkVerdict(t, r.view(chat.ID), task.NeedsYou, "All done. Anything else?")

	// Ben types to the agent instead of answering: the card goes.
	if err := r.flow.AfterTurnStart(r.ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := r.openRequests(chat.ID); len(open) != 0 {
		t.Errorf("open after a new turn = %+v", open)
	}

	card, err = r.flow.Done(r.ctx, sess.ID, "Answered it")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.flow.Answer(r.ctx, card.ID, request.Answer{Option: request.OptionDoneMore}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("anything else with nothing written: %v", err)
	}
	if _, _, err := r.flow.Answer(r.ctx, card.ID, request.Answer{Option: request.OptionDoneMore, Text: "Now check the staging logs"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: chat.ID, Kind: MessageSay})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Body != "Now check the staging logs" {
		t.Errorf("said = %+v", msgs)
	}

	card, err = r.flow.Done(r.ctx, sess.ID, "Checked them too")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.flow.Answer(r.ctx, card.ID, request.Answer{Option: request.OptionDoneClose}); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID); got.ClosedAt.IsZero() {
		t.Errorf("the chat is still open: %+v", got)
	}
}

func TestATasksAgentSaysItIsDoneAndBenClosesItFromTheCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var stopped []string
	h.flow.stopSessions = func(_ context.Context, taskID string) error {
		stopped = append(stopped, taskID)
		return nil
	}
	card, err := h.flow.Done(h.ctx, h.sess.ID, "Already on main as 49b91e2 and deployed")
	if err != nil {
		t.Fatal(err)
	}
	if card.Type != store.RequestDone {
		t.Fatalf("card = %+v", card)
	}
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Option: request.OptionDoneClose}); err != nil {
		t.Fatal(err)
	}
	got, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != store.StageClosed || len(stopped) != 1 {
		t.Errorf("the task is %s, stopped %v, after Close on its done card; want closed and its sessions stopped", got.Stage, stopped)
	}
}
