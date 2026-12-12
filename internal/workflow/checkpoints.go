package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// Checkpoint is one of the three points where Ben is asked: before the PR,
// before reviewers and before the merge.
type Checkpoint = request.Checkpoint

const (
	MessageOpenPR      store.MessageKind = "open_pr"
	MessageBenRedirect store.MessageKind = "ben_redirect"
	MessageBenChose    store.MessageKind = "ben_chose"
)

// checkpointStep is a checkpoint's ask or act, run in the caller's
// transaction.
type checkpointStep func(context.Context, store.Tx) error

// beforePR decides, in the caller's transaction, whether Ben is asked before
// the PR: with the task's setting on, his review card is raised; off, the
// card is recorded answered by auto with the option that approves it, and
// hopper approves the diff now. The reviewers and merge checkpoints decide
// in prCards, since their acts call GitHub.
func (s *Service) beforePR(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	coder string,
	review request.Review,
	diff *diffSnapshot,
) error {
	settings, err := s.settingsIn(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if settings.BeforePR {
		return s.raiseBeforePR(ctx, tx, taskID, coder, review, diff)
	}
	id, err := raiseBenCard(ctx, tx, taskID, coder, review, diff)
	if err != nil {
		return err
	}
	if err := s.answerAuto(ctx, tx, id, request.Answer{Option: approveOption(review)}); err != nil {
		return err
	}
	if err := s.autoApprove(taskID, diff)(ctx, tx); err != nil {
		return err
	}
	did := "sent the coder to open the PR"
	if review.Lands {
		did = "sent the coder to land the work"
	}
	slog.Info("ask before the PR is off; approved the diff without asking", "task", taskID, "request", id)
	return recordAuto(ctx, tx, taskID, request.CheckpointBeforePR, did, id)
}

// approveOption is the review card's option, counted from 1, that lands the
// work or opens its PR.
func approveOption(rv request.Review) int {
	for i, o := range rv.Options {
		if o.Action == request.DoLand || o.Action == request.DoPR {
			return i + 1
		}
	}
	return 1
}

// toBen ends the agent phase at checkpoint before_pr: the task is in review,
// Ben has it, and his review card lists the diff snapshot, if there is one.
func (s *Service) toBen(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	l *store.Loop,
	coder string,
	review request.Review,
	diff *diffSnapshot,
) error {
	return s.benReview(ctx, tx, taskID, l, coder, review, diff, false)
}

// askBen is toBen that raises Ben's card whatever the before_pr setting.
func (s *Service) askBen(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	l *store.Loop,
	coder string,
	review request.Review,
	diff *diffSnapshot,
) error {
	return s.benReview(ctx, tx, taskID, l, coder, review, diff, true)
}

func (s *Service) benReview(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	l *store.Loop,
	coder string,
	review request.Review,
	diff *diffSnapshot,
	always bool,
) error {
	l.Phase = store.LoopPhaseBen
	l.WaitingOn = store.WaitingOnBen
	if err := tx.SaveLoop(ctx, l); err != nil {
		return err
	}
	_, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.Stage = store.StageReview
		return nil
	})
	if err != nil {
		return err
	}
	t, err := tx.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	_, review.Lands = s.landRepo(*t)
	review.Stage = request.StageBen
	review.Options = s.defaultOptions(*t, request.StageBen)
	if !always {
		// A rebase that changed approved work is never approved unseen: a
		// reviewer's verdict on it goes through approveRebase, so reaching
		// here mid rebase means nobody gave one.
		events, err := tx.CurrentLoopEvents(ctx, taskID)
		if err != nil {
			return err
		}
		_, always = lastRebaseRound(events)
	}
	if always {
		return s.raiseBeforePR(ctx, tx, taskID, coder, review, diff)
	}
	return s.beforePR(ctx, tx, taskID, coder, review, diff)
}

