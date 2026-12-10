package workflow

import (
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
)

func TestHandoffNamesAChatAsAChat(t *testing.T) {
	t.Parallel()
	brief := &store.Brief{Goal: "Find the slow step", Status: "Builds twice", UpdatedAt: time.Now()}
	cases := []struct {
		name string
		task store.Task
		role store.SessionRole
		want string
	}{
		{"task coder", store.Task{ID: "t-1", Ticket: "ENG-1", Title: "Fix it", Kind: store.TaskKindTask}, store.SessionRoleMain,
			"You are taking over as the coder on ENG-1: Fix it. "},
		{"task reviewer", store.Task{ID: "t-1", Ticket: "ENG-1", Title: "Fix it", Kind: store.TaskKindTask}, store.SessionRoleReview,
			"You are taking over as the reviewer on ENG-1: Fix it. "},
		{"chat", store.Task{ID: "t-2", Title: "Why e2e is slow", Kind: store.TaskKindChat}, store.SessionRoleMain,
			"You are taking over Ben's chat t-2: Why e2e is slow. "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := handoff(c.task, brief, c.role, false)
			if !strings.HasPrefix(got, c.want) {
				t.Errorf("handoff = %q, want it to start %q", got, c.want)
			}
			if strings.Contains(got, "coder") && c.task.Kind == store.TaskKindChat {
				t.Errorf("a chat's handoff names a coder: %q", got)
			}
		})
	}
	if got := handoff(store.Task{ID: "t-2", Title: "x", Kind: store.TaskKindChat}, &store.Brief{}, store.SessionRoleMain, false); !strings.HasSuffix(got, "The chat has no brief yet.") {
		t.Errorf("a chat without a brief = %q", got)
	}
}
