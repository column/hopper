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

// autoAnswered is what the agent is told when hopper answers its card for
// Ben, who runs its plan in auto mode.
func autoAnswered(id string, shape request.Shape, a request.Answer) string {
	if rv, ok := shape.(*request.Review); ok && rv.Next != "" && !request.NextIsForBen(rv.Next) {
		return fmt.Sprintf("Ben runs this plan in auto mode, so hopper approved your review %s for him. "+
			"Go ahead with your proposed next step: %s. He reads every answer hopper gave on his behalf later.", id, rv.Next)
	}
	return fmt.Sprintf("Ben runs this plan in auto mode, so hopper answered the card %s (%q) for him: %s. "+
		"Go on with it; he reads every answer hopper gave on his behalf later. "+
		"If it truly cannot go on without him, say why in your brief's status, carry on with what you can, and end your turn.",
		id, shape.Title(), a.Choice(shape.Choices()))
}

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

// cardNoteMessage is Ben's note on one of hopper's PR cards, which he
// answered with choice.
func cardNoteMessage(title, choice, note string) string {
	return fmt.Sprintf("Ben answered hopper's card %q with %q, and wrote for you: %s", title, choice, note)
}

// rolloutMessage tells the coder its PR merged with left still to roll out.
func rolloutMessage(number int, left string) string {
	return fmt.Sprintf("PR #%d merged, but rollout is left: %s. Apply and verify what's left, using runs for anything this session can't do, "+
		"and keep the todos current. Then `hopper done`: the retro and the close card come after it, and tickets waiting on this one start.", number, left)
}

func reviewRedirected(id, text string) string {
	return fmt.Sprintf("Ben replied to your review %s: %s", id, text)
}

func chatPromoted(ticket string) string {
	return fmt.Sprintf("This chat is now %s, on its own branch.", ticket)
}

const noBriefSummary = "The turn ended with nothing asked, and the task has no brief yet."

// briefMissing is the reason a Stop hook gives when it blocks a turn from
// ending. The command is filled in with the current brief, and a chat's
// title, so the agent edits it rather than starting over.
func briefMissing(current brief.Fields, kind brief.Kind) string {
	var cmd strings.Builder
	cmd.WriteString("hopper brief set")
	flag := func(name, value, placeholder string) {
		if value == "" {
			value = placeholder
		}
		cmd.WriteString(" --" + name + " " + shellQuote(value))
	}
	if kind == brief.KindChat {
		flag("title", current.Title, "<what this chat is about, in a few words>")
	}
	flag("goal", current.Goal, "<one to three sentences: what this changes and why>")
	if kind == brief.KindPlan {
		flag("where", current.Where, "<where the plan stands>")
	}
	if kind != brief.KindChat {
		flag("next", current.Next, "<the next step>")
	}
	if current.Status != "" {
		flag("status", current.Status, "")
	}

	return "Do not end your turn yet: rewrite the task brief for where things stand now, for Ben coming to it cold. " +
		"Edit this and run it:\n\n" + cmd.String() + "\n\n" +
		"Then bring the todos up to date (`hopper todo ls`, `hopper todo add/start/done`): they are where things stand."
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
// rest is: outputs are the files on the devbox that hold it, by step.
func runFinished(v RunView, outputs map[int]string) string {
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
		if path := outputs[st.Step]; path != "" {
			b.WriteString("\n" + indent("Full output: "+path))
		}
	}
	b.WriteString("\n\n" + runFooter(v, len(outputs) > 0))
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
			"hopper never runs it again by itself.", v.ID, stopped.Step)
	case store.RunSkipped:
		return fmt.Sprintf("Your run %s stopped before step %d, which did not run: %s", v.ID, stopped.Step, stopped.Summary)
	default:
		return fmt.Sprintf("Your run %s stopped: step %d %s.", v.ID, stopped.Step, stopped.State)
	}
}

func stepLine(st store.Run) string {
	line := stepOutcomeLine(st)
	if st.RunGrantID != "" {
		line += fmt.Sprintf(" Approved by run grant %s.", st.RunGrantID)
	}
	return line
}

func stepOutcomeLine(st store.Run) string {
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

func runFooter(v RunView, onDevbox bool) string {
	ref := ""
	for _, st := range v.Steps {
		if st.OutputRef != "" {
			ref = st.OutputRef
		}
	}
	text := fmt.Sprintf("`hopper runs show %s` prints these summaries again.", v.ID)
	if ref == "" || onDevbox {
		return text
	}
	return fmt.Sprintf("The full output is on Ben's laptop in %s, out of your reach. %s", ref, text)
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

// grantDecided tells the agent Ben's decision on its grant request and, for
// an approval, how to use the grant.
func grantDecided(
	id string,
	asked run.Grant,
	d GrantDecision,
	now time.Time,
) string {
	if d.Decision == GrantDenied {
		return fmt.Sprintf("Ben denied your run grant request %s. His reason: %s\n\nEach run still needs his approval. "+
			"Do not ask for the same grant again without changing what he objected to.", id, d.Reason)
	}
	left := d.ExpiresAt.Sub(now).Round(time.Minute)
	var b strings.Builder
	fmt.Fprintf(&b, "Ben approved your grant request %s as grant %s: %s. It lasts until %s (%s from now) and covers up to %d runs.",
		id, d.RunGrantID, asked.Scope.Words(), d.ExpiresAt.UTC().Format(time.RFC3339), left, d.MaxRuns)
	if asked.MaxRuns > d.MaxRuns || shorter(asked, left) {
		b.WriteString(" That is less than you asked for.")
	}
	b.WriteString("\n\nA run whose every step falls inside the grant now runs without asking: raise it with " +
		"`hopper run --wait 5m -f <file>` and its result prints inline. A run with any step outside it still waits for Ben, " +
		"and so does every run once the grant expires, reaches its cap or Ben revokes it.")
	return b.String()
}

func shorter(asked run.Grant, left time.Duration) bool {
	want, err := asked.Length()
	return err == nil && left < want-time.Minute
}

// bensTodo tells the agent of a todo Ben added on the page.
func bensTodo(t store.Todo) string {
	return "Ben added a todo (" + t.ID + "): " + t.Text + "\n\n" +
		"Do it as part of this task, then `hopper todo done " + t.ID + "`; if it can't or shouldn't be done, " +
		"`hopper todo drop " + t.ID + " --reason \"...\"` and say why."
}

// waitOver wakes a session whose `hopper wait --until` has come.
func waitOver(why string) string {
	return "Wait over: " + why
}