// raiseBeforePR raises Ben's review card for round n of his review, where n
// counts the before_pr cards the task has had. A plan's look ticket gets a
// look card, and only once the task links a dev server on the box: until
// then its coder is asked to start one, and the card comes at the end of
// that turn.
func (s *Service) raiseBeforePR(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	coder string,
	review request.Review,
	diff *diffSnapshot,
) error {
	at, err := placeOf(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if at.look {
		live, dead, err := s.liveBoxLink(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if !live {
			return s.askForDevServer(ctx, tx, taskID, dead)
		}
		if err := endDevServerWait(ctx, tx, taskID); err != nil {
			return err
		}
		review.Look = true
	}
	id, err := raiseBenCard(ctx, tx, taskID, coder, review, diff)
	if err != nil {
		return err
	}
	return holdIfBusy(ctx, tx, taskID, id)
}

// raiseBenCard raises Ben's review card and returns its ID.
func raiseBenCard(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	coder string,
	review request.Review,
	diff *diffSnapshot,
) (string, error) {
	round, err := nextBenRound(ctx, tx, taskID)
	if err != nil {
		return "", err
	}
	review.Round = round
	review.Checkpoint = request.CheckpointBeforePR
	if diff != nil {
		review.Patch = diff.patch
	}
	if diff != nil && diff.path != "" {
		doc, err := diff.add(ctx, tx, taskID, round)
		if err != nil {
			return "", err
		}
		items := []request.Item{{Kind: request.ItemDiff, Title: doc.Title, DocID: doc.ID}}
		if diff.plan != nil {
			plan, err := tx.CreateDoc(ctx, store.Doc{ID: diff.plan.id, TaskID: taskID, Kind: store.DocMarkdown, Title: diff.plan.title, Path: diff.plan.path, Round: round})
			if err != nil {
				return "", err
			}
			diff.plan.used = true
			items = append(items, request.Item{Kind: request.ItemDoc, Title: plan.Title, DocID: plan.ID})
		}
		review.Items = append(items, review.Items...)
	}
	if err := review.Validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(review)
	if err != nil {
		return "", fmt.Errorf("encode review: %w", err)
	}
	r, err := tx.CreateRequest(ctx, store.Request{
		TaskID:    taskID,
		SessionID: coder,
		Type:      store.RequestReview,
		Payload:   payload,
		RaisedBy:  store.RaisedByDaemon,
	})
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

func nextBenRound(ctx context.Context, tx store.Tx, taskID string) (int, error) {
	reviews, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestReview, IncludeClosed: true})
	if err != nil {
		return 0, err
	}
	n := 1
	for _, r := range reviews {
		var rv request.Review
		if json.Unmarshal(r.Payload, &rv) == nil && rv.Checkpoint == request.CheckpointBeforePR {
			n++
		}
	}
	return n, nil
}

// answerCheckpoint takes Ben's answer to a checkpoint's card and records it
// in one transaction. An option that lands or opens the PR grants that step on
// the card's diff and sends the coder to it; Send comments sends his drafts;
// any other option goes back to the coder as his choice. Text grants any step
// on the diff and goes back to the coder, whose call it is what he asked for.
// A card answered meanwhile is refused.
func (s *Service) answerCheckpoint(
	ctx context.Context,
	id string,
	rv request.Review,
	a request.Answer,
) (*store.Request, error) {
	answer, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("encode answer: %w", err)
	}
	req, err := s.store.GetRequest(ctx, id)
	if err != nil {
		return nil, err
	}
	chosen, picked := rv.Chosen(a)
	if picked && len(rv.Options) == 0 && chosen.Action == request.DoPR {
		if chosen.Action, err = s.approveAction(ctx, req.TaskID); err != nil {
			return nil, err
		}
	}
	var action request.OptionAction
	switch {
	case picked && (chosen.Action == request.DoLand || chosen.Action == request.DoPR):
		action = chosen.Action
	case !picked && a.Text != "" && (rv.Stage == request.StageBen || rv.Checkpoint == request.CheckpointBeforePR):
		action = request.DoAny
	}
	approval, err := s.approvalOf(ctx, req.TaskID, rv, action)
	if err != nil {
		return nil, err
	}
	var answered *store.Request
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		req, err := tx.GetRequest(ctx, id)
		if err != nil {
			return err
		}
		if req.State != store.RequestOpen {
			return validate.Errorf("%s is already %s", id, req.State)
		}
		var step checkpointStep
		switch {
		case !picked:
			step = s.redirect(req.TaskID, a.Text)
		case chosen.Action == request.DoComments:
			step = s.sendComments(req.TaskID, rv.Round)
		case action != "":
			step = s.approveAs(req.TaskID, chosen.Action, benChose(chosen, rv.Stage))
		default:
			step = s.backToCoder(req.TaskID, MessageBenChose, benChose(chosen, rv.Stage))
		}
		if err := step(ctx, tx); err != nil {
			return err
		}
		if approval.action != "" {
			if _, err := tx.UpdateTask(ctx, req.TaskID, func(t *store.Task) error {
				t.ApprovalAction, t.ApprovalPatch = string(approval.action), approval.patch
				return nil
			}); err != nil {
				return err
			}
		}
		now := s.now()
		answered, err = tx.UpdateRequest(ctx, id, store.EventRequestAnswered, func(r *store.Request) error {
			r.State = store.RequestAnswered
			r.Answer = answer
			r.AnsweredAt = now
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("Ben answered a checkpoint", "task", answered.TaskID, "checkpoint", rv.Checkpoint, "action", chosen.Action, "approval", approval.action)
	return answered, nil
}

type approval struct {
	action request.OptionAction
	patch  string
}

// approvalOf is what Ben's answer on a card about the diff lets the coder do
// with that diff: action, the land or the PR he chose, or any when he
// answered in his own words. The patch ID pins it to the diff the card
// showed, taken when it was raised; a card raised before cards carried one
// grants the diff as it is now.
func (s *Service) approvalOf(ctx context.Context, taskID string, rv request.Review, action request.OptionAction) (approval, error) {
	if action == "" {
		return approval{}, nil
	}
	if rv.Patch != "" {
		return approval{action: action, patch: rv.Patch}, nil
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return approval{}, err
	}
	if t.Worktree == "" {
		return approval{}, nil
	}
	patch, err := git.PatchID(ctx, t.Worktree)
	if err != nil {
		return approval{}, fmt.Errorf("read the diff Ben answered: %w", err)
	}
	return approval{action: action, patch: patch}, nil
}

// approveAction is what Approve does on a card raised with no options: it
// lands the work or opens the PR, as the task's repo is configured.
func (s *Service) approveAction(ctx context.Context, taskID string) (request.OptionAction, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	if _, ok := s.landRepo(*t); ok {
		return request.DoLand, nil
	}
	return request.DoPR, nil
}

// then runs a and then b.
func then(a, b checkpointStep) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		if err := a(ctx, tx); err != nil {
			return err
		}
		return b(ctx, tx)
	}
}

