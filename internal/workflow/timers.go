package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/column/hopper/internal/store"
)

// timerPoll is how often RunTimers looks for timers that are due unwoken.
const timerPoll = 15 * time.Second

// firedTimer is what a timer's handler is given: who it is for and what it
// carries, not the record. Note is what its kind's prepare step returned.
type firedTimer struct {
	OwnerID string
	DueAt   time.Time
	Reason  string
	Payload []byte
	Note    string
}

// timerHandler does what a timer of its kind is for, in the transaction that
// marks it fired. It reports whether it queued a message.
type timerHandler func(ctx context.Context, tx store.Tx, t firedTimer) (bool, error)

// timerKind is how a kind of timer fires. prepare, when set, does the slow
// part, such as a call to Linear, before the transaction that marks the timer
// fired, since nothing slow may run inside one; its note goes to fire. An
// error from it leaves the timer pending for the next poll.
type timerKind struct {
	prepare func(ctx context.Context, t firedTimer) (string, error)
	fire    timerHandler
}

func (s *Service) timerKinds() map[store.TimerKind]timerKind {
	return map[store.TimerKind]timerKind{
		store.TimerWait:     {fire: s.fireWait},
		store.TimerToTodo:   {prepare: s.moveToTodo, fire: s.fireToTodo},
		store.TimerPlanWake: {fire: s.firePlanWake},
		store.TimerCheck:    {fire: s.fireCheck},
	}
}

// RunTimers fires timers as they come due.
func (s *Service) RunTimers(ctx context.Context) error {
	ticker := time.NewTicker(timerPoll)
	defer ticker.Stop()
	for {
		if err := s.PollTimers(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("fire timers", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-s.timerWake:
		}
	}
}

func (s *Service) wakeTimers() {
	select {
	case s.timerWake <- struct{}{}:
	default:
	}
}

// PollTimers fires each pending timer that is due, through its kind's handler.
func (s *Service) PollTimers(ctx context.Context) error {
	due, err := s.store.ListTimers(ctx, store.TimerFilter{State: store.TimerPending, DueBy: s.now()})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range due {
		if _, err := s.fireTimer(ctx, t, false); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// errNotDue is a timer whose due time moved after the poll read it, or
// whose handler found its owner not ready for it.
var errNotDue = errors.New("timer not due")

// fireTimer fires t through its kind, now if it is still due, or at once
// when early (Wake now), and reports whether it fired: a timer that ended or
// moved meanwhile does not.
func (s *Service) fireTimer(ctx context.Context, t store.Timer, early bool) (bool, error) {
	kind, ok := s.timerKinds()[t.Kind]
	if !ok {
		return false, fmt.Errorf("timer %s: no handler for kind %q", t.ID, t.Kind)
	}
	ft := firedTimer{OwnerID: t.OwnerID, DueAt: t.DueAt, Reason: t.Reason, Payload: t.Payload}
	if kind.prepare != nil {
		s.ticketTimerMu.Lock()
		defer s.ticketTimerMu.Unlock()
		// Read again under the lock: a timer dropped or moved since the
		// poll read it does nothing.
		cur, err := s.store.GetTimer(ctx, t.ID)
		if err != nil || cur.State != store.TimerPending || !early && (cur.DueAt.IsZero() || cur.DueAt.After(s.now())) {
			return false, err
		}
		ft = firedTimer{OwnerID: cur.OwnerID, DueAt: cur.DueAt, Reason: cur.Reason, Payload: cur.Payload}
		note, err := kind.prepare(ctx, ft)
		if err != nil {
			return false, fmt.Errorf("fire %s timer %s of %s: %w", t.Kind, t.ID, t.OwnerID, err)
		}
		ft.Note = note
	}
	fired, queued := false, false
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		fired, queued = false, false
		now := s.now()
		_, err := tx.UpdateTimer(ctx, t.ID, func(t *store.Timer) error {
			if !early && (t.DueAt.IsZero() || t.DueAt.After(now)) {
				return errNotDue
			}
			t.State, t.FiredAt = store.TimerFired, now
			return nil
		})
		if errors.Is(err, store.ErrTimerEnded) || errors.Is(err, errNotDue) {
			return nil
		}
		if err != nil {
			return err
		}
		fired = true
		queued, err = kind.fire(ctx, tx, ft)
		return err
	})
	if errors.Is(err, errNotDue) {
		// The handler found its owner not ready for it: the timer stays
		// pending for the next poll.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("fire %s timer %s of %s: %w", t.Kind, t.ID, t.OwnerID, err)
	}
	if queued {
		s.wakeOutbox()
	}
	return fired, nil
}

// ResolveTimers gives each of the owner's pending timers that waits for event
// its due time, offset after at, and reports how many it resolved.
func (s *Service) ResolveTimers(ctx context.Context, ownerID, event string, at time.Time) (int, error) {
	n := 0
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		n, err = resolveTimers(ctx, tx, ownerID, event, at)
		return err
	})
	if err == nil && n > 0 {
		s.wakeTimers()
	}
	return n, err
}

// resolveTimers is ResolveTimers in tx; the caller wakes the timer loop.
func resolveTimers(ctx context.Context, tx store.Tx, ownerID, event string, at time.Time) (int, error) {
	pending, err := tx.ListTimers(ctx, store.TimerFilter{OwnerID: ownerID, State: store.TimerPending})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, t := range pending {
		if t.AfterEvent != event || !t.DueAt.IsZero() {
			continue
		}
		if _, err := tx.UpdateTimer(ctx, t.ID, func(t *store.Timer) error {
			t.DueAt = at.Add(t.AfterOffset)
			return nil
		}); err != nil {
			return 0, err
		}
		n++
	}
	return n, nil
}

// cancelTimers cancels the owner's pending timers of kind and reports
// whether there were any.
func cancelTimers(ctx context.Context, tx store.Tx, ownerID string, kind store.TimerKind) (bool, error) {
	pending, err := tx.ListTimers(ctx, store.TimerFilter{OwnerID: ownerID, Kind: kind, State: store.TimerPending})
	if err != nil {
		return false, err
	}
	for _, t := range pending {
		if _, err := tx.UpdateTimer(ctx, t.ID, func(t *store.Timer) error {
			t.State = store.TimerCancelled
			return nil
		}); err != nil {
			return false, err
		}
	}
	return len(pending) > 0, nil
}

// timerOwner is the owner kind of a task's timers.
func timerOwner(t *store.Task) store.TimerOwnerKind {
	if t.Kind == store.TaskKindPlan {
		return store.TimerOwnerPlan
	}
	return store.TimerOwnerTask
}
