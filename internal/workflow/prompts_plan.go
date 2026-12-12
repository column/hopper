package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/store"
)

// planKickoff is a plan's first message: the skill, the plan's own ticket,
// what Ben asked for, and how hopper's stages go.
func planKickoff(tk Ticket, dir string, inRepo bool, prompt string) string {
	where := "a scratch directory, not a repo"
	if inRepo {
		where = "a worktree of the repo"
	}
	return fmt.Sprintf(`%s

This is a plan task. %s is the plan's own ticket: every ticket the plan files goes under it, and hopper tracks it as a parent. You work in %s, %s.

hopper moves the plan through shaping, slicing, filing and implementing. Each gate is a card Ben approves:

- When the plan doc is ready, `+"`hopper show`"+` it and run `+"`hopper ready slicing --doc <doc-id> --summary \"...\"`"+`. His approval moves the plan to slicing.
- Then write the tickets file and run `+"`hopper ready filing -f <file> --summary \"...\"`"+`. Its parent is %s; leave it out. His approval files the tickets (Backlog, blockers, check, Todo) and moves the plan to implementing; don't run `+"`hopper plan file`"+` yourself, though its `+"`--dry-run`"+` is fine.
- While the tickets are worked the plan stays live. hopper wakes you when a ticket is done or dropped, when a ticket's checks finish, when Ben decides something on the plan (a revision, auto mode, an answer to your card), when a ticket suggests a change (`+"`hopper plan suggest`"+`), and on a comment on %s. Changes go to Ben on one card, `+"`hopper ready revision`"+`. Once every ticket is done or dropped you write the retro, and `+"`hopper plan retro`"+` moves the plan to done.
- Every turn, keep the plan brief current: `+"`hopper brief set --where`"+` (where the plan stands), `+"`--next`"+` (the next step and who has it) and `+"`--decision`"+` when a decision is made or changes. Ben reads them on the plan's page, beside your replies to him.

Ben asked:

%s`, useSkill("plan", tk), tk.ID, where, dir, tk.ID, tk.ID, strings.TrimSpace(prompt))
}

func planApproved(ticket string) string {
	return fmt.Sprintf("Ben approved the plan for %s. Slice it into tickets as the `plan` skill says, then run `hopper ready filing -f <file> --summary \"...\"`. %s", ticket, planBriefLine)
}

func planFilingApproved(ticket string) string {
	return fmt.Sprintf("Ben approved the tickets for %s. hopper is filing them now; you'll hear when they are filed or if filing fails. %s", ticket, planBriefLine)
}

func planFiled(ticket string, filed []string) string {
	return fmt.Sprintf("hopper filed the plan's tickets under %s, and the plan is implementing: %s. Ingest makes each a task and starts it once its blockers land.",
		ticket, strings.Join(filed, ", "))
}

func planFilingFailed(ticket, cause string) string {
	return fmt.Sprintf("Filing the tickets under %s failed, and Ben sent the plan back to slicing:\n\n%s\n\nFix the tickets file, check it with `hopper plan file -f <file> --dry-run --parent %s`, and run `hopper ready filing -f <file> --summary \"...\"` again. Tickets already filed are found again by their last line.",
		ticket, cause, ticket)
}

// planFromTaskPrompt is what a task made a plan asks for: the work its own
// ticket describes, and Ben's note, if any.
func planFromTaskPrompt(ticket, note string) string {
	prompt := fmt.Sprintf("Plan the work %s describes. `hopper ticket` prints it with its comments.", ticket)
	if note != "" {
		prompt += "\n\n" + note
	}
	return prompt
}

// codingMadePlan tells a coding task's agent that Ben made the task a plan.
func codingMadePlan(tk Ticket, dir, prompt string) string {
	return fmt.Sprintf(`Ben made this task a plan. Stop coding: don't open a PR, land or ask for review. Keep the worktree as it is; what you changed in it stays, and the tickets can build on it or drop it.

Start the plan doc from what you have learned so far: what you read, what you tried, what is already done in the worktree, and what you were unsure of.

%s`, planKickoff(tk, dir, true, prompt))
}

// chatMadePlan tells a chat's agent that the chat is now a plan on its own
// ticket.
func chatMadePlan(tk Ticket, dir string) string {
	return fmt.Sprintf(`This chat is now a plan on %s, on its own branch. Start the plan doc from what the chat has worked out so far.

%s`, tk.ID, planKickoff(tk, dir, true, chatPlanPrompt))
}

// chatPlanPrompt is what a chat made a plan asks for.
const chatPlanPrompt = "Plan the work this chat turned into."

