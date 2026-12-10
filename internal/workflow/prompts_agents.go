package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/store"
)

const interruptedText = "You were interrupted: your session stopped mid-turn and hopper restarted it. " +
	"Check the brief (`hopper brief show`) and carry on."

// handoff is the first message of a session that starts fresh in a role: the
// task and its brief, since it cannot read the conversation before it.
func handoff(t store.Task, b *store.Brief, role store.SessionRole, interrupted bool) string {
	var out strings.Builder
	name := t.Ticket
	if name == "" {
		name = t.ID
	}
	fmt.Fprintf(&out, "You are taking over as the %s on %s: %s. ", roleNoun(role), name, t.Title)
	if interrupted {
		out.WriteString("The session before you stopped mid-turn. ")
	}
	out.WriteString("You cannot read its conversation; start from the brief.\n")
	if b.UpdatedAt.IsZero() {
		out.WriteString("\nThe task has no brief yet. Read the ticket and the worktree's changes, then start.")
		return out.String()
	}
	fmt.Fprintf(&out, "\nGoal: %s\nStatus: %s\n", b.Goal, b.Status)
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&out, "%s:\n", title)
		for _, item := range items {
			fmt.Fprintf(&out, "- %s\n", item)
		}
	}
	list("Done", b.Done)
	list("Todo", b.Todo)
	out.WriteString("\nCheck the worktree (git status, git log) against the brief, then carry on with the next step.")
	return out.String()
}

func roleNoun(role store.SessionRole) string {
	if role == store.SessionRoleReview {
		return "reviewer"
	}
	return "coder"
}
