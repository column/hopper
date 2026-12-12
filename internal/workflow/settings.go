package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

// defaultSettings are a task's settings before Ben changes one: review.auto
// and the checkpoints' policies from the config.
func (s *Service) defaultSettings() task.Settings {
	return task.Settings{
		AgentReview:     s.config().Review.Auto,
		BeforePR:        s.config().Checkpoints.BeforePR != config.CheckpointAuto,
		BeforeReviewers: s.config().Checkpoints.BeforeReviewers != config.CheckpointAuto,
		BeforeMerge:     s.config().Checkpoints.BeforeMerge != config.CheckpointAuto,
	}
}

// planSettings are the defaults of a plan's ticket, in auto mode or not: Ben
// consented to ship the plan's tickets when he approved it, so the agent
// review stands in for him and no checkpoint asks him.
func planSettings() task.Settings {
	return task.Settings{AgentReview: true}
}

// taskPlace is where a task sits for its settings: under a plan or not, and
// whether filing marked its ticket look, which Ben looks at on its dev
// server before it ships, plan or no plan.
type taskPlace struct {
	inPlan bool
	look   bool
}

func (s *Service) foldSettings(changes []store.SettingChange, at taskPlace) task.Settings {
	folded := make([]task.SettingChange, len(changes))
	for i, c := range changes {
		folded[i] = task.SettingChange{Setting: task.Setting(c.Setting), On: c.On}
	}
	defaults := s.defaultSettings()
	if at.inPlan {
		defaults = planSettings()
	}
	if at.look {
		defaults.BeforePR = true
	}
	return task.FoldSettings(defaults, folded)
}

// placeReader reads where a task sits, in a transaction or not.
type placeReader interface {
	GetTask(ctx context.Context, id string) (*store.Task, error)
	PlanFor(ctx context.Context, taskID string) (string, error)
	IsLookTicket(ctx context.Context, ticket string) (bool, error)
}

// placeOf is where the task sits: under an open plan or not, and whether
// filing marked its ticket look.
func placeOf(ctx context.Context, r placeReader, taskID string) (taskPlace, error) {
	planID, err := r.PlanFor(ctx, taskID)
	if err != nil {
		return taskPlace{}, err
	}
	t, err := r.GetTask(ctx, taskID)
	if err != nil {
		return taskPlace{}, err
	}
	look := false
	if t.Kind == store.TaskKindTask {
		if look, err = r.IsLookTicket(ctx, t.Ticket); err != nil {
			return taskPlace{}, err
		}
	}
	return taskPlace{inPlan: planID != "", look: look}, nil
}

// Settings are the task's settings now.
func (s *Service) Settings(ctx context.Context, taskID string) (task.Settings, error) {
	changes, err := s.store.SettingChanges(ctx, taskID)
	if err != nil {
		return task.Settings{}, err
	}
	at, err := placeOf(ctx, s.store, taskID)
	if err != nil {
		return task.Settings{}, err
	}
	return s.foldSettings(changes, at), nil
}

func (s *Service) settingsIn(ctx context.Context, tx store.Tx, taskID string) (task.Settings, error) {
	changes, err := tx.SettingChanges(ctx, taskID)
	if err != nil {
		return task.Settings{}, err
	}
	at, err := placeOf(ctx, tx, taskID)
	if err != nil {
		return task.Settings{}, err
	}
	return s.foldSettings(changes, at), nil
}

// SettingChange is a change to one of a task's settings. TaskID names the
// task; without it, SessionID's task. By says who: "ben" when no session.
type SettingChange struct {
	TaskID    string
	SessionID string
	Setting   task.Setting
	On        bool
}

