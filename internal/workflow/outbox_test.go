package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
)

func (h *harness) queue(role store.SessionRole, body string) {
	h.t.Helper()
	err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		return h.flow.Queue(h.ctx, tx, store.Message{TaskID: h.task.ID, Role: role, Kind: store.MessageKickoff, Body: body})
	})
	if err != nil {
		h.t.Fatalf("queue %q: %v", body, err)
	}
}

func (h *harness) messages() []store.Message {
	h.t.Helper()
	messages, err := h.store.ListMessages(h.ctx, store.MessageFilter{TaskID: h.task.ID})
	if err != nil {
		h.t.Fatalf("list messages: %v", err)
	}
	return messages
}

// started records the tmux session and the harness's SessionStart, after
// which an idle session can be sent to.
func (h *harness) started(id string) {
	h.t.Helper()
	h.launched(id)
	h.reportedStart(id)
}

func (h *harness) launched(id string) {
	h.t.Helper()
	_, err := h.store.UpdateSession(h.ctx, id, store.EventSessionLaunched, func(s *store.Session) error {
		s.TmuxName = "tmux-" + id
		return nil
	})
	if err != nil {
		h.t.Fatalf("launch session: %v", err)
	}
}

func (h *harness) reportedStart(id string) {
	h.t.Helper()
	_, err := h.store.UpdateSession(h.ctx, id, store.EventSessionStarted, func(s *store.Session) error {
		s.NativeID = "n-" + id
		return nil
	})
	if err != nil {
		h.t.Fatalf("start session: %v", err)
	}
}

func (h *harness) setTurn(id string, state store.TurnState) {
	h.t.Helper()
	_, err := h.store.UpdateSession(h.ctx, id, store.EventSessionTurnEnded, func(s *store.Session) error {
		s.TurnState = state
		return nil
	})
	if err != nil {
		h.t.Fatalf("set turn state: %v", err)
	}
}

func (h *harness) deliver() error {
	h.t.Helper()
	return h.flow.Deliver(h.ctx)
}

func TestDeliverSendsTheOldestMessageForEachRoleOnePerPass(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleMain, "first")
	h.queue(store.SessionRoleReview, "for the reviewer")
	h.queue(store.SessionRoleMain, "second")

	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(h.sent) != 1 || h.sent[0] != h.sess.ID+": first" {
		t.Fatalf("sent %q, want only the oldest message, to the main session", h.sent)
	}
	m := h.messages()
	if m[0].State != store.MessageDelivered || m[0].Attempts != 1 || m[0].DeliveredAt.IsZero() {
		t.Errorf("first = %+v, want delivered after one attempt", m[0])
	}
	if m[1].State != store.MessagePending || m[2].State != store.MessagePending {
		t.Errorf("the reviewer's and the second message = %s, %s; want both pending", m[1].State, m[2].State)
	}

	reviewer := h.newSession(store.SessionRoleReview)
	h.started(reviewer.ID)
	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(h.sent) != 3 || !strings.Contains(strings.Join(h.sent, "\n"), reviewer.ID+": for the reviewer") {
		t.Errorf("sent %q, want the second main message and the reviewer's", h.sent)
	}
}

func TestAReplacementReadsItsHandoffBeforeWhatWasQueued(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleMain, "feedback")
	if err := h.flow.Replacing(h.ctx, h.task.ID, store.SessionRoleMain, true, false); err != nil {
		t.Fatal(err)
	}

	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(h.sent) != 1 || strings.Contains(h.sent[0], "feedback") {
		t.Fatalf("sent %q, want the handoff first", h.sent)
	}
	if m := h.messages(); m[0].State != store.MessagePending || m[1].Kind != MessageHandoff || m[1].State != store.MessageDelivered {
		t.Errorf("messages = %+v, want the handoff delivered and the feedback still pending", m)
	}
}

