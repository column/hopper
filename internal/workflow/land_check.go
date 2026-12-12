package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

const MessageRebaseReview store.MessageKind = "rebase_review"

// LandCheck is hopper land check's answer: whether the coder may land, and
// what to do next.
type LandCheck struct {
	Approved bool   `json:"approved"`
	Message  string `json:"message"`
}

// sessionInChat is whether sessionID is a live session of a chat, whose work
// lands without an approval, so the land command's own check passes it.
func (s *Service) sessionInChat(ctx context.Context, sessionID string) (bool, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return false, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	return t.Kind == store.TaskKindChat, nil
}

// rebase is what rebasing the approved change onto main did to it: was is
// the approved change, found in the reflog, now the rebased one with patch
// ID patch, and landed the commit it is on main as, when the coder landed it
// unapproved.
type rebase struct {
	was       git.Change
	found     bool
	now       git.Change
	patch     string
	rangeDiff []byte
	landed    string
}

// rebaseRound is a round of a rebase review, recorded as its loop.rebase
// event: Patch is the candidate the round's verdict approves, the patch ID of
// the change sent for review.
type rebaseRound struct {
	Patch  string `json:"patch"`
	Change string `json:"change,omitempty"`
}

// LandCheck tells the coder of a task sent to land whether the change its
// rebased HEAD carries is still the one approved. A rebase that moved only
// the lines around the work keeps the approval. One that changed the work
// goes back to the reviewer agent with what changed, or to Ben with the agent
// review off, and the coder is sent the land skill again once it is approved.
func (s *Service) LandCheck(ctx context.Context, sessionID string) (*LandCheck, error) {
	if chat, err := s.sessionInChat(ctx, sessionID); err != nil || chat {
		return &LandCheck{Approved: true, Message: "A chat's work needs no approval: land it."}, err
	}
	t, _, err := s.landingTask(ctx, sessionID, "land check")
	if err != nil {
		return nil, err
	}
	switch {
	case t.Stage == store.StageLanded:
		return nil, validate.Errorf("%s", landedFixMessage(t.ID))
	case t.Stage != store.StageLanding:
		return nil, validate.Errorf("%s is in stage %s; hopper land check is for work sent to land", t.ID, t.Stage)
	case t.Worktree == "":
		return nil, validate.Errorf("%s has no worktree to check", t.ID)
	}
	dirty, err := git.Uncommitted(ctx, t.Worktree)
	if err != nil {
		return nil, fmt.Errorf("read the worktree's status: %w", err)
	}
	if dirty {
		return nil, validate.Errorf("the worktree has uncommitted changes; commit your work, rebase it and check again")
	}
	now, err := git.HeadChange(ctx, t.Worktree)
	if err != nil {
		return nil, fmt.Errorf("read HEAD's change: %w", err)
	}
	if now.Base == now.Tip {
		return nil, validate.Errorf("HEAD carries no change from origin's default branch; there is nothing to land")
	}
	return s.checkLanding(ctx, *t, now, "")
}

// landedFixMessage refuses a fix to work that landed, deployed or not: it is
// a change of its own, which Ben or the reviewer approves before it lands.
func landedFixMessage(taskID string) string {
	return taskID + " already landed, so a fix forward is a new change to approve. " +
		"Commit it, run `hopper ready ben --summary \"<what the fix does and why>\"` " +
		"(or `hopper ready review` for the agent review first), and end your turn: " +
		"hopper sends you the land skill again once the fix is approved. Do not land or deploy it before then."
}

// checkLanding compares the change now with the task's approval, and starts
// a rebase review when it is not the approved change.
func (s *Service) checkLanding(ctx context.Context, t store.Task, now git.Change, landed string) (*LandCheck, error) {
	if t.ApprovalAction == "" {
		return &LandCheck{Approved: true, Message: landApproved}, nil
	}
	if t.ApprovalAction != string(request.DoLand) && t.ApprovalAction != string(request.DoAny) {
		return nil, validate.Errorf("Ben has not approved land for %s; put it in front of him with `hopper ready ben`", t.ID)
	}
	patch, err := now.PatchID(ctx, t.Worktree)
	if err != nil {
		return nil, fmt.Errorf("read the change %s carries: %w", now, err)
	}
	if patch == t.ApprovalPatch {
		return &LandCheck{Approved: true, Message: landApproved}, nil
	}
	r := rebase{now: now, patch: patch, landed: landed}
	if r.was, r.found, err = git.FindChange(ctx, t.Worktree, t.ApprovalPatch); err != nil {
		return nil, fmt.Errorf("find the approved change: %w", err)
	}
	if r.found {
		replays, err := git.Replays(ctx, t.Worktree, r.was, now)
		if err != nil {
			return nil, fmt.Errorf("replay the approved change %s: %w", r.was, err)
		}
		if replays {
			if err := s.keepApproval(ctx, t, patch); err != nil {
				return nil, err
			}
			slog.Info("a rebase replayed the approved change cleanly", "task", t.ID, "was", r.was, "now", now)
			return &LandCheck{Approved: true, Message: landApproved}, nil
		}
		if r.rangeDiff, err = git.RangeDiff(ctx, t.Worktree, r.was, now); err != nil {
			return nil, fmt.Errorf("compare the approved change with the rebased one: %w", err)
		}
	}
	toReviewer, err := s.startRebaseReview(ctx, t, r)
	if err != nil {
		return nil, err
	}
	return &LandCheck{Message: rebaseRefused(toReviewer, landed)}, nil
}

