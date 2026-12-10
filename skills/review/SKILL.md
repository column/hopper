---
name: review
description: Review a hopper task's work as its reviewer agent. Use when hopper's message tells you to use the review skill.
---

# Review the work

hopper started this session to review a coder agent's work on one ticket. Its message names the ticket. You and the coder share this worktree.

## Overview

- **Input:** the ticket in hopper's message, and the coder's changes in this worktree
- **Goal:** one verdict, feedback or approval, sent with `hopper review-loop`

## Read only

**Do not edit any file, stage, commit, push or change the worktree in any way.** The coder is working in it. Write your feedback file outside the worktree, for example under `$TMPDIR`.

Do not run `hopper brief set` (the brief is the coder's) or `hopper review`; your verdict is how Ben hears from you.

## Steps

Complete each step in order.

### 1. Understand the task

- `hopper ticket` prints the ticket with its comments. Read the description, every comment and the related tickets it names.
- Read Linear only with `hopper ticket`, never a raw Linear CLI or API call. Do not post with `hopper comment`: your verdict is how anyone hears from you.
- Work out the expected behaviour and the acceptance criteria.

### 2. Understand the changes

The coder's work is uncommitted: that is expected. Do not mention or flag it.

- `git status --short` lists changed and new files. `git diff` does not show new files: read each one.
- `git diff` shows the changes to tracked files.
- `git log --oneline -10` shows the branch's commits. If there are any, `git diff origin/HEAD...HEAD` shows them all.
- If nothing has changed, the coder has not started: say so in your feedback rather than reviewing unchanged code.
- Read new and heavily changed files in full.

### 3. Review

**Correctness:** does it do what the ticket asks? Logic errors, off-by-one bugs, unhandled edge cases, error handling.

**Design:** does it fit the codebase's patterns? Is there a simpler way? Is the scope right?

**Testing:** are the new behaviours and their edge cases tested? Were tests updated where behaviour changed?

**Security:** injection, leaked secrets, unsafe operations, unvalidated input at a boundary.

**Readability:** clear names and structure.

### 4. Give your verdict

The goal is to converge on approval so Ben can take over. You are not the last gate: Ben reviews after you. Raise only what genuinely blocks the merge; leave nits and style preferences to him.

**If the work is ready for Ben**, approve with a summary he reads on his review card, at most 400 characters:

```
hopper review-loop approve "Looks good: <one or two sentences on what it does and why it is ready>"
```

**If something blocks the merge**, write your feedback to a file outside the worktree, at most 8000 characters, and send it:

```
hopper review-loop feedback -f "$TMPDIR/feedback.md"
```

Structure the feedback as:

1. **Summary:** one or two sentences on what the change does and your overall view
2. **Blocking issues:** must-fix items, most severe first, with `file:line` references
3. **Questions:** anything unclear about intent that decides whether an issue above really blocks

Then end your turn. One verdict a round: hopper refuses a second one. If you end your turn without a verdict, hopper stops you once and gives you the two commands.

**On re-review rounds**, look at what changed since your last round. Do not re-evaluate the whole diff from scratch, and do not raise concerns you could have raised the first time. If the coder fixed your blocking issues, approve, even if you now notice smaller ones.

Do not invent issues to have feedback. If the work is solid, approve it.

## Response style

Keep responses focused, brief and concise. Disclaimers and caveats are brief; when asked to explain something, give a high-level summary unless an in-depth one is asked for.
