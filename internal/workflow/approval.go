package workflow

import (
	"context"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// setApproval records on the task the step Ben's answer allows, and the patch
// ID of the diff he saw. An empty action clears the approval.
func setApproval(taskID string, action request.OptionAction, patch string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		_, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
			t.ApprovalAction = string(action)
			t.ApprovalPatch = patch
			if action == "" {
				t.ApprovalPatch = ""
			}
			return nil
		})
		return err
	}
}