func planSuggested(ticket string, auto bool) string {
	if auto {
		return fmt.Sprintf("Tickets under %s suggested changes to the plan. `hopper plan suggestions` lists the ones still open. Auto mode is on: you decide them yourself. Group them, write the plan doc's next version with a changelog entry, `hopper show` it, and run `hopper ready revision --doc <doc-id> [-f <tickets.yaml>] --accept sg-1=\"why\" --reject sg-2=\"why\" --summary \"...\"`. hopper files accepted tickets without a card and puts each verdict and its reason in the changelog. A revision that changes a D-n decision still goes to Ben: add `--changes-decision D-n`. See the `plan` skill.", ticket)
	}
	return fmt.Sprintf("Tickets under %s suggested changes to the plan. `hopper plan suggestions` lists the ones Ben has not decided. Group them, write the plan doc's next version with a changelog entry, `hopper show` it, and bring the changes to Ben on one card: `hopper ready revision --doc <doc-id> [-f <tickets.yaml>] --accept sg-1=\"why\" --reject sg-2=\"why\" --summary \"...\"`, naming each suggestion it decides, as the `plan` skill says.", ticket)
}

// planBriefLine ends each message that wakes the planner on something that
// changes where the plan stands.
const planBriefLine = "Then update the plan brief: `hopper brief set --where`, `--next`, and `--decision` if a decision changed."

// planAutoChanged tells the planner Ben turned its plan's auto mode on or
// off.
func planAutoChanged(ticket string, on bool) string {
	if on {
		return fmt.Sprintf("Ben turned auto mode on for %s. From now on you decide suggestions yourself: accept or reject new tickets and changes to tickets that have not started, and message, pause or resume running tickets when the plan calls for it, without a card. Give every verdict its reason: hopper puts them in the changelog for Ben to check. A change to a D-n decision still goes to Ben (`--changes-decision D-n`). See the `plan` skill. %s", ticket, planBriefLine)
	}
	return fmt.Sprintf("Ben turned auto mode off for %s. Suggestions, and stepping in on running tickets, go to him on a revision card again, as the `plan` skill says. %s", ticket, planBriefLine)
}

func planLanded(ticket string, ended, open []string, auto bool) string {
	next := "Nothing else is open."
	if len(open) > 0 {
		next = "Still open: " + strings.Join(open, ", ") + "."
	}
	who := "bring it to Ben"
	if auto {
		who = "auto mode is on, so decide it yourself"
	}
	return fmt.Sprintf("Under %s, %s is done or was dropped. %s Check that what comes next still makes sense: if a ticket that has not started needs changing, or one running needs a word or a pause, %s as the `plan` skill says. %s",
		ticket, strings.Join(ended, ", "), next, who, planBriefLine)
}

func planRetro(ticket string, ended []string, pendingChecks string) string {
	last := ""
	if len(ended) > 0 {
		last = " (last: " + strings.Join(ended, ", ") + ")"
	}
	checks := ""
	if pendingChecks != "" {
		checks = fmt.Sprintf(" Its tickets have later checks still to run (%s): the plan does not wait for them, so list them in the retro as pending. A check that fails reopens its ticket and brings Ben a card.", pendingChecks)
	}
	return fmt.Sprintf("Every ticket under %s has landed or been dropped%s.%s Write the plan's retro as the `plan` skill says, `hopper show` it, and run `hopper plan retro --doc <doc-id>`, which moves the plan to done. %s", ticket, last, checks, planBriefLine)
}

func planRevisionApproved(ticket string, filing bool) string {
	if filing {
		return fmt.Sprintf("Ben approved the revision of %s. hopper is filing its tickets now; you'll hear when they are filed or if filing fails. Then carry out the rest of the revision: comment on running tickets, pause or resume them. %s", ticket, planBriefLine)
	}
	return fmt.Sprintf("Ben approved the revision of %s. Carry out what it says that is not filing: comment on running tickets, pause or resume them. %s", ticket, planBriefLine)
}

// planCheckFinished tells the planner checks of one of its tickets finished
// against one deploy: passed, failed or accepted. checks are that deploy's
// checks of the ticket, each with its state.
func planCheckFinished(plan, ticket string, d *store.Deploy, cs []store.Check) string {
	var b strings.Builder
	on := ""
	if d != nil {
		on = " on its " + deployText(*d)
	}
	fmt.Fprintf(&b, "Under %s, checks of %s finished%s:\n\n", plan, ticket, on)
	for _, c := range cs {
		state := strings.ReplaceAll(string(c.State), "_", " ")
		fmt.Fprintf(&b, "- %s %s: %s\n", c.ID, state, c.What)
	}
	b.WriteString("\nA failed check waits for Ben's card on the ticket, to send it back or accept it. " +
		"Check that what comes next still makes sense, as the `plan` skill says. " + planBriefLine)
	return b.String()
}

// resumedBeforeStartText is the note of a resume that came before the
// ticket's task started, read once it has.
func resumedBeforeStartText(speaker, note string) string {
	return "Your ticket was paused before you started, and resumed. " + speaker + " says:\n\n" + note
}

func resumedText(ticket, reason, speaker, note string) string {
	b := fmt.Sprintf("hopper resumed %s, which was paused", ticket)
	if reason != "" {
		b += " (" + reason + ")"
	}
	b += ". Read your ticket again with `hopper ticket`: it may have changed."
	if note != "" {
		b += "\n\n" + speaker + " says:\n\n" + note
	}
	return b + "\n\nThen go on with your work."
}