func TestDeliverWaitsForTheHarnessToStartAndTheTurnToEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.queue(store.SessionRoleMain, "hello")

	if err := h.deliver(); err != nil || len(h.sent) != 0 {
		t.Fatalf("before the harness started: sent %q, %v; want nothing", h.sent, err)
	}
	// SessionStart can arrive before Start has recorded the tmux session.
	h.reportedStart(h.sess.ID)
	if err := h.deliver(); err != nil || len(h.sent) != 0 {
		t.Fatalf("before the tmux session was recorded: sent %q, %v; want nothing", h.sent, err)
	}
	h.launched(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnRunning)
	if err := h.deliver(); err != nil || len(h.sent) != 0 {
		t.Fatalf("mid-turn: sent %q, %v; want nothing", h.sent, err)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.deliver(); err != nil || len(h.sent) != 1 {
		t.Fatalf("idle: sent %q, %v; want the message", h.sent, err)
	}

	if _, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = h.flow.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.queue(store.SessionRoleMain, "for a dead session")
	if err := h.deliver(); err != nil || len(h.sent) != 1 {
		t.Errorf("after the session ended: sent %q, %v; want nothing more", h.sent, err)
	}
	if m := h.messages(); m[1].State != store.MessagePending || m[1].Attempts != 0 {
		t.Errorf("message for a dead session = %+v, want pending and untried", m[1])
	}
}

func TestAFailedSendCountsAnAttemptAndLeavesTheMessagePending(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleMain, "lost")
	h.queue(store.SessionRoleMain, "behind it")
	h.sendErr = errors.New("message was not confirmed by the session")
	h.failedAttempts = 4

	for attempt := 1; attempt <= maxSendAttempts; attempt++ {
		if err := h.deliver(); !errors.Is(err, h.sendErr) {
			t.Fatalf("attempt %d: got %v, want the send error", attempt, err)
		}
		m := h.messages()[0]
		if m.State != store.MessagePending || m.Attempts != attempt || m.LastError != h.sendErr.Error() {
			t.Fatalf("after attempt %d: %+v", attempt, m)
		}
	}

	h.sendErr = nil
	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(h.sent) != 0 {
		t.Errorf("sent %q after %d failures; want nothing, and nothing past the stuck message", h.sent, maxSendAttempts)
	}
	if m := h.messages(); m[0].Attempts != maxSendAttempts || m[1].Attempts != 0 {
		t.Errorf("messages = %+v", m)
	}
}

func TestQueueWritesInTheCallersTransaction(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cause := errors.New("the cause failed to record")
	err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		if err := h.flow.Queue(h.ctx, tx, store.Message{TaskID: h.task.ID, Role: store.SessionRoleMain, Kind: store.MessageKickoff, Body: "hi"}); err != nil {
			return err
		}
		return cause
	})
	if !errors.Is(err, cause) || len(h.messages()) != 0 {
		t.Errorf("got %v and %d messages; want the cause and nothing queued", err, len(h.messages()))
	}
	err = h.store.InTx(h.ctx, func(tx store.Tx) error {
		return h.flow.Queue(h.ctx, tx, store.Message{TaskID: h.task.ID, Role: "chat", Kind: store.MessageKickoff, Body: "hi"})
	})
	if err == nil {
		t.Error("unknown role: got nil error")
	}
}

func TestASendThatReachedNoSessionIsNotCounted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.queue(store.SessionRoleMain, "hello")
	h.sendErr = errors.New("session has ended")
	h.failedAttempts = 0

	for range maxSendAttempts + 1 {
		if err := h.deliver(); !errors.Is(err, h.sendErr) {
			t.Fatalf("got %v, want the send error", err)
		}
	}
	m := h.messages()[0]
	if m.State != store.MessagePending || m.Attempts != 0 || m.LastError != "" {
		t.Errorf("message = %+v, want pending with no attempts counted", m)
	}
	if n := countEvents(h, store.EventMessageSendFailed); n != 0 {
		t.Errorf("%d send failures recorded, want none", n)
	}

	h.sendErr = nil
	if err := h.deliver(); err != nil || len(h.sent) != 1 {
		t.Errorf("once a send can reach the session: sent %q, %v", h.sent, err)
	}
}

func countEvents(h *harness, typ store.EventType) int {
	h.t.Helper()
	events, err := h.store.EventsAfter(h.ctx, 0, 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Type == typ {
			n++
		}
	}
	return n
}
