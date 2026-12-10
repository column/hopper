// Package ghwatch is the poller that follows the PRs of tasks in stage pr. It
// only reads: it finds each task's PR by branch, reads them all in one call,
// and hands each answer to the workflow, which alone writes waits, cards and
// stages.
package ghwatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// DefaultPause is how long a rate limit stops the watcher.
const DefaultPause = 5 * time.Minute

// Flow is the part of the workflow the watcher calls.
type Flow interface {
	PRRepoOf(t store.Task) (workflow.PRRepo, bool)
	ApplyPR(ctx context.Context, taskID string, now pr.Status) error
	// GitHubFailed is a look at the task's PR that failed, so Ben is told
	// rather than left with a task that says nothing.
	GitHubFailed(ctx context.Context, taskID string, err error) error
}

type Deps struct {
	Store    *store.Store
	Flow     Flow
	GH       gh.Runner
	Interval time.Duration
	// Pause is how long a rate limit stops the watcher; zero is DefaultPause.
	Pause time.Duration
}

type Watcher struct {
	store    *store.Store
	flow     Flow
	gh       gh.Runner
	interval time.Duration
	pause    time.Duration
	warned   map[string]bool
}

func New(d Deps) *Watcher {
	w := &Watcher{store: d.Store, flow: d.Flow, gh: d.GH, interval: d.Interval, pause: d.Pause, warned: map[string]bool{}}
	if w.pause == 0 {
		w.pause = DefaultPause
	}
	return w
}

// Run polls at once and then every interval until ctx ends. A rate limit
// stops it for the pause.
func (w *Watcher) Run(ctx context.Context) error {
	for {
		wait := w.interval
		if err := w.Poll(ctx); errors.Is(err, gh.ErrRateLimit) {
			slog.Warn("GitHub rate limit: the PR watcher pauses", "for", w.pause, "err", err)
			wait = w.pause
		} else if err != nil {
			slog.Error("poll GitHub for PRs", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

type watched struct {
	task store.Task
	ref  pr.Ref
}

// Poll takes one look at every task in stage pr. It stops at a rate limit,
// which it returns as gh.ErrRateLimit; other failures are per task, handed
// to the workflow, logged, and joined.
func (w *Watcher) Poll(ctx context.Context) error {
	tasks, err := w.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var (
		items []watched
		refs  []pr.Ref
		errs  []error
	)
	for _, t := range tasks {
		if t.Stage != store.StagePR {
			continue
		}
		repo, ok := w.flow.PRRepoOf(t)
		if !ok {
			if !w.warned[t.ID] {
				w.warned[t.ID] = true
				slog.Warn("a task in stage pr has no GitHub repo in the config or no branch; its PR is not watched", "task", t.ID, "repo", t.Repo)
			}
			continue
		}
		ref, err := w.ref(ctx, t, repo)
		if errors.Is(err, gh.ErrRateLimit) {
			return err
		}
		if err != nil {
			errs = append(errs, w.failed(ctx, t.ID, err))
			continue
		}
		items = append(items, watched{task: t, ref: ref})
		if ref.Number != 0 {
			refs = append(refs, ref)
		}
	}
	statuses, failed, err := pr.Fetch(ctx, w.gh, refs)
	if errors.Is(err, gh.ErrRateLimit) {
		return err
	}
	for _, it := range items {
		if it.ref.Number != 0 && err != nil {
			errs = append(errs, w.failed(ctx, it.task.ID, err))
			continue
		}
		if ferr := failed[it.ref]; ferr != nil {
			errs = append(errs, w.failed(ctx, it.task.ID, ferr))
			continue
		}
		if err := w.flow.ApplyPR(ctx, it.task.ID, statuses[it.ref]); err != nil {
			slog.Error("apply a look at a PR", "task", it.task.ID, "pr", it.ref, "err", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// failed hands a failed look to the workflow and returns it, for the log.
func (w *Watcher) failed(ctx context.Context, taskID string, err error) error {
	err = fmt.Errorf("look at the PR of %s: %w", taskID, err)
	if ferr := w.flow.GitHubFailed(ctx, taskID, err); ferr != nil {
		slog.Error("tell Ben a look at GitHub failed", "task", taskID, "err", ferr)
	}
	return err
}

// ref is the task's PR: the one recorded, unless it was closed without
// merging, else the one hopper adopted, else the one its branch has now. A branch with none is a zero
// number.
func (w *Watcher) ref(ctx context.Context, t store.Task, repo workflow.PRRepo) (pr.Ref, error) {
	p, err := w.store.GetPR(ctx, t.ID)
	if err == nil && p.State != store.PRClosed {
		if ref, ok := pr.ParseURL(p.URL); ok {
			return ref, nil
		}
		return pr.Ref{Repo: repo.GitHub, Number: p.Number}, nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return pr.Ref{}, err
	}
	// A PR the agent opened on another branch, which hopper adopted.
	if ref, ok := pr.ParseURL(t.PRURL); ok && err != nil {
		return ref, nil
	}
	found, err := pr.Find(ctx, w.gh, repo.GitHub, repo.Branch)
	if errors.Is(err, pr.ErrNoPR) {
		return pr.Ref{Repo: repo.GitHub}, nil
	}
	if err != nil {
		return pr.Ref{}, err
	}
	return pr.Ref{Repo: repo.GitHub, Number: found.Number}, nil
}
