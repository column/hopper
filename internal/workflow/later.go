package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// laterMax is how far ahead a later may wake.
	laterMax = 366 * 24 * time.Hour
	// laterContextLimit is the length of a later ticket's context.
	laterContextLimit = 8000
)

// LaterFiling is work a task's agent cannot do now, filed as a ticket of its
// own that waits in Backlog until At.
type LaterFiling struct {
	SessionID string
	Title     string
	// Context is everything the agent that picks the ticket up needs: what to
	// check, how, and what was done before.
	Context string
	At      time.Time
	// Parent is a tracked parent's ID, ticket or title; empty is the filing
	// task's own parent.
	Parent string
}

// FileLater files the ticket in Backlog under its parent, due on the day it
// wakes, and records it with the to_todo timer that moves it to Todo, where
// ingest makes it a task.
func (s *Service) FileLater(ctx context.Context, f LaterFiling) (*store.Later, error) {
	f.Title = strings.TrimSpace(f.Title)
	f.Context = strings.TrimSpace(f.Context)
	if err := oneLine("title", f.Title, maxTitleLength); err != nil {
		return nil, err
	}
	if err := validate.Text("context", f.Context, laterContextLimit); err != nil {
		return nil, err
	}
	now := s.now()
	switch {
	case f.At.IsZero():
		return nil, validate.Errorf("a wake time is required")
	case !f.At.After(now):
		return nil, validate.Errorf("the wake time %s has passed; give a time to come", f.At.Format(time.RFC3339))
	case f.At.Sub(now) > laterMax:
		return nil, validate.Errorf("the wake time %s is more than a year away", f.At.Format(time.RFC3339))
	}
	sess, err := s.mainSession(ctx, f.SessionID, "files later tickets")
	if err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	parent, err := s.laterParent(ctx, t, f.Parent)
	if err != nil {
		return nil, err
	}
	_, label, err := s.ticketRepo(t.Repo)
	if err != nil {
		return nil, err
	}
	n := linear.NewIssue{
		Title:       f.Title,
		Description: laterDescription(f, t, now),
		State:       linear.Backlog,
		Label:       label,
		DueDate:     f.At.In(time.Local).Format(time.DateOnly),
	}
	if parent.Kind == store.ParentProject {
		n.Project = parent.LinearID
	} else {
		n.Parent = parent.Ticket
	}
	issue, err := s.createIssue(ctx, n)
	if err != nil {
		return nil, err
	}
	l, err := s.store.CreateLater(ctx, store.Later{
		TaskID: t.ID, Ticket: issue.Identifier, Title: f.Title, URL: issue.URL, ParentID: parent.ID, WakeAt: f.At,
	})
	if err != nil {
		return nil, fmt.Errorf("%s was filed in Backlog, but hopper did not record when to wake it; move it to Todo by hand: %w", issue.Identifier, err)
	}
	s.wakeTimers()
	slog.Info("filed a later ticket", "task", t.ID, "ticket", l.Ticket, "wake_at", l.WakeAt)
	return l, nil
}

// laterParent is the tracked parent a later ticket goes under: the one named,
// or the filing task's own.
func (s *Service) laterParent(ctx context.Context, t *store.Task, ref string) (store.Parent, error) {
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return store.Parent{}, err
	}
	if ref = strings.TrimSpace(ref); ref != "" {
		p, ok := findParent(parents, ref)
		if !ok {
			return store.Parent{}, validate.Errorf("parent %q is not tracked; a later ticket goes under a tracked parent, so ingest takes it when it wakes", ref)
		}
		return p, nil
	}
	for _, p := range parents {
		if p.ID == t.ParentID {
			return p, nil
		}
	}
	return store.Parent{}, validate.Errorf("task %s has no tracked parent; name one with --parent", t.ID)
}

func laterDescription(f LaterFiling, t *store.Task, now time.Time) string {
	from := t.Title
	if t.Ticket != "" {
		from = t.Ticket + " (" + t.Title + ")"
	}
	return fmt.Sprintf("%s\n\n---\nFiled by hopper from %s on %s. hopper moves this ticket to Todo at %s, and it becomes a task of its own; until then it waits in Backlog.",
		f.Context, from, now.In(time.Local).Format(time.DateOnly), f.At.In(time.Local).Format("2006-01-02 15:04 MST"))
}

// ListLaters lists the laters still waiting, soonest first.
func (s *Service) ListLaters(ctx context.Context) ([]store.Later, error) {
	return s.store.ListLaters(ctx, store.LaterFilter{State: store.LaterWaiting})
}

// WakeLater fires a waiting later's timer now, for Ben, which moves its
// ticket to Todo.
func (s *Service) WakeLater(ctx context.Context, id string) (*store.Later, error) {
	l, err := s.store.GetLater(ctx, id)
	if err != nil {
		return nil, err
	}
	if l.State != store.LaterWaiting {
		return nil, validate.Errorf("%s is %s already", l.Ticket, l.State)
	}
	timer, err := s.laterTimer(ctx, *l)
	if err != nil {
		return nil, err
	}
	if _, err := s.fireTimer(ctx, timer, true); err != nil {
		return nil, err
	}
	return s.store.GetLater(ctx, id)
}