// SetSetting changes one of a task's settings and does what the change asks
// now. Agent review off during the agent review stops the reviewer and sends
// the work to Ben; on while Ben's review card is open closes the card and
// starts the agent review. A checkpoint applies the next time its card would
// be raised.
func (s *Service) SetSetting(ctx context.Context, c SettingChange) (task.Settings, error) {
	taskID, by := c.TaskID, "ben"
	if taskID == "" {
		sess, err := s.liveSession(ctx, c.SessionID)
		if err != nil {
			return task.Settings{}, err
		}
		taskID, by = sess.TaskID, sess.ID
	}
	if _, err := task.ParseSetting(string(c.Setting)); err != nil {
		return task.Settings{}, validate.Errorf("%v", err)
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return task.Settings{}, err
	}
	if t.Kind != store.TaskKindTask || t.Stage == store.StageClosed {
		return task.Settings{}, validate.Errorf("%s is a closed task or a chat; it has no settings to change", taskID)
	}
	coder, err := s.coderSession(ctx, taskID)
	if err != nil {
		return task.Settings{}, err
	}
	var diff *diffSnapshot
	if c.Setting == task.SettingAgentReview && !c.On && t.Stage == store.StageReview {
		diff = s.takeDiff(ctx, taskID)
	}
	tk := s.ticketFor(ctx, *t)
	var (
		settings     task.Settings
		toBen        bool
		reviewStarts bool
	)
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if err := tx.ChangeSetting(ctx, taskID, store.SettingChange{Setting: string(c.Setting), On: c.On, By: by}); err != nil {
			return err
		}
		if settings, err = s.settingsIn(ctx, tx, taskID); err != nil {
			return err
		}
		if c.Setting != task.SettingAgentReview {
			return nil
		}
		l, err := tx.GetLoop(ctx, taskID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		switch {
		case !c.On && t.Stage == store.StageReview && l != nil && l.Phase == store.LoopPhaseAgent:
			toBen = true
			if _, err := tx.DropPending(ctx, taskID, store.SessionRoleReview, "the agent review was turned off"); err != nil {
				return err
			}
			if err := cancelLoopQuestions(ctx, tx, taskID); err != nil {
				return err
			}
			if err := cancelReviewerRequests(ctx, tx, taskID); err != nil {
				return err
			}
			return s.toBen(ctx, tx, taskID, l, coder, request.Review{Summary: skippedSummary(l.Round)}, diff)
		case c.On && t.Stage == store.StageCoding && l != nil && l.Phase == store.LoopPhaseBen:
			// A skip marked before the setting existed.
			return tx.ResetLoop(ctx, taskID)
		case c.On && t.Stage == store.StageReview && l != nil && l.Phase == store.LoopPhaseBen:
			started, err := s.reviewInsteadOfBen(ctx, tx, taskID, tk)
			reviewStarts = started
			return err
		}
		return nil
	})
	diff.settle(err)
	if err != nil {
		return task.Settings{}, err
	}
	slog.Info("changed a task setting", "task", taskID, "setting", c.Setting, "on", c.On, "by", by, "to_ben", toBen, "review_starts", reviewStarts)
	if toBen {
		s.stopReviewers(ctx, taskID, "agent review turned off")
	}
	if reviewStarts {
		s.WakeStarts()
	}
	return settings, nil
}

// reviewInsteadOfBen closes Ben's open review card and starts the agent
// review in its place. With no card open there is nothing to take back, and
// the setting applies at the coder's next finished turn.
func (s *Service) reviewInsteadOfBen(ctx context.Context, tx store.Tx, taskID string, tk Ticket) (bool, error) {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestReview})
	if err != nil {
		return false, err
	}
	cancelled := 0
	for _, r := range open {
		var rv request.Review
		if json.Unmarshal(r.Payload, &rv) != nil || rv.Checkpoint != request.CheckpointBeforePR {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return false, err
		}
		cancelled++
	}
	if cancelled == 0 {
		return false, nil
	}
	return true, s.startAgentReview(ctx, tx, taskID, tk)
}

// startAgentReview starts a new agent review at round 1, in place of Ben's
// review: the old loop's questions to Ben are moot, and the reviewer is sent
// its kickoff.
func (s *Service) startAgentReview(ctx context.Context, tx store.Tx, taskID string, tk Ticket) error {
	return s.startAgentReviewWith(ctx, tx, taskID, MessageReviewKickoff, reviewerKickoff(tk))
}

// startAgentReviewWith is startAgentReview with the reviewer sent body, of
// kind, in place of the kickoff.
func (s *Service) startAgentReviewWith(ctx context.Context, tx store.Tx, taskID string, kind store.MessageKind, body string) error {
	if err := cancelLoopQuestions(ctx, tx, taskID); err != nil {
		return err
	}
	if err := tx.ResetLoop(ctx, taskID); err != nil {
		return err
	}
	if err := endDevServerWait(ctx, tx, taskID); err != nil {
		return err
	}
	if err := tx.SaveLoop(ctx, &store.Loop{TaskID: taskID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer}); err != nil {
		return err
	}
	return s.Queue(ctx, tx, store.Message{
		TaskID: taskID, Role: store.SessionRoleReview, Kind: kind, Body: body,
	})
}

