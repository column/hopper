package workflow

import (
	"context"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// setGrant records on the task the step Ben's answer allows, and the patch
// ID of the diff he saw. An empty action clears the grant.
func setGrant(taskID string, action request.OptionAction, patch string) checkpointStep {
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
