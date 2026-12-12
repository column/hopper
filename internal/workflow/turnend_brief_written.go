package workflow

import (
	"context"
	"log/slog"

	"github.com/column/hopper/internal/store"
)

// briefChanges are the events that leave a written brief out of date: work
// the agent put in front of Ben, his answers and comments, runs, and the PR.
// A chat's reply is not one: it records every turn's last message. Nor is
// a clip: the brief's Clipboard shows it already.
// Sessions, messages and the brief's own events are not among them, and of
// timers only a wait counts: a later's to_todo or a plan's plan_wake does not
// hold its owner, so it changes nothing the brief says. A check's timer is
// not one either; the check's own events are.
var briefChanges = []store.EventType{
	store.EventRequestRaised,
	store.EventRequestAnswered,
	store.EventRunCreated,
	store.EventRunUpdated,
	store.EventWaitCreated,
	store.EventWaitEnded,
	store.EventTimerCreated,
	store.EventTimerFired,
	store.EventTimerCancelled,
	store.EventTimerUpdated,
	store.EventDocAdded,
	store.EventLinkSet,
	store.EventNoteCreated,
	store.EventCommentCreated,
	store.EventCommentPosted,
	store.EventTicketMoved,
	store.EventPRUpdated,
	store.EventCheckUpdated,
}

// briefWritten blocks the main session's turn from ending when the brief is
// out of date and Ben is the next to read it. It blocks once per turn; the
// second time the turn ends and the brief is marked stale. A turn is let go
// when a message waits for the session, which starts its next turn at once,
// or when nothing has changed since the brief was written: no event in
// briefChanges and no change in the worktree. A task with no brief is always
// held. A chat keeps a brief as a task does, and names itself in it.
func (s *Service) briefWritten(ctx context.Context, sess *store.Session) (string, error) {
	if sess.Role != store.SessionRoleMain {
		return "", nil
	}
	current, err := s.briefOrEmpty(ctx, sess.TaskID)
	if err != nil {
		return "", err
	}
	if current.WrittenIn(sess.ID, sess.Turn) {
		return "", nil
	}
	if current.StopBlockedIn(sess.ID, sess.Turn) {
		_, err := s.store.UpdateBrief(ctx, sess.TaskID, store.EventBriefStale, func(b *store.Brief) error {
			b.Stale = true
			return nil
		})
		return "", err
	}
	if next, err := s.nextMessage(ctx, sess); err != nil || next {
		return "", err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return "", err
	}
	if changed, err := s.changedSinceBrief(ctx, *t); err != nil || !changed {
		return "", err
	}
	_, err = s.store.UpdateBrief(ctx, sess.TaskID, store.EventBriefStopBlocked, func(b *store.Brief) error {
		b.StopBlockedSession, b.StopBlockedTurn = sess.ID, sess.Turn
		return nil
	})
	if err != nil {
		return "", err
	}
	f := fieldsOf(current)
	chat := t.Kind == store.TaskKindChat
	if chat && t.Title != chatTitle {
		f.Title = t.Title
	}
	return briefMissing(f, chat), nil
}

// changedSinceBrief reports whether the task's brief is unwritten, or
// something it should mention has happened since it was written. A worktree
// git cannot read counts as changed.
func (s *Service) changedSinceBrief(ctx context.Context, t store.Task) (bool, error) {
	change, err := s.store.ChangeSinceBrief(ctx, t.ID, briefChanges...)
	if err != nil {
		return false, err
	}
	if change.WrittenAt.IsZero() || change.Changed {
		return true, nil
	}
	if t.Worktree == "" {
		return false, nil
	}
	changed, err := s.worktreeChanged(ctx, t.Worktree, change.WrittenAt)
	if err != nil {
		slog.Warn("could not tell whether the worktree changed since the brief; holding the turn for it", "task", t.ID, "err", err)
		return true, nil
	}
	return changed, nil
}
