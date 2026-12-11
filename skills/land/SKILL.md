---
name: land
description: Land approved work for a Linear issue straight on main, with no pull request, and deploy it. Use when hopper says "Use the `land` skill", or when Ben asks you to land it on main.
---

# Land on Main

Land the approved work for the Linear issue named in hopper's message, then deploy it.

## Overview
- **Input:** Linear Issue ID, and the land and deploy commands in hopper's message (`Land command: ...`, then `Deploy command: ...` or `No deploy command.`)
- **Goal:** The work on origin's main as one commit, deployed, and hopper told

Ben approved this diff, on his card or in his own words. hopper accepts the land only for the diff he saw: if you change the code after his approval, put it in front of him again first. **Do not open a pull request or push your branch**: the land command is the only way onto main.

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

### 3. Land
- Run the land command from the worktree's root, exactly as given. Check how it quotes the title first: a `"`, `` ` `` or `$` needs escaping, and make wants `$` written as `$$`.
- It lists the files the commit changes, which should be only your ticket's, and prints the commit it landed (`landed <commit>`).
- **If it refuses** (uncommitted files, HEAD not on top of origin/main, a push rejected because main moved): fix that and go back to step 2.
- **If something you landed breaks:** it is on main already, so fix forward: commit the fix, then steps 2 and 3 again. The fix's commit is the one you report.
- **If you're stuck after two tries:** ask Ben with `hopper ask`, with what you ran and what it printed, and end your turn.

### 4. Tell hopper it landed
```
hopper landed <commit>
```
- hopper checks that origin's main has the commit and moves the task to stage landed.
- **With no deploy command**, this ends the work: rewrite the brief first (step 6), then run it, and end your turn. hopper then asks you for a retro, and raises Ben's close card after it, with a comment for the ticket from your brief.

### 5. Deploy
- Deploy from exactly origin's main, never your branch, so you don't roll back what landed after you:
  ```
  git fetch origin
  git checkout --detach origin/main
  ```
- Run the deploy command from the worktree's root. It may restart hopper's daemon; your session keeps running.
- **If it succeeds:** rewrite the brief (step 6), then run `hopper deployed`, which ends the work. hopper then asks you for a retro, and raises Ben's close card after it.
- **If it fails because of your change:** fix forward as in step 3, run `hopper landed <commit>` with the fix's commit, and deploy again.
- **If it fails for anything else:** ask Ben with `hopper ask`, with what it printed, and end your turn.

### 6. All done
Before the step that ends the work, rewrite the brief (`hopper brief set`). hopper's page shows the landed commit and the deploy by itself, and the close card's comment for the ticket starts with them, so the status says only what they don't: what shipped, and anything Ben should know before he closes the task. Then end your turn. Closing the task from Ben's card moves the ticket; don't do anything else.

## Response style

Keep responses focused, brief, and concise. Disclaimers and caveats are brief, with most of the response on the main answer; when asked to explain something, give a high-level summary unless an in-depth one is specifically requested.
