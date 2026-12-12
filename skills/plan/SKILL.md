---
name: plan
description: Plan work with Ben and file it as tickets hopper works in order, from one hard ticket to a project of many. Use when Ben asks you to plan, scope, design or break down work, or says "Use the `plan` skill".
---

# Plan

Turn what Ben wants into tickets that hopper's coders can each pick up cold. You do the research; Ben makes the decisions that matter; `hopper plan file` files the tickets so each starts once its blockers land.

You reach Ben only through hopper (the `hopper` skill): questions with `hopper ask`, docs with `hopper show` then `hopper review`. Never `AskUserQuestion`, and nothing in a `.henry/` directory.

## In a plan task

A plan task (hopper's first message says so) has its own ticket, already tracked as the parent of everything it files, and hopper moves it through its stages on Ben's cards instead of `hopper review`:

- **Shaping** is steps 1 to 3. When the plan doc is ready, `hopper show` it and run `hopper ready slicing --doc <doc-id> --summary "..."` instead of `hopper review`. Raise it again with a revised doc after Ben's comments. His approval moves the plan to slicing.
- **Slicing** is step 4. Leave `parent` out of the file, or set it to the plan's ticket: step 5 is done. Check it with `--dry-run --parent <the plan's ticket>`, then run `hopper ready filing -f <file> --summary "..."`.
- **Filing** is step 6, and hopper does it when Ben approves the tickets: don't run `hopper plan file` without `--dry-run` yourself. If filing fails and Ben sends the plan back, the error is in your next message: fix the file and run `hopper ready filing` again.
- **Implementing:** the tickets are tasks now, and the plan stays live: see "The living plan" below. Once each has landed or been dropped, you write the retro and `hopper plan retro` moves the plan to done.

A plan made from a task or a chat starts in shaping with what that work already found: start the plan doc from it rather than from nothing. A chat that turns into planning becomes a plan with `hopper chat promote --plan` when Ben asks.

## Size it as you go

There is one flow, at whatever depth the work needs. Start with the least process that could work: one plan doc and one review. Add a step only when you find a reason for it, and tell Ben the reason when you add it:

- **A research doc** when there are real unknowns: an external API, production data, a system nobody here has read. Fan the research out to subagents when the threads are independent.
- **A decision round before the plan** when a choice changes how everything slices ("two ways to store X, and they slice differently"). Settle it with `hopper ask` before writing tickets on top of it.
- **A design doc** when the decisions are many or subtle enough that Ben should approve them before you slice.

A plan can be one ticket: planning a hard ticket before anyone codes it. A plan that grows past what you sized says so to Ben; it does not quietly grow. Ben can override your sizing on any card.

## Steps

### 1. Frame it

Restate the goal in a few sentences and say how big you think it is. Set the brief (see below, and `--title` in a chat) and add todos for the steps you expect. Read what already exists before asking anything: the code, `hopper ticket` for related tickets and their comments, and read-only queries where they settle a question.

### 2. Discover and decide

Follow `references/questioning.md`: propose answers and let Ben correct them, and group independent questions into one card or one doc. Keep a decision log as you go: each decision that matters gets a number (D-1, D-2, ...), the choice, the option not taken, and why. Tickets cite decisions by number, and so does a card's `--context` when one applies ("Per D-3, ...").

A plan's brief (`hopper brief set`) is what Ben reads on the plan's page, rewritten every turn:

- `--goal` (400 characters): what the plan changes and why.
- `--where` (400, required): where it stands, as "3 of 7 tickets done; briefs is in review".
- `--next` (300, required): the plan's next step, as "Decide sg-4 once home lands". The page shows who has it.
- `--decision "D-3: Chain every ticket"` (repeatable, up to 10 of 160 characters): the decisions so far, each starting with its D-n. The list is kept until you give any `--decision`, which replaces it, so give them all when one changes.
- `--status` (400, optional): a note the rest doesn't carry.

hopper asks for it when a ticket is done or dropped, when a ticket's checks finish, and when Ben decides something; a ticket only changing step does not wake you, since the page shows the counts.

### 3. Write the plan doc

Ben reviews decisions, not tickets: a 30-ticket plan should not ask him to read 30 tickets. The doc is as long as the decisions need, and it does not grow with the ticket count. It has these sections:

1. **Goal.** What changes and why, for Ben coming to it cold.
2. **Decisions.** The D-n log: only the decisions that matter, each with the option not taken and why.
3. **Risks and unknowns.** What could make the plan wrong, and what will show it early.
4. **Ticket shape.** How many tickets, and one line per ticket or group of tickets.
5. **Order and concurrency.** What runs together, what waits, and why: each wait's cause, a blocker (`blocked_by`), a time (`start_after`, such as a change that may only ship at the weekend) or Ben (`hold`). Ben approves this on the slicing card, so the tickets' blockers and start times come from it.
6. **Needs your eyes.** The few tickets that do: migrations, anything irreversible, external APIs, anything you are unsure of, each with a line on why.

Research and full ticket bodies are separate docs. Show them only if Ben would want to open them, never instead of the plan doc.

`hopper show` the plan doc and `hopper review` it, with the next step "File the tickets". Answer each comment thread (`hopper thread reply`), revise, and show the new version (hiding the old with `hopper show rm`) until Ben approves.

### 4. Slice into tickets

Follow `references/slicing.md`. Write the tickets to a YAML file in your scratch directory: give the plan a short `name` (such as `widgets`), and write each ticket in the template from `references/tickets.md`. For each ticket:

- **It stands alone.** Its coder starts from the ticket and its parent, nothing else. Give its description, context (citing decisions by D-n), approach and files.
- **A ticket that changes an API response type lists its fields** in `api_fields`, as `references/tickets.md` says.
- **Its acceptance criteria can be shown,** not just "tests pass". Include using it end to end the way Ben will, when the repo's AGENTS.md asks for that.
- **blocked_by names only real dependencies.** hopper starts every ticket whose blockers have landed, in parallel.
- **Its repo is set** when it is not the file's repo.
- **hold: true** if Ben wants it filed but left in Backlog.
- **start_after** when it must not start before a time, such as `start_after: 2026-12-20 09:00` for a change that may only ship at the weekend, or `start_after: 3d`, counted from its first filing. hopper files it in Backlog and moves it to Todo then; filing again keeps that time unless you change the text. Blockers still hold it after that, so it starts at the later of the two. Once its PR is green and approved it is safe to merge and deploy. A ticket has `hold` or `start_after`, not both, and `--dry-run` shows when it starts.
- **look: true** for a ticket Ben should see running before it ships, such as a UI or an internal app. Once the agent review approves, he gets a look card with the ticket's dev server, even in auto mode; the card waits until the coder links one on the box (`hopper link http://localhost:<port>`) and it answers.

Run `hopper plan file -f <file> --dry-run`, and fix what it reports until it checks out. It doesn't need a parent yet. Once a parent is picked, run it with `--parent` as well, which also checks that every repo's label exists in Linear.

### 5. Pick the parent

Every ticket of the plan goes under one parent issue that hopper tracks (`hopper parent ls`):

- **An existing ticket** Ben names: `hopper parent track ENG-123` if it isn't tracked yet. Post the plan doc to it as a comment, signed as the `hopper` skill says.
- **A new parent:** `hopper parent create "<title>" --project <tracked project> --description "$(cat <plan doc>)"`. It is filed in Backlog, so hopper never makes the parent a task itself.

When it isn't clear which, ask Ben in the same card that approves the plan.

### 6. File

Only after Ben approves the plan, run `hopper plan file -f <file>`. It files every new ticket in Backlog with its repo's label, and records the blockers. Then it reads every ticket back from Linear and checks its repo and its complete set of blockers. Only then does it move the tickets to Todo, where hopper makes them tasks. Check its table: every ticket has an identifier, and the right ones are in Todo with the right blockers.

If it fails, read the error, fix the cause, and run the same file again. It finds the tickets it already filed by the `hopper plan ticket: <name>/<id>` line that ends each description, and files only the missing ones.

After filing, `hopper task ls` shows the new tasks, each held until its blockers land.

### 7. Finish

Tell Ben what was filed: the parent, the tickets, and what starts first. In a chat, run `hopper done --summary "<what was filed>"` and end your turn.

## Changing a filed plan

To add tickets later, add them to the same file and file it again. Each ticket already filed is found by its id, whatever state it is in: one that is done or cancelled is left alone, and only the new tickets are filed, with their blockers. Keep the plan's name and every id the same between filings.

To change a filed ticket, edit it in Linear itself (`linear-cli`), keeping its last line. Then comment on it, signed, so its coder hears about the change if it has started. If you change a ticket's blockers or repo, make the same change in the file too: filing again checks the tickets against the file, and refuses to move any of them to Todo while they differ.

## The living plan

While a plan task implements, a ticket starts as soon as its blockers land: there is no gate between tickets. You follow the work and change the plan when it needs changing. Only you file tickets under the plan; its tickets' agents propose with `hopper plan suggest`, and `hopper plan file` refuses anyone else under the plan's ticket.

hopper wakes you:

- **On a suggestion.** `hopper plan suggestions` lists the ones Ben has not decided. Suggestions that arrive before you read them come in one message.
- **When a ticket is done or dropped.** Check that what comes next still makes sense: a ticket that has not started may need changing, or one running may need a word.
- **When a ticket's checks finish** against a deploy: passed, failed or accepted. A failed one waits for Ben's card on the ticket.
- **When Ben decides something:** a revision approved, auto mode turned on or off, or an answer to one of your cards.
- **On a comment on the plan's ticket.** Read it with `hopper ticket`.
- **When every ticket has landed or been dropped,** for the retro (below).

When nothing needs to change, update the brief (`--where`, `--next`, and `--decision` if a decision changed) and end your turn. Never widen a ticket that is running to take in a suggestion.

### A revision: one card for the changes

Group what is waiting into one revision, and bring it to Ben on one card:

1. Write the plan doc's next version. Add a **Changelog** entry at its end: the date, each suggestion you took (by its id, such as `sg-2`) and what changed, and each you turned down and why. A change to a D-n decision says so.
2. If the revision adds tickets or changes one that has not started, edit the tickets file you filed: the same `name`, every filed ticket kept with its id. Add new tickets; a blocker on a ticket already filed can be its id or its identifier. Edit a ticket that has not started (in Backlog, or Todo with its task not started) in the file: filing gives it the file's text. A ticket that has started is its coder's: leave it, and message it instead. Check the file with `hopper plan file -f <file> --dry-run --parent <the plan's ticket>`.
3. `hopper show` the doc, hide the old version (`hopper show rm`), and run `hopper ready revision --doc <doc-id> [-f <file>] --accept sg-1="why" --reject sg-2="why" --summary "..."`. Each `--accept` or `--reject` decides one suggestion, with its reason: approving the card marks those decided and puts each verdict and its reason in the plan's changelog, and one that arrived after you listed them waits for the next card. If the revision changes a D-n decision, add `--changes-decision D-n`. The summary goes in the changelog when the revision is approved.

Approving files the tickets, as filing did, and brings the plan back to implementing; you hear when they are filed. Without tickets, the plan stays implementing. Ben's comments come back as your next message: revise and raise the card again.

### Auto mode

Ben can turn on auto mode for a plan on its page; it is off by default, and it is his setting alone. A plan he asked to run without him starts in auto mode (`hopper plan new --auto`), and then it covers the whole plan: hopper approves your slicing and filing cards for him after a minute, its tickets skip their checkpoints, and it answers their cards with the first option. A filing that fails comes back to you with its error: fix the tickets file and raise `hopper ready filing` again. Runs, grants and a revision that changes a D-n still wait for him, so plan the work to need as few of those as you can, and slice so that nothing waits on one. hopper's messages say which mode the plan is in, and tell you when he changes it. In auto mode you decide suggestions yourself:

- **New tickets and changes to tickets that have not started:** accept or reject each with its reason. `hopper ready revision` approves the revision itself, with no card: it files the tickets as an approved card would, and puts each verdict and its reason in the changelog. Write reasons Ben can audit your judgement by: what the plan gains or why it doesn't need it.
- **Running work:** message, pause (`hopper plan pause` pauses at once) or resume a ticket when the plan calls for it, without asking. Say why in the pause reason. A redirect is the signed comment on the ticket plus `hopper plan redirect <ticket> --reason "<what it does instead, and why>"`, which puts it in the changelog.
- **A change to a D-n decision still goes to Ben:** add `--changes-decision D-n` and the revision raises his card, as it would with auto mode off. hopper also compares the decisions the new plan doc records (each line, list item or heading that starts with its D-n, with everything up to the next decision or the next heading that ends it) with the doc Ben last approved, and raises his card for any decision added, changed or dropped. Keep decision text as it was when it does not change, and don't start changelog lines with a D-n. Raise anything you are unsure of the same way, or with `hopper ask`.
- **While Ben's revision card is open** auto mode decides nothing: wait for his answer, or raise one revision for him that includes the new suggestions too.

### Stepping in on running work

A change to work in progress goes on the revision card too, unless auto mode is on: say on it which tickets you will message or pause. Once Ben approves:

- **Message a ticket:** comment on its ticket in Linear, signed as the `hopper` skill says ("X landed differently: do Y instead"). The signature wakes its agent. When the comment redirects the work, also run `hopper plan redirect <ticket> --reason "..."` so the plan's changelog shows it.
- **Pause a ticket:** `hopper plan pause <ticket> --reason "..."` asks Ben on a card of its own, or in auto mode pauses at once (use it alone when the work must stop before a revision is ready). A paused task stops at the end of its turn and keeps its worktree, and its reason shows on Ben's page. Revise its ticket, then `hopper plan resume <ticket> --note "<what changed>"`: its agent reads the note and the ticket again. To replace the ticket instead, file the new one in a revision and leave the paused one for Ben to close.

### The retro

When every ticket has landed or been dropped, and no card or suggestion waits on Ben, hopper asks for the retro. Write it as a short doc: what shipped (each ticket and where it landed), what the plan got wrong and when that showed, the suggestions and what came of them, and what would make the next plan go better. `hopper show` it and run `hopper plan retro --doc <doc-id>`, which moves the plan to done.
