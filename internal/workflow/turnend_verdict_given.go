package workflow

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/store"
)

// verdictGiven keeps the reviewer's turn going once when it owes a verdict
// and gave none. The second miss in the same turn lets it end and asks Ben
// whether to ask the reviewer again or take the review himself.
func (s *Service) verdictGiven(ctx context.Context, sess *store.Session) (string, error) {
	if sess.Role != store.SessionRoleReview {
		return "", nil
	}
	l, err := s.store.GetLoop(ctx, sess.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if l.Phase != store.LoopPhaseAgent || l.WaitingOn != store.WaitingOnReviewer {
		return "", nil
	}
	// A round the reviewer has not been sent yet is not owed by this turn:
	// the coder answered while the reviewer was still busy. The message that
	// started this turn may not be marked delivered yet; it was read.
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: sess.TaskID, Role: store.SessionRoleReview, State: store.MessagePending})
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(pending, func(m store.Message) bool { return !s.startedTurn(m.ID, sess) }) {
		return "", nil
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return "", err
	}
	tk := s.ticketFor(ctx, *t)
	var block string
	raised := false
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		blocked, err := tx.VerdictBlockedIn(ctx, sess.TaskID, sess.ID, sess.Turn)
		if err != nil {
			return err
		}
		if !blocked {
			block = verdictMissing(l.Round)
			return tx.MarkVerdictBlocked(ctx, sess.TaskID, sess.ID, sess.Turn)
		}
		raised, err = raiseOnce(ctx, tx, sess.TaskID, reviewerSilentQuestion(tk, l.Round))
		return err
	})
	if err != nil {
		return "", err
	}
	if raised {
		slog.Info("the reviewer gave no verdict twice; asked Ben", "task", sess.TaskID, "session", sess.ID, "round", l.Round)
	}
	return block, nil
}
