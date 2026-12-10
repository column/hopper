package workflow

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/store"
)

// reviewerSilent handles a reviewer turn that ended owing a verdict: Ben is
// asked whether to ask the reviewer again or take the review himself, so the
// task never waits on the reviewer silently.
func (s *Service) reviewerSilent(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleReview {
		return false, nil
	}
	l, err := s.store.GetLoop(ctx, sess.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if l.Phase != store.LoopPhaseAgent || l.WaitingOn != store.WaitingOnReviewer {
		return false, nil
	}
	// A round the reviewer has not been sent yet is not owed by this turn:
	// the coder answered while the reviewer was still busy.
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: sess.TaskID, Role: store.SessionRoleReview, State: store.MessagePending})
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(pending, func(m store.Message) bool { return !s.startedTurn(m.ID, sess) }) {
		return false, nil
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	tk := s.ticketFor(ctx, *t)
	var raised bool
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		raised, err = raiseOnce(ctx, tx, sess.TaskID, reviewerSilentQuestion(tk, l.Round))
		return err
	})
	if err != nil {
		return true, err
	}
	if raised {
		slog.Info("the reviewer ended its turn without a verdict; asked Ben", "task", sess.TaskID, "session", sess.ID, "round", l.Round)
	}
	return true, nil
}
