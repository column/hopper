package workflow

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// useSkill is tape's stage message: it names the skill and the ticket, and the
// skill says the rest.
func useSkill(skill string, tk Ticket) string {
	return fmt.Sprintf("Use the `%s` skill for %s. Follow that skill exactly.", skill, tk.forLinear())
}

func coderKickoff(tk Ticket) string {
	return useSkill("code", tk)
}

func reviewerKickoff(tk Ticket) string {
	return useSkill("review", tk) + " Review the current worktree state, report findings conversationally, and do not edit files, " +
		"create commits, or otherwise change the worktree."
}

// loopEvent is tape's review-loop message, with the event's text after it
// since hopper has no command to read it.
func loopEvent(ticket string, role store.SessionRole, event string, round int, text string) string {
	msg := fmt.Sprintf("Use the `review-loop` skill for %s. You are the %s agent. Read the new review-loop event (%s, round %d), "+
		"act exactly as the skill instructs, and respond with the appropriate `hopper review-loop` command.",
		ticket, roleNoun(role), event, round)
	if text = strings.TrimSpace(text); text != "" {
		msg += "\n\n" + text
	}
	return msg
}

func loopFeedback(ticket string, round int, feedback string) string {
	return loopEvent(ticket, store.SessionRoleMain, "feedback", round, feedback)
}

func loopRereview(ticket string, round, maxRounds int, note string) string {
	text := fmt.Sprintf("This is round %d of %d.", round, maxRounds)
	if note = strings.TrimSpace(note); note != "" {
		text += " The coder's note:\n\n" + note
	}
	return loopEvent(ticket, store.SessionRoleReview, "ready", round, text)
}

func reviewerNudge(ticket string, round int) string {
	return loopEvent(ticket, store.SessionRoleReview, "Ben asks for your verdict", round, "")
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
	return useSkill("pr", tk)
}

func landMessage(tk Ticket, repo config.Repo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nLand command: `%s`", useSkill("land", tk), strings.ReplaceAll(repo.LandCommand, "{title}", tk.name()))
	if repo.DeployCommand == "" {
		b.WriteString("\nNo deploy command.")
	} else {
		fmt.Fprintf(&b, "\nDeploy command: `%s`", repo.DeployCommand)
	}
	return b.String()
}

// landPushedMessage sends the coder back to the land skill once the change
// it landed without approval is approved.
func landPushedMessage(tk Ticket, repo config.Repo, sha string) string {
	head, commands, _ := strings.Cut(landMessage(tk, repo), "\n\n")
	return fmt.Sprintf("%s\n\nThe change is approved, and it is on main already as %s. If you have changed nothing since, "+
		"go straight to step 5: run `hopper landed %s`, then deploy. If you made a fix, land it as the skill says "+
		"and give `hopper landed` the fix's commit.\n\n%s", head, sha, sha, commands)
}

// rebaseReviewMaxDiff bounds the range-diff a rebase review's message
// carries; a longer one is left to the command that prints it.
const rebaseReviewMaxDiff = 12000

// rebaseReviewMessage sends the reviewer what rebasing the approved change
// onto main changed in it.
func rebaseReviewMessage(tk Ticket, r rebase) string {
	var b strings.Builder
	b.WriteString(useSkill("review", tk))
	b.WriteString(" This is a rebase review: the change was approved, then rebasing it onto origin's main changed its diff")
	if r.landed != "" {
		fmt.Fprintf(&b, ", and the coder landed it on main as %s before it was approved again", r.landed)
	}
	b.WriteString(". Review only what the rebase changed, such as how conflicts were resolved and whether the result " +
		"still does what was approved, not the whole change again. Do not edit files, create commits, or otherwise change the worktree.\n\n")
	if !r.found {
		fmt.Fprintf(&b, "hopper could not find the approved change in the worktree's reflog to compare with, "+
			"so review the whole rebased change: `git diff %s %s`.", r.now.Base, r.now.Tip)
		return b.String()
	}
	fmt.Fprintf(&b, "What the rebase changed, from `git range-diff --creation-factor=100 %s..%s %s..%s`:",
		r.was.Base, r.was.Tip, r.now.Base, r.now.Tip)
	if len(r.rangeDiff) > rebaseReviewMaxDiff {
		b.WriteString(" it is too long to show here, so run that command in the worktree.")
		return b.String()
	}
	fmt.Fprintf(&b, "\n\n```\n%s\n```", strings.TrimRight(string(r.rangeDiff), "\n"))
	return b.String()
}

