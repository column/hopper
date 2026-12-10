---
name: code
description: Implement the ticket of a hopper task. Use when hopper's first message tells you to use the code skill, or when asked to implement or code a ticket in a hopper session.
---

# Implement the ticket

hopper started this session to implement one ticket in this worktree. Its first message gives the ticket's ID, title, text and link.

## Overview

- **Input:** the ticket in hopper's first message
- **Goal:** a complete, tested, linted change in this worktree, ready for review

## Steps

Complete each step in order.

### 1. Understand the task

- Read the ticket in hopper's first message. `hopper ticket` prints it with its comments; `hopper ticket ENG-123` prints another one, such as a parent or a blocker.
- Read the description, every comment, and the related tickets it names.
- Do not move the ticket in Linear: hopper does that.
- Use Linear only through hopper: `hopper ticket` to read, and `hopper comment ENG-124 "<text>"` (at most 2000 characters) to tell the agent on another ticket something that changes its work; never a raw Linear CLI or API call, since hopper knows a comment is yours only when it posted it.
- hopper moves your ticket to In Progress when work starts. Use `hopper ticket state <state>` (or `hopper ticket state ENG-123 <state>`) only when Ben asks you to; it takes only the states hopper's config allows, by default In Progress and Validation, never Done.
- If you cannot find enough to work from, ask Ben (see "Ask Ben" below) and end your turn.

### 2. Make a plan

- If the ticket already has a detailed plan, go to step 4.
- Otherwise plan the change concretely. **Planning is the most important step. Be thorough.**
- Read the related files, see how the functions you will touch are used, and weigh the tradeoffs.
- Prefer existing functions and libraries. Search the codebase before writing a new helper; exporting an existing one is fine.
- Avoid extensive refactors. If the change needs one, ask Ben before you start it: he will probably want it in a separate ticket.
- The plan names the files you will change, the tests you will add or update, and the edge cases.
- Where it matters, compare the options and say why you chose one.
- If Ben should see the plan before you build, write it to `../plan.md`, `hopper show` it and raise `hopper review "<summary>" --doc <id>`; the `hopper` skill says how.

### 3. Tests

- Most code should have unit test coverage. Update an existing test before adding a new one; add new ones where needed. Greenfield code almost always needs new tests.
- Ask of each test: does it add value, or does it repeat what another test covers?
- If the change affects checked-in generated files, edit the source inputs and run the generator. Do not edit generated files by hand, and do not add tests that only assert generated output.
- In the Column monorepo, tests that call `test.TruncateTables`/`TruncateAPIDBTables` or `test.SetEnv` cannot run in CI's parallel bucket. A **new package** with such tests goes in one of the `SERIAL_TESTS_*` groups in the `Makefile`, next to its siblings.
- Run DB-backed packages one at a time locally: suites that share one test DB truncate each other's rows and fail in misleading ways.

### 4. Code

- Write the code from the plan.
- Run the tests relevant to the change, old and new, and the linter on every file you changed.
- Lint reports pre-existing issues in any file you touch. Fix them in the files you modify.
- If a function you touch is near a `funlen` or `gocyclo` limit, extract a helper rather than trimming comments or blank lines.
- For Terraform: in the changed root, `terraform init -backend=false`, then `terraform fmt -check` and `terraform validate`. A plan needs credentials this session does not have; raise a run (`hopper run -f`) or say so in your brief.
- Fix every failing test and lint finding.
- Work only in this worktree. If a search returns paths in another checkout, translate them to this one before editing.
- For UI work, start the dev server in the background and leave it running, link it with `hopper link http://localhost:<port>/<page> --label "<what to look at>"`, and check the page yourself. Ben opens the link from his review card.

#### Coding guidelines

- Write self-documenting code: clear names, small focused functions, obvious structure. Reach for a better name or an extracted helper before a comment.
- Default to no comments, doc comments included. Add one only for a non-obvious why, a workaround, or an external constraint.
- Format raw SQL with one field per line and clauses on their own lines:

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

A clause with one field may stay on one line: `WHERE t.field1 = true`.

- A function with more than one parameter has each on its own line; parameters of the same type may share one.

```
func GetInfrastructureEndpointTxn(
	txn *gorm.DB,
	endpointID id.InfrastructureEndpoint,
) (*models.InfrastructureEndpoint, error) {
```

### 5. Done

**Do not commit, push or open a PR**, even if the repo's CLAUDE.md or AGENTS.md says to. The `pr` skill does that, once Ben has approved the work.

Write the brief (`hopper brief set`), then end your turn. Write its goal and status for Ben as if he has not read the ticket: the goal says what the ticket changes and why, and the status where things stand and what is next, each in a few `- ` bullets; the `hopper` skill has the format and limits. For UI work the status also says the app is linked and what to try there. Do not run `hopper review`: when your turn ends with the work in the worktree and nothing asked, hopper sends it to a reviewer agent, and once the reviewer approves, to Ben.

## Ask Ben

`hopper ask "<question>" -o "<option>" -o "<option>"`, then end your turn; the answer is your next message. An `aws` or `kubectl` command goes through `hopper run -f <file>`. The `hopper` skill has the limits for both.

## The review loop

The reviewer's feedback arrives as a message starting "The reviewer's feedback on round". Follow the `review-loop` skill for it.

## Ben's comments

Ben's line comments arrive as a message starting "Ben reviewed your work". Make the changes, reply to every thread with `hopper thread reply <id> "<text>"` (at most 2000 characters), write the brief and end your turn: hopper takes the work back to Ben with a new snapshot of the diff. Do not commit or push.

## Response style

Keep responses focused, brief and concise. Disclaimers and caveats are brief; when asked to explain something, give a high-level summary unless an in-depth one is asked for.
