package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/worktree"
)

// StopFunc stops every live session of a task and records each as ended.
type StopFunc func(ctx context.Context, taskID string) error

// CloseOptions are Ben's choices when he closes a task by hand.
type CloseOptions struct {
	WorktreeChoice
	// NoLinear leaves the ticket where it is.
	NoLinear bool `json:"no_linear,omitempty"`
}

// WorktreeChoice is what closing a task or chat by hand does with a worktree
// that holds unpushed work. With neither set, such a close is refused.
type WorktreeChoice struct {
	// KeepWorktree leaves the worktree and local branch on disk.
	KeepWorktree bool `json:"keep_worktree,omitempty"`
	// Discard removes them anyway, losing the unpushed work.
	Discard bool `json:"discard,omitempty"`
}

// checkUnpushed refuses to close t when its worktree would go with unpushed
// work Ben has not chosen to discard.
func (s *Service) checkUnpushed(ctx context.Context, t store.Task, c WorktreeChoice) error {
	if c.KeepWorktree && c.Discard {
		return validate.Errorf("keep the worktree or discard it, not both")
	}
	if c.KeepWorktree || c.Discard {
		return nil
	}
	unpushed, err := s.unpushed(ctx, t)
	if err != nil || unpushed == "" {
		return err
	}
	return validate.Errorf("%s has %s, which closing would delete with its worktree; push it, "+
		"close with --discard (Close and delete on the page) to delete it anyway, "+
		"or with --keep-worktree (Keep worktree) to leave the worktree and branch on disk", t.ID, unpushed)
}

type closeOptions struct {
	CloseOptions
	// card is the close card being answered, which is recorded as answered
	// rather than cancelled.
	card string
	// comment is posted on the ticket; empty posts nothing.
	comment string
	// stage, when set, is the stage the task must still be at: a task that
	// moved on since the close was decided is left alone.
	stage store.Stage
	// byHand is Ben ending the ticket, which cancels its unresolved checks.
	byHand bool
}

// errMovedOn is a close refused because the task left the stage it was
// decided at.
var errMovedOn = errors.New("the task moved on since its close was decided")

// CloseTask closes a task or a plan by hand: what the close card does, for
// a task with no open PR. The PR's own close card is how a task with one
// ends. Closing a plan leaves the tickets it filed to their tasks.
func (s *Service) CloseTask(ctx context.Context, taskID string, o CloseOptions) (*store.Task, error) {
	return s.closeByHand(ctx, taskID, closeOptions{CloseOptions: o}, func(ctx context.Context, step checkpointStep) error {
		return s.store.InTx(ctx, func(tx store.Tx) error { return step(ctx, tx) })
	})
}

// closeByHand is CloseTask with o, whose close commit writes: on its own, or
// with the answer to the card that asked for it.
func (s *Service) closeByHand(ctx context.Context, taskID string, o closeOptions, commit func(context.Context, checkpointStep) error) (*store.Task, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Kind != store.TaskKindTask && t.Kind != store.TaskKindPlan {
		return nil, validate.Errorf("%s is a %s; only tasks and plans are closed this way", taskID, t.Kind)
	}
	if why, err := s.CloseBlocked(ctx, *t); err != nil {
		return nil, err
	} else if why != "" {
		return nil, validate.Errorf("%s", why)
	}
	if err := s.checkNoOpenPR(ctx, *t); err != nil {
		return nil, err
	}
	if err := s.checkUnpushed(ctx, *t, o.WorktreeChoice); err != nil {
		return nil, err
	}
	if !s.claim(closeClaim(taskID)) {
		return nil, validate.Errorf("%s is busy: a check is being added or it is closing; try again", taskID)
	}
	defer s.release(closeClaim(taskID))
	if o.card != "" {
		// A close from the done card waits for the checks; Close task does not.
		if err := s.refuseWhileValidating(ctx, taskID); err != nil {
			return nil, err
		}
	}
	defer s.markClosing(taskID)()
	o.byHand = true
	step, err := s.closeTask(ctx, taskID, o)
	if err != nil {
		return nil, fmt.Errorf("close %s: %w", taskID, err)
	}
	if err := commit(ctx, step); err != nil {
		return nil, err
	}
	return s.store.GetTask(ctx, taskID)
}

// markClosing holds off the task's reviewer until the returned func runs: a
// coder that finishes its turn during a close can still hand the task to
// review, but no reviewer starts in a worktree being removed.
func (s *Service) markClosing(taskID string) func() {
	s.mu.Lock()
	s.closing[taskID]++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closing[taskID]--; s.closing[taskID] == 0 {
			delete(s.closing, taskID)
		}
	}
}

func (s *Service) isClosing(taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing[taskID] > 0
}

