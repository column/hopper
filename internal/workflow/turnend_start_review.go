package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/store"
)

// startReview starts the agent review when the coder's turn ends in coding
// with nothing open and work in the worktree. With the task's agent review
// setting off (review.auto is its default), the work goes straight to Ben.
func (s *Service) startReview(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleMain {
		return false, nil
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	if t.Kind != store.TaskKindTask || t.Stage != store.StageCoding || t.Worktree == "" {
		return false, nil
	}
	if held, err := s.held(ctx, t.ID); err != nil || held {
		return false, err
	}
	changed, err := git.HasChanges(ctx, t.Worktree)
	if err != nil {
		slog.Warn("could not tell whether the worktree changed; not starting a review", "task", t.ID, "err", err)
		return false, nil
	}
	if !changed {
		return false, nil
	}
	plan, err := s.checkPlan(ctx, *t)
	if err != nil {
		slog.Warn("could not tell whether the diff needs a terraform plan; going on without one", "task", t.ID, "err", err)
		plan = planCheck{}
	}
	if held, err := s.holdForPlan(ctx, *t, plan); err != nil || held {
		return held, err
	}
	review, err := s.briefReview(ctx, t.ID)
	if err != nil {
		return false, err
	}
	tk := s.ticketFor(ctx, *t)
	started, skip, busy := false, false, ""
	// The diff snapshot runs git, so it is taken before the write whenever the
	// work may go to Ben; the write decides, and settle drops an unused one.
	var diff *diffSnapshot
	settings, err := s.Settings(ctx, t.ID)
	if err != nil {
		return false, err
	}
	if l, err := s.store.GetLoop(ctx, t.ID); !settings.AgentReview || (err == nil && l.Phase == store.LoopPhaseBen) {
		diff = s.takeDiff(ctx, t.ID)
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		current, err := tx.GetTask(ctx, t.ID)
		if err != nil || current.Stage != store.StageCoding {
			return err
		}
		if busy, err = s.coderBusy(ctx, tx, sess); err != nil || busy != "" {
			return err
		}
		// Read with the write, so a setting changed a moment ago is not lost. A
		// loop already Ben's is a skip marked before the setting existed.
		settings, err := s.settingsIn(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		marker, err := tx.GetLoop(ctx, t.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		skip = !settings.AgentReview || (marker != nil && marker.Phase == store.LoopPhaseBen)
		started = true
		l := &store.Loop{TaskID: t.ID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer}
		if skip {
			return s.toBen(ctx, tx, t.ID, l, sess.ID, review, diff)
		}
		_, err = tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.Stage = store.StageReview
			return nil
		})
		if err != nil {
			return err
		}
		if err := tx.SaveLoop(ctx, l); err != nil {
			return err
		}
		return s.Queue(ctx, tx, store.Message{
			TaskID: t.ID, Role: store.SessionRoleReview, Kind: MessageReviewKickoff, Body: reviewerKickoff(tk) + plan.forReviewer(),
		})
	})
	diff.settle(err)
	if busy != "" {
		slog.Info("the coder is not idle; the review starts when its next turn ends", "task", t.ID, "busy", busy)
		return true, err
	}
	if err != nil || !started {
		return started, err
	}
	if skip {
		slog.Info("the coder finished; sent to Ben without an agent review", "task", t.ID)
		return true, nil
	}
	slog.Info("the coder finished; starting the agent review", "task", t.ID)
	s.WakeStarts()
	return true, nil
}

// coderBusy says why the task's coder is not idle with nothing queued: a turn
// running, or a message waiting for it. A hand-off to the reviewer then
// would review a tree the coder is about to change, so it waits for the turn
// end that follows. As in deliverNext, the message that started the turn
// that just ended does not count even while its send is unrecorded, and nor
// does one no session confirmed, which waits for a replacement session.
func (s *Service) coderBusy(ctx context.Context, tx store.Tx, ended *store.Session) (string, error) {
	taskID := ended.TaskID
	sessions, err := tx.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return "", err
	}
	for _, sess := range sessions {
		if sess.Role == store.SessionRoleMain && sess.TurnState == store.TurnRunning {
			return fmt.Sprintf("%s is in turn %d", sess.ID, sess.Turn), nil
		}
	}
	pending, err := tx.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Role: store.SessionRoleMain, State: store.MessagePending})
	if err != nil {
		return "", err
	}
	for _, m := range pending {
		if m.Attempts < maxSendAttempts && !s.startedTurn(m.ID, ended) {
			return fmt.Sprintf("%s message %s is queued for it", m.Kind, m.ID), nil
		}
	}
	return "", nil
}

// held reports whether the task has a wait, a wait timer or an open request that holds it
// (a Linear comment card does not, nor a wait for a dev server, which the
// coder's turn ends).
func (s *Service) held(ctx context.Context, taskID string) (bool, error) {
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: taskID})
	if err != nil || slices.ContainsFunc(open, holdsTask) {
		return err == nil, err
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{TaskID: taskID})
	if err != nil || slices.ContainsFunc(waits, func(w store.Wait) bool { return w.Kind != store.WaitDevServer }) {
		return err == nil, err
	}
	timers, err := s.pendingWaits(ctx, taskID)
	return len(timers) > 0, err
}
