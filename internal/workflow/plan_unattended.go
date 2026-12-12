package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// AnswerByAuto marks an answer hopper gave for Ben because he runs the
// card's plan in auto mode: its tickets go on without him, and every such
// answer stays on record for him to read later.
const AnswerByAuto = "auto"

// autoAnswerAfter is how long a card of an auto plan stays up before hopper
// answers it, so a card raised just before its turn ended, or one Ben is
// looking at, is not answered from under him.
const autoAnswerAfter = time.Minute

// maxAutoRounds is how many rounds past the agent review's cap hopper allows
// for Ben; after that the loop cap card waits for him.
const maxAutoRounds = 1

// autoAnswer answers, as Ben's click would, the open cards of the plans he
// runs in auto mode and of their tasks: every card a step has no use for him
// on. A run or grant, a card for a checkpoint he turned on for the task, and
// any card hopper cannot decide for him wait for him as always.
func (s *Service) autoAnswer(ctx context.Context) error {
	open, err := s.store.ListRequests(ctx, store.RequestFilter{})
	if err != nil {
		return err
	}
	var errs []error
	plans := map[string]string{}
	for _, r := range open {
		if r.State != store.RequestOpen || s.now().Sub(r.CreatedAt) < autoAnswerAfter || s.autoFailedRecently(r.ID) {
			continue
		}
		plan, seen := plans[r.TaskID]
		if !seen {
			if plan, err = s.store.AutoPlan(ctx, r.TaskID); err != nil {
				errs = append(errs, err)
				continue
			}
			plans[r.TaskID] = plan
		}
		if plan == "" {
			continue
		}
		if s.autoAnsweredTooOften(r.TaskID) {
			continue
		}
		a, ok, err := s.autoAnswerFor(ctx, r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		a.By = AnswerByAuto
		if _, _, err := s.Answer(ctx, r.ID, a); err != nil {
			s.noteAutoFailed(r.ID)
			errs = append(errs, fmt.Errorf("answer %s for Ben (it waits for him; tried again in %s): %w", r.ID, autoRetryAfter, err))
			continue
		}
		s.noteAutoAnswered(r.TaskID)
		slog.Info("answered a card for Ben: its plan runs in auto mode", "task", r.TaskID, "plan", plan, "request", r.ID, "type", r.Type, "option", a.Option)
	}
	return errors.Join(errs...)
}

// autoAnswerFor is the answer hopper gives for Ben to r, and whether it
// gives one.
func (s *Service) autoAnswerFor(ctx context.Context, r store.Request) (request.Answer, bool, error) {
	shape, err := request.Decode(r.Type, r.Payload)
	if err != nil {
		return request.Answer{}, false, err
	}
	settings, err := s.Settings(ctx, r.TaskID)
	if err != nil {
		return request.Answer{}, false, err
	}
	switch shape := shape.(type) {
	case *request.Close, *request.Done:
		// A ticket validating its checks waits for them, not for a card.
		v, err := s.validatingNow(ctx, r.TaskID)
		if err != nil || v {
			return request.Answer{}, false, err
		}
		if _, done := shape.(*request.Done); done {
			return request.Answer{Option: request.OptionDoneClose}, true, nil
		}
		return request.Answer{Option: request.OptionClose}, true, nil
	case *request.Merge:
		return request.Answer{Option: request.OptionMerge}, !settings.BeforeMerge, nil
	case *request.Review:
		// A revision reaches Ben only when it changes a recorded decision,
		// which is his to make even in auto mode.
		// A look card is Ben's whatever the setting says now: he looks at
		// the dev server himself.
		if shape.Stage == request.StageRevision || shape.Look || (shape.Checkpoint != "" && settings.BeforePR) {
			return request.Answer{}, false, nil
		}
		if shape.Checkpoint != "" {
			// A reviewer's verdict on a changed rebase never raises this
			// card, so one raised mid rebase had none: Ben's to give.
			events, err := s.store.CurrentLoopEvents(ctx, r.TaskID)
			if err != nil {
				return request.Answer{}, false, err
			}
			if _, rebased := lastRebaseRound(events); rebased {
				return request.Answer{}, false, nil
			}
		}
		return request.Answer{Option: 1}, true, nil
	case *request.Question:
		return s.autoAnswerQuestion(ctx, r, *shape)
	}
	// Runs, grants, reviewers, errors and problems: Ben's.
	return request.Answer{}, false, nil
}

func (s *Service) autoAnswerQuestion(ctx context.Context, r store.Request, q request.Question) (request.Answer, bool, error) {
	if r.RaisedBy == store.RaisedByAgent {
		// The agent's own question: its first option is its recommendation.
		return request.Answer{Option: 1}, true, nil
	}
	switch q.Action {
	case request.ActionCheckFailed, request.ActionProdLive:
		// A failure in production, or a deploy that may not have happened,
		// is Ben's call.
		return request.Answer{}, false, nil
	case request.ActionRetroFollowUps, request.ActionRetroHopper:
		// A plan's ticket files what its retro found without a card; one
		// raised is a filing that failed, which waits for Ben.
		return request.Answer{}, false, nil
	case request.ActionPlanFiling:
		// Filing again files the same file, so a ticket that differs from
		// Linear fails the same way each time: the plan's agent fixes it.
		return request.Answer{Option: optionBackToSlicing}, true, nil
	case request.ActionLoopCap:
		l, err := s.store.GetLoop(ctx, r.TaskID)
		if errors.Is(err, store.ErrNotFound) {
			return request.Answer{}, false, nil
		}
		if err != nil {
			return request.Answer{}, false, err
		}
		return request.Answer{Option: optionOneMore}, l.Extended < maxAutoRounds, nil
	case request.ActionStartFailed, request.ActionReviewerSilent, request.ActionLinearComment,
		request.ActionCIFailed, request.ActionPRComments, request.ActionConflict, request.ActionNoPR,
		request.ActionPlanPause:
		// The first option sends the work on: retry, send it to the agent,
		// rebase again.
		return request.Answer{Option: 1}, true, nil
	}
	return request.Answer{}, false, nil
}

// autoRetryAfter is how long hopper leaves a card it failed to answer for
// Ben before it tries again.
const autoRetryAfter = 30 * time.Minute

func (s *Service) autoFailedRecently(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.autoFailed[id]
	return ok && s.now().Sub(at) < autoRetryAfter
}

func (s *Service) noteAutoFailed(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.autoFailed == nil {
		s.autoFailed = map[string]time.Time{}
	}
	s.autoFailed[id] = s.now()
}

// A task whose cards hopper answered maxAutoAnswers times within
// autoAnswerWindow is in a loop, such as a card that comes back each turn:
// its next cards wait for Ben, rather than spend the night going round.
const (
	maxAutoAnswers   = 5
	autoAnswerWindow = 15 * time.Minute
)

func (s *Service) autoAnsweredTooOften(taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := s.recentAutoAnswers(taskID)
	if len(recent) < maxAutoAnswers {
		return false
	}
	if !s.autoLoopLogged[taskID] {
		if s.autoLoopLogged == nil {
			s.autoLoopLogged = map[string]bool{}
		}
		s.autoLoopLogged[taskID] = true
		slog.Warn("hopper answered this task's cards too often; its cards wait for Ben", "task", taskID, "answers", len(recent), "within", autoAnswerWindow)
	}
	return true
}

func (s *Service) noteAutoAnswered(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.autoAnswers == nil {
		s.autoAnswers = map[string][]time.Time{}
	}
	s.autoAnswers[taskID] = append(s.recentAutoAnswers(taskID), s.now())
	delete(s.autoLoopLogged, taskID)
}

// recentAutoAnswers is when hopper answered the task's cards within the
// window; the caller holds s.mu.
func (s *Service) recentAutoAnswers(taskID string) []time.Time {
	var recent []time.Time
	for _, at := range s.autoAnswers[taskID] {
		if s.now().Sub(at) < autoAnswerWindow {
			recent = append(recent, at)
		}
	}
	return recent
}
