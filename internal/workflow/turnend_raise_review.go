package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// raiseReview raises a review when the main session's turn ended with
// nothing asked and nothing to wait on, so an agent that stopped short
// reaches Ben, whose Approve sends it on to its next todo. With every todo
// finished there is nothing to approve: the task shows as finished, for
// Ben to close or to type to its agent, unless the agent raised its own card
// (hopper done, ready or review). A task
// Ben has passed to the PR or to landing, or one reopened to run a later
// check, is left alone: there an idle coder
// is normal, as is an idle plan once Ben has approved its tickets. A chat's
// turn ending is Ben's to read, not a review.
func (s *Service) raiseReview(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleMain {
		return false, nil
	}
	if chat, err := s.isChat(ctx, sess); err != nil || chat {
		return false, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	switch t.Stage {
	case store.StagePR, store.StageLanding, store.StageLanded, store.StageClosed, store.StageChecking,
		store.StageFiling, store.StageImplementing, store.StageDone:
		return false, nil
	}
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: sess.TaskID})
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(open, holdsTask) {
		return false, nil
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{TaskID: sess.TaskID})
	if err != nil {
		return false, err
	}
	if len(waits) > 0 {
		return false, nil
	}
	if timers, err := s.pendingWaits(ctx, sess.TaskID); err != nil || len(timers) > 0 {
		return false, err
	}
	current, err := s.briefOrEmpty(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	if len(current.Todo) == 0 && len(current.Done) > 0 {
		return false, nil
	}
	review, err := s.briefReview(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	payload, err := json.Marshal(review)
	if err != nil {
		return false, fmt.Errorf("encode review: %w", err)
	}
	req, err := s.store.CreateRequest(ctx, store.Request{
		TaskID:    sess.TaskID,
		SessionID: sess.ID,
		Type:      store.RequestReview,
		Payload:   payload,
		RaisedBy:  store.RaisedByDaemon,
	})
	if err != nil {
		return false, fmt.Errorf("raise review: %w", err)
	}
	slog.Info("turn ended with nothing asked; raised a review", "task", sess.TaskID, "session", sess.ID, "request", req.ID)
	return true, nil
}

// isTurnEndReview reports whether r is a review raiseReview raised: the
// daemon's, with no checkpoint and no stage, which tells it from the
// before-PR checkpoint card the daemon also raises.
func isTurnEndReview(r store.Request) bool {
	if r.Type != store.RequestReview || r.RaisedBy != store.RaisedByDaemon {
		return false
	}
	var rv request.Review
	if err := json.Unmarshal(r.Payload, &rv); err != nil {
		return false
	}
	return rv.Checkpoint == "" && rv.Stage == ""
}

// briefReview is a review card made from the task's brief: its status, or
// else what its todos say, or else where a plan stands; and its first open
// todo, or else its Next.
func (s *Service) briefReview(ctx context.Context, taskID string) (request.Review, error) {
	current, err := s.briefOrEmpty(ctx, taskID)
	if err != nil {
		return request.Review{}, err
	}
	review := request.Review{Summary: request.SummaryWithin(cmp.Or(strings.TrimSpace(current.Status), todoSummary(current), strings.TrimSpace(current.Where)))}
	if review.Summary == "" {
		review.Summary = noBriefSummary
	}
	if len(current.Todo) > 0 {
		review.Next = request.NextWithin(current.Todo[0])
	} else if current.Next != "" {
		review.Next = request.NextWithin(current.Next)
	}
	return review, nil
}
