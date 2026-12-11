package workflow

import (
	"context"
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
	// laterPoll is how often RunLaters looks for tickets whose time has come.
	laterPoll = time.Minute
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
// wakes, and records when to move it to Todo, where ingest makes it a task.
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

// RunLaters wakes the laters whose time has come, once a minute.
func (s *Service) RunLaters(ctx context.Context) error {
	ticker := time.NewTicker(laterPoll)
	defer ticker.Stop()
	for {
		if err := s.PollLaters(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("wake later tickets", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// PollLaters ends the laters whose ticket already has a task, which Ben moved
// to Todo early, and moves the ones whose time has come to Todo.
func (s *Service) PollLaters(ctx context.Context) error {
	laters, err := s.ListLaters(ctx)
	if err != nil || len(laters) == 0 {
		return err
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		return err
	}
	taken := map[string]string{}
	for _, t := range tasks {
		if t.Ticket != "" {
			taken[t.Ticket] = t.ID
		}
	}
	now := s.now()
	var errs []error
	for _, l := range laters {
		if id, ok := taken[l.Ticket]; ok {
			if _, err := s.store.EndLater(ctx, l.ID, store.LaterWoken, "already task "+id); err != nil && !errors.Is(err, store.ErrLaterEnded) {
				errs = append(errs, err)
			}
			continue
		}
		if l.WakeAt.After(now) {
			continue
		}
		if _, err := s.wakeLater(ctx, l); err != nil {
			errs = append(errs, fmt.Errorf("wake %s: %w", l.Ticket, err))
		}
	}
	return errors.Join(errs...)
}

// WakeLater moves a waiting later's ticket to Todo now, for Ben.
func (s *Service) WakeLater(ctx context.Context, id string) (*store.Later, error) {
	l, err := s.store.GetLater(ctx, id)
	if err != nil {
		return nil, err
	}
	if l.State != store.LaterWaiting {
		return nil, validate.Errorf("%s is %s already", l.Ticket, l.State)
	}
	return s.wakeLater(ctx, *l)
}

// DropLater stops hopper waking a later; its ticket stays where it is.
func (s *Service) DropLater(ctx context.Context, id string) (*store.Later, error) {
	l, err := s.store.EndLater(ctx, id, store.LaterDropped, "dropped by Ben; the ticket stays where it is")
	if errors.Is(err, store.ErrLaterEnded) {
		return nil, validate.Errorf("%s", err)
	}
	return l, err
}

// wakeLater moves the ticket to Todo, unless someone has started, finished or
// cancelled it, and has ingest read its parent at once.
func (s *Service) wakeLater(ctx context.Context, l store.Later) (*store.Later, error) {
	if s.linear == nil {
		return nil, errNoLinear
	}
	lctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	moved, err := s.linear.MoveTo(lctx, l.Ticket, linear.Todo)
	note := "moved to Todo"
	switch {
	case errors.Is(err, linear.ErrNotFound):
		note = "gone from Linear"
	case err != nil:
		return nil, err
	case !moved:
		note = "left alone: started, done or cancelled in Linear"
	}
	woke, err := s.store.EndLater(ctx, l.ID, store.LaterWoken, note)
	if err != nil {
		return nil, err
	}
	slog.Info("woke a later ticket", "ticket", l.Ticket, "note", note)
	s.wakeIngest()
	return woke, nil
}