const landApproved = "This is the change that was approved: land it."

// keepApproval moves the task's approval to patch, the same work rebased.
func (s *Service) keepApproval(ctx context.Context, t store.Task, patch string) error {
	return s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != t.Stage || cur.ApprovalPatch != t.ApprovalPatch {
			return validate.Errorf("%s moved on meanwhile", t.ID)
		}
		_, err = tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.ApprovalPatch = patch
			return nil
		})
		return err
	})
}

// startRebaseReview puts the rebased change r in review: a new agent review
// whose reviewer is sent what the rebase changed, or with the agent review
// off, Ben's review card whatever his checkpoint settings, since a rebase
// that changed the work needs someone to look at it. It reports whether the
// reviewer agent has it.
func (s *Service) startRebaseReview(ctx context.Context, t store.Task, r rebase) (bool, error) {
	settings, err := s.Settings(ctx, t.ID)
	if err != nil {
		return false, err
	}
	coder, err := s.coderSession(ctx, t.ID)
	if err != nil {
		return false, err
	}
	var diff *diffSnapshot
	if !settings.AgentReview {
		if diff, err = s.snapshotChange(ctx, t, r.now); err != nil {
			slog.Warn("could not snapshot the rebased diff; the review card goes out without it", "task", t.ID, "err", err)
		}
	}
	toReviewer := false
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != store.StageLanding || cur.ApprovalPatch != t.ApprovalPatch {
			return validate.Errorf("%s moved on meanwhile", t.ID)
		}
		if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.Stage = store.StageReview
			if r.landed != "" {
				t.LandedSHA = r.landed
			}
			return nil
		}); err != nil {
			return err
		}
		settings, err := s.settingsIn(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if !settings.AgentReview {
			if err := tx.ResetLoop(ctx, t.ID); err != nil {
				return err
			}
			// The round is recorded as the reviewer's would be, so the card
			// is known for a rebase with no verdict, which only Ben approves.
			if err := addRebaseRound(ctx, tx, t.ID, 1, rebaseRound{Patch: r.patch, Change: r.String()}); err != nil {
				return err
			}
			l := &store.Loop{TaskID: t.ID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer}
			return s.askBen(ctx, tx, t.ID, l, coder, request.Review{Summary: rebaseSummary()}, diff)
		}
		toReviewer = true
		if err := s.startAgentReviewWith(ctx, tx, t.ID, MessageRebaseReview, rebaseReviewMessage(s.ticketFor(ctx, *cur), r)); err != nil {
			return err
		}
		return addRebaseRound(ctx, tx, t.ID, 1, rebaseRound{Patch: r.patch, Change: r.String()})
	})
	diff.settle(err)
	if err != nil {
		return false, err
	}
	slog.Info("rebasing the approved change changed it; sent it to be approved again",
		"task", t.ID, "was", r.was, "found", r.found, "now", r.now, "landed", r.landed, "reviewer", toReviewer)
	if toReviewer {
		s.WakeStarts()
	}
	return toReviewer, nil
}

func addRebaseRound(ctx context.Context, tx store.Tx, taskID string, round int, rr rebaseRound) error {
	body, err := json.Marshal(rr)
	if err != nil {
		return fmt.Errorf("encode the rebase round: %w", err)
	}
	_, err = tx.AddLoopEvent(ctx, store.LoopEvent{TaskID: taskID, Round: round, Type: store.LoopRebase, Body: string(body)})
	return err
}

// lastRebaseRound is the newest round of the rebase review in events, if
// they are one.
func lastRebaseRound(events []store.LoopEvent) (rebaseRound, bool) {
	for _, e := range slices.Backward(events) {
		var rr rebaseRound
		if e.Type == store.LoopRebase && json.Unmarshal([]byte(e.Body), &rr) == nil && rr.Patch != "" {
			return rr, true
		}
	}
	return rebaseRound{}, false
}

