package workflow

import (
	"context"

	"github.com/column/hopper/internal/store"
)

// deliverNext hands the turn to the outbox when a message waits for this
// session's task and role, so the next thing the session does is read it. The
// send runs in the outbox loop: the harness is not idle until this hook returns.
// The message that started this turn does not count even while its send is
// unrecorded: a short turn can end before that send returns, and nothing
// would revisit this turn after.
func (s *Service) deliverNext(ctx context.Context, sess *store.Session) (bool, error) {
	next, err := s.nextMessage(ctx, sess)
	if err != nil || !next {
		return false, err
	}
	s.wakeOutbox()
	return true, nil
}

// nextMessage reports whether a message waits to be sent to sess once its
// turn ends, so its next turn starts at once.
func (s *Service) nextMessage(ctx context.Context, sess *store.Session) (bool, error) {
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{
		TaskID: sess.TaskID,
		Role:   sess.Role,
		State:  store.MessagePending,
	})
	if err != nil {
		return false, err
	}
	for _, m := range pending {
		if s.startedTurn(m.ID, sess) {
			continue
		}
		return m.Attempts < maxSendAttempts, nil
	}
	return false, nil
}
