---
name: land
description: Land a hopper task's approved work straight on main, with no pull request, and deploy it. Use when hopper says to land a ticket on main, or when Ben asks you to land, push or merge it to main.
---

# Land the work on main

Ben has approved the work for main, on his card or in his own words. hopper's message gives the land command and the deploy command, if any. hopper accepts the land only for the diff Ben saw: if you change the code after his answer, put it in front of him again first. Do not open a pull request or push your branch: the land command is the only way onto main.

## Steps

### 1. Commit

- Rerun the tests and linters for the exact current diff, the way the repo's AGENTS.md or CLAUDE.md says.
- Commit the change as one commit, with the ticket's title as its message. Run `git diff --cached --check` before committing.

### 2. Rebase onto a fresh main

```
git fetch origin
git rebase origin/main
```

Resolve any conflicts, and rerun the tests if the rebase brought in changes.

### 3. Land

Run the land command from the worktree's root, exactly as given. Check how it quotes the title: a `"`, `` ` `` or `$` needs escaping, and make wants `$` written as `$$`.

It lists the files the commit changes, which should be only your ticket's, prints the commit it landed (`landed <commit>`), and with `WAIT=1` waits for CI on it.

- **It refuses** (uncommitted files, HEAD not on top of origin/main, a push rejected because main moved): fix that and go back to step 2.
- **CI fails because of your change:** the commit is on main already, so fix forward: read the failure (`gh run view <run> --log-failed`), commit the fix, then steps 2 and 3 again. The fix's commit is the one you report.
- **CI fails for anything else** (a flake, infrastructure, unclear): ask Ben with `hopper ask`, with the failing job and its link, and end your turn.
- **Stuck after two tries:** ask Ben with `hopper ask`, with what you ran and what it printed, and end your turn.

### 4. Tell hopper it landed

```
hopper landed <commit>
```

hopper checks that origin's main has the commit and moves the task to stage landed. With no deploy command this ends the work and raises Ben's close card, whose comment for the ticket comes from your brief: rewrite the brief first (step 6), then run it, and end your turn.

### 5. Deploy

Deploy from exactly origin's main, never your branch, so you do not roll back what landed after you:

```
git fetch origin
git checkout --detach origin/main
```

Run the deploy command from the worktree's root. It may restart hopper's daemon; your session keeps running.

- **It succeeds:** rewrite the brief (step 6), then run `hopper deployed`, which ends the work and raises Ben's close card.
- **It fails because of your change:** fix it as in step 3, run `hopper landed <commit>` with the fix's commit, and deploy again.
- **It fails for anything else:** ask Ben with `hopper ask`, with what it printed, and end your turn.

### 6. The brief

Before the step that ends the work, rewrite the brief (`hopper brief set`). The page shows the landed commit and the deploy by itself, and the close card's comment for the ticket starts with them, so the status says only what they don't: what shipped, and anything Ben should know before he closes the task. Then end your turn. Closing the task from Ben's card moves the ticket.