// CloseBlocked is why the task or chat cannot be closed by hand now, or ""
// when it can. It reads only what hopper has recorded; CloseTask also asks
// GitHub for a PR the watcher has not seen yet.
func (s *Service) CloseBlocked(ctx context.Context, t store.Task) (string, error) {
	switch t.Kind {
	case store.TaskKindChat:
		if !t.ClosedAt.IsZero() {
			return fmt.Sprintf("%s is already closed", t.ID), nil
		}
	case store.TaskKindTask:
		if t.Stage == store.StageClosed {
			return fmt.Sprintf("%s is already closed", t.ID), nil
		}
		p, err := s.store.GetPR(ctx, t.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
		if p != nil && p.State == store.PROpen {
			return fmt.Sprintf("%s has PR #%d open; merge it from its card, or close the PR on GitHub first", t.ID, p.Number), nil
		}
	case store.TaskKindPlan:
		if t.Stage == store.StageClosed {
			return fmt.Sprintf("%s is already closed", t.ID), nil
		}
		if s.isFiling(t.ID) {
			return fmt.Sprintf("hopper is filing %s's tickets now; close it once filing ends", t.ID), nil
		}
	default:
		return fmt.Sprintf("%s is a %s; only tasks, plans and chats are closed by hand", t.ID, t.Kind), nil
	}
	running, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestRun, IncludeClosed: true, Unfinished: true})
	if err != nil {
		return "", err
	}
	if len(running) > 0 {
		return fmt.Sprintf("%s has run %s with steps not finished; deny or finish them first", t.ID, running[0].ID), nil
	}
	return "", nil
}

// ClosePlan is what closing the task would do beyond stopping it: the state
// its ticket moves to, if any, and whether hopper removes a worktree it made.
func (s *Service) ClosePlan(t store.Task) (ticketState string, removesWorktree bool) {
	if t.Ticket != "" && s.linear != nil {
		ticketState = s.config().Linear.CloseState
	}
	_, own := s.closeWorktree(t)
	return ticketState, own || s.ownPlanScratch(t)
}

// ownPlanScratch reports whether t is a plan working in the scratch
// directory hopper made for it.
func (s *Service) ownPlanScratch(t store.Task) bool {
	return t.Kind == store.TaskKindPlan && t.Repo == "" && t.Worktree != "" && filepath.Clean(t.Worktree) == s.planScratch(t)
}

// Unpushed says what work closing the task by hand would delete with its
// worktree, or "" when there is none or hopper did not make the worktree.
func (s *Service) Unpushed(ctx context.Context, taskID string) (string, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	return s.unpushed(ctx, *t)
}

func (s *Service) unpushed(ctx context.Context, t store.Task) (string, error) {
	wt, ok := s.closeWorktree(t)
	if !ok {
		return "", nil
	}
	u, err := worktree.FindUnpushed(ctx, wt, t.LandedSHA)
	if err != nil {
		return "", fmt.Errorf("check %s for unpushed work before closing: %w", t.ID, err)
	}
	if !u.Any() {
		return "", nil
	}
	return u.String(wt.Branch), nil
}

// checkNoOpenPR asks GitHub whether the task's branch has an open PR, since
// the watcher may not have seen one yet. A task with no branch on GitHub has
// none to ask about.
func (s *Service) checkNoOpenPR(ctx context.Context, t store.Task) error {
	where, ok := s.PRRepoOf(t)
	reads := s.ghRead
	if reads == nil {
		reads = s.gh
	}
	if !ok || reads == nil {
		return nil
	}
	var found pr.Found
	err := s.callGH(ctx, func(ctx context.Context) error {
		var err error
		found, err = pr.Find(ctx, reads, where.GitHub, where.Branch)
		return err
	})
	switch {
	case errors.Is(err, pr.ErrNoPR):
		return nil
	case err != nil:
		return fmt.Errorf("check GitHub for an open PR on %s before closing: %w", where.Branch, err)
	case found.State == pr.Open:
		return validate.Errorf("%s has PR #%d open; merge it from its card, or close the PR on GitHub first", t.ID, found.Number)
	}
	return nil
}

