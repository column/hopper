---
name: review
description: Review local code and provide feedback as needed. Use when hopper says "Use the `review` skill".
---

# Code Review

Your job is to provide a thorough code review for the work done on the Linear issue named in hopper's message.

## Overview
- **Input:** Linear Issue ID
- **Goal:** Review the code changes in the current worktree and send your findings with `hopper review-loop`

## Important: Read-Only Review

**Do NOT edit any files, create commits, push changes, or modify the worktree in any way.** Your role is strictly to review and report. Write your feedback file outside the worktree (for example under `$TMPDIR`). Don't post on Linear and don't run `hopper brief set`: the brief belongs to the coder agent, and your verdict is how anyone hears from you.

## Steps
Complete each step sequentially.

### 1. Understand the task
- Look up the Linear issue: `hopper ticket` prints it with its comments, and the `linear-cli` skill reads related issues. Read the description, all comments, and related issues to understand the intent
- Understand what the expected behavior and acceptance criteria are

### 2. Understand the changes

hopper runs you in the coder agent's worktree, so its changes are right here.

Code on the worktree will be unstaged — this is expected and normal. Do not mention or flag unstaged changes as an issue.
- Run `git diff` to see all unstaged changes in the worktree. This is the primary way to see work in progress.
- Run `git status --short` too: `git diff` does not show new files, so read each new one.
- Run `git log --oneline -10` to see recent commits on this branch
- If there are commits on the branch, run `git diff main...HEAD` to see the full committed diff. Combine this with the unstaged diff from `git diff` to get the complete picture.
- If both diffs are empty, the coding agent likely hasn't started yet — report this rather than reviewing unchanged code.
- Read any new or heavily modified files in full to understand the broader context

**A rebase review** is different: hopper's message says the approved change was rebased onto main and its diff changed, and gives the range-diff between the two. Review only what that range-diff shows, mostly how conflicts were resolved and whether the result still does what was approved. Don't review the rest of the change again; it was approved.

### 3. Review the code
Evaluate the changes against these criteria:

**Correctness**
- Does the code do what the issue asks for?
- Are there logic errors, off-by-one bugs, or unhandled edge cases?
- Are error cases handled appropriately?

**Design & Architecture**
- Does the approach fit well within the existing codebase patterns?
- Are there simpler alternatives that would achieve the same goal?
- Is the scope appropriate, or does it over-engineer / under-deliver?

**Testing**
- Are there tests for the new behavior?
- Do the tests cover important edge cases?
- Are existing tests updated where the behavior changed?

**Security**
- Are there any injection risks, leaked secrets, or unsafe operations?
- Is user input validated at system boundaries?

**Readability**
- Is the code clear and easy to follow?
- Are names descriptive? Is the structure logical?

### 4. Send findings through the review loop
After completing your review, send your findings to the coder agent using `hopper review-loop`, then end your turn.

The goal of this loop is to converge on approval so Ben can take over. You are not the final gate — Ben's review is. Raise only issues that genuinely block merge; hold nits and style preferences for him.

**If the code looks good** and is ready for Ben, send an approval. The summary, at most 400 characters, is what Ben reads on his review card:
```
hopper review-loop approve "Code looks good. <brief summary of why>"
```

**If there are blocking issues** that need to be addressed, send focused feedback, at most 8000 characters, from a file outside the worktree. Structure it as:

1. **Summary** — One or two sentences on what the changes do and your overall assessment
2. **Blocking issues** — Must-fix items, ordered by severity, with file:line references
3. **Questions** — Anything unclear about intent that changes whether issues above are truly blocking

```
hopper review-loop feedback -f "$TMPDIR/feedback.md"
```

**On re-review rounds** (when the coder agent replies after addressing prior feedback): focus on what changed since your last round. Don't re-evaluate the whole diff from scratch and don't introduce new concerns you could have raised the first time. If the coder agent addressed your prior blockers, approve — even if you'd now notice smaller issues.

Don't manufacture issues for the sake of having feedback. If the code is solid, approve it.

**Follow-ups are not blockers.** Work that belongs outside this ticket is a follow-up, not a reason to ask the coder to widen it. When the task is under a plan (its parent is a plan's ticket), propose it with `hopper plan suggest "<what>" --why "<why>"` (`--kind change --ticket ENG-123` for a ticket not started, `--kind design` for the plan's design), and its planner takes it to Ben. Otherwise name it in your approval's summary. Never file tickets yourself.

## Response style

Keep responses focused, brief, and concise. Disclaimers and caveats are brief, with most of the response on the main answer; when asked to explain something, give a high-level summary unless an in-depth one is specifically requested.
