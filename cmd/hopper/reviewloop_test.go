package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/column/hopper/internal/workflow"
)

func TestReviewLoopHelpStatesTheLimitsTheDaemonEnforces(t *testing.T) {
	for _, tt := range []struct {
		long  string
		limit int
	}{
		{reviewLoopFeedbackCmd.Long, workflow.FeedbackLimit},
		{reviewLoopApproveCmd.Long, workflow.ApprovalLimit},
		{reviewLoopReadyCmd.Long, workflow.ReadyNoteLimit},
	} {
		if want := "at most " + strconv.Itoa(tt.limit) + " characters"; !strings.Contains(strings.Join(strings.Fields(tt.long), " "), want) {
			t.Errorf("help does not say %q:\n%s", want, tt.long)
		}
	}
}
