---
name: code
description: Implement a Linear issue. Use when hopper says "Use the `code` skill", or when asked to implement or code a ticket.
---

# Implement Linear Issue

Implement the Linear issue named in hopper's message.

## Overview
- **Input:** Linear Issue ID
- **Goal:** Implement a complete, tested, linted solution

## Steps
Complete each step sequentially.

### 1. Identify the task
- Look up the Linear Issue: `hopper ticket` prints it with its comments, `hopper ticket ENG-123` prints another, and the `linear-cli` skill does the rest. Read the description, all comments, and look at all related issues (parent, sub-issues, related, etc)
- We'll be implementing the issue hopper named. Its sub-issues are tasks of their own in hopper
- hopper owns the issue's state: don't change it in Linear
- If there are no instructions, check if any were provided in chat
- If you can't find any instructions for the issue, ask Ben (`hopper ask`)
- Set the brief's goal (`hopper brief set --goal ...`) and add the work's product-level steps as todos (`hopper todo add`, see the `hopper` skill)

### 2. Make a plan
- If the issue already has a detailed plan, skip to step 4 (Code)
- Otherwise, develop a concrete plan for how you'll implement the feature
- **Planning is the most important step. Be very thorough.**
- Planning typically includes understanding full context for the issue by reading related files, understanding how functions are used, considering tradeoffs, etc.
- Prefer using existing functions and libraries. Search the codebase before writing new helpers
- Extensive refactors should be avoided. If this change requires an extensive refactor, **tell Ben (`hopper ask`) and stop planning**. He'll probably want to do the refactoring in a separate issue
- Your plan should include specific files you'll change, tests that need to be updated and/or created, edge cases (if any), etc.
- When appropriate, compare multiple possibilities and think through the tradeoffs

### 3. Test guidelines
- Most code should have unit test coverage
- Before adding new unit tests, see if you can update existing tests for the new behavior
- If necessary, create new tests. Avoid test bloat. Greenfield code almost always requires new tests, though.
- Ask yourself: Does this test add value? Or is it fluff/slop/testing something that another test covers.
- If a change affects checked-in generated files, do not edit those files directly. Edit the source inputs, run the generator, and verify the generated output matches the source change.
- Do not add tests that only assert generated code output unless there is no meaningful behavioral coverage; prefer running the generator, inspecting the generated diff, and covering downstream behavior.
- Tests that call `test.TruncateTables`/`TruncateAPIDBTables` (typical for store/service suites that truncate in `SetupTest`) or `test.SetEnv` assert `TEST_TYPE != "parallel"`, so they can't run in CI's parallel bucket. If you add a **new package** with such tests, register it in one of the `SERIAL_TESTS_*` groups in the `Makefile` (next to its siblings), or CI's `golang_test_parallelizable_light` fails with `Should not be: "parallel"`. Read-only or fully row-isolated DB tests that never truncate or SetEnv can stay in the parallel bucket. Local `scripts/go-test` doesn't set `TEST_TYPE=parallel`, so it won't catch this — verify by inspection.
- Run DB-backed packages one at a time locally. Several at once (or concurrent `scripts/go-test` invocations) share one local test DB, where one suite's `SetupTest` truncation can wipe another's rows — producing misleading `record not found` / wrong-count failures that aren't real regressions.

