package workflow

import (
	"fmt"
	"strings"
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
- The plan is done once every ticket has landed or been dropped.

Ben asked:

%s`, useSkill("plan", tk), tk.ID, where, dir, tk.ID, strings.TrimSpace(prompt))
}

func planApproved(ticket string) string {
	return fmt.Sprintf("Ben approved the plan for %s. Slice it into tickets as the `plan` skill says, then run `hopper ready filing -f <file> --summary \"...\"`.", ticket)
}

func planFilingApproved(ticket string) string {
	return fmt.Sprintf("Ben approved the tickets for %s. hopper is filing them now; you'll hear when they are filed or if filing fails.", ticket)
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
