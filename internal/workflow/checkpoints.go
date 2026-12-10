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
)

// checkpointStep is a checkpoint's ask or act, run in the caller's
// transaction.
type checkpointStep func(context.Context, store.Tx) error

// checkpoint decides, in the caller's transaction, whether Ben is asked at
// cp: with the task's setting on, ask raises his card and approving it runs
// act; off, act runs now and is recorded on the task. The reviewers and
// merge checkpoints decide in prCards, since their acts call GitHub.
func (s *Service) checkpoint(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	cp Checkpoint,
	ask, act checkpointStep,
) error {
	settings, err := s.settingsIn(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if settings.On(checkpointSetting(cp)) {
		return ask(ctx, tx)
	}
	if err := act(ctx, tx); err != nil {
		return err
	}
	slog.Info("a checkpoint is off; did its step without asking", "task", taskID, "checkpoint", cp)
	return recordAuto(ctx, tx, taskID, cp, autoDid(cp), "")
}

// autoDid says what a checkpoint's act does, for the task's record.
func autoDid(cp Checkpoint) string {
	if cp == request.CheckpointBeforePR {
		return "sent the coder to open the PR"
	}
	return string(cp)
}

// checkpointAct is the act a checkpoint's card was raised with.
func (s *Service) checkpointAct(cp Checkpoint, taskID string) (checkpointStep, error) {
	switch cp {
	case request.CheckpointBeforePR:
		return s.approveWork(taskID), nil
	}
	return nil, fmt.Errorf("no act for checkpoint %q", cp)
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
	return s.checkpoint(ctx, tx, taskID, request.CheckpointBeforePR, func(ctx context.Context, tx store.Tx) error {
		return raiseBeforePR(ctx, tx, taskID, coder, review, diff)
	}, s.approveWork(taskID))
}

// raiseBeforePR raises Ben's review card for round n of his review, where n
// counts the before_pr cards the task has had.
func raiseBeforePR(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	coder string,
	review request.Review,
	diff *diffSnapshot,
) error {
	round, err := nextBenRound(ctx, tx, taskID)
	if err != nil {
		return err
	}
	review.Round = round
	review.Checkpoint = request.CheckpointBeforePR
	if diff != nil {
		doc, err := diff.add(ctx, tx, taskID, round)
		if err != nil {
			return err
		}
		review.Items = append([]request.Item{{Kind: request.ItemDiff, Title: doc.Title, DocID: doc.ID}}, review.Items...)
	}
	if err := review.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(review)
	if err != nil {
		return fmt.Errorf("encode review: %w", err)
	}
	_, err = tx.CreateRequest(ctx, store.Request{
		TaskID:    taskID,
		SessionID: coder,
		Type:      store.RequestReview,
		Payload:   payload,
		RaisedBy:  store.RaisedByDaemon,
	})
	return err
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
// in one transaction: approving it does the checkpoint's act; text sends the
// work back to the coder. A card answered meanwhile is refused.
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
	approved := rv.Approved(a)
	approval, err := s.approvalOf(ctx, id, rv, a)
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
		step := s.redirect(req.TaskID, a.Text)
		switch {
		case approved:
			if step, err = s.checkpointAct(rv.Checkpoint, req.TaskID); err != nil {
				return err
			}
		case rv.SendsComments(a):
			step = s.sendComments(req.TaskID, rv.Round)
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
	slog.Info("Ben answered a checkpoint", "task", answered.TaskID, "checkpoint", rv.Checkpoint, "approved", approved)
	return answered, nil
}

type approval struct {
	action request.OptionAction
	patch  string
}

// approvalOf is what Ben's answer on a card about the diff lets the coder do
// with that diff: the land or the PR he chose, or, when he answered in his
// own words, whichever of them they ask for. The patch ID pins it to the diff
// as it is now, which is the diff he saw unless the coder has changed it.
func (s *Service) approvalOf(ctx context.Context, id string, rv request.Review, a request.Answer) (approval, error) {
	var g approval
	switch o, picked := rv.Chosen(a); {
	case picked && (o.Action == request.DoLand || o.Action == request.DoPR):
		g.action = o.Action
	case a.Text != "" && (rv.Stage == request.StageBen || rv.Checkpoint == request.CheckpointBeforePR):
		g.action = request.DoAny
	default:
		return g, nil
	}
	req, err := s.store.GetRequest(ctx, id)
	if err != nil {
		return g, err
	}
	t, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return g, err
	}
	if t.Worktree == "" {
		return approval{}, nil
	}
	if g.patch, err = git.PatchID(ctx, t.Worktree); err != nil {
		return approval{}, fmt.Errorf("read the diff Ben answered: %w", err)
	}
	return g, nil
}

// openPR is before_pr's act: the coder is sent to open the PR and the task
// moves to stage pr.
func (s *Service) openPR(taskID string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		return leaveBenReview(ctx, tx, taskID, store.StagePR, func() error {
			t, err := tx.GetTask(ctx, taskID)
			if err != nil {
				return err
			}
			return s.Queue(ctx, tx, store.Message{
				TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageOpenPR, Body: openPRMessage(s.ticketFor(ctx, *t)),
			})
		})
	}
}

// redirect sends Ben's text to the coder and puts the task back in coding
// with no loop, so the coder's next finished turn starts the agent review
// again.
func (s *Service) redirect(taskID, text string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		return leaveBenReview(ctx, tx, taskID, store.StageCoding, func() error {
			if err := tx.ResetLoop(ctx, taskID); err != nil {
				return err
			}
			t, err := tx.GetTask(ctx, taskID)
			if err != nil {
				return err
			}
			repo, _ := s.cfg.Repo(cmp.Or(t.Repo, s.cfg.DefaultRepo))
			return s.Queue(ctx, tx, store.Message{
				TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageBenRedirect, Body: benRedirect(s.ticketFor(ctx, *t), text, repo),
			})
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
	return then()
}
