package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/workflow"
)

type askRecorder struct {
	mu   sync.Mutex
	now  []workflow.Ask
	sent [][]workflow.Ask
	fail bool
}

func (r *askRecorder) asks(context.Context) ([]workflow.Ask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.now), nil
}

func (r *askRecorder) send(_ context.Context, asks []workflow.Ask) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return errors.New("daemon unreachable")
	}
	r.sent = append(r.sent, asks)
	return nil
}

func (r *askRecorder) sends() [][]workflow.Ask {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTheAskReporterSendsChangesAndClearsAsItStops(t *testing.T) {
	pin := workflow.Ask{TaskID: "t-1", Key: "r-1:pin", Reason: "Enter your YubiKey PIN"}
	rec := &askRecorder{}
	a := &askReporter{asks: rec.asks, send: rec.send, wake: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- a.Run(ctx) }()

	waitFor(t, "the first report", func() bool { return len(rec.sends()) == 1 })
	a.Wake()
	time.Sleep(50 * time.Millisecond)
	if n := len(rec.sends()); n != 1 {
		t.Errorf("sent %d times with nothing changed; want once", n)
	}
	rec.mu.Lock()
	rec.now = []workflow.Ask{pin}
	rec.mu.Unlock()
	a.Wake()
	waitFor(t, "the PIN ask", func() bool { s := rec.sends(); return len(s) == 2 && slices.Equal(s[1], []workflow.Ask{pin}) })

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s := rec.sends(); len(s) != 3 || len(s[2]) != 0 {
		t.Errorf("sent %v; want the asks cleared as hopper up stops", s)
	}
}