// openPR is before_pr's act: the coder is sent to open the PR and the task
// moves to stage pr. chose, if any, says what Ben chose, after the message.
func (s *Service) openPR(taskID, chose string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		return leaveBenReview(ctx, tx, taskID, store.StagePR, func() error {
			t, err := tx.GetTask(ctx, taskID)
			if err != nil {
				return err
			}
			return s.Queue(ctx, tx, store.Message{
				TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageOpenPR, Body: withChoice(openPRMessage(s.ticketFor(ctx, *t)), chose),
			})
		})
	}
}

// redirect sends Ben's text to the coder and puts the task back in coding
// with no loop, so the coder's next finished turn starts the agent review
// again.
func (s *Service) redirect(taskID, text string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		repo, _ := s.config().Repo(cmp.Or(t.Repo, s.config().DefaultRepo))
		return s.backToCoder(taskID, MessageBenRedirect, benRedirect(s.ticketFor(ctx, *t), text, repo))(ctx, tx)
	}
}

// backToCoder puts a task Ben is reviewing back in coding with no loop and
// sends the coder body.
func (s *Service) backToCoder(taskID string, kind store.MessageKind, body string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		return leaveBenReview(ctx, tx, taskID, store.StageCoding, func() error {
			if err := tx.ResetLoop(ctx, taskID); err != nil {
				return err
			}
			return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: kind, Body: body})
		})
	}
}

// leaveBenReview moves a task Ben is reviewing to stage and runs then. A task
// that has left Ben's review since is left alone.
func leaveBenReview(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	stage store.Stage,
	then func() error,
) error {
	t, err := tx.GetTask(ctx, taskID)
	if err != nil || t.Stage != store.StageReview {
		return err
	}
	l, err := tx.GetLoop(ctx, taskID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && l.Phase != store.LoopPhaseBen) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.Stage = stage
		return nil
	}); err != nil {
		return err
	}
	if err := endDevServerWait(ctx, tx, taskID); err != nil {
		return err
	}
	return then()
}
