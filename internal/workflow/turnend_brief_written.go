package workflow

import (
	"context"

	"github.com/column/hopper/internal/store"
)

// briefWritten blocks the main session's turn from ending when the brief was
// not rewritten during it. It blocks once per turn; the second time the turn
// ends and the brief is marked stale. A chat keeps a brief as a task does, and
// names itself in it.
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
	_, err = s.store.UpdateBrief(ctx, sess.TaskID, store.EventBriefStopBlocked, func(b *store.Brief) error {
		b.StopBlockedSession, b.StopBlockedTurn = sess.ID, sess.Turn
		return nil
	})
	if err != nil {
		return "", err
	}
	f := fieldsOf(current)
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return "", err
	}
	chat := t.Kind == store.TaskKindChat
	if chat && t.Title != chatTitle {
		f.Title = t.Title
	}
	return briefMissing(f, chat), nil
}
