---
name: land
description: Land approved work for a Linear issue straight on main, with no pull request, and deploy it. Use when hopper says "Use the `land` skill", or when Ben asks you to land it on main.
---

# Land on Main

Land the approved work for the Linear issue named in hopper's message, then deploy it.

## Overview
- **Input:** Linear Issue ID, and the land and deploy commands in hopper's message (`Land command: ...`, then `Deploy command: ...` or `No deploy command.`)
- **Goal:** The work on origin's main as one commit, deployed, and hopper told

This diff was approved, by Ben on his card or in his own words, or by the reviewer agent. hopper accepts the land only for the change that was approved: if you change the code after the approval, put it in front of Ben again first. **Do not open a pull request or push your branch**: the land command is the only way onto main, and only after `hopper land check` says to land.

## Steps
Complete each step sequentially.

### 1. Commit changes
- Re-run the tests and linters relevant to the exact current diff, the way the repo's AGENTS.md or CLAUDE.md says. Do not rely on earlier verification.
- Stage and commit your changes with one commit, with the ticket's title as the message.
- After staging and before committing, run `git diff --cached --check`; fix any whitespace or patch errors before committing.

### 2. Rebase onto a fresh main
```
git fetch origin
git rebase origin/main
```
- Resolve any conflicts, and re-run the tests if the rebase brought in changes.

### 3. Check the rebased change
```
hopper land check
```
- hopper compares the change your committed HEAD now carries with the one that was approved. A rebase that replayed your work cleanly, even if it moved the lines around it, passes: go on to step 4.
- **If it refuses because the rebase changed your work** (a resolved conflict, usually), hopper has sent what changed to the reviewer agent, or to Ben. **Do not run the land command, push or deploy.** Rewrite the brief to say the rebase is being reviewed, and end your turn. hopper sends you this skill again once the change is approved, or the reviewer's feedback through the review loop.
- If it refuses for anything else (uncommitted files, nothing to land), fix that and run it again.

### 4. Land
- Run the land command from the worktree's root, exactly as given. Check how it quotes the title first: a `"`, `` ` `` or `$` needs escaping, and make wants `$` written as `$$`.
- It lists the files the commit changes, which should be only your ticket's, and prints the commit it landed (`landed <commit>`).
- **If it refuses** (uncommitted files, HEAD not on top of origin/main, a push rejected because main moved): fix that and go back to step 2. A rebase onto a main that moved needs `hopper land check` again.
- **If something you landed breaks:** it is on main already, so fix forward, but the fix is a new change, deployed or not. Commit it on top of what landed, run `hopper ready ben --summary "<what broke and what the fix does>"` (or `hopper ready review` for the agent review first), and end your turn. `hopper land check`, the land command and `hopper landed` all refuse a fix in stage landed until it is approved. Ben approving it sends you this skill again, and the fix lands from step 1 like any approved change. Never unset `HOPPER_SESSION` to get past the land command's check.
- **If you're stuck after two tries:** ask Ben with `hopper ask`, with what you ran and what it printed, and end your turn.

### 5. Tell hopper it landed
```
hopper landed <commit>
```
- hopper checks that origin's main has the commit and moves the task to stage landed.
- **If it refuses and says not to deploy** (the commit is not the approved change, or its rebase is still in review), the reviewer agent has it. It is on main already, but **do not deploy it**, and don't ask Ben to record it: end your turn. hopper tells you what to do once it is approved.
- **With no deploy command**, this ends the shipping: rewrite the brief first (step 7), then run it, and end your turn. hopper then sends you the ticket's checks due at deploy+0 (step 8), then asks you for a retro, and raises Ben's close card after it, with a comment for the ticket from your brief.

### 6. Deploy
- Deploy only after `hopper landed` accepted the commit. Never deploy work hopper refused.
- Deploy from exactly origin's main, never your branch, so you don't roll back what landed after you:
  ```
  git fetch origin
  git checkout --detach origin/main
  ```
- Run the deploy command from the worktree's root. It may restart hopper's daemon; your session keeps running.
- **If it succeeds:** rewrite the brief (step 7), then run `hopper deployed`, which ends the shipping. hopper then sends you the ticket's checks due at deploy+0 (step 8), then asks you for a retro, and raises Ben's close card after it.
- **If it fails because of your change:** fix forward as in step 4: the fix goes to Ben with `hopper ready ben` before it lands. Don't run `hopper deployed` for the broken land.
- **If it fails for anything else:** ask Ben with `hopper ask`, with what it printed, and end your turn.

### 7. All done
Before the step that ends the shipping, rewrite the brief (`hopper brief set`). hopper's page shows the landed commit and the deploy by itself, and the close card's comment for the ticket starts with them, so the status says only what they don't: what shipped, and anything Ben should know before he closes the task. Then end your turn. Closing the task from Ben's card moves the ticket; don't do anything else.

### 8. Validate
- With checks due at deploy+0 (`hopper validate ls`), hopper sends them to you once the deploy is recorded (`Validating: ...`). Run each against what is live, not your worktree, then report it: `hopper validate pass <id> --evidence "<what you ran and what it showed>"`, or `hopper validate fail <id> --evidence "..."`.
- Once every one has passed, hopper asks you for the retro. A failure goes to Ben, who sends the work back to you (it comes back in coding, and the fix ships as a new land and deploy) or accepts it. After `fail`, end your turn.
- With no checks yet and a change Ben would notice in production, add one before you run `hopper landed` or `hopper deployed`: `hopper validate add "<what proves it>"`.

## Response style

Keep responses focused, brief, and concise. Disclaimers and caveats are brief, with most of the response on the main answer; when asked to explain something, give a high-level summary unless an in-depth one is specifically requested.
