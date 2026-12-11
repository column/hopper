package workflow

import (
	"context"
	"log/slog"

	"github.com/column/hopper/internal/store"
)

// pausedHere ends a paused task's turn with nothing after it: no review
// starts or is raised, and no message is sent. The task's next turn, once it
// is resumed, ends as any other.
func (s *Service) pausedHere(ctx context.Context, sess *store.Session) (bool, error) {
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil || !t.Paused() {
		return false, err
	}
	slog.Info("a paused task's turn ended; it waits to be resumed", "task", t.ID, "session", sess.ID, "role", sess.Role)
	return true, nil
}
