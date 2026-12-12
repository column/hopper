package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// ReadyCall is the coder saying its task is ready for Stage, with the
// summary and options Ben sees on the card.
type ReadyCall struct {
	SessionID string
	Stage     request.ReadyStage
	Summary   string
	Options   []request.Option
	// DocID is the plan doc a plan's slicing card shows, and Tickets the
	// tickets file (YAML) its filing card files.
	DocID   string
	Tickets string
	// Answers are the suggestions a revision decides; Verdicts what it
	// makes of them, and why. ChangesDecisions are the D-n decisions it
	// changes, which bring it to Ben even in auto mode.
	Answers          []string
	Verdicts         []SuggestionVerdict
	ChangesDecisions []string
	// approvedDocID is the plan doc an auto revision was checked against.
	approvedDocID string
}

// ReadyResult is what hopper ready did: raised a card for Ben, or, for a
// plan in auto mode, decided the revision without one.
type ReadyResult struct {
	RequestID string `json:"request_id,omitempty"`
	Decided   bool   `json:"decided,omitempty"`
}

// ReadyFor moves the coder's task to the stage it says it is ready for, and
// returns the card that raised for Ben, if any. The card replaces the task's
// open ready card. coding puts the task back in the coder's hands and lifts
// Ben's approval; review starts the agent review; ben raises Ben's card on the
// diff; merge and close raise the cards that merge the PR and close the task,
// which only Ben answers.
func (s *Service) ReadyFor(ctx context.Context, c ReadyCall) (string, error) {
	out, err := s.ReadyOutcome(ctx, c)
	return out.RequestID, err
}

// ReadyOutcome is ReadyFor, saying also whether a plan's revision was decided
// without a card.
func (s *Service) ReadyOutcome(ctx context.Context, c ReadyCall) (ReadyResult, error) {
	if c.Stage.ForPlan() {
		return s.readyPlan(ctx, c)
	}
	id, err := s.readyFor(ctx, c)
	return ReadyResult{RequestID: id}, err
}

func (s *Service) readyFor(ctx context.Context, c ReadyCall) (string, error) {
	c.Summary = strings.TrimSpace(c.Summary)
	t, sess, err := s.readyTask(ctx, c)
	if err != nil {
		return "", err
	}
	// hopper closing a plan's ticket and the coder moving it on take turns.
	if !s.claim(closeClaim(t.ID)) {
		return "", validate.Errorf("hopper is closing %s now: its work is done", t.ID)
	}
	defer s.release(closeClaim(t.ID))
	if !s.claim(mergeClaim(t.ID)) {
		return "", validate.Errorf("a merge of %s's PR is in flight: Ben answered its merge card; try again once it is done", t.ID)
	}
	defer s.release(mergeClaim(t.ID))
	var diff *diffSnapshot
	var card request.Shape
	var cardType store.RequestType
	var closeCard closeStep
	switch c.Stage {
	case request.StageReview:
		changed, err := git.HasChanges(ctx, t.Worktree)
		if err != nil {
			return "", fmt.Errorf("read %s's worktree: %w", t.ID, err)
		}
		if !changed {
			return "", validate.Errorf("%s has no changes for a reviewer to review", t.ID)
		}
	case request.StageBen:
		if diff, err = s.snapshotDiff(ctx, t.ID); err != nil {
			return "", fmt.Errorf("snapshot %s's diff: %w", t.ID, err)
		}
	case request.StageMerge:
		cardType = store.RequestMerge
		if card, err = s.readyMergeCard(ctx, *t, c.Summary); err != nil {
			return "", err
		}
	case request.StageClose:
		closing, err := s.readyCloseCard(ctx, *t, c.Summary)
		if err != nil {
			return "", err
		}
		if closeCard, err = s.afterDeploy(ctx, *t, closing); err != nil {
			return "", err
		}
	}
	// A reviewer at work on the loop this call replaces is stopped first, so
	// nothing it sends lands on the next one.
	if l, err := s.store.GetLoop(ctx, t.ID); err == nil && l.Phase == store.LoopPhaseAgent &&
		c.Stage != request.StageMerge && c.Stage != request.StageClose {
		s.stopReviewers(ctx, t.ID, "the coder ran hopper ready "+string(c.Stage))
	}
	var id string
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != t.Stage {
			return validate.Errorf("%s moved to stage %s meanwhile; try again", t.ID, cur.Stage)
		}
		if err := cancelReadyCards(ctx, tx, t.ID); err != nil {
			return err
		}
		if c.Stage == request.StageCoding || c.Stage == request.StageReview || c.Stage == request.StageBen {
			if err := reopenShipped(ctx, tx, *cur); err != nil {
				return err
			}
		}
		l, err := tx.GetLoop(ctx, t.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if l != nil && l.Phase == store.LoopPhaseAgent {
			if _, err := tx.DropPending(ctx, t.ID, store.SessionRoleReview, "the coder replaced the agent review"); err != nil {
				return err
			}
			if _, err := tx.DropPending(ctx, t.ID, store.SessionRoleMain, "the coder replaced the agent review", MessageLoopFeedback); err != nil {
				return err
			}
		}
		switch c.Stage {
		case request.StageCoding:
			if err := toStage(ctx, tx, t.ID, store.StageCoding); err != nil {
				return err
			}
			if err := cancelLoopQuestions(ctx, tx, t.ID); err != nil {
				return err
			}
			if err := tx.ResetLoop(ctx, t.ID); err != nil {
				return err
			}
			if err := setApproval(t.ID, "", "")(ctx, tx); err != nil {
				return err
			}
		case request.StageReview:
			if err := toStage(ctx, tx, t.ID, store.StageReview); err != nil {
				return err
			}
			if err := s.startAgentReview(ctx, tx, t.ID, s.ticketFor(ctx, *t)); err != nil {
				return err
			}
		case request.StageBen:
			if err := cancelLoopQuestions(ctx, tx, t.ID); err != nil {
				return err
			}
			if err := tx.ResetLoop(ctx, t.ID); err != nil {
				return err
			}
			if err := tx.SaveLoop(ctx, &store.Loop{TaskID: t.ID, Round: 1, Phase: store.LoopPhaseBen, WaitingOn: store.WaitingOnBen}); err != nil {
				return err
			}
			if err := toStage(ctx, tx, t.ID, store.StageReview); err != nil {
				return err
			}
			_, lands := s.landRepo(*t)
			review := request.Review{Summary: c.Summary, Stage: request.StageBen, Options: c.Options, Lands: lands}
			if len(review.Options) == 0 {
				review.Options = s.defaultOptions(*t, request.StageBen)
			}
			if id, err = raiseBenCard(ctx, tx, t.ID, sess.ID, review, diff); err != nil {
				return err
			}
		case request.StageMerge:
			if id, err = createCard(ctx, tx, t.ID, cardType, card); err != nil {
				return err
			}
		case request.StageClose:
			if id, err = closeCard(ctx, tx); err != nil {
				return err
			}
		}
		return tx.RecordReady(ctx, t.ID, store.Ready{Stage: string(c.Stage), Summary: c.Summary, RequestID: id})
	})
	diff.settle(err)
	if err != nil {
		return "", err
	}
	if c.Stage == request.StageReview {
		s.WakeStarts()
	}
	slog.Info("the coder said its task is ready", "task", t.ID, "stage", c.Stage, "request", id)
	return id, nil
}

