// Package ingest reads each tracked parent from Linear and hands what it saw
// to the workflow, which makes and updates the tasks.
package ingest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// RateLimitPause is how long ingest stops after Linear refuses a request for
// the key's budget. Linear refills it continuously, so a short pause is
// enough, and it leaves room for everything else sharing the key.
const RateLimitPause = 5 * time.Minute

type Deps struct {
	Store  *store.Store
	Flow   *workflow.Service
	Linear *linear.Client
	// Interval is the time between passes; a tracked parent also starts one.
	Interval time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

type Poller struct {
	store    *store.Store
	flow     *workflow.Service
	linear   *linear.Client
	interval time.Duration
	now      func() time.Time

	mu          sync.Mutex
	pausedUntil time.Time
	// viewer is the ID of the key's own Linear user, read once.
	viewer string
}

func New(d Deps) *Poller {
	p := &Poller{store: d.Store, flow: d.Flow, linear: d.Linear, interval: d.Interval, now: d.Now}
	if p.now == nil {
		p.now = time.Now
	}
	return p
}

// Run makes a pass at once, then every interval and whenever a parent is
// tracked.
func (p *Poller) Run(ctx context.Context) error {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		if err := p.Poll(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("ingest from Linear", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-p.flow.IngestWake():
		}
	}
}

// Poll makes one pass: each tracked parent, issues before projects so a
// ticket under both is filed under its issue. A rate limit ends the pass and
// pauses ingest; any other error skips that parent only.
func (p *Poller) Poll(ctx context.Context) error {
	if until := p.PausedUntil(); p.now().Before(until) {
		return nil
	}
	parents, err := p.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return fmt.Errorf("list tracked parents: %w", err)
	}
	slices.SortStableFunc(parents, func(a, b store.Parent) int {
		return cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind))
	})
	var errs []error
	for _, parent := range parents {
		seen, err := p.read(ctx, parent)
		if errors.Is(err, linear.ErrRateLimited) {
			p.pause()
			return errors.Join(append(errs, err)...)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s: %w", name(parent), err))
			continue
		}
		if err := p.flow.ApplyIssues(ctx, seen); err != nil {
			errs = append(errs, fmt.Errorf("apply %s: %w", name(parent), err))
		}
		err = p.comments(ctx, parent)
		if errors.Is(err, linear.ErrRateLimited) {
			p.pause()
			return errors.Join(append(errs, err)...)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("comments on %s: %w", name(parent), err))
		}
	}
	return errors.Join(errs...)
}

// comments reads the comments on a parent's tickets since its cursor and
// hands them to the workflow, which moves the cursor past them.
func (p *Poller) comments(ctx context.Context, parent store.Parent) error {
	if p.viewer == "" {
		viewer, err := p.linear.Viewer(ctx)
		if err != nil {
			return fmt.Errorf("read the key's own user: %w", err)
		}
		p.viewer = viewer.ID
	}
	comments, err := p.linear.CommentsSince(ctx, parent.LinearID, parent.Kind == store.ParentProject, workflow.CommentsSince(parent))
	if err != nil {
		return err
	}
	return p.flow.ApplyComments(ctx, workflow.CommentsSeen{Parent: parent, Viewer: p.viewer, Comments: comments})
}

// queuedTickets reports whether ingest made a task of the ticket that is
// still queued: its blockers are wanted whatever state the ticket is in.
func (p *Poller) queuedTickets(ctx context.Context) (func(string) bool, error) {
	tasks, err := p.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	queued := map[string]bool{}
	for _, t := range tasks {
		if t.Stage == store.StageQueued && t.ParentID != "" && t.Ticket != "" {
			queued[t.Ticket] = true
		}
	}
	return func(ticket string) bool { return queued[ticket] }, nil
}

func (p *Poller) read(ctx context.Context, parent store.Parent) (workflow.Seen, error) {
	var (
		lp     linear.Parent
		issues []linear.Issue
		err    error
	)
	queued, err := p.queuedTickets(ctx)
	if err != nil {
		return workflow.Seen{}, err
	}
	if parent.Kind == store.ParentProject {
		lp, issues, err = p.linear.ProjectIssues(ctx, parent.LinearID, queued)
	} else {
		lp, issues, err = p.linear.IssueChildren(ctx, parent.LinearID, queued)
	}
	return workflow.Seen{Parent: parent, Linear: lp, Issues: issues}, err
}

// PausedUntil is when ingest resumes after a rate limit; zero when it is not
// paused.
func (p *Poller) PausedUntil() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pausedUntil
}

func (p *Poller) pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pausedUntil = p.now().Add(RateLimitPause)
	slog.Warn("Linear rate limited ingest; pausing", "until", p.pausedUntil)
}

func kindOrder(k store.ParentKind) int {
	if k == store.ParentIssue {
		return 0
	}
	return 1
}

func name(p store.Parent) string {
	if p.Ticket != "" {
		return p.Ticket
	}
	return fmt.Sprintf("project %q", p.Title)
}
