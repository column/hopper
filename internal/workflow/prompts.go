package workflow

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
)

func questionAnswered(id, question, choice string) string {
	return fmt.Sprintf("Ben answered your question %s (%q): %s", id, question, choice)
}

// reviewApproved is what the agent is told when Ben approves its review. A
// next step addressed to Ben is his to do, so it is not handed back.
func reviewApproved(id, next string) string {
	if next == "" || request.NextIsForBen(next) {
		return fmt.Sprintf("Ben approved your review %s. Carry on with the next step in your brief.", id)
	}
	return fmt.Sprintf("Ben approved your review %s. Go ahead with your proposed next step: %s", id, next)
}

func reviewRedirected(id, text string) string {
	return fmt.Sprintf("Ben replied to your review %s: %s", id, text)
}

func chatPromoted(ticket string) string {
	return fmt.Sprintf("This chat is now %s, on its own branch. Use the `code` skill to carry on with it as that ticket.", ticket)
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
	flag("goal", current.Goal, "- <what the ticket changes>\n- <why>")
	flag("status", current.Status, "- <where things stand>\n- <what is next>")
	flags("todo", current.Todo, "<a step still to do>")
	flags("done", current.Done, "<something finished>")

	return fmt.Sprintf(`Do not end your turn yet: rewrite the task brief first. The brief is all a fresh session gets to pick this task up. Run this, with every value rewritten for where things stand now:

%s

%s Leave out history and hedging. Limits: %s. Repeat --todo and --done once per item. Then end your turn.`,
		cmd.String(), brief.HowToWrite, brief.Limits(),
	)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const (
	lastStepTailLimit  = 2048
	otherStepTailLimit = 512
)

// runFinished is the result of a run as the agent receives it: the outcome,
// each step's exit code, duration and the end of its output, and where the
// rest is.
func runFinished(v RunView) string {
	var b strings.Builder
	b.WriteString(runHeadline(v))
	b.WriteString("\n")
	last := lastStarted(v.Steps)
	for i, st := range v.Steps {
		b.WriteString("\n" + stepLine(st))
		limit := otherStepTailLimit
		if i == last {
			limit = lastStepTailLimit
		}
		if tail := run.Tail(st.Summary, limit); tail != "" && !st.StartedAt.IsZero() {
			b.WriteString("\n" + indent(tail))
		}
	}
	b.WriteString("\n\n" + runFooter(v))
	return b.String()
}

func runHeadline(v RunView) string {
	stopped := firstUnsucceeded(v.Steps)
	switch v.Outcome {
	case store.RunSucceeded:
		if left := omitted(v.Steps); len(left) > 0 {
			return fmt.Sprintf("Your run %s finished: the steps Ben approved succeeded. He left out %s, which did not run.", v.ID, stepList(left))
		}
		if len(v.Steps) == 1 {
			return fmt.Sprintf("Your run %s finished: its step succeeded.", v.ID)
		}
		return fmt.Sprintf("Your run %s finished: all %d steps succeeded.", v.ID, len(v.Steps))
	case store.RunDenied:
		if stopped.Step == 1 {
			return fmt.Sprintf("Ben denied your run %s, so nothing ran. His reason: %s", v.ID, stopped.Summary)
		}
		return fmt.Sprintf("Ben stopped your run %s before step %d. His reason: %s", v.ID, stopped.Step, stopped.Summary)
	case store.RunUnknown:
		return fmt.Sprintf("Your run %s was interrupted during step %d, so whether that step took effect is unknown. "+
			"hopper never runs it again by itself: check the real state before you propose it again.", v.ID, stopped.Step)
	case store.RunSkipped:
		return fmt.Sprintf("Your run %s stopped before step %d, which did not run: %s", v.ID, stopped.Step, stopped.Summary)
	default:
		return fmt.Sprintf("Your run %s stopped: step %d %s.", v.ID, stopped.Step, stopped.State)
	}
}

func stepLine(st store.Run) string {
	command := strings.Join(st.Argv, " ")
	switch {
	case st.StartedAt.IsZero():
		return fmt.Sprintf("Step %d, %s: %s, not run.", st.Step, command, st.State)
	case st.ExitCode == nil:
		return fmt.Sprintf("Step %d, %s: %s after %s, no exit code.", st.Step, command, st.State, duration(st))
	default:
		return fmt.Sprintf("Step %d, %s: %s, exit %d after %s.", st.Step, command, st.State, *st.ExitCode, duration(st))
	}
}

func runFooter(v RunView) string {
	ref := ""
	for _, st := range v.Steps {
		if st.OutputRef != "" {
			ref = st.OutputRef
		}
	}
	text := fmt.Sprintf("`hopper runs show %s` prints these summaries again.", v.ID)
	if ref == "" {
		return text
	}
	return fmt.Sprintf("The full output is on Ben's laptop in %s, which you cannot read; if you need more of it, raise a run that narrows the output (a --query, a selector, -o jsonpath). %s", ref, text)
}

func lastStarted(steps []store.Run) int {
	last := -1
	for i, st := range steps {
		if !st.StartedAt.IsZero() {
			last = i
		}
	}
	return last
}

func omitted(steps []store.Run) []int {
	var left []int
	for _, st := range steps {
		if st.State == store.RunOmitted {
			left = append(left, st.Step)
		}
	}
	return left
}

func stepList(steps []int) string {
	words := make([]string, len(steps))
	for i, n := range steps {
		words[i] = strconv.Itoa(n)
	}
	if len(words) == 1 {
		return "step " + words[0]
	}
	return "steps " + strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

func firstUnsucceeded(steps []store.Run) store.Run {
	for _, st := range steps {
		if !st.State.Passed() {
			return st
		}
	}
	return store.Run{}
}

func duration(st store.Run) string {
	if st.EndedAt.IsZero() {
		return "an unknown time"
	}
	return st.EndedAt.Sub(st.StartedAt).Round(time.Millisecond).String()
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(text, "\n", "\n    ")
}