// readyTask is the task of the coder calling ready, checked against what the
// call asks.
func (s *Service) readyTask(ctx context.Context, c ReadyCall) (*store.Task, *store.Session, error) {
	sess, err := s.liveSession(ctx, c.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if sess.Role != store.SessionRoleMain {
		return nil, nil, validate.Errorf("only the coder runs hopper ready")
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, nil, err
	}
	if t.Kind == store.TaskKindPlan {
		return nil, nil, validate.Errorf("%s is a plan; its stages are hopper ready slicing and hopper ready filing", t.ID)
	}
	if t.Kind != store.TaskKindTask {
		return nil, nil, validate.Errorf("%s is a %s; hopper ready is for tasks", t.ID, t.Kind)
	}
	switch c.Stage {
	case request.StageCoding, request.StageReview, request.StageBen, request.StageMerge, request.StageClose:
	default:
		return nil, nil, validate.Errorf("unknown stage %q; use coding, review, ben, merge or close", c.Stage)
	}
	if c.Stage != request.StageCoding && c.Stage != request.StageReview && c.Summary == "" {
		return nil, nil, validate.Errorf("hopper ready %s needs a --summary for Ben's card", c.Stage)
	}
	if len(c.Options) > 0 && c.Stage != request.StageBen {
		return nil, nil, validate.Errorf("options are for hopper ready ben; %s has no card of yours to choose on", c.Stage)
	}
	_, lands := s.landRepo(*t)
	for _, o := range c.Options {
		switch {
		case o.Action == request.DoMerge || o.Action == request.DoClose:
			return nil, nil, validate.Errorf("option %q: %s is Ben's on its own card; use hopper ready %s", o.Label, o.Action, o.Action)
		case o.Action == request.DoLand && !lands:
			return nil, nil, validate.Errorf("option %q: %s's repo opens PRs; it does not land on main", o.Label, t.ID)
		}
	}
	if err := (&request.Review{Summary: "x", Stage: c.Stage, Options: c.Options}).Validate(); err != nil {
		return nil, nil, err
	}
	if c.Summary != "" {
		if err := (&request.Review{Summary: c.Summary}).Validate(); err != nil {
			return nil, nil, err
		}
	}
	if from := readyFrom[c.Stage]; !slices.Contains(from, t.Stage) {
		shipped, err := s.shippedPR(ctx, *t, c.Stage)
		if err != nil {
			return nil, nil, err
		}
		if !shipped {
			return nil, nil, validate.Errorf("%s is in stage %s; hopper ready %s is for a task in stage %s", t.ID, t.Stage, c.Stage, joinStages(from))
		}
	}
	if (c.Stage == request.StageReview || c.Stage == request.StageBen) && t.Worktree == "" {
		return nil, nil, validate.Errorf("%s has no worktree", t.ID)
	}
	return t, sess, nil
}

// readyFrom is the task stages each ready stage may be called from. Changes
// to a PR are pushed to it in stage pr. A fix to landed work goes through
// review again, and lands once it is approved.
var readyFrom = map[request.ReadyStage][]store.Stage{
	request.StageCoding: {store.StageCoding, store.StageReview, store.StageLanding, store.StageLanded},
	request.StageReview: {store.StageCoding, store.StageReview, store.StageLanded},
	request.StageBen:    {store.StageCoding, store.StageReview, store.StageLanded},
	request.StageMerge:  {store.StagePR},
	request.StageClose:  {store.StagePR, store.StageLanded},
}

// shippedPR reports whether t is a PR task whose merge shipped, which a
// fix sends back to coding or review as its next attempt, as for landed
// work.
func (s *Service) shippedPR(ctx context.Context, t store.Task, stage request.ReadyStage) (bool, error) {
	if t.Stage != store.StagePR || !slices.Contains(readyFrom[stage], store.StageLanded) || stage == request.StageClose {
		return false, nil
	}
	return s.hasDeploy(ctx, t)
}

func joinStages(stages []store.Stage) string {
	names := make([]string, len(stages))
	for i, st := range stages {
		names[i] = string(st)
	}
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// readyMergeCard is the merge card for the task's open PR, with the coder's
// summary.
func (s *Service) readyMergeCard(ctx context.Context, t store.Task, summary string) (request.Shape, error) {
	p, err := s.store.GetPR(ctx, t.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if p == nil || p.State != store.PROpen {
		return nil, validate.Errorf("%s has no open PR to merge", t.ID)
	}
	card := request.Merge{PR: request.PR{Number: p.Number, URL: p.URL}, CI: p.CI, Approvals: []string{}, Head: p.HeadSHA,
		Key: "merge:" + p.HeadSHA, Summary: request.MergeSummaryWithin(summary)}
	return &card, nil
}

// readyCloseCard is the close card for work that merged or landed, with the
// coder's summary on the ticket's comment. A task with no work is Ben's to
// close by hand.
func (s *Service) readyCloseCard(ctx context.Context, t store.Task, summary string) (*request.Close, error) {
	if repo, ok := s.landRepo(t); ok && t.Stage == store.StageLanded {
		deployed, err := s.hasDeploy(ctx, t)
		if err != nil {
			return nil, err
		}
		if repo.DeployCommand != "" && !deployed {
			return nil, validate.Errorf("%s landed and is not deployed; deploy it and run hopper deployed", t.ID)
		}
		landed := request.Landed{SHA: t.LandedSHA, Deployed: repo.DeployCommand != "", URL: commitURL(repo, t.LandedSHA)}
		return &request.Close{Landed: &landed, Ticket: t.Ticket, Key: "close:landed:" + t.LandedSHA, CloseState: s.config().Linear.CloseState,
			Comment: request.CommentWithin(fmt.Sprintf("Landed on main in %s.\n\n%s", cmp.Or(landed.URL, landed.SHA), summary))}, nil
	}
	p, err := s.store.GetPR(ctx, t.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if p != nil && p.State == store.PRMerged {
		waiting, err := s.awaitsRelease(ctx, t, s.prRepo(t), pr.Status{State: pr.Merged}, "")
		if err != nil {
			return nil, err
		}
		if waiting {
			return nil, validate.Errorf("PR #%d merged and its shipping has not ended: hopper raises the close once the deploy bot comments on %s "+
				"that every service is live in prod, or Ben records the merge as the deploy after 3 days", p.Number, t.Ticket)
		}
		return &request.Close{PR: request.PR{Number: p.Number, URL: p.URL}, Ticket: t.Ticket, Key: fmt.Sprintf("close:%d", p.Number),
			Comment: request.CommentWithin(fmt.Sprintf("Merged in %s.\n\n%s", p.URL, summary)), CloseState: s.config().Linear.CloseState}, nil
	}
	return nil, validate.Errorf("%s has nothing merged or landed; Ben closes a task with no work by hand", t.ID)
}

// readyCards are the cards a coder's ready call raises, which the next call
// replaces: Ben's review of the diff, and the merge and close cards.
func isReadyCard(r store.Request) bool {
	switch r.Type {
	case store.RequestMerge, store.RequestClose:
		return true
	case store.RequestReview:
		var rv request.Review
		return json.Unmarshal(r.Payload, &rv) == nil && (rv.Stage != "" || rv.Checkpoint == request.CheckpointBeforePR)
	}
	return false
}

// cancelReadyCards cancels the task's open ready cards: a new ready call
// replaces them.
func cancelReadyCards(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID})
	if err != nil {
		return err
	}
	for _, r := range open {
		if !isReadyCard(r) {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
		slog.Info("a ready card was replaced", "task", taskID, "request", r.ID, "type", r.Type)
	}
	return nil
}

func toStage(ctx context.Context, tx store.Tx, taskID string, stage store.Stage) error {
	_, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.Stage = stage
		return nil
	})
	if err != nil {
		return err
	}
	return endDevServerWait(ctx, tx, taskID)
}
