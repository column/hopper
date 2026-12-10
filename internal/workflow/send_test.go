package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
)

// A send given up on while the session is busy is withdrawn, so it does not
// arrive later out of the blue.
func TestASendGivenUpOnIsWithdrawn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)
	// The sender gives up only once its message is queued, however slowly
	// that happens, so no timer can race the queueing.
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.flow.Send(ctx, h.sess.ID, "too late")
		done <- err
	}()
	for deadline := time.Now().Add(time.Minute); len(h.messages()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the send was never queued")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("send to a busy session: %v, want it given up", err)
	}
	ms := h.messages()
	if len(ms) != 1 || ms[0].Kind != MessageSend || ms[0].State != store.MessageFailed {
		t.Fatalf("messages %+v, want one withdrawn send", ms)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	if len(h.sent) != 0 {
		t.Errorf("a withdrawn send was delivered: %q", h.sent)
	}
}

func TestASendIsDeliveredWhenTheSessionIsIdle(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	done := make(chan error, 1)
	go func() {
		_, err := h.flow.Send(h.ctx, h.sess.ID, "hello")
		done <- err
	}()
	deadline := time.After(time.Minute)
	for {
		if err := h.deliver(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if ms := h.messages(); len(ms) != 1 || ms[0].Kind != MessageSend || ms[0].State != store.MessageDelivered {
				t.Errorf("messages %+v, want one delivered send", ms)
			}
			return
		case <-deadline:
			t.Fatal("send never returned")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// A send whose delivery has started cannot be withdrawn: the text is being
// typed, so it is recorded as delivered.
func TestASendBeingDeliveredIsNotWithdrawn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		return h.flow.Queue(h.ctx, tx, store.Message{TaskID: h.task.ID, Role: store.SessionRoleMain, Kind: MessageSend, Body: "hi"})
	})
	if err != nil {
		t.Fatal(err)
	}
	id := h.messages()[0].ID
	var withdrawErr error
	h.duringSend = func() { withdrawErr = h.flow.withdraw(h.ctx, id, context.Canceled) }
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(withdrawErr, context.Canceled) {
		t.Errorf("withdraw during the send: %v", withdrawErr)
	}
	if ms := h.messages(); ms[0].State != store.MessageDelivered || len(h.sent) != 1 {
		t.Errorf("message %+v, sent %q; want it delivered once", ms[0], h.sent)
	}
}
