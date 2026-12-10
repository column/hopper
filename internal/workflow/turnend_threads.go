package workflow

import (
	"context"
	"errors"
	"log/slog"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

// answeringBen reports whether sess is a coder whose turn is answering Ben's
// comments: the task is in Ben's review and the loop waits on the coder.
func (s *Service) answeringBen(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleMain {
		return false, nil
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil || t.Stage != store.StageReview {
		return false, err
	}
	l, err := s.store.GetLoop(ctx, sess.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return l.Phase == store.LoopPhaseBen && l.WaitingOn == store.WaitingOnCoder, nil
}

// agentReviewTurnedOnSinceBen is agent review turned on, and left on, since
// Ben last answered a review card: he wants the agent review that the
// coder's next finished turn starts, not another round of his own.
func agentReviewTurnedOnSinceBen(ctx context.Context, tx store.Tx, taskID string) (bool, error) {
	changes, err := tx.SettingChanges(ctx, taskID)
	if err != nil {
		return false, err
	}
	var last *store.SettingChange
	for i := range changes {
		if changes[i].Setting == string(task.SettingAgentReview) {
			last = &changes[i]
		}
	}
	if last == nil || !last.On {
		return false, nil
	}
	answered, err := tx.LastAnswerSeq(ctx, taskID, store.RequestReview)
	if err != nil {
		return false, err
	}
	return last.Seq > answered, nil
}

// nextRound takes the work back to Ben once the coder's turn answering his
// comments ends with nothing open: a new snapshot of the diff and the next
// round's card. Threads still without a reply after the one block go along
// as they are, so the task never waits on the coder silently.
func (s *Service) nextRound(ctx context.Context, sess *store.Session) (bool, error) {
	answering, err := s.answeringBen(ctx, sess)
	if err != nil || !answering {
		return false, err
	}
	if held, err := s.held(ctx, sess.TaskID); err != nil || held {
		return true, err
	}
	review, err := s.briefReview(ctx, sess.TaskID)
	if err != nil {
		return true, err
	}
	diff := s.takeDiff(ctx, sess.TaskID)
	var open []string
	raised, reviewStarts := false, false
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, sess.TaskID)
		if err != nil || t.Stage != store.StageReview {
			return err
		}
		l, err := tx.GetLoop(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		if l.Phase != store.LoopPhaseBen || l.WaitingOn != store.WaitingOnCoder {
			return nil
		}
		on, err := agentReviewTurnedOnSinceBen(ctx, tx, sess.TaskID)
		if err != nil {
			return err
		}
		if on {
			reviewStarts = true
			return s.startAgentReview(ctx, tx, sess.TaskID, s.ticketFor(ctx, *t))
		}
		if open, _, err = unanswered(ctx, tx, sess.TaskID); err != nil {
			return err
		}
		l.WaitingOn = store.WaitingOnBen
		if err := tx.SaveLoop(ctx, l); err != nil {
			return err
		}
		raised = true
		_, review.Lands = s.landRepo(*t)
		review.Stage = request.StageBen
		review.Options = s.defaultOptions(*t, request.StageBen)
		return s.checkpoint(ctx, tx, sess.TaskID, request.CheckpointBeforePR, func(ctx context.Context, tx store.Tx) error {
			return raiseBeforePR(ctx, tx, sess.TaskID, sess.ID, review, diff)
		}, s.autoApprove(sess.TaskID, diff))
	})
	diff.settle(err)
	if err == nil && reviewStarts {
		slog.Info("the coder answered Ben's comments, and agent review is on; started it", "task", sess.TaskID)
		s.WakeStarts()
		return true, nil
	}
	if err != nil || !raised {
		return true, err
	}
	slog.Info("the coder answered Ben's comments; raised his next round", "task", sess.TaskID, "unanswered", len(open))
	return true, nil
}