// cancelLoopQuestions cancels the open questions about the agent review
// loop, its round cap and a silent reviewer, once that loop is over.
func cancelLoopQuestions(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		return err
	}
	for _, r := range open {
		var q request.Question
		if json.Unmarshal(r.Payload, &q) != nil || (q.Action != request.ActionLoopCap && q.Action != request.ActionReviewerSilent) {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// cancelReviewerRequests cancels what the task's reviewers raised and Ben has
// not answered: once the reviewer is stopped, nothing would take the answer.
func cancelReviewerRequests(ctx context.Context, tx store.Tx, taskID string) error {
	sessions, err := tx.ListSessions(ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		return err
	}
	reviewers := map[string]bool{}
	for _, sess := range sessions {
		if sess.Role == store.SessionRoleReview {
			reviewers[sess.ID] = true
		}
	}
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID})
	if err != nil {
		return err
	}
	for _, r := range open {
		if !reviewers[r.SessionID] {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// stopReviewers stops the task's live reviewer sessions once the agent
// review is over. A failure is logged: the review is already Ben's.
func (s *Service) stopReviewers(ctx context.Context, taskID, why string) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		slog.Warn("list the reviewer sessions to stop", "task", taskID, "err", err)
		return
	}
	for _, sess := range sessions {
		if sess.Role != store.SessionRoleReview {
			continue
		}
		if s.stopSession == nil {
			slog.Warn("this daemon cannot stop the reviewer", "task", taskID, "session", sess.ID)
			continue
		}
		if err := s.stopSession(ctx, sess.ID, why); err != nil {
			slog.Warn("stop the reviewer", "task", taskID, "session", sess.ID, "err", err)
		}
	}
}

// recordAuto records a step hopper took because its checkpoint was off.
func recordAuto(ctx context.Context, tx store.Tx, taskID string, cp Checkpoint, did, requestID string) error {
	return tx.RecordAutoCheckpoint(ctx, taskID, store.CheckpointAuto{Checkpoint: string(cp), Did: did, RequestID: requestID})
}

// autoAnswered records a card hopper answered itself, because its checkpoint
// was off, with what the answer does: its key marks the occasion handled,
// as Ben's answer would, and the answer is by auto.
func (s *Service) autoAnswered(
	taskID string,
	typ store.RequestType,
	shape request.Shape,
	a request.Answer,
	cp Checkpoint,
	did string,
	then checkpointStep,
) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		id, err := s.createAnswered(ctx, tx, taskID, typ, shape, a)
		if err != nil {
			return err
		}
		if err := then(ctx, tx); err != nil {
			return err
		}
		return recordAuto(ctx, tx, taskID, cp, did, id)
	}
}

// createAnswered records a card of typ hopper raised and answered itself
// with a, by auto, and returns its ID.
func (s *Service) createAnswered(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	typ store.RequestType,
	shape request.Shape,
	a request.Answer,
) (string, error) {
	if err := shape.Validate(); err != nil {
		return "", fmt.Errorf("record %s on %s: %w", typ, taskID, err)
	}
	payload, err := json.Marshal(shape)
	if err != nil {
		return "", fmt.Errorf("encode %s: %w", typ, err)
	}
	req, err := tx.CreateRequest(ctx, store.Request{TaskID: taskID, Type: typ, Payload: payload, RaisedBy: store.RaisedByDaemon})
	if err != nil {
		return "", err
	}
	return req.ID, s.answerAuto(ctx, tx, req.ID, a)
}

// answerAuto records a as hopper's answer to request id, by auto, for a step
// Ben is not asked about.
func (s *Service) answerAuto(ctx context.Context, tx store.Tx, id string, a request.Answer) error {
	a.By = AnswerByAuto
	answer, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode answer: %w", err)
	}
	now := s.now()
	_, err = tx.UpdateRequest(ctx, id, store.EventRequestAnswered, func(r *store.Request) error {
		r.State = store.RequestAnswered
		r.Answer = answer
		r.AnsweredAt = now
		return nil
	})
	return err
}
