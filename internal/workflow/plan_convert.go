package workflow

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// MessageMadePlan tells a task's agent, or a chat's, that it is now a plan.
const MessageMadePlan store.MessageKind = "made_plan"

// MakePlan makes a queued or coding task a plan in shaping, with its ticket
// as the plan's own: hopper tracks the ticket as a parent, so what the plan
// files under it becomes tasks. A queued task starts as a plan does, with
// the plan's kickoff in place of any coder kickoff a failed launch left. A
// coding task whose session has launched keeps its worktree and session: the agent is told at the end of its
// turn to stop coding and seed the plan doc with what it has learned. note is
// what Ben adds, if anything.
func (s *Service) MakePlan(ctx context.Context, taskID, note string) (*store.Task, error) {
	note = strings.TrimSpace(note)
	if note != "" {
		if err := validate.Text("note", note, maxSayLength); err != nil {
			return nil, err
		}
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if err := plannable(*t); err != nil {
		return nil, err
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	launched := false
	if t.Stage == store.StageCoding {
		if launched, err = s.sessionLaunched(ctx, taskID); err != nil {
			return nil, err
		}
		if !launched {
			return nil, validate.Errorf("%s is starting its session; make it a plan once it has started", taskID)
		}
	}
	queuedDir, inRepo, err := s.queuedPlanDir(*t)
	if err != nil {
		return nil, err
	}
	if err := s.trackTicket(ctx, t.Ticket); err != nil {
		return nil, err
	}
	prompt := planFromTaskPrompt(t.Ticket, note)
	coding := t.Stage == store.StageCoding
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		planned, err := tx.UpdateTask(ctx, taskID, func(cur *store.Task) error {
			if err := plannable(*cur); err != nil {
				return err
			}
			// A queued task that started meanwhile has a session only once
			// its launch is recorded; the next try sees which.
			if cur.Stage != t.Stage {
				return validate.Errorf("%s moved from %s to %s; try again", taskID, t.Stage, cur.Stage)
			}
			cur.Kind, cur.Stage = store.TaskKindPlan, store.StageShaping
			cur.Repo = cmp.Or(cur.Repo, s.config().DefaultRepo)
			cur.StartError, cur.StartAttempts = "", 0
			return nil
		})
		if err != nil {
			return err
		}
		if err := tx.CreatePlan(ctx, taskID, prompt, "Made a plan from the task"); err != nil {
			return err
		}
		tk := s.ticketFor(ctx, *planned)
		if !coding {
			// A coder launch that failed left its kickoff; the plan's
			// replaces it, so its session starts with the plan skill.
			if _, err := tx.DropPending(ctx, taskID, store.SessionRoleMain, "the task became a plan", store.MessageKickoff); err != nil {
				return err
			}
			return s.Queue(ctx, tx, store.Message{
				TaskID: taskID, Role: store.SessionRoleMain, Kind: store.MessageKickoff,
				Body: planKickoff(tk, queuedDir, inRepo, prompt),
			})
		}
		if err := tx.ResetLoop(ctx, taskID); err != nil {
			return err
		}
		return s.Queue(ctx, tx, store.Message{
			TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageMadePlan,
			Body: codingMadePlan(tk, planned.Worktree, prompt),
		})
	})
	if err != nil {
		return nil, err
	}
	slog.Info("made a task a plan", "task", taskID, "ticket", t.Ticket, "was_coding", coding)
	if coding {
		s.wakeOutbox()
	} else {
		s.WakePlans()
	}
	return s.store.GetTask(ctx, taskID)
}

// queuedPlanDir is where a queued task's plan starts, as preparePlanDir
// makes it: a worktree of its repo, or a scratch directory when it has none.
// It is "" for a task already coding.
func (s *Service) queuedPlanDir(t store.Task) (dir string, inRepo bool, err error) {
	if t.Stage != store.StageQueued {
		return "", false, nil
	}
	t.Repo = cmp.Or(t.Repo, s.config().DefaultRepo)
	if t.Repo == "" {
		return s.planScratch(t), false, nil
	}
	_, w, err := s.worktreeFor(t)
	if err != nil {
		return "", false, err
	}
	return w.Dir, true, nil
}

// plannable says why t cannot be made a plan, or nil.
func plannable(t store.Task) error {
	switch {
	case t.Kind != store.TaskKindTask:
		return validate.Errorf("%s is a %s; only a task is made a plan this way", t.ID, t.Kind)
	case !t.ClosedAt.IsZero() || t.Stage == store.StageClosed:
		return validate.Errorf("%s is closed", t.ID)
	case t.Stage != store.StageQueued && t.Stage != store.StageCoding:
		return validate.Errorf("%s is in %s; only a queued or coding task can become a plan", t.ID, t.Stage)
	case t.Ticket == "":
		return validate.Errorf("%s has no ticket; a plan's ticket is the parent of what it files", t.ID)
	}
	return nil
}

// trackTicket tracks the ticket as a parent, so the tickets a plan files
// under it become tasks.
func (s *Service) trackTicket(ctx context.Context, ticket string) error {
	lctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	issue, err := s.linear.Issue(lctx, ticket)
	if err != nil {
		return linearErr(err)
	}
	return s.trackIssue(ctx, linear.CreatedIssue{ID: issue.ID, Identifier: issue.Identifier, Title: issue.Name})
}

func (s *Service) trackIssue(ctx context.Context, issue linear.CreatedIssue) error {
	_, err := s.store.TrackParent(ctx, store.Parent{LinearID: issue.ID, Ticket: issue.Identifier, Title: issue.Title, Kind: store.ParentIssue})
	if err != nil {
		return fmt.Errorf("track %s as the plan's parent: %w", issue.Identifier, err)
	}
	return nil
}