// rebaseRefused tells the coder its rebased change went to be approved
// again, by the reviewer agent or by Ben.
func rebaseRefused(toReviewer bool, landed string) string {
	to := "Ben"
	if toReviewer {
		to = "the reviewer agent"
	}
	if landed != "" {
		return fmt.Sprintf("%s is not the change that was approved: rebasing it changed the diff. hopper sent what changed to %s. "+
			"It is on main already, but do not deploy it: end your turn. hopper tells you what to do once the change is approved.", landed, to)
	}
	return fmt.Sprintf("The rebase changed the approved diff, so it has to be approved again. hopper sent what changed to %s. "+
		"Do not run the land command or deploy: end your turn. hopper sends you the `land` skill again once the change is approved.", to)
}

func landedInReview(sha string) string {
	return fmt.Sprintf("%s landed while the reviewer agent is still checking the rebase. It is on main already, but do not deploy it: "+
		"end your turn. hopper tells you what to do once the change is approved.", sha)
}

func rebaseMoved() string {
	return "The change in the worktree is not the one this round sent you: it changed since. " +
		"Review it as it is now, what changed against the approved change, and give your verdict again."
}

func rebaseApproved(summary string) string {
	return "The reviewer agent approved the rebased change: " + summary
}

func rebaseSummary() string {
	return "Rebasing the approved change onto main changed its diff; approve it again to land it."
}

func openPRAgainMessage(tk Ticket) string {
	return useSkill("pr", tk) + " The branch has no open pull request."
}

func ciFailedMessage(p store.PR, checks []store.Note) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Use the `pr` skill for PR #%d (%s). CI failed:", p.Number, p.URL)
	for _, c := range checks {
		fmt.Fprintf(&b, "\n- %s", c.Body)
		if c.URL != "" {
			fmt.Fprintf(&b, ": %s", c.URL)
		}
	}
	return b.String()
}

func prCommentsMessage(p *store.PR, comments []store.Note, from string) string {
	var b strings.Builder
	on := "the PR"
	if p != nil {
		on = fmt.Sprintf("PR #%d (%s)", p.Number, p.URL)
	}
	fmt.Fprintf(&b, "Use the `pr` skill for %s. %s sent you %s on it:", on, from, plural(len(comments), "a comment", "comments"))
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
	return fmt.Sprintf("Use the `pr` skill for PR #%d. It now has merge conflicts with its base branch.", number)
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

func prAdoptedMessage(tk Ticket, url string) string {
	return fmt.Sprintf("hopper took %s as the PR of %s and moved the task to stage pr. hopper now watches it and brings Ben its CI, reviewers and merge cards, so stop polling it yourself. Fix what hopper sends you about it, such as failing CI or review comments.", url, tk.name())
}

// lookNeedsServer asks a look ticket's coder for the dev server Ben looks at
// before it ships.
func lookNeedsServer(dead string) string {
	msg := "The agent review approved, and Ben looks at this ticket on a running dev server before it ships. "
	if dead != "" {
		msg += "Nothing answers at " + dead + ". "
	}
	return msg +
		"Start the dev server on the box, leave it running, and link it: `hopper link http://localhost:<port> --label \"Dev server\"`. " +
		"Then end your turn: hopper raises Ben's look card with the link. If it cannot run, say why with `hopper ask`."
}