// closeTask does what closing a task asks of the box and of Linear: it stops
// the task's sessions, removes its worktree and local branch, moves the ticket
// to linear.close_state and posts the comment, in that order, so a close that
// failed part way and is tried again redoes nothing but the comment's post.
// It returns the writes that record it: the task closed, the comment's ID kept
// as hopper's own, and the task's other open requests cancelled.
func (s *Service) closeTask(ctx context.Context, taskID string, o closeOptions) (checkpointStep, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if o.stage != "" && t.Stage != o.stage {
		return nil, fmt.Errorf("close %s at %s: it is at %s: %w", taskID, o.stage, t.Stage, errMovedOn)
	}
	if s.stopSessions == nil {
		return nil, errors.New("this daemon cannot stop sessions")
	}
	running, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestRun, IncludeClosed: true, Unfinished: true})
	if err != nil {
		return nil, err
	}
	if len(running) > 0 {
		return nil, validate.Errorf("%s has run %s with steps not finished; deny or finish them first", taskID, running[0].ID)
	}
	if err := s.stopSessions(ctx, taskID); err != nil {
		return nil, fmt.Errorf("stop the sessions: %w", err)
	}
	if !o.KeepWorktree {
		if err := s.removeWorktree(ctx, *t); err != nil {
			return nil, err
		}
	}
	var commentID string
	switch {
	case t.Ticket == "" || o.NoLinear:
	case s.linear == nil:
		slog.Warn("closed a task without a Linear key: the ticket is not moved or commented on", "task", t.ID, "ticket", t.Ticket)
	default:
		ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
		defer cancel()
		if _, err := s.linear.Finish(ctx, t.Ticket, s.config().Linear.CloseState); err != nil {
			return nil, fmt.Errorf("move %s to %s: %w", t.Ticket, s.config().Linear.CloseState, err)
		}
		if o.comment != "" {
			posted, err := s.linear.CreateComment(ctx, t.Ticket, o.comment)
			if err != nil {
				return nil, fmt.Errorf("comment on %s: %w", t.Ticket, err)
			}
			commentID = posted.ID
		}
	}
	return func(ctx context.Context, tx store.Tx) error {
		now := s.now()
		cur, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if !sameForClose(t.Stage, cur.Stage) || cur.Worktree != t.Worktree {
			return validate.Errorf("%s moved to %s while it was closing; close it again", taskID, cur.Stage)
		}
		var keep map[string]bool
		stays := false
		if !o.byHand {
			if keep, stays, err = s.closeRace(ctx, tx, taskID); err != nil {
				return err
			}
		}
		if _, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
			t.Stage, t.ClosedAt = store.StageClosed, now
			if stays {
				t.Stage, t.ClosedAt = store.StageChecking, time.Time{}
				if !o.KeepWorktree {
					t.Worktree = ""
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if commentID != "" {
			if err := tx.RecordPosted(ctx, commentID, taskID, t.Ticket); err != nil {
				return err
			}
		}
		if o.byHand {
			if err := cancelChecks(ctx, tx, taskID); err != nil {
				return err
			}
		}
		if _, err := tx.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{
			store.WaitCI: nil, store.WaitReviewers: nil, store.WaitMerge: nil, store.WaitProdLive: nil, store.WaitDevServer: nil,
		}); err != nil {
			return err
		}
		open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Held: true})
		if err != nil {
			return err
		}
		for _, r := range open {
			if r.ID == o.card || keptCard(r, keep) {
				continue
			}
			if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
				r.State = store.RequestCancelled
				return nil
			}); err != nil {
				return err
			}
		}
		if stays {
			slog.Info("a check failed while the task closed; it stays open, checking, for Ben's card", "task", taskID)
			return nil
		}
		slog.Info("closed a task", "task", taskID, "ticket", t.Ticket, "comment", commentID, "kept_worktree", o.KeepWorktree, "discarded", o.Discard, "linear", !o.NoLinear)
		return nil
	}, nil
}

// sameForClose says whether a task that was at stage from when its close
// began can still be closed at stage now. The coder and reviewer move it
// between coding and review on their own, which changes nothing Ben chose;
// a PR opening, landing or another close does.
func sameForClose(from, now store.Stage) bool {
	loop := func(st store.Stage) bool { return st == store.StageCoding || st == store.StageReview }
	return from == now || (loop(from) && loop(now))
}

// closeWorktree is the worktree closing t by hand removes: a chat's detached
// one, or the one hopper made for a task.
func (s *Service) closeWorktree(t store.Task) (worktree.Worktree, bool) {
	if t.Kind == store.TaskKindChat {
		repo, ok := s.config().Repo(t.Repo)
		if !ok {
			return worktree.Worktree{}, false
		}
		return s.chatWorktree(repo, t.ID), true
	}
	_, wt, ok := s.ownWorktree(t)
	return wt, ok
}

// ownWorktree is the worktree hopper made for the task: the one at the path
// it would make, under worktrees_dir. A task that works in a directory of
// Ben's (`hopper task new --dir`) has none, even one inside worktrees_dir.
func (s *Service) ownWorktree(t store.Task) (string, worktree.Worktree, bool) {
	if t.Worktree == "" || !within(s.config().WorktreesDir, t.Worktree) {
		return "", worktree.Worktree{}, false
	}
	repo, wt, err := s.worktreeFor(t)
	if err != nil || filepath.Clean(t.Worktree) != wt.Dir {
		return "", worktree.Worktree{}, false
	}
	return repo.Name, wt, true
}

// removeWorktree removes the worktree and local branch hopper made for the
// task, or the scratch directory it made for a plan without a repo, and
// leaves any other directory alone.
func (s *Service) removeWorktree(ctx context.Context, t store.Task) error {
	if s.ownPlanScratch(t) {
		if err := os.RemoveAll(t.Worktree); err != nil {
			return fmt.Errorf("remove the plan's directory: %w", err)
		}
		return nil
	}
	repo, wt, ok := s.ownWorktree(t)
	if !ok {
		if t.Worktree != "" {
			slog.Info("closing leaves a directory hopper did not make", "task", t.ID, "dir", t.Worktree)
		}
		return nil
	}
	if err := worktree.Remove(ctx, wt); err != nil {
		return fmt.Errorf("remove the worktree of %s: %w", repo, err)
	}
	return nil
}

// within reports whether path is strictly inside dir.
func within(dir, path string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