// noteRebaseCandidate records, for a rebase review, the change the coder
// answered the reviewer's feedback with as the next round's candidate.
func (s *Service) noteRebaseCandidate(ctx context.Context, taskID string) (string, error) {
	events, err := s.store.CurrentLoopEvents(ctx, taskID)
	if err != nil {
		return "", err
	}
	if _, ok := lastRebaseRound(events); !ok {
		return "", nil
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	patch, err := git.PatchID(ctx, t.Worktree)
	if err != nil {
		return "", fmt.Errorf("read the change you answered with: %w", err)
	}
	return patch, nil
}

func (r rebase) String() string {
	s := "rebased " + r.now.String()
	if r.found {
		s = "approved " + r.was.String() + ", " + s
	}
	if r.landed != "" {
		s += ", landed as " + r.landed
	}
	return s
}

// approveRebase ends a rebase review the reviewer approved: the round's
// candidate, patch, which diff shows, is approved to land and the coder is
// sent to land it. Ben approved the work before the rebase, so he is asked
// again only when the task's own setting asks him before the PR or land, or
// when hopper could not read the change.
func (s *Service) approveRebase(
	ctx context.Context,
	tx store.Tx,
	l *store.Loop,
	coder, summary, patch string,
	diff *diffSnapshot,
) error {
	asks, err := s.asksBeforeLanding(ctx, tx, l.TaskID)
	if err != nil {
		return err
	}
	if asks || diff == nil {
		return s.askBen(ctx, tx, l.TaskID, l, coder, request.Review{Summary: summary}, diff)
	}
	l.Phase = store.LoopPhaseBen
	l.WaitingOn = store.WaitingOnBen
	if err := tx.SaveLoop(ctx, l); err != nil {
		return err
	}
	if err := s.recordRebaseApproved(ctx, tx, l.TaskID, coder, summary, diff); err != nil {
		return err
	}
	return then(setApproval(l.TaskID, request.DoLand, patch),
		s.approveAs(l.TaskID, request.DoLand, rebaseApproved(summary)))(ctx, tx)
}

// recordRebaseApproved records the review card of the rebased diff, answered
// by auto with the option that lands it, as the step hopper took for Ben.
func (s *Service) recordRebaseApproved(
	ctx context.Context,
	tx store.Tx,
	taskID, coder, summary string,
	diff *diffSnapshot,
) error {
	t, err := tx.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	review := request.Review{Summary: summary, Stage: request.StageBen, Options: s.defaultOptions(*t, request.StageBen)}
	_, review.Lands = s.landRepo(*t)
	id, err := raiseBenCard(ctx, tx, taskID, coder, review, diff)
	if err != nil {
		return err
	}
	if err := s.answerAuto(ctx, tx, id, request.Answer{Option: approveOption(review)}); err != nil {
		return err
	}
	return recordAuto(ctx, tx, taskID, request.CheckpointBeforePR, "sent the coder to land the rebased work", id)
}

// asksBeforeLanding reports whether Ben set the task's own before_pr
// setting on, rather than leaving it at the config's default.
func (s *Service) asksBeforeLanding(ctx context.Context, tx store.Tx, taskID string) (bool, error) {
	changes, err := tx.SettingChanges(ctx, taskID)
	if err != nil {
		return false, err
	}
	on := false
	for _, c := range changes {
		if c.Setting == string(task.SettingBeforePR) {
			on = c.On
		}
	}
	return on, nil
}

// holdLanded records commit, landed while a rebase review of the task is
// open, so the round's approval sends the coder to record it rather than to
// land again. It reports whether there was such a review.
func (s *Service) holdLanded(ctx context.Context, t store.Task, commit string) (bool, error) {
	held := false
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := tx.GetLoop(ctx, t.ID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		events, err := tx.CurrentLoopEvents(ctx, t.ID)
		if err != nil {
			return err
		}
		if _, ok := lastRebaseRound(events); !ok || l.Phase != store.LoopPhaseAgent {
			return nil
		}
		held = true
		_, err = tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.LandedSHA = commit
			return nil
		})
		return err
	})
	if held {
		slog.Warn("the coder landed while its rebase was in review", "task", t.ID, "sha", commit)
	}
	return held, err
}

// pushedUnapproved reports whether the task's coder landed its change on main
// as LandedSHA before the change was approved again, and hopper has not
// recorded it as landed yet.
func pushedUnapproved(t store.Task) bool {
	return t.LandedSHA != "" && t.Stage != store.StageLanded && t.Stage != store.StageClosed
}
