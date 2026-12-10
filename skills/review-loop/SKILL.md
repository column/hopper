---
name: review-loop
description: Read and respond to hopper's structured review-loop events between the coder and reviewer agents. Use when hopper says "Use the `review-loop` skill".
---

# Review Loop

You have a structured review-loop event for the Linear issue named in hopper's message.

The goal is to converge on reviewer approval quickly. Do not send chatter; every event should move the task closer to approval.

## 1. Read your event

hopper's message carries the event: it says which agent you are, `coder` or `reviewer`, names the event and its round, and puts the event's text after it: the reviewer's feedback for the coder, or the coder's note for the reviewer.

## 2. Act on the event

### If you are the `coder` agent

- **Received feedback:** Apply the fixes you agree with. For suggestions you disagree with, leave the code alone and explain why. Run the tests and linter for what you changed. Then send exactly one ready event, at most 1000 characters:
  ```
  hopper review-loop ready "Addressed X and Y. Disagreed on Z because <reason>."
  ```
  Rewrite the brief (`hopper brief set`), then end your turn. hopper sends the work back to the reviewer.

### If you are the `reviewer` agent

Re-read the current diff with `git diff`, `git status --short` (for new files) plus `git diff main...HEAD` before judging. The coder agent may have acted on prior feedback. Change nothing in the worktree.

Decide approve-or-feedback. There is no third option.

- **Blocking issues remain:** send focused feedback, at most 8000 characters, from a file outside the worktree. Only flag issues that should actually block merge; drop nits you would normally leave for a human PR comment.
  ```
  hopper review-loop feedback -f "$TMPDIR/feedback.md"
  ```
- **Code is ready for Ben's review:** approve, with a summary of at most 400 characters that he reads on his review card.
  ```
  hopper review-loop approve "Code looks good. <one-line summary>"
  ```

Then end your turn.

Bias toward approval on later rounds. If the coder agent addressed your prior concerns, approve even if you now notice minor issues. Raising the bar each round is how loops get stuck.

## Reopening an approved loop

If you are the coder agent and Ben asks for additional changes after approval, make them and end your turn: hopper sends the work back for review by itself, so there is no command to reopen the loop.

## Response style

Keep responses focused, brief, and concise. Disclaimers and caveats are brief, with most of the response on the main answer; when asked to explain something, give a high-level summary unless an in-depth one is specifically requested.
