package session

import (
	"context"
	"errors"
	"log/slog"

	"github.com/column/hopper/internal/store"
)

// Find reports the tmux session StartSession made for id, which it names
// after the session ID.
func (r *TmuxRunner) Screen(ctx context.Context, ref Ref) (string, error) {
	return r.tmux.CapturePane(ctx, ref.TmuxName)
}

func (r *TmuxRunner) Find(ctx context.Context, id string) (Ref, bool, error) {
	ref := Ref{ID: id, TmuxName: id}
	ok, err := r.tmux.HasSession(ctx, ref.TmuxName)
	if err != nil || !ok {
		return Ref{}, false, err
	}
	return ref, true, nil
}

var errAdopted = errors.New("the session was adopted already")

// Adopt finishes the start of a session a daemon stopped mid-start left
// unrecorded. If its tmux session is running, Adopt records it as launched
// and watches it, and reports true. If not, the session never launched and
// is ended.
func (s *Service) Adopt(ctx context.Context, id string) (bool, error) {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return false, err
	}
	if sess.Ended() {
		return false, nil
	}
	if sess.TmuxName != "" {
		return true, nil
	}
	ref, found, err := s.runner.Find(ctx, sess.ID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, s.end(ctx, sess.ID, "never launched")
	}
	// Another caller may have adopted it since the read above: only the one
	// that records the launch watches it.
	_, err = s.store.UpdateSession(ctx, sess.ID, store.EventSessionLaunched, func(sess *store.Session) error {
		if sess.TmuxName != "" {
			return errAdopted
		}
		sess.TmuxName = ref.TmuxName
		return nil
	})
	if errors.Is(err, errAdopted) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	s.runner.Watch(ref, adopted(*sess))
	slog.Info("adopted a session launched before a restart", "session", sess.ID, "tmux", ref.TmuxName)
	return true, nil
}
