package workflow

import (
	"context"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/store"
)

// A beforeStep returns a reason to keep the session's turn going, or "".
type beforeStep func(ctx context.Context, sess *store.Session) (string, error)

// An afterStep returns true when it handled the end of the session's turn.
type afterStep func(ctx context.Context, sess *store.Session) (bool, error)

// The order of the steps is behaviour: every before step runs and their
// reasons go back together, since a continued turn is not blocked again; the
// first after step that handles the turn ends the pass. Each step is a
// function in its own turnend_*.go file.
func (s *Service) beforeTurnEndSteps() []beforeStep {
	return []beforeStep{
		s.briefWritten,
		s.verdictGiven,
		s.threadsReplied,
		s.questionsAnswered,
	}
}

func (s *Service) afterTurnEndSteps() []afterStep {
	return []afterStep{
		s.deliverNext,
		s.loopNext,
		s.nextRound,
		s.startReview,
		s.raiseReview,
	}
}

// BeforeTurnEnd returns a reason to keep the session's turn going, or "" to
// let it end. said reads what the turn said last; nil when it is not known.
func (s *Service) BeforeTurnEnd(ctx context.Context, sessionID string, said func() (string, error)) (string, error) {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if sess.Ended() {
		return "", nil
	}
	var blocks []string
	for _, step := range s.beforeTurnEndSteps() {
		block, err := step(ctx, sess)
		if err != nil {
			return "", err
		}
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	// What the turn said is read from outside hopper's store; failing to read
	// it skips this check alone, so the others' reasons still stand.
	block, err := s.proseQuestion(ctx, sess, said)
	if err != nil {
		slog.Warn("check the turn's last message for a question to Ben", "session", sess.ID, "err", err)
	}
	if block != "" {
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// AfterTurnEnd decides what follows a turn that ended.
func (s *Service) AfterTurnEnd(ctx context.Context, sessionID string) error {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if err := s.turnCompleted(ctx, sess); err != nil {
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
