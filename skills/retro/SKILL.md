---
name: retro
description: A short retro on a task whose work just landed or merged, while you still have its context. Use when hopper says "Use the `retro` skill".
---

# Retro

The work on the ticket named in hopper's message has landed or merged. Before Ben closes the task, look back on it in one short turn. Nothing is a fine answer: don't invent findings.

## What to look for

- **Follow-up work you found**: work that belongs in its own ticket, such as a bug next door, a cleanup you left, or a step the ticket missed. Not what you already did.
- **The plan**: what the plan or the ticket got wrong, or what you got wrong about it.
- **hopper**: what slowed you down in hopper or its skills, such as a command that refused you for no good reason, a skill step that misled you, or a message that left you unsure what to do.

## Where each goes

You never file anything yourself. hopper's message says where follow-ups go for this task:

- **A ticket of a plan:** each follow-up, and what the plan got wrong, goes to the plan's agent: `hopper plan suggest "<what>" --why "<why>"` (`--kind change --ticket ENG-123` for a ticket not started, `--kind design` for the plan's design).
- **Any other task:** each follow-up is `hopper retro follow-up "<title>" --detail "<what to do and why>"`. They come to Ben on one card; approving it files them in Backlog under the task's parent.
- **About hopper**, for any task: `hopper retro hopper "<title>" --detail "<what happened and what would have helped>"`. They come to Ben on one card; approving it files them in Backlog in the hopper project. A plan's ticket has no card: hopper files them once your turn ends.

Write each title as a ticket's title, and each detail for an agent that starts from the ticket alone: what to do, where, and why. One item per command.

## All done

Rewrite the brief (`hopper brief set`): leave the goal as it was, and give the retro's outcome in a line of the status, "Retro: nothing" if it found nothing. Then end your turn. hopper raises Ben's close card once the turn has ended and he has decided the retro's cards; a plan's ticket it closes itself, with no card. Don't close the task or change the ticket.

## Response style

Keep responses focused, brief, and concise.
