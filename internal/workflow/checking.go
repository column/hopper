package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/store"
)

// closeCheckedTickets closes again, quietly, each ticket reopened to run a
// later check whose checks are resolved, once its checker is idle: no move
// in Linear, no comment, no retro and no card, since the ticket stayed done.
func (s *Service) closeCheckedTickets(ctx context.Context) error {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range tasks {
		if t.Kind != store.TaskKindTask || t.Stage != store.StageChecking {
			continue
		}
		if err := s.closeChecked(ctx, t); err != nil {
			errs = append(errs, fmt.Errorf("close the checked ticket %s: %w", t.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) closeChecked(ctx context.Context, t store.Task) error {
	open, err := s.store.ListChecks(ctx, store.CheckFilter{TaskID: t.ID, States: []checks.State{checks.Running, checks.Failed}})
	if err != nil || len(open) > 0 {
		return err
	}
	if waiting, err := s.closeWaits(ctx, s.store, t.ID); err != nil || waiting {
		return err
	}
	if !s.claim(closeClaim(t.ID)) {
		return nil
	}
	defer s.release(closeClaim(t.ID))
	defer s.markClosing(t.ID)()
	step, err := s.closeTask(ctx, t.ID, closeOptions{CloseOptions: CloseOptions{NoLinear: true}, stage: store.StageChecking})
	if errors.Is(err, errMovedOn) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.store.InTx(ctx, step.tx(ctx)); err != nil {
		return err
	}
	slog.Info("closed a ticket again: its later checks are resolved", "task", t.ID, "ticket", t.Ticket)
	return nil
}

// prepareCheckingSendBack readies a checking task for Send back before the
// answer's write: its checker stopped and its scratch worktree removed, so
// the ordinary start makes the ticket's branch and worktree afresh. It does
// nothing for a task that is not checking. The returned func releases the
// close claim it holds until the write is done.
func (s *Service) prepareCheckingSendBack(ctx context.Context, taskID string) (func(), error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Stage != store.StageChecking {
		return func() {}, nil
	}
	if !s.claim(closeClaim(taskID)) {
		return nil, fmt.Errorf("%s is closing now; answer again once it has", taskID)
	}
	done := s.markClosing(taskID)
	release := func() {
		done()
		s.release(closeClaim(taskID))
	}
	if s.stopSessions != nil {
		if err := s.stopSessions(ctx, taskID); err != nil {
			release()
			return nil, fmt.Errorf("stop the checker of %s: %w", taskID, err)
		}
	}
	if err := s.removeWorktree(ctx, *t); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// closeRace is what a close that is not by hand writes in its last
// transaction: a check the close's stopped coder was running goes
// back to waiting, due now, so the next timer poll reopens the ticket to run
// it; and a check reported failed during the close keeps the task open, in
// checking, with its card. It returns the cards to keep and whether the
// task stays open.
func (s *Service) closeRace(ctx context.Context, tx store.Tx, taskID string) (map[string]bool, bool, error) {
	open, err := tx.ListChecks(ctx, store.CheckFilter{TaskID: taskID, States: []checks.State{checks.Running, checks.Failed}})
	if err != nil {
		return nil, false, err
	}
	keep := map[string]bool{}
	for _, c := range open {
		if c.State == checks.Failed {
			keep[checkCardKey+c.ID] = true
		}
	}
	rearmed, err := s.rearmRunning(ctx, tx, taskID, store.Timer{DueAt: s.now()}, "its coder was stopped by a close; the check runs again")
	if err != nil {
		return nil, false, err
	}
	if len(rearmed) > 0 {
		slog.Info("a close stopped the coder of running checks; they run again", "task", taskID, "checks", len(rearmed))
	}
	return keep, len(keep) > 0, nil
}

// rearmRunning puts the task's running checks back to waiting on timer, and
// drops the messages that would send them to the coder that was stopped:
// the timer sends them again, to whichever coder runs them next. It returns
// the checks it re-armed.
func (s *Service) rearmRunning(ctx context.Context, tx store.Tx, taskID string, timer store.Timer, why string) ([]store.Check, error) {
	running, err := tx.ListChecks(ctx, store.CheckFilter{TaskID: taskID, States: []checks.State{checks.Running}})
	if err != nil || len(running) == 0 {
		return nil, err
	}
	for _, c := range running {
		if _, err := tx.RearmCheck(ctx, c.ID, timer); err != nil {
			return nil, err
		}
	}
	if _, err := tx.DropPending(ctx, taskID, store.SessionRoleMain, why, MessageChecks); err != nil {
		return nil, err
	}
	if !timer.DueAt.IsZero() {
		s.wakeTimers()
	}
	return running, nil
}

// keptCard reports whether r is one of the failed checks' cards a close
// leaves open.
func keptCard(r store.Request, keep map[string]bool) bool {
	if len(keep) == 0 || r.Type != store.RequestQuestion {
		return false
	}
	q, err := questionOf(r)
	return err == nil && strings.HasPrefix(q.Key, checkCardKey) && keep[q.Key]
}

// pendingChecks are the due times of cs that wait with one, soonest first:
// the later checks a done ticket shows as "1 check on Dec 19".
func pendingChecks(cs []store.Check) []time.Time {
	var due []time.Time
	for _, c := range cs {
		if c.State == checks.Waiting && !c.DueAt.IsZero() {
			due = append(due, c.DueAt)
		}
	}
	slices.SortFunc(due, time.Time.Compare)
	return due
}

// pendingChecksText says how many later checks are pending and when the
// last comes due, as "2 checks pending, last on Jan 2", or "" for none.
func pendingChecksText(due []time.Time) string {
	switch len(due) {
	case 0:
		return ""
	case 1:
		return "1 check pending, on " + due[0].Local().Format("Jan 2")
	}
	return fmt.Sprintf("%d checks pending, last on %s", len(due), slices.MaxFunc(due, time.Time.Compare).Local().Format("Jan 2"))
}
