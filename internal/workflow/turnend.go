package workflow

import (
	"context"

	"github.com/column/hopper/internal/store"
)

// A beforeStep returns a reason to keep the session's turn going, or "".
type beforeStep func(ctx context.Context, sess *store.Session) (string, error)

// An afterStep returns true when it handled the end of the session's turn.
type afterStep func(ctx context.Context, sess *store.Session) (bool, error)

// The order of the steps is behaviour: the first that blocks or handles the
// turn ends the pass. Each step is a function in its own turnend_*.go file.
func (s *Service) beforeTurnEndSteps() []beforeStep {
	return []beforeStep{
		s.briefWritten,
		s.verdictGiven,
	}
}

func (s *Service) afterTurnEndSteps() []afterStep {
	return []afterStep{
		s.deliverNext,
		s.loopNext,
		s.startReview,
		s.raiseReview,
	}
}

// BeforeTurnEnd returns a reason to keep the session's turn going, or "" to
// let it end.
func (s *Service) BeforeTurnEnd(ctx context.Context, sessionID string) (string, error) {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if sess.Ended() {
		return "", nil
	}
	for _, step := range s.beforeTurnEndSteps() {
		block, err := step(ctx, sess)
		if err != nil || block != "" {
			return block, err
		}
	}
	return "", nil
}

// AfterTurnEnd decides what follows a turn that ended.
func (s *Service) AfterTurnEnd(ctx context.Context, sessionID string) error {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	for _, step := range s.afterTurnEndSteps() {
		handled, err := step(ctx, sess)
		if err != nil || handled {
			return err
		}
	}
	return nil
}
