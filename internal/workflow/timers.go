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
// carries, not the record.
type firedTimer struct {
	OwnerID string
	DueAt   time.Time
	Reason  string
	Payload []byte
}

// timerHandler does what a timer of its kind is for, in the transaction that
// marks it fired. It reports whether it queued a message.
type timerHandler func(ctx context.Context, tx store.Tx, t firedTimer) (bool, error)

func (s *Service) timerHandlers() map[store.TimerKind]timerHandler {
	return map[store.TimerKind]timerHandler{
		store.TimerWait: s.fireWait,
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
	handlers := s.timerHandlers()
	var errs []error
	queued := false
	for _, t := range due {
		handle, ok := handlers[t.Kind]
		if !ok {
			errs = append(errs, fmt.Errorf("timer %s: no handler for kind %q", t.ID, t.Kind))
			continue
		}
		q, err := s.fireTimer(ctx, t, handle)
		if err != nil {
			errs = append(errs, fmt.Errorf("fire %s timer %s of %s: %w", t.Kind, t.ID, t.OwnerID, err))
		}
		queued = queued || q
	}
	if queued {
		s.wakeOutbox()
	}
	return errors.Join(errs...)
}

// errNotDue is a timer whose due time moved after the poll read it.
var errNotDue = errors.New("timer not due")

func (s *Service) fireTimer(ctx context.Context, t store.Timer, handle timerHandler) (bool, error) {
	queued := false
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		queued = false
		now := s.now()
		fired, err := tx.UpdateTimer(ctx, t.ID, func(t *store.Timer) error {
			if t.DueAt.IsZero() || t.DueAt.After(now) {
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
		queued, err = handle(ctx, tx, firedTimer{OwnerID: fired.OwnerID, DueAt: fired.DueAt, Reason: fired.Reason, Payload: fired.Payload})
		return err
	})
	return queued, err
}

// ResolveTimers gives each of the owner's pending timers that waits for event
// its due time, offset after at, and reports how many it resolved.
func (s *Service) ResolveTimers(ctx context.Context, ownerID, event string, at time.Time) (int, error) {
	n := 0
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		n = 0
		pending, err := tx.ListTimers(ctx, store.TimerFilter{OwnerID: ownerID, State: store.TimerPending})
		if err != nil {
			return err
		}
		for _, t := range pending {
			if t.AfterEvent != event || !t.DueAt.IsZero() {
				continue
			}
			if _, err := tx.UpdateTimer(ctx, t.ID, func(t *store.Timer) error {
				t.DueAt = at.Add(t.AfterOffset)
				return nil
			}); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if n > 0 {
		s.wakeTimers()
	}
	return n, err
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