// laterTimer is the pending to_todo timer of a waiting later.
func (s *Service) laterTimer(ctx context.Context, l store.Later) (store.Timer, error) {
	timers, err := s.store.ListTimers(ctx, store.TimerFilter{OwnerID: l.TaskID, Kind: store.TimerToTodo, State: store.TimerPending, Ticket: l.Ticket})
	if err != nil {
		return store.Timer{}, err
	}
	if len(timers) == 0 {
		return store.Timer{}, fmt.Errorf("later %s of %s has no pending timer: %w", l.ID, l.Ticket, store.ErrNotFound)
	}
	return timers[0], nil
}

// DropLater stops hopper waking a later: it cancels its timer, and its
// ticket stays where it is.
func (s *Service) DropLater(ctx context.Context, id string) (*store.Later, error) {
	s.ticketTimerMu.Lock()
	defer s.ticketTimerMu.Unlock()
	var dropped *store.Later
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		dropped, err = tx.EndLater(ctx, id, store.LaterDropped, "dropped by Ben; the ticket stays where it is")
		if err != nil {
			return err
		}
		_, err = cancelTicketTimers(ctx, tx, dropped.Ticket)
		return err
	})
	if errors.Is(err, store.ErrLaterEnded) {
		return nil, validate.Errorf("%s", err)
	}
	return dropped, err
}

// moveToTodo is a to_todo timer's Linear step: it moves the ticket to Todo,
// unless it has a task already, or someone started, finished or cancelled it.
// Its note says which.
func (s *Service) moveToTodo(ctx context.Context, t firedTimer) (string, error) {
	ticket, err := timerTicket(t.Payload)
	if err != nil {
		return "", err
	}
	if id, err := s.ticketTask(ctx, ticket); err != nil || id != "" {
		return "already task " + id, err
	}
	if s.linear == nil {
		return "", errNoLinear
	}
	lctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	moved, err := s.linear.MoveTo(lctx, ticket, linear.Todo)
	switch {
	case errors.Is(err, linear.ErrNotFound):
		return "gone from Linear", nil
	case err != nil:
		return "", err
	case !moved:
		return "left alone: started, done or cancelled in Linear", nil
	}
	return "moved to Todo", nil
}

// fireToTodo ends the ticket's waiting later, if it is one, with what the
// Linear step did, and has ingest read the ticket's parent at once.
func (s *Service) fireToTodo(ctx context.Context, tx store.Tx, t firedTimer) (bool, error) {
	ticket, err := timerTicket(t.Payload)
	if err != nil {
		return false, err
	}
	if err := endLaters(ctx, tx, ticket, t.Note); err != nil {
		return false, err
	}
	slog.Info("a to_todo timer fired", "ticket", ticket, "owner", t.OwnerID, "note", t.Note)
	s.wakeIngest()
	return false, nil
}

// TicketTaken ends what waits to move a ticket to Todo once it has a task,
// as when Ben moved it to Todo early: its waiting later and to_todo timers.
func (s *Service) TicketTaken(ctx context.Context, ticket, taskID string) error {
	s.ticketTimerMu.Lock()
	defer s.ticketTimerMu.Unlock()
	return s.store.InTx(ctx, func(tx store.Tx) error {
		if err := endLaters(ctx, tx, ticket, "already task "+taskID); err != nil {
			return err
		}
		_, err := cancelTicketTimers(ctx, tx, ticket)
		return err
	})
}

func endLaters(ctx context.Context, tx store.Tx, ticket, note string) error {
	laters, err := tx.ListLaters(ctx, store.LaterFilter{State: store.LaterWaiting, Ticket: ticket})
	if err != nil {
		return err
	}
	for _, l := range laters {
		if _, err := tx.EndLater(ctx, l.ID, store.LaterWoken, note); err != nil {
			return err
		}
	}
	return nil
}

// cancelTicketTimers cancels the ticket's pending to_todo timers and reports
// whether there were any.
func cancelTicketTimers(ctx context.Context, tx store.Tx, ticket string) (bool, error) {
	pending, err := tx.ListTimers(ctx, store.TimerFilter{Kind: store.TimerToTodo, State: store.TimerPending, Ticket: ticket})
	if err != nil {
		return false, err
	}
	for _, t := range pending {
		if _, err := tx.UpdateTimer(ctx, t.ID, func(t *store.Timer) error {
			t.State = store.TimerCancelled
			return nil
		}); err != nil {
			return false, err
		}
	}
	return len(pending) > 0, nil
}

func timerTicket(payload []byte) (string, error) {
	var p store.TicketTimer
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", fmt.Errorf("read to_todo payload: %w", err)
	}
	if p.Ticket == "" {
		return "", errors.New("to_todo timer names no ticket")
	}
	return p.Ticket, nil
}

// ticketTask is the ID of the ticket's task, or empty when it has none.
func (s *Service) ticketTask(ctx context.Context, ticket string) (string, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		return "", err
	}
	for _, t := range tasks {
		if t.Ticket == ticket {
			return t.ID, nil
		}
	}
	return "", nil
}
