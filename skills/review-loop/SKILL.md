---
name: review-loop
description: Answer a round of hopper's agent review, as the coder or the reviewer. Use when hopper sends the reviewer's feedback or asks for a re-review.
---

# The review loop

A reviewer agent reviews the coder's work in the same worktree, a round at a time, until it approves. hopper carries every message: the coder gets the reviewer's feedback, and when the coder's turn ends the reviewer is asked to look again. After the last allowed round, Ben decides whether to go on.

Every turn should move the work closer to approval. Do not send chatter.

## If you are the coder

Your message starts "The reviewer's feedback on round".

1. Apply the fixes you agree with. Where you disagree, leave the code alone and say why.
2. Run the tests and the linter for what you changed.
3. Say you are ready, with a note of what changed and why you left anything, at most 1000 characters:
   ```
   hopper review-loop ready "Renamed x to y and added the empty-list test. Kept the retry: the API is flaky under load."
   ```
4. Rewrite the brief (`hopper brief set`), with the goal and status written for Ben as if he has not read the ticket, in `- ` bullets (the `hopper` skill has the format), then end your turn. hopper sends the work back for re-review when it ends.

Do not commit or push: the `pr` skill does that after Ben approves.

If a fix changes the work on another ticket, tell its agent with `hopper comment ENG-124 "<text>"`. Use Linear only through `hopper ticket` and `hopper comment`, never a raw Linear CLI or API call.

## If you are the reviewer

Your message starts "The coder has answered your round".

1. Re-read the changes: `git status --short`, `git diff`, and new files in full. The coder may have acted on your feedback or explained why not.
2. Change nothing in the worktree. Read tickets only with `hopper ticket`, and do not post comments.
3. Give one verdict. There is no third option.
   - **Blocking issues remain:** write them to a file outside the worktree, at most 8000 characters, and send it. Flag only what should block the merge; drop the nits.
     ```
     hopper review-loop feedback -f "$TMPDIR/feedback.md"
     ```
   - **Ready for Ben:** approve, with a summary of at most 400 characters that he reads on his review card.
     ```
     hopper review-loop approve "Looks good: <one-line summary>"
     ```
4. End your turn.

Lean toward approval in later rounds. If the coder addressed your earlier concerns, approve even if you now notice smaller issues: raising the bar each round is how loops get stuck. hopper asks Ben after five rounds of feedback.

## Response style

Keep responses focused, brief and concise. Disclaimers and caveats are brief; when asked to explain something, give a high-level summary unless an in-depth one is asked for.
