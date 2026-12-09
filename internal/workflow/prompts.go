package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/brief"
)

func questionAnswered(id, question, choice string) string {
	return fmt.Sprintf("Ben answered your question %s (%q): %s", id, question, choice)
}

func reviewApproved(id, next string) string {
	if next == "" {
		return fmt.Sprintf("Ben approved your review %s. Carry on with the next step in your brief.", id)
	}
	return fmt.Sprintf("Ben approved your review %s. Go ahead with your proposed next step: %s", id, next)
}

func reviewRedirected(id, text string) string {
	return fmt.Sprintf("Ben replied to your review %s: %s", id, text)
}

const noBriefSummary = "The turn ended with nothing asked, and the task has no brief yet."

// briefMissing is the reason a Stop hook gives when it blocks a turn from
// ending. The command is filled in with the current brief so the agent edits
// it rather than starting over.
func briefMissing(current brief.Fields) string {
	var cmd strings.Builder
	cmd.WriteString("hopper brief set")
	flag := func(name, value, placeholder string) {
		if value == "" {
			value = placeholder
		}
		cmd.WriteString(" --" + name + " " + shellQuote(value))
	}
	flags := func(name string, values []string, placeholder string) {
		if len(values) == 0 {
			values = []string{placeholder}
		}
		for _, v := range values {
			flag(name, v, placeholder)
		}
	}
	flag("goal", current.Goal, "<what this task is for>")
	flag("status", current.Status, "<where it stands now, in prose>")
	flags("done", current.Done, "<something finished>")
	flags("next", current.Next, "<the next step>")
	flags("decided", current.Decided, "<a decision and why>")

	return fmt.Sprintf(`Do not end your turn yet: rewrite the task brief first. The brief is all a fresh session gets to pick this task up. Run this, with every value rewritten for where things stand now:

%s

Repeat --done, --next and --decided once per item. Limits: goal %d characters; status %d; up to %d done items of %d; up to %d next steps of %d; up to %d decisions of %d. Then end your turn.`,
		cmd.String(),
		brief.GoalLimit, brief.StatusLimit, brief.MaxDone, brief.DoneLimit,
		brief.MaxNext, brief.NextLimit, brief.MaxDecided, brief.DecidedLimit,
	)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
