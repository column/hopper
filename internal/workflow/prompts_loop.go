package workflow

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

const verdictCommands = `  hopper review-loop feedback -f <file>    blocking issues, at most 8000 characters
  hopper review-loop approve "<summary>"   ready for Ben, at most 400 characters`

// coderKickoff is the coder's first message, the one that assigns the work.
// Every line after the first leaves out what the ticket does not have.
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
	return b.String()
}

func reviewerKickoff(tk Ticket) string {
	return fmt.Sprintf("Review %s\n\nUse the `review` skill.", tk.name())
}

func loopFeedback(round int, feedback string) string {
	return fmt.Sprintf("The reviewer's feedback on round %d:\n\n%s", round, feedback)
}

func loopRereview(round, maxRounds int, note string) string {
	text := fmt.Sprintf("The coder has answered your round %d feedback (round %d of %d).", round-1, round, maxRounds)
	if note = strings.TrimSpace(note); note != "" {
		text += " Their note:\n\n" + note
	}
	return text
}

func verdictMissing(round int) string {
	return fmt.Sprintf("Do not end your turn yet: give your verdict on round %d. Run one of these:\n\n%s", round, verdictCommands)
}

func reviewerNudge(round int) string {
	return fmt.Sprintf("Ben asks for your verdict on round %d.", round)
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
	return fmt.Sprintf("Ben approved the diff for %s.", tk.name())
}

func landMessage(tk Ticket, repo config.Repo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Land %s on main: Ben approved the diff, and %s lands with no pull request. Use the `land` skill.\n\nLand command: `%s`",
		tk.name(), repo.Name, strings.ReplaceAll(repo.LandCommand, "{title}", tk.name()))
	if repo.DeployCommand == "" {
		b.WriteString("\nNo deploy command.")
	} else {
		fmt.Fprintf(&b, "\nDeploy command: `%s`", repo.DeployCommand)
	}
	return b.String()
}

func openPRAgainMessage(tk Ticket) string {
	return fmt.Sprintf("Your branch for %s has no open pull request.", tk.name())
}

func ciFailedMessage(p store.PR, checks []store.Note) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CI failed on PR #%d (%s):", p.Number, p.URL)
	for _, c := range checks {
		fmt.Fprintf(&b, "\n- %s", c.Body)
		if c.URL != "" {
			fmt.Fprintf(&b, ": %s", c.URL)
		}
	}
	return b.String()
}

func prCommentsMessage(p *store.PR, comments []store.Note) string {
	var b strings.Builder
	on := "the PR"
	if p != nil {
		on = fmt.Sprintf("PR #%d (%s)", p.Number, p.URL)
	}
	fmt.Fprintf(&b, "Ben sent you %s on %s:", plural(len(comments), "a comment", "comments"), on)
	for _, c := range comments {
		author := c.Author
		if author == "" {
			author = "Someone"
		}
		fmt.Fprintf(&b, "\n\n%s", author)
		if c.URL != "" {
			fmt.Fprintf(&b, " (%s)", c.URL)
		}
		fmt.Fprintf(&b, ":\n%s", strings.TrimSpace(c.Body))
	}
	return b.String()
}

func rebaseMessage(number int) string {
	return fmt.Sprintf("PR #%d now has merge conflicts with its base branch.", number)
}

// benChose is the event of Ben choosing o on the coder's card for stage.
func benChose(o request.Option, stage request.ReadyStage) string {
	return fmt.Sprintf("Ben chose %q (%s) on your %s card.", o.Label, o.Action, cmp.Or(stage, request.StageBen))
}

// withChoice puts Ben's choice, if any, after body, which keeps the head
// agents know the message by.
func withChoice(body, chose string) string {
	if chose == "" {
		return body
	}
	return body + "\n\n" + chose
}

func benRedirect(tk Ticket, text string, repo config.Repo) string {
	msg := fmt.Sprintf(`Ben reviewed the diff and sent comments:

%s`, text)
	if repo.LandCommand == "" {
		return msg
	}
	msg += fmt.Sprintf("\n\n%s can also land on main: `%s`", repo.Name, strings.ReplaceAll(repo.LandCommand, "{title}", tk.name()))
	if repo.DeployCommand != "" {
		msg += fmt.Sprintf(", then `%s`", repo.DeployCommand)
	}
	return msg + "."
}
