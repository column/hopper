# One ticket path: deploys and checks

Every ticket goes **todo → coding → shipping → validating → done**. Shipping is
whatever the repo's config says. It ends with a deploy record. Checks due at the
deploy run before done. Later checks are timers that can reopen a done ticket.
This doc is for ENG-39408 §4 and its build tickets (last section). Where it and
a ticket differ, the doc wins.

## Steps (D-10)

A ticket's step is derived from its stage, its current attempt's deploy and its
checks. It is not stored. Plans and chats have no step.

| Step | When (the first row that matches) |
|---|---|
| todo | `queued` |
| coding | `coding`, `review` (the agent review and Ben's look at the diff) |
| validating | `checking` (T-6); or a check is `running` or `failed` (T-5); or the current attempt has a deploy and a deploy+0 check is still `waiting` |
| shipping | `pr`, `rollout`, `landing`, `landed` with no deploy for the current attempt |
| done | the current attempt has a deploy; or `closed` |

**T-1. Close waits for the deploy and the deploy+0 checks; the retro comes after
validating.** Today the retro and close card come at the merge or the land. They
move to the end of validating, so a closed ticket is a validated one and the
retro can see the check results. One function, `afterDeploy`, replaces the
three `closeAfterRetro` call sites (land.go, pr.go and ready.go). If deploy+0
checks are unresolved, it does nothing; each pass or Accept calls it again.
Otherwise it goes to the retro and the close card. *Not taken:* closing at the
merge as now and validating a closed task. That needs a session and worktree on
a closed task, which T-6 keeps for the rare later check.

**T-1a. A plan counts a child as ended only when its step is done.** The plan's
`settled` (plan_task.go) reads the step. A landed or merged stage alone no
longer counts, and neither does Linear calling a ticket hopper tracks
completed. Linear's state still decides for tickets hopper doesn't track.

## The deploy record

**T-2. A `deploy` table, one row per deploy, with a `deploy.recorded` event in
the same transaction.** Its columns are `id`, `task_id`, `attempt`, `repo`,
`kind`, `sha` (the commit that went live, as its source names it), `ref` (the
comment, run or PR URL that says so), `at` and `note`. Recording a deploy calls
`ResolveTimers(task, "deploy", at)`, which dates only undated timers. *Not
taken:* a `deployed_sha` beside `deployed_at` on the task. That keeps only the
last deploy, and checks need to know which deploy they count from.

**T-2a. Attempts.** The task gets `ship_attempt`, which starts at 1. One
function, `reopenShipped`, adds 1. It is today's `reopenLanded` (ready.go)
widened: it runs for a task that is `landed` or has a deploy for the current
attempt, and it clears the landed markers as now. All three `hopper ready`
paths call it: `coding`, `review` and `ben`, the last two going straight to
review. Send back (T-5) calls it too. "Has a deploy" always means a
deploy row of the current attempt. A deploy from an earlier attempt satisfies
nothing. A check added while the current attempt has no deploy is undated and
binds to the next deploy. One added after that deploy is dated from it. Timers
already dated keep their anchor.

**T-2b. Upgrade.** `task.deployed_at` stays and is no longer read. Once, on its
first start, the deploys build backfills attempt-1 rows (note `backfilled`)
without calling `afterDeploy`, because those tasks already have their close
cards. It backfills two cases. An open task with `deployed_at` gets a row of
kind `deploy`, with its `landed_sha` and `deployed_at`. An open task that is
`landed` in a repo with no deploy command, or `pr` with its PR merged, gets
kind `land` or `merge`, with the time it entered that stage. It runs in Go,
not SQL, because it reads the repos' config.

Who writes it (D-11: terraform or app is read from the PR's files):

| Repo kind | Shipping | Deploy written by | kind | sha |
|---|---|---|---|---|
| hopper (`land: main` + `deploy_command`) | land, then deploy | `hopper deployed` | `deploy` | landed SHA |
| `land: main`, no deploy command | land | `hopper landed` | `land` | landed SHA |
| PR repo, nothing to roll out | PR, merge | the PR look that sees the merge | `merge` | merge commit |
| column app code (`prod_deploy_comment: true`) | PR, merge, prod-live deploy | the deploy watcher (T-3) | `release` | the comment's commit |
| column terraform (PR changes `terraform/`) | PR, merge, apply | the coder's `hopper done` from `rollout` | `rollout` | merge commit |
| internal apps (PR repo + `deploy_command`) | PR, merge, deploy | the coder's `hopper done` from `rollout` | `rollout` | merge commit |

The merge's SHA and time come from GitHub (`mergeCommit`, `mergedAt`), and the
deploys build adds the merge commit to `pr.Status`. A PR repo with a
`deploy_command` goes to `rollout` at the merge, the same way terraform does,
and the message names the command. *Not taken:* recording terraform from the
apply run's result. A PR can change several roots, each applied by its own run,
and only the coder knows when all of them are applied.

**T-3. Column: the deploy bot's prod-live comment on the ticket is the deploy.**
Here is what column does today. `columnctl releases deploy-services` dispatches
`deploy-services.yml`. Its `tag-release` job tags the deployed commit
`release-YYYY-MM-DD-HH-MM-SS` for prod in *both* modes. Sandbox is tagged too,
and its run can finish before the live one, so a tag is not a prod-live signal.
After a prod-live run, `post-linear-updates` posts on every ticket whose PR's
head branch names it (`findLinearTicketsInRange`). That comment says
`**Deployed to production live**`, lists the services deployed and failed, and
gives `**Commit:**` with the full SHA in its link, the PRs and `**Time:**`. It
skips a ticket when none of its services succeeded. hopper's branches name the
ticket, so its PRs match.

A repo key, `prod_deploy_comment: true` (column only), turns on the watcher.
For each task of the repo that is merged with no deploy for the current
attempt, every 5 minutes it reads the ticket's comments since the merge and
keeps the deploy bot's comments (`botActor`). Each kind has its own rule, from
the bot's renderer (`render_comment`). Ancestry means
`git merge-base --is-ancestor <merge> <commit>`, run after a fetch.
- **Deploy:** starts `**Deployed to production live**`, lists the task's PR
  under `**PRs:**`, and its `**Commit:**` contains the merge. Its
  `**Services deployed:**` become deployed, its `**Services failed:**` failed,
  and its `**Services with unknown status:**` unknown. A deploy comment whose
  commit doesn't contain the merge credits nothing.
- **Rollback:** starts `:warning: **Rolled back in production live**`. The bot
  posts it only on tickets it matched, so it doesn't need the task's PR under
  `**PRs being rolled back:**`. Its `**Services deployed:**` are the services
  rolled back. If its `**Rolling back to:**` commit does not contain the merge,
  each of those services becomes rolled back, because the change is gone from
  them. If it does contain the merge, they become deployed, since the change is
  still in what they run. Its failed and unknown services become failed and
  unknown, as for a deploy.

Taking the comments oldest first, it keeps each service's latest outcome:
deployed, failed, unknown or rolled back.

**T-3a. Shipping ends only on a full deploy.** That means every service any of
those comments names has a latest outcome of deployed. One deployed and one
failed is not a deploy. Neither is an unknown or a rolled-back service. When a
later comment completes the set (a redeploy of the failed service), the deploy
is recorded. Its `sha` is that comment's commit, `ref` is its URL, `at` is its
creation time, and `note` lists the comments that made it up. Until then, the
partial picture shows on the task's shipping line ("prod-live: api deployed,
worker failed") and goes on the fallback card. The Linear read and the git
calls run before the transaction that records the deploy. *Known gap:* the
bot's services for a ticket are those of the PRs it matched, so a service the
change affects that this deploy didn't include is invisible here. The deploy+0
check is what catches it.

*Fallback:* after 3 days without a full deploy, Ben gets a card that auto mode
doesn't answer. It shows any partial outcomes, with **Keep waiting** (asks
again in 3 days) or **Record the merge as the deploy** (kind `merge`, note `no
full prod-live comment`). A repo without the
key records the merge at once. *Not taken:* the `release-*` tag. Sandbox sets
it, it has no deploy time, and it says nothing about which services went out.
*Not taken:* GitHub's Deployments API, which refuses the box's token; column has
no GitHub Releases either. *Risk:* the watcher parses the bot's markdown. A
format change shows up as tickets falling to the 3-day card, not as false
deploys, because every field must match.

## Checks

**T-4. A check is a timer of kind `check` plus a row in a `checks` table.** The
Go package is `internal/checks`, so it doesn't clash with `internal/validate`.

- CLI: `hopper validate add "<what proves it>" [--at deploy+0|deploy+2h|deploy+7d]`
  (deploy+0 is the default; only `deploy+<duration>` is accepted),
  `hopper validate pass|fail <id> --evidence "..."` and `hopper validate ls`.
  The code skill says to add at least one check for any change Ben would notice
  in production.
- Storage: the timer has `after_event = deploy` and `after_offset`, or a due
  time per T-2a. Its payload is `{check_id}`. The row holds `id`, `task_id`,
  `timer_id`, `what`, `offset`, `state`, `evidence`, `deploy_id` and
  `decided_at`, and each change writes a `check.*` event. The states are
  `waiting`, `running`, `failed` (Ben's card is open), and the resolved ones:
  `passed`, `accepted`, `sent_back` and `cancelled`. *Not taken:* putting the
  result in the timer's payload. "Unresolved checks of this task" has to be a
  cheap read.
- A pending `check` timer never holds the task (`startQueue`, `held()`, the
  end-of-turn review card, `taskView` or its GitHub-error override), and a test
  says so (sg-6).

**Validating.** When a check fires on an open task, its row becomes `running`
and the coder gets one message listing every running check. Messages are keyed
by task and deploy, so checks due together arrive together. The coder reports
each with `pass` or `fail`.

**T-5. A failed check stays unresolved until Ben answers its card.** A `fail`
sets the row to `failed` and raises a card with the check, its evidence and
the deploy. Auto mode never answers it, and the ticket stays validating.
- **Send back:** the row becomes `sent_back`, `reopenShipped` adds an attempt,
  and a new `waiting` check with the same text and offset is made, undated,
  for that attempt (T-2a). An open task with a live coder goes to `coding`
  with the evidence. A `checking` task has only a scratch worktree, or none,
  so it goes to `queued` with the evidence for its kickoff. The ordinary start
  then makes its branch and worktree and moves Linear to In Progress.
- **Accept:** the row becomes `accepted`. On an open task this calls
  `afterDeploy`. On a `checking` task (T-6) it counts as a pass.

*Not taken:* sending a failure straight back to the coder. Ben's v3 doc keeps
failed checks as cards that stay (§2), because a failure in production is his
call.

## Later checks and reopening

A check at deploy+N with N > 0 doesn't hold the close. The ticket is done, and
its row and page say "1 check on Dec 19", from the `waiting` checks' due times.

**T-6. A later check that fires on a closed task moves the task to a new stage,
`checking`, and the start path gives it a coder.** The fire's transaction moves
the task from `closed` to `checking`, clears `closed_at`, marks the check
`running` and queues its message, all in one write. `checking` is durable, so
a restart picks it up. `startQueue` treats a `checking` task with a `running`
check and no live coder the way it treats a `queued` one, but outside the
concurrency cap,
because checks are short and rare. It starts it through `startChecking`, which
reuses `start`'s worktree, `ClaimTask` and `startSession`. The worktree is
made at `origin/main` on a scratch branch. `startChecking` skips the kickoff
message, because the check message is the first one, and skips
`ticketStarted`, so Linear doesn't move. When every running or failed check is
resolved, the task closes quietly through `closeTask` with no Linear move, no
comment, no retro and no card. On Send back it goes `checking` → `queued`
(T-5).
*Not taken:* a new task, or a follow-up ticket, per later check. The ticket
would show done while its check fails, and the evidence would sit on a ticket
Ben never opened. *Not taken:* reusing `queued`. That would send the kickoff,
move Linear, and wait behind the cap.

**T-7. A plan doesn't wait for its tickets' later checks.** The plan reaches
its retro when every ticket's step is done (T-1a). The retro and the plan's
page list the `waiting` later checks ("2 checks pending, last on Jan 2"). A
later check that reopens a ticket makes that ticket validating, and a failure
brings Ben its card. *Not taken:* holding the plan open, since a deploy+30d
check would hold it a month.

## What crosses the network, and racing a close

A timer handler runs inside the transaction that marks the timer fired, so
nothing slow can run in it. A kind that has to call out follows ENG-39420's
pattern (timers.go, later.go). The slow call goes in a `prepare` step outside
the transaction. `ticketTimerMu` is held from re-reading the timer (still
pending and due) until it is marked fired. Every cancel or reschedule of that
kind takes the same lock and checks the timers it read before its slow call
(`wakeWon`).

**T-8. The check timer's firing only writes, so the kind needs no `prepare`
and no lock.**

| Step | Network or subprocess | Where it runs |
|---|---|---|
| Check fires; `closed` → `checking` | none | timer handler, in the transaction |
| Worktree and coder for `checking` | git, tmux | `startChecking`, from `startQueue` |
| Deploy watcher (T-3) | Linear comments, `git fetch`, `merge-base` | its poll first, then one transaction that records the deploy and resolves timers |
| Merge commit and merge time | GitHub | the PR look's read, before its transaction, as now |
| Send back: Linear to In Progress | Linear | the card's answer, read before the write, like other state moves |
| Validate pass, fail or accept; deploy recorded | none | one transaction each |

**T-9. Close and a firing check: whichever commits first wins, and the other
sees it.** `closeTask` stops sessions and removes the worktree before its last
transaction (close.go), and the race sits in that gap.
- The fire handler re-reads the task in its transaction. If the task is open
  but has no live main session, because the close already stopped it (or a
  crash did), the handler returns `errNotDue`. The timer stays pending, and the
  next poll sees the task either closed (T-6 reopens it) or with a coder
  again.
- If the fire committed first, with a live coder, and the close stopped that
  coder afterwards, the close's last transaction re-arms every `running` check.
  Its row goes back to `waiting` with a new timer due now, and the next poll
  reopens the task through T-6. This covers the quiet close after a pass too,
  when a second check comes due during it.
- If a check was reported `failed` after the close began, the automatic or
  quiet close's last transaction does not close the task. It commits it as
  `checking` with `closed_at` cleared. Its sessions are already stopped and its
  worktree gone, and `checking` with no `running` check starts no coder. It
  leaves the failed check's card open: that card is skipped by the sweep that
  cancels the task's other open requests. Either answer then works from
  `checking` (T-5): Accept closes quietly, and Send back queues the task.
- Closing by hand is Ben ending the ticket: its last transaction cancels every
  `waiting`, `running` or `failed` check, and closes `failed` checks' cards.

*Not taken:* a lock shared by the close and the timer loop. The close holds it
across stopping tmux and removing a worktree, which would stall every timer.

## What each ticket builds

- **deploys (ENG-39422):** the `deploy` table and event, `ship_attempt`
  and `reopenShipped` on all three ready paths (T-2a), the backfill (T-2b), and every row of the T-2 table except the
  watcher. Until T-3 lands, column records its merge. Also `ResolveTimers` on
  each deploy, `afterDeploy` (T-1; with no checks yet it goes straight to the
  retro and close), the merge commit on `pr.Status`, `TaskView.Step`, the
  plan's counts by step, and `settled` by step (T-1a).
- **checks-now (ENG-39423):** `internal/checks`, the `check` timer kind, the
  `checks` table, `hopper validate`, validating and its message, the failed-check
  card with Send back and Accept (T-5), close waiting for deploy+0 checks, and
  T-9's fire rule and close-by-hand cancel.
- **checks-later (ENG-39424):** the due line, the `checking` stage and
  `startChecking` (T-6), the quiet close, Send back from `checking` to
  `queued`, and T-9's re-arm and failed-during-close rule. Also the plan's
  pending-checks line (T-7).
- **New: column deploys.** `prod_deploy_comment` and the watcher, with
  full-deploy tracking per service (T-3a), the partial line, and the 3-day
  card (T-3). It comes after deploys and can run beside the checks
  tickets.
