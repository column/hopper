package workflow

import (
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestAPendingMessageHandlesTheTurnBeforeAReviewIsRaised(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleReview, "for the reviewer only")
	h.queue(store.SessionRoleMain, "next")
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)

	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("after turn end: %v", err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("raised %+v while a message waits for the session", open)
	}
	select {
	case <-h.flow.outboxWake:
	default:
		t.Error("deliverNext did not wake the outbox")
	}

	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("after turn end: %v", err)
	}
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Errorf("open = %+v, want the review once the main session's messages are out", open)
	}
}

// TestATurnThatEndsBeforeItsSendReturnsStillRaisesAReview: the message's
// turn is short enough to end while the send that started it waits for its
// confirmation to come back. The message is not yet recorded as delivered,
// but it is not one the session still has to read.
func TestATurnThatEndsBeforeItsSendReturnsStillRaisesAReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleMain, "do the thing")
	var afterErr error
	h.duringSend = func() {
		h.duringSend = nil
		h.startTurn(h.sess.ID)
		h.setTurn(h.sess.ID, store.TurnIdle)
		afterErr = h.flow.AfterTurnEnd(h.ctx, h.sess.ID)
	}

	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if afterErr != nil {
		t.Fatalf("after turn end: %v", afterErr)
	}
	if m := h.messages()[0]; m.State != store.MessageDelivered {
		t.Errorf("message = %+v, want delivered", m)
	}
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Errorf("open = %+v, want the review the finished turn raises", open)
	}
}

// TestTheNextMessageHoldsATurnEvenOnceItsSendHasBegun: the store records
// the end of a turn before its steps run, and that wakes the outbox, which can
// begin sending the next message first. That message is still one the session
// has to read, so no review is raised on the turn that ended.
func TestTheNextMessageHoldsATurnEvenOnceItsSendHasBegun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleMain, "next")
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	var afterErr error
	h.duringSend = func() {
		h.duringSend = nil
		afterErr = h.flow.AfterTurnEnd(h.ctx, h.sess.ID)
	}

	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if afterErr != nil {
		t.Fatalf("after turn end: %v", afterErr)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("raised %+v on the turn before the message being sent", open)
	}
	if len(h.sent) != 1 || h.messages()[0].State != store.MessageDelivered {
		t.Errorf("sent %q, messages %+v; want the message delivered", h.sent, h.messages())
	}
}

func stepName(fn any) string {
	name := runtime.FuncForPC(reflect.ValueOf(fn).Pointer()).Name()
	name = name[strings.LastIndex(name, ".")+1:]
	return strings.TrimSuffix(name, "-fm")
}

func TestTurnEndStepsAreInTheDesignedOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var before, after []string
	for _, step := range h.flow.beforeTurnEndSteps() {
		before = append(before, stepName(step))
	}
	for _, step := range h.flow.afterTurnEndSteps() {
		after = append(after, stepName(step))
	}
	if want := []string{"briefWritten"}; !slices.Equal(before, want) {
		t.Errorf("before a turn ends: %q, want %q", before, want)
	}
	if want := []string{"releaseHeldAtTurnEnd", "pausedHere", "retroEnded", "deliverNext", "reviewerSilent", "loopNext", "nextRound", "startReview", "raiseReview"}; !slices.Equal(after, want) {
		t.Errorf("after a turn ends: %q, want %q", after, want)
	}
}