### 4. Code
- Write the code based on the latest version of the plan
- Run all tests relevant to your change, including existing tests and new tests you wrote.
- Run the linter for all changed files
- CI's golang_lint analyzes entire files your PR modifies, not just changed lines — so it surfaces pre-existing issues in any file you touch. Fix lint findings in files you modify even if you didn't introduce them; do not assume new-from-rev filtering.
- When a function you touch is already near a `funlen`/`gocyclo` limit, prefer a structural fix (extract a helper) over shaving comments or blank lines to fit — cosmetic line-count trims pass local lint but silently regress in CI when a later gofmt or edit re-adds a line.
- For Terraform-only changes, the test/lint equivalent is: in the changed Terraform root, run `terraform init -backend=false` (installs modules/providers without backend or AWS access), then `terraform fmt -check` and `terraform validate`. When credentials and backend access are available, also run the untargeted `terraform plan` now instead of deferring it to the PR phase, and confirm the only diff is the change you intended. `fmt` and `validate` cannot see drift between config and live infrastructure, and provider diff-suppression rules can mask a stale attribute that your change then unmasks into a failing apply — an attribute you did not touch appearing in the diff means the config is behind reality, and you must reconcile it in the same PR. The `pr` skill still covers posting the plan.
- If any tests fail or the linter fails, fix the issues
- Work in the primary working directory (the worktree checked out to this issue's branch). Edits, builds, and tests must all land there. If a search/Explore agent returns absolute paths under a different checkout (an additional working directory), translate them into the primary worktree before editing — do not edit the sibling checkout.
- A `cd` persists across Bash calls, so a stray `cd` can silently run builds/tests in the wrong checkout. Before trusting a green build/test, confirm it ran in the worktree (e.g. the `GOCACHE`/path in the command output points at the worktree). `git -C <worktree> status` should show your changes.

#### Coding guidelines
- Write self-documenting code wherever possible: clear names, small focused functions, and structure that makes the intent obvious. Reach for a better name or an extracted helper before a comment.
- Only add a comment when the code can't explain itself, e.g. a non-obvious why, a workaround, or an external constraint. Don't comment what the code already says.
- Raw SQL queries should be formatted like this
```
SELECT
    t.field1,
    t.field2,
    t2.field3
FROM table t
JOIN table2 t2 ON t.id = t2.id
WHERE
    t.field1 = true
    AND t2.field3 = false
```
If a clause only has one field it's okay to include on a single line, like
```
WHERE t.field1 = true
```

If a function has more than one parameter, format it like this with each param on a newline. Params of the same type may be on one line.
```
func GetInfrastructureEndpointTxn(
	txn *gorm.DB,
	endpointID id.InfrastructureEndpoint,
) (*models.InfrastructureEndpoint, error) {
	endpoint := &models.InfrastructureEndpoint{}
	err := txn.Where("infrastructure_endpoint_id = ? AND removed_at IS NULL", endpointID).Take(endpoint).Error
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return endpoint, nil
}
```

Before adding a new helper function, look around the codebase to make sure it doesn't already exist somewhere else that could easily be reused without major refactoring. Light refactoring (i.e. exporting a function) is acceptable.

### Follow-up work
Keep to your ticket. Work you find that belongs elsewhere (a new ticket, a change to a ticket not started, a flaw in the plan's design) is a follow-up, never a reason to widen your ticket:
- **Your task is under a plan** (its parent is a plan's ticket): propose it with `hopper plan suggest "<what>" --why "<why>"` (`--kind change --ticket ENG-123` for a ticket not started, `--kind design` for the plan's design). The plan's agent takes it to Ben. Never file tickets under a plan yourself, and go on with your own work.
- **Otherwise:** say what you found in the brief's status, so Ben sees it on the card, and file it only if he asks.

### 5. All done
**Don't commit the code, push your changes, or do anything else**, even if the repo's CLAUDE.md or AGENTS.md says to push or open a PR. Ben will review the code before pushing: when he approves, hopper sends you "Use the `pr` skill", or "Use the `land` skill" for a repo that lands straight on main.

Rewrite the brief, then end your turn.

## Keep the brief current

Before ending every turn, rewrite the brief (`hopper brief set`, see the `hopper` skill) and bring the todos up to date: start the one you are on, mark finished ones done. hopper holds the end of a turn that didn't rewrite it. Commands only Ben's laptop can run go in a run (`hopper run -f`); a local app you're working on gets attached (`hopper link`).

## Review-loop follow-ups

If hopper resumes you with "Use the `review-loop` skill", follow that skill instead of this one: the reviewer's feedback is in the message; apply agreed fixes and respond with `hopper review-loop ready "<summary>"`. After additional changes Ben asks for on an already-approved task, just end your turn when they're done: hopper sends the work back for review.

## Response style

Keep responses focused, brief, and concise. Disclaimers and caveats are brief, with most of the response on the main answer; when asked to explain something, give a high-level summary unless an in-depth one is specifically requested.
