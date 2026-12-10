package workflow

import (
	"context"
	"fmt"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// grant records on the task the step Ben's answer allows, and the patch ID of
// the diff he saw. An empty action clears the grant.
func grant(taskID string, action request.OptionAction, patch string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		_, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
			t.GrantAction = string(action)
			t.GrantPatch = patch
			if action == "" {
				t.GrantPatch = ""
			}
			return nil
		})
		return err
	}
}

// cardPatch is the patch ID of the diff a card showed. A card raised before
// cards carried one grants the diff as it is now.
func (s *Service) cardPatch(ctx context.Context, taskID string, rv request.Review) (string, error) {
	if rv.Patch != "" {
		return rv.Patch, nil
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t.Worktree == "" {
		return "", err
	}
	patch, err := git.PatchID(ctx, t.Worktree)
	if err != nil {
		return "", fmt.Errorf("read the diff Ben answered on: %w", err)
	}
	return patch, nil
}

// checkGrant refuses step want unless Ben granted it, or answered in words,
// on the same diff: the one commit landed makes, or with landed "", the one
// the task's worktree has now.
func (s *Service) checkGrant(ctx context.Context, t store.Task, want request.OptionAction, landed string) error {
	action := request.OptionAction(t.GrantAction)
	if action != want && action != request.DoAny {
		return validate.Errorf("Ben has not approved %s for %s; raise it with `hopper ready ben`", want, t.ID)
	}
	if t.Worktree == "" {
		return validate.Errorf("%s has no worktree to check the diff Ben approved in", t.ID)
	}
	var patch string
	var err error
	if landed != "" {
		patch, err = git.CommitPatchID(ctx, t.Worktree, landed)
	} else {
		patch, err = git.PatchID(ctx, t.Worktree)
	}
	if err != nil {
		return fmt.Errorf("read %s's diff to check it is the one Ben approved: %w", t.ID, err)
	}
	if t.GrantPatch == "" || patch != t.GrantPatch {
		return validate.Errorf("the diff changed since Ben approved it; re-raise with `hopper ready ben`")
	}
	return nil
}
