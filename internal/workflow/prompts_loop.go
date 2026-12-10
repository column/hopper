package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

const verdictCommands = `  hopper review-loop feedback -f <file>    blocking issues, at most 8000 characters
  hopper review-loop approve "<summary>"   ready for Ben, at most 400 characters`

// coderKickoff is the coder's first message. Every line after the first
// leaves out what the ticket does not have.
func coderKickoff(tk Ticket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Implement %s\n", tk.name())
	if tk.URL != "" {
		b.WriteString(tk.URL + "\n")
	}
	if text := strings.TrimSpace(tk.Text); text != "" {
		b.WriteString("\n" + text + "\n")
	}
	b.WriteString("\nUse the `code` skill.")
	if tk.ID != "" {
		b.WriteString(" `hopper ticket` prints the ticket with its comments.")
	}
	b.WriteString(" When the work is done and tested, end your turn: hopper sends it to a reviewer agent, then to Ben. " +
		"Do not commit or push until the `pr` skill tells you to.")
	return b.String()
}

func reviewerKickoff(tk Ticket) string {
	return fmt.Sprintf(`Review %s

The coder has finished a first pass in this worktree. Use the `+"`review`"+` skill: read the diff and change nothing. Then give one verdict and end your turn:

%s`, tk.name(), verdictCommands)
}

func loopFeedback(round int, feedback string) string {
	return fmt.Sprintf(`The reviewer's feedback on round %d:

%s

Use the `+"`review-loop`"+` skill: fix what you agree with, and say why for anything you leave. Then run `+
		"`hopper review-loop ready \"<what changed>\"`"+` and end your turn; hopper sends the work back for re-review. Do not commit or push.`,
		round, feedback)
}

// loopRereview asks the reviewer to look again. Later rounds push harder
// toward approval: raising the bar each round is how loops get stuck.
func loopRereview(round, maxRounds int, note string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The coder has answered your round %d feedback", round-1)
	if note = strings.TrimSpace(note); note != "" {
		fmt.Fprintf(&b, ". Their note:\n\n%s\n\n", note)
	} else {
		b.WriteString(".\n\n")
	}
	b.WriteString("Use the `review-loop` skill: re-read the diff, look at what changed since your last round, and give one verdict, then end your turn:\n\n")
	b.WriteString(verdictCommands)
	b.WriteString("\n\nLean toward approval. If the coder fixed your blocking issues, approve, even if you now notice smaller ones.")
	if round >= 3 {
		fmt.Fprintf(&b, " This is round %d of %d: raise only what must block the merge.", round, maxRounds)
	}
	return b.String()
}

func verdictMissing(round int) string {
	return fmt.Sprintf(`Do not end your turn yet: give your verdict on round %d. Run one of these, then end your turn:

%s`, round, verdictCommands)
}

func reviewerNudge(round int) string {
	return fmt.Sprintf(`Ben asks for your verdict on round %d. Use the `+"`review-loop`"+` skill, give one verdict, then end your turn:

%s`, round, verdictCommands)
}

func loopCapQuestion(tk Ticket, rounds int, lastFeedback string) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("The agent review of %s has had %d rounds of feedback without approval. Give it one more round, or review it yourself?", tk.name(), rounds)),
		Options: []string{"One more round", "Review it myself"},
		Context: request.ContextWithin("The reviewer's last feedback: " + lastFeedback),
		Action:  request.ActionLoopCap,
	}
}

func reviewerSilentQuestion(tk Ticket, round int) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("The reviewer of %s twice ended its turn on round %d without approving or giving feedback.", tk.name(), round)),
		Options: []string{"Ask it again", "Review it myself"},
		Context: "hopper kept its first turn end going with the two commands. Ask it again sends it a reminder.",
		Action:  request.ActionReviewerSilent,
	}
}

// agentReviewReason is a task's reason in the queue while the reviewer
// agent has it.
func agentReviewReason(l *store.Loop) string {
	if l.WaitingOn == store.WaitingOnCoder {
		return fmt.Sprintf("Agent review: the coder is answering round %d", l.Round-1)
	}
	return fmt.Sprintf("Agent review: round %d is with the reviewer", l.Round)
}

func cappedSummary(rounds int, lastFeedback string) string {
	return request.SummaryWithin(fmt.Sprintf("Sent to you after %d rounds of agent review without approval. The reviewer's last feedback: %s", rounds, lastFeedback))
}

func silentSummary(round int) string {
	return fmt.Sprintf("Sent to you: the reviewer agent gave no verdict on round %d.", round)
}

func skippedSummary(round int) string {
	return fmt.Sprintf("Sent to you before the agent review finished, at round %d.", round)
}

func reviewerExitedSummary(round int) string {
	return fmt.Sprintf("Sent to you: the reviewer agent's session ended during round %d.", round)
}

func reviewerFailedSummary(err error) string {
	return request.SummaryWithin("Sent to you: the reviewer agent did not start. " + err.Error())
}

func openPRMessage(tk Ticket) string {
	return fmt.Sprintf("Ben reviewed the diff for %s and approved it. Use the `pr` skill to commit, push and open the pull request.", tk.name())
}

func openPRAgainMessage(tk Ticket) string {
	return fmt.Sprintf("Your branch for %s has no open pull request. Use the `pr` skill to commit, push and open it.", tk.name())
}

func ciFailedMessage(p store.PR) string {
	return fmt.Sprintf(`CI failed on PR #%d (%s): %s.

Read the failures with `+"`gh pr checks %d`"+` and the run logs, fix them, push, and end your turn.`,
		p.Number, p.URL, strings.Join(p.Failing, ", "), p.Number)
}

func benRedirect(text string) string {
	return fmt.Sprintf(`Ben reviewed the diff and wants changes before the PR:

%s

Make them, then end your turn; hopper sends the work for review again. Do not commit or push.`, text)
}
