package workflow

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

const MessagePRAdopted store.MessageKind = "pr_adopted"

// adoptPR takes a PR an agent opened on its own, outside stage pr, as the
// task's PR. A task in coding moves to stage pr, so the watcher follows the
// PR and Ben gets its CI, reviewers and merge cards. A task in review only
// records it, for the stage pr Ben's answer leads to. The PR may live in a
// repo other than the task's worktree, as when a chat in one repo opened a
// PR in another. url is not a GitHub PR, or the task already has one, is
// false.
func (s *Service) adoptPR(ctx context.Context, tx store.Tx, taskID, url string) (bool, error) {
	ref, ok := pr.ParseURL(url)
	if !ok {
		return false, nil
	}
	t, err := tx.GetTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	if t.Kind != store.TaskKindTask || !t.ClosedAt.IsZero() || t.PRURL != "" {
		return false, nil
	}
	if t.Stage != store.StageCoding && t.Stage != store.StageReview {
		return false, nil
	}
	canonical := fmt.Sprintf("https://github.com/%s/pull/%d", ref.Repo, ref.Number)
	moved := t.Stage == store.StageCoding
	if _, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.PRURL = canonical
		if moved {
			t.Stage = store.StagePR
		}
		return nil
	}); err != nil {
		return false, err
	}
	if moved {
		if err := cancelReviewCards(ctx, tx, taskID); err != nil {
			return false, err
		}
		if err := s.Queue(ctx, tx, store.Message{
			TaskID: taskID, Role: store.SessionRoleMain, Kind: MessagePRAdopted, Body: prAdoptedMessage(s.ticketFor(ctx, *t), canonical),
		}); err != nil {
			return false, err
		}
	}
	slog.Info("adopted a PR the agent opened", "task", taskID, "pr", canonical, "stage_pr", moved)
	return true, nil
}

// adoptLinkedPR adopts the first GitHub PR among the task's links, as when a
// chat that linked its PR becomes a task.
func (s *Service) adoptLinkedPR(ctx context.Context, tx store.Tx, taskID string) error {
	events, err := tx.LinkEvents(ctx, taskID)
	if err != nil {
		return err
	}
	for _, l := range task.FoldLinks(linkChanges(events)) {
		if adopted, err := s.adoptPR(ctx, tx, taskID, l.URL); err != nil || adopted {
			return err
		}
	}
	return nil
}

// prRepo is the config of the repo the task's PR is in: the configured repo
// whose GitHub is the PR's, else the task's own repo.
func (s *Service) prRepo(t store.Task) config.Repo {
	if ref, ok := pr.ParseURL(t.PRURL); ok {
		for _, name := range s.config().RepoNames() {
			if r, _ := s.config().Repo(name); r.GitHub == ref.Repo {
				return r
			}
		}
	}
	repo, _ := s.config().Repo(cmp.Or(t.Repo, s.config().DefaultRepo))
	return repo
}

// cancelReviewCards cancels the task's open review cards: they ask Ben to
// approve work that is now a PR, whose own cards take over.
func cancelReviewCards(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID})
	if err != nil {
		return err
	}
	for _, r := range open {
		if r.Type != store.RequestReview || r.State != store.RequestOpen {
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
