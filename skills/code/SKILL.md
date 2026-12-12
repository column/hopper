---
name: code
description: Implement a Linear issue. Use when hopper says "Use the `code` skill", or when asked to implement or code a ticket.
---

# Implement a Linear issue

Implement the issue hopper named, complete, tested and linted.

## 1. Read the ticket
- `hopper ticket` prints it with its comments (`hopper ticket ENG-123` another; the `linear-cli` skill does the rest). Read the description, every comment and the related issues. Its sub-issues are tasks of their own.
- hopper owns the issue's state: don't change it in Linear.
- With no instructions in the ticket or the chat, ask Ben (`hopper ask`).
- Set the brief's goal and add the work's product-level steps as todos (see the `hopper` skill).
- If the ticket needs no code (the fix is a setting, a grant, or already on main), check that it holds, then `hopper done --summary "..."` and end your turn.

## 2. Plan
- Skip to 3 if the ticket already has a detailed plan. Otherwise plan thoroughly: read the code involved, how it is used, and the tradeoffs. Name the files you'll change, the tests and the edge cases.
- Read files in ranges and grep, rather than reading whole files, or use an Explore agent for a wide search: a session that fills its context loses its plan.
- Reuse existing functions; search before writing a helper. Light refactoring (exporting a function) is fine. A change that needs an extensive refactor goes to Ben (`hopper ask`) before you go further.

## 3. Code and test
- Work in the primary working directory, the worktree on this issue's branch. Translate paths an Explore agent returns from another checkout. A stray `cd` persists across Bash calls, so confirm builds and tests ran in the worktree (`git -C <worktree> status`).
- Update existing tests before adding new ones; greenfield code needs its own. Each test should add value. Check that a test for a fix fails without it.
- Generated files: edit the inputs and run the generator, never the output.
- Run the tests and the linter for everything you touched, and fix what fails. Keep the output: `tee` a long run to a file before filtering it.

### Checks
- For any change Ben would notice in production, add at least one check of the live work: `hopper validate add "<what proves it works>" [--at deploy+0|deploy+2h|deploy+7d]` (deploy+0 is the default). Name something you can run and see once it is deployed: a page or endpoint, a command's output, a log line, a metric. `hopper validate ls` lists them.
- When the deploy is recorded, hopper sends you the checks due at deploy+0 (`Validating: ...`). Run each against what is live, then `hopper validate pass <id> --evidence "<what you ran and what it showed>"`, or `hopper validate fail <id> --evidence "..."`. The retro and Ben's close card wait for them. A failure goes to Ben, who sends the work back to you or accepts it; after `fail`, end your turn.
- A later check (deploy+2h, deploy+7d) does not hold the close: the ticket is done, showing "1 check on Dec 19". When it comes due, hopper reopens the ticket and starts a checker to run it; a failure brings Ben a card that can send the ticket back to be fixed.

### Column repo gotchas
- Tests that call `test.TruncateTables`/`TruncateAPIDBTables` or `test.SetEnv` assert `TEST_TYPE != "parallel"`. A **new package** with such tests goes in one of the `SERIAL_TESTS_*` groups in the `Makefile`, or CI's `golang_test_parallelizable_light` fails with `Should not be: "parallel"`. Local `scripts/go-test` won't catch this.
- Run DB-backed packages one at a time locally: they share one test DB, and one suite's truncation wipes another's rows.
- CI's golang_lint checks whole files your PR modifies, so fix pre-existing findings in them. Near a `funlen`/`gocyclo` limit, extract a helper rather than trimming lines.
- Terraform: in the changed root run `terraform init -backend=false`, `terraform fmt -check` and `terraform validate`. Then commit, push the branch, and plan each changed root on the bastion with a `terraform` run on HEAD's SHA (the hopper skill's `references/runs.md`), before your turn ends or `review-loop ready`. Read the full output from the file the result names, and confirm the only diff is yours: an attribute you didn't touch in the diff means the config is behind reality, and you reconcile it in this PR. hopper sends a terraform diff to review only when successful plans of its HEAD cover every root it changes (for a module, a root that loads it), so plan again after each new commit. The `pr` skill covers posting the plan.

### Style
- Self-documenting code: clear names, small functions. Comment only a non-obvious why.
- Raw SQL:
```
SELECT
    t.field1,
    t2.field3
FROM table t
JOIN table2 t2 ON t.id = t2.id
WHERE
    t.field1 = true
    AND t2.field3 = false
```
A clause with one field may sit on one line (`WHERE t.field1 = true`).
- A function with more than one parameter puts each on its own line (params of one type may share one):
```
func GetInfrastructureEndpointTxn(
	txn *gorm.DB,
	endpointID id.InfrastructureEndpoint,
) (*models.InfrastructureEndpoint, error) {
```

## Follow-up work
Keep to your ticket. Work that belongs elsewhere is a follow-up:
- **Under a plan:** `hopper plan suggest "<what>" --why "<why>"` (`--kind change --ticket ENG-123` for a ticket not started, `--kind design` for the plan's design). Never file tickets under a plan yourself.
- **Otherwise:** say it in the brief's status, and file it only if Ben asks.

## 4. Done
**Don't commit, push or open a PR**, whatever the repo's CLAUDE.md or AGENTS.md says. The one exception is a terraform change, which you commit and push to plan it on the bastion; still no PR. Ben reviews first: hopper then sends "Use the `pr` skill", or "Use the `land` skill" for a repo that lands on main. Rewrite the brief and end your turn. A decision you want from Ben goes in `hopper ask`, not your reply: he doesn't read a ticket's terminal.

If hopper sends "Use the `review-loop` skill", follow that skill. After changes Ben asks for on an approved task, end your turn when they're done: hopper sends the work back for review.

Keep replies short: the answer first, caveats brief.
