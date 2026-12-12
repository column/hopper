package workflow

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// MessageWaitOver wakes a session whose wait timer has come.
	MessageWaitOver store.MessageKind = "wait_over"
	// dateWaitMax is how far ahead a session may wait; longer is a later ticket.
	dateWaitMax = 7 * 24 * time.Hour
	// waitReasonLimit is the length of why a session waits.
	waitReasonLimit = 200
)

// WaitUntil records that the task of the agent's session has nothing to do
// until a time, for why, as a wait timer. It replaces a wait timer the task
// had. hopper wakes the session then, and anything that starts a turn before
// cancels it.
func (s *Service) WaitUntil(ctx context.Context, sessionID string, until time.Time, why string) (*store.Timer, error) {
	why = strings.TrimSpace(why)
	if err := oneLine("reason", why, waitReasonLimit); err != nil {
		return nil, err
	}
	now := s.now()
	switch {
	case until.IsZero():
		return nil, validate.Errorf("a time to wait until is required")
	case !until.After(now):
		return nil, validate.Errorf("%s has passed; give a time to come", until.Local().Format(time.RFC3339))
	case until.Sub(now) > dateWaitMax:
		return nil, validate.Errorf("%s is more than 7 days away; work that far off is a ticket of its own: hopper later", until.Local().Format(time.RFC3339))
	}
	sess, err := s.mainSession(ctx, sessionID, "waits")
	if err != nil {
		return nil, err
	}
	var created *store.Timer
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		if _, err := cancelTimers(ctx, tx, t.ID, store.TimerWait); err != nil {
			return err
		}
		created, err = tx.CreateTimer(ctx, store.Timer{OwnerKind: timerOwner(t), OwnerID: t.ID, Kind: store.TimerWait, DueAt: until, Reason: why})
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("session waits", "task", sess.TaskID, "session", sess.ID, "until", until, "reason", why, "timer", created.ID)
	return created, nil
}

// endWait cancels the task's wait timer when a turn of its main session
// starts: whatever started the turn woke it early.
func (s *Service) endWait(ctx context.Context, sess *store.Session) error {
	if sess.Role != store.SessionRoleMain {
		return nil
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		_, err := cancelTimers(ctx, tx, sess.TaskID, store.TimerWait)
		return err
	})
}

// fireWait queues "Wait over" for the task's main session, which starts its
// turn, or a fresh session's from the brief when it has ended. A closed
// task's wait just ends.
func (s *Service) fireWait(ctx context.Context, tx store.Tx, w firedTimer) (bool, error) {
	t, err := tx.GetTask(ctx, w.OwnerID)
	if err != nil || !t.ClosedAt.IsZero() {
		return false, err
	}
	if err := s.Queue(ctx, tx, store.Message{TaskID: w.OwnerID, Role: store.SessionRoleMain, Kind: MessageWaitOver, Body: waitOver(w.Reason)}); err != nil {
		return false, err
	}
	slog.Info("woke a waiting session", "task", w.OwnerID, "until", w.DueAt, "reason", w.Reason)
	return true, nil
}

// pendingWaits are the wait timers that hold tasks, by owner.
func (s *Service) pendingWaits(ctx context.Context, ownerID string) (map[string]store.Timer, error) {
	timers, err := s.store.ListTimers(ctx, store.TimerFilter{OwnerID: ownerID, Kind: store.TimerWait, State: store.TimerPending})
	if err != nil {
		return nil, err
	}
	waits := make(map[string]store.Timer, len(timers))
	for _, t := range timers {
		waits[t.OwnerID] = t
	}
	return waits, nil
}

// waitReason is how a wait timer reads on the page: when, and why.
func waitReason(w store.Timer, now time.Time) string {
	until := w.DueAt.Local()
	format := "15:04"
	if y, m, d := now.Local().Date(); until.Year() != y || until.Month() != m || until.Day() != d {
		format = "Mon 15:04"
	}
	return "Waiting until " + until.Format(format) + ": " + w.Reason
}
