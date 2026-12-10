package workflow

import (
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/request"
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
	if want := []string{"briefWritten", "verdictGiven", "threadsReplied", "questionsAnswered"}; !slices.Equal(before, want) {
		t.Errorf("before a turn ends: %q, want %q", before, want)
	}
	if want := []string{"deliverNext", "loopNext", "nextRound", "startReview", "raiseReview"}; !slices.Equal(after, want) {
		t.Errorf("after a turn ends: %q, want %q", after, want)
	}
}

func TestAsksInProse(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"Shall I open the PR?":                     true,
		"Want me to keep the old flag? \n":         true,
		"**Which one do you prefer?**":             true,
		"Please confirm the schema before I push.": true,
		"Give me the go-ahead and I'll land it.":   true,
		"Opened the PR.":                           false,
		"Why? Because the cache was cold.":         false,
		"I'll go ahead and land it.":               false,
		"":                                         false,
	} {
		if got := asksInProse(text); got != want {
			t.Errorf("asksInProse(%q) = %t, want %t", text, got, want)
		}
	}
}

// TestATurnEndingOnAProseQuestionIsKeptGoingOnce: the coder's turn that ends
// asking Ben in prose is held once with a pointer to hopper ask or ready; a
// turn that raised something for Ben, the next try, and a turn that asks
// nothing all end.
func TestATurnEndingOnAProseQuestionIsKeptGoingOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	asking := func() (string, error) { return "Tests pass. Shall I open the PR?", nil }
	end := func(said func() (string, error)) string {
		t.Helper()
		block, err := h.flow.BeforeTurnEnd(h.ctx, h.sess.ID, said)
		if err != nil {
			t.Fatal(err)
		}
		return block
	}

	h.startTurn(h.sess.ID)
	if block := end(asking); !strings.Contains(block, proseQuestionAsked) {
		t.Fatalf("a prose question was let through: %q", block)
	}
	if block := end(asking); strings.Contains(block, proseQuestionAsked) {
		t.Errorf("the same turn was held twice for its question: %q", block)
	}

	h.startTurn(h.sess.ID)
	if block := end(func() (string, error) { return "Opened the PR.", nil }); strings.Contains(block, proseQuestionAsked) {
		t.Errorf("a turn that asks nothing was held: %q", block)
	}

	h.startTurn(h.sess.ID)
	if _, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Open the PR?", Options: []string{"Yes", "No"}}); err != nil {
		t.Fatal(err)
	}
	if block := end(asking); strings.Contains(block, proseQuestionAsked) {
		t.Errorf("a turn that asked with hopper ask was held: %q", block)
	}

	h.startTurn(h.sess.ID)
	if block := end(asking); !strings.Contains(block, proseQuestionAsked) {
		t.Errorf("an ask from an earlier turn let this turn's prose question through: %q", block)
	}

	rev := h.newSession(store.SessionRoleReview)
	h.startTurn(rev.ID)
	if block, err := h.flow.BeforeTurnEnd(h.ctx, rev.ID, asking); err != nil || strings.Contains(block, proseQuestionAsked) {
		t.Errorf("the reviewer was held for a prose question: %q, %v", block, err)
	}
}

// TestAnUnreadableLastMessageKeepsTheOtherReasons: when what the turn said
// cannot be read, the other checks still keep the turn going.
func TestAnUnreadableLastMessageKeepsTheOtherReasons(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startTurn(h.sess.ID)
	block, err := h.flow.BeforeTurnEnd(h.ctx, h.sess.ID, func() (string, error) { return "", errors.New("transcript gone") })
	if err != nil || !strings.Contains(block, "rewrite the task brief") {
		t.Errorf("block = %q, %v; want the brief's reason and no error", block, err)
	}
}
