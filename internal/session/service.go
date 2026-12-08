package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
)

var errAlreadyEnded = errors.New("session already ended")

type Service struct {
	store  *store.Store
	runner Runner
	now    func() time.Time
}

func NewService(st *store.Store, runner Runner) *Service {
	return &Service{store: st, runner: runner, now: time.Now}
}

func (s *Service) StartForTask(ctx context.Context, taskID string) (*store.Session, error) {
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	ws, err := s.runner.CreateWorkspace(ctx, WorkspaceSpec{Dir: task.Worktree})
	if err != nil {
		return nil, err
	}
	sess, err := s.store.CreateSession(ctx, store.Session{
		TaskID:  task.ID,
		Role:    store.SessionRoleMain,
		Harness: harness.Claude,
	})
	if err != nil {
		return nil, err
	}

	ref, err := s.runner.StartSession(ctx, Spec{ID: sess.ID, Dir: ws.Dir})
	if err != nil {
		startErr := fmt.Errorf("start session %s: %w", sess.ID, err)
		if endErr := s.end(ctx, sess.ID, "launch failed"); endErr != nil {
			return nil, errors.Join(startErr, endErr)
		}
		return nil, startErr
	}
	return s.store.UpdateSession(ctx, sess.ID, store.EventSessionLaunched, func(sess *store.Session) error {
		sess.TmuxName = ref.TmuxName
		return nil
	})
}

func (s *Service) Send(
	ctx context.Context,
	id, msg string,
) (int, error) {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return 0, err
	}
	if sess.Ended() {
		return 0, fmt.Errorf("send to %s: %w", id, ErrEnded)
	}
	return s.runner.Send(ctx, Ref{ID: sess.ID, TmuxName: sess.TmuxName}, msg)
}

// Hook applies one harness hook report to the session and hands it to the
// runner. Reports for a session that has already ended are dropped.
func (s *Service) Hook(
	ctx context.Context,
	id, event string,
	payload json.RawMessage,
) error {
	sig, err := harness.ParseClaudeHook(event, payload)
	if err != nil {
		return err
	}
	if sig.Kind == harness.SignalIgnored {
		return nil
	}
	now := s.now()
	eventType, apply := transition(sig, now)
	_, err = s.store.UpdateSession(ctx, id, eventType, func(sess *store.Session) error {
		if sess.Ended() {
			return errAlreadyEnded
		}
		apply(sess)
		sess.LastEventAt = now
		return nil
	})
	if errors.Is(err, errAlreadyEnded) {
		return nil
	}
	if err != nil {
		return err
	}
	if sig.Kind == harness.SignalPermissionRequested {
		slog.Warn("permission request in a bypass-permissions session", "session", id)
	}
	s.runner.Observe(Event{SessionID: id, Signal: sig})
	return nil
}

func transition(sig harness.Signal, now time.Time) (store.EventType, func(*store.Session)) {
	switch sig.Kind {
	case harness.SignalSessionStarted:
		return store.EventSessionStarted, func(sess *store.Session) {
			sess.NativeID = sig.NativeID
		}
	case harness.SignalTurnStarted:
		return store.EventSessionTurnStarted, func(sess *store.Session) {
			sess.Turn++
			sess.TurnState = store.TurnRunning
		}
	case harness.SignalTurnEnded:
		return store.EventSessionTurnEnded, func(sess *store.Session) {
			sess.TurnState = store.TurnIdle
		}
	case harness.SignalSessionEnded:
		return store.EventSessionEnded, func(sess *store.Session) {
			sess.TurnState = store.TurnIdle
			sess.EndedAt = now
		}
	default:
		return store.EventSessionPermissionRequested, func(*store.Session) {}
	}
}

// Run adopts the sessions an earlier daemon left running, then records the
// sessions the runner sees end.
func (s *Service) Run(ctx context.Context) error {
	live, err := s.store.ListSessions(ctx, store.SessionFilter{})
	if err != nil {
		return fmt.Errorf("list live sessions: %w", err)
	}
	for _, sess := range live {
		if sess.TmuxName == "" {
			continue
		}
		s.runner.Watch(Ref{ID: sess.ID, TmuxName: sess.TmuxName}, sess.TurnState == store.TurnRunning)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-s.runner.Events():
			if err := s.end(ctx, ev.SessionID, ev.Signal.Reason); err != nil {
				slog.Error("record session end", "session", ev.SessionID, "err", err)
			}
		}
	}
}

func (s *Service) end(
	ctx context.Context,
	id, reason string,
) error {
	now := s.now()
	_, err := s.store.UpdateSession(ctx, id, store.EventSessionEnded, func(sess *store.Session) error {
		if sess.Ended() {
			return errAlreadyEnded
		}
		sess.TurnState = store.TurnIdle
		sess.EndedAt = now
		sess.LastEventAt = now
		return nil
	})
	if errors.Is(err, errAlreadyEnded) {
		return nil
	}
	if err != nil {
		return err
	}
	slog.Info("session ended", "session", id, "reason", reason)
	return nil
}
