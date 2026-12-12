package workflow

import (
	"context"
	"errors"
	"log/slog"

	"github.com/column/hopper/internal/store"
)

// loopNext handles every coder turn end in the agent phase. Once the coder
// has answered the reviewer's feedback, with nothing open or waited on, it
// sends the work back for re-review, or after the last allowed round asks Ben
// for one more round or to take the review himself.
func (s *Service) loopNext(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleMain {
		return false, nil
	}
	l, err := s.store.GetLoop(ctx, sess.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || l.Phase != store.LoopPhaseAgent {
		return false, err
	}
	if l.WaitingOn != store.WaitingOnCoder {
		return true, nil
	}
	if held, err := s.held(ctx, sess.TaskID); err != nil || held {
		return true, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return true, err
	}
	tk := s.ticketFor(ctx, *t)
	plan, err := s.checkPlan(ctx, *t)
	if err != nil {
		slog.Warn("could not tell whether the diff needs a terraform plan; going on without one", "task", t.ID, "err", err)
		plan = planCheck{}
	}
	if held, err := s.holdForPlan(ctx, *t, plan); err != nil || held {
		return true, err
	}
	capped, busy := false, ""
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := tx.GetLoop(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		if l.Phase != store.LoopPhaseAgent || l.WaitingOn != store.WaitingOnCoder {
			return nil
		}
		if busy, err = s.coderBusy(ctx, tx, sess); err != nil || busy != "" {
			return err
		}
		if rounds := l.Round - 1; rounds >= s.config().Review.MaxRounds+l.Extended {
			events, err := tx.CurrentLoopEvents(ctx, sess.TaskID)
			if err != nil {
				return err
			}
			capped, err = raiseOnce(ctx, tx, sess.TaskID, loopCapQuestion(tk, rounds, lastFeedback(events)))
			return err
		}
		return s.queueRereview(ctx, tx, l, plan)
	})
	if err != nil {
		return true, err
	}
	if busy != "" {
		slog.Info("the coder is not idle; the work goes back for re-review when its next turn ends", "task", sess.TaskID, "busy", busy)
	}
	if capped {
		slog.Info("the agent review reached its last round; asked Ben", "task", sess.TaskID, "rounds", l.Round-1)
	}
	return true, nil
}
