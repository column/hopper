package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// MessageWaitOver wakes a session whose date wait has come.
	MessageWaitOver store.MessageKind = "wait_over"
	// dateWaitPoll is how often RunDateWaits looks for waits that are due.
	dateWaitPoll = 15 * time.Second
	// dateWaitMax is how far ahead a session may wait; longer is a later ticket.
	dateWaitMax = 7 * 24 * time.Hour
	// waitReasonLimit is the length of why a session waits.
	waitReasonLimit = 200
)

// WaitUntil records that the task of the agent's session has nothing to do
// until a time, for why. It replaces a date wait the task had. hopper wakes
// the session then, and anything that starts a turn before ends the wait.
func (s *Service) WaitUntil(ctx context.Context, sessionID string, until time.Time, why string) (*store.Wait, error) {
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
	w := store.Wait{Key: until.UTC().Format(time.RFC3339), Until: until, Reason: why}
	if _, err := s.store.UpdateWaits(ctx, sess.TaskID, map[store.WaitKind][]store.Wait{store.WaitDate: {w}}); err != nil {
		return nil, err
	}
	w.TaskID, w.Kind = sess.TaskID, store.WaitDate
	slog.Info("session waits", "task", sess.TaskID, "session", sess.ID, "until", until, "reason", why)
	return &w, nil
}

// endDateWait ends the task's date wait when a turn of its main session
// starts: whatever started the turn woke it early.
func (s *Service) endDateWait(ctx context.Context, sess *store.Session) error {
	if sess.Role != store.SessionRoleMain {
		return nil
	}
	_, err := s.store.UpdateWaits(ctx, sess.TaskID, map[store.WaitKind][]store.Wait{store.WaitDate: nil})
	return err
}

// RunDateWaits wakes the sessions whose date wait has come.
func (s *Service) RunDateWaits(ctx context.Context) error {
	ticker := time.NewTicker(dateWaitPoll)
	defer ticker.Stop()
	for {
		if err := s.PollDateWaits(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("wake waiting sessions", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// PollDateWaits ends each date wait that is due and queues "Wait over" for
// its task's main session, which starts its turn, or a fresh session's from
// the brief when it has ended. A closed task's wait just ends.
func (s *Service) PollDateWaits(ctx context.Context) error {
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{Kind: store.WaitDate})
	if err != nil {
		return err
	}
	now := s.now()
	var errs []error
	queued := false
	for _, w := range waits {
		if w.Until.After(now) {
			continue
		}
		woke, err := s.wakeDateWait(ctx, w)
		if err != nil {
			errs = append(errs, fmt.Errorf("wake %s: %w", w.TaskID, err))
		}
		queued = queued || woke
	}
	if queued {
		s.wakeOutbox()
	}
	return errors.Join(errs...)
}

func (s *Service) wakeDateWait(ctx context.Context, w store.Wait) (bool, error) {
	woke := false
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		ended, err := tx.UpdateWaits(ctx, w.TaskID, map[store.WaitKind][]store.Wait{store.WaitDate: nil})
		if err != nil || !ended {
			return err
		}
		t, err := tx.GetTask(ctx, w.TaskID)
		if err != nil || !t.ClosedAt.IsZero() {
			return err
		}
		woke = true
		return s.Queue(ctx, tx, store.Message{TaskID: w.TaskID, Role: store.SessionRoleMain, Kind: MessageWaitOver, Body: waitOver(w.Reason)})
	})
	if woke {
		slog.Info("woke a waiting session", "task", w.TaskID, "until", w.Until, "reason", w.Reason)
	}
	return woke, err
}

// dateWaitReason is how a date wait reads on the page: when, and why.
func dateWaitReason(w store.Wait, now time.Time) string {
	until := w.Until.Local()
	format := "15:04"
	if y, m, d := now.Local().Date(); until.Year() != y || until.Month() != m || until.Day() != d {
		format = "Mon 15:04"
	}
	return "Waiting until " + until.Format(format) + ": " + w.Reason
}
