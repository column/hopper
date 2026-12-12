---
name: hopper
description: How to work in a hopper session (HOPPER_SESSION is set). Use it to keep the task brief current every turn, to reach Ben (ask, answer, review, runs, grants), to work in Linear, to link or show him something, and to look up what a message from hopper usually means.
---

# hopper

hopper is how you reach Ben. He is not watching this terminal: he reads your task's brief and the cards you raise on hopper's page, and his replies arrive as your next message. When the CLI refuses something, its error says what to fix. Run each hopper command on its own, never piped, chained with `&&` or with its stderr silenced, so you see every refusal.

## Every turn

- `hopper brief set --goal '<one to three sentences>' --next '<step>' [--live '<what is deployed>'] [--status '<note>']`, before the turn ends. It is all a fresh session gets. A plan's brief has its own fields: see the `plan` skill.
  - Goal (400 characters): what changes and why, for Ben coming to it cold.
  - Next (300, required on a ticket): the next step, rewritten every turn. The page shows who has it from the task's state.
  - Live (300): what is deployed, in Ben's words. It is kept until you set it again, and `--live ""` clears it; set it when hopper says the deploy was recorded. The page shows the deploy beside it, and the checks below.
  - Status (400, optional): what the todos and the other fields don't say.
  - In a chat, `--title "<a few words>"`, changed as the topic moves; a chat needs no Next or Live.
- `hopper todo add "<step>" [--start|--done]`, `todo start|done <id> [--note]`, `todo drop <id> --reason`, `todo ls`. Todos are a handful of product-level steps Ben would recognise ("Show the list on the page"). Mark one done once its work has been used, not just written. They are your own steps, never a chore for Ben: what only he can do goes to him as a card.
- Cards show only between your turns, except a run. Raise what you need, then end the turn; never raise a card and keep working. `hopper request ls` lists your open cards. `hopper request withdraw <id> --reason "..."` takes off one that no longer says where things stand.

## Reaching Ben

- `hopper ask "<question>" -o "<option>" -o "<option>" --context "<why>"`: a decision. The question can be 400 characters, the context 300 and each option 120. Any decision goes here, never only in your reply: on a ticket Ben doesn't read the terminal. If he answers with a question, answer it, and ask again only when the options change. If he writes in your terminal instead, your open questions close. Put your recommendation first: in a plan Ben runs in auto mode, hopper answers your cards for him after a minute with the first option, and you carry on.
- `hopper review "<summary>" --doc <id> --next "<step>"`: show him a doc or plan (`hopper show` it first) and propose the next step. A proposal for his feedback is a review, not done.
- `hopper done --summary "<what it did>"`: every todo is done and nothing is left for hopper's flow, such as a ticket that needed no change. It isn't done while you are asking Ben to try something. Finished code on a ticket needs only the end of your turn: hopper takes it to review.
- `hopper ready <stage> --summary "..." [-o "Label=>action"]`: put the task in front of Ben for a stage, or move it back (`ready coding`).
- `hopper run -f <file>`: anything this session can't run itself: an `aws`, `kubectl` or internalappsproxy write, or any check on Ben's laptop, read-only ones included. Never paste a command for him to copy. `hopper run withdraw <r-id>` takes one back. See `references/runs.md`.
- `hopper grant -f <file>`: a scope of runs for a multi-step change, such as a nodegroup roll; never for one run. See `references/grants.md`.
- `hopper wait --until <15m|18:10|"2026-12-12 09:00"> --reason "<why>"`: nothing to do until a time, at most 7 days away. Then end your turn; hopper wakes you with "Wait over". Never use your harness's sleep, loop or wakeup.
- `hopper validate add "<what proves it>" [--at deploy+0]`, `validate pass|fail <id> --evidence "..."`, `validate ls`: checks of the live work. hopper sends the ones due after the deploy; the `code` skill says when to add them.
- `hopper later "<title>" --at <3d|2026-12-18> --context-file <file> [--parent ENG-123]`: work for another day is a Backlog ticket, which hopper moves to Todo at that time. Its agent starts from the ticket alone, so the context says what to do and how.

## On the page

- `hopper show <file>`: a markdown doc or image Ben reads and comments on. Docs for Ben are markdown files shown this way, not documents in another tool. `hopper show rm <doc-id>` hides one you are done with.
- `hopper link <url> --label "<text>"`, `hopper link --file <image>`: a dev server, dashboard, screenshot or PR. Link any PR you open: on a ticket hopper follows its CI, reviewers and merge, so don't poll it. Never commit screenshots. `hopper link rm <url>` drops a link.
- `hopper clip "<label>" -f <file>|--text "<text>"`: text Ben copies to paste on his laptop, such as a Slack draft. Never a command; that's a run. Same label replaces it; `hopper clip rm "<label>"` once he's used it.
- `hopper thread reply <id> "<text>"`: answer one of his comment threads.

## Linear, plans and retros

- `hopper ticket [ENG-123]` prints a ticket with its comments. Everything else in Linear goes through the `linear-cli` skill, which posts as Ben: end every comment with `— hopper $HOPPER_SESSION`, so hopper wakes the right agent and Ben can tell your comments from his.
- hopper owns your ticket's state: `hopper ticket state` moves it, and only when Ben asks. A Todo ticket you file under a tracked parent becomes a task.
- Planning, scoping or breaking work into tickets uses the `plan` skill. On a plan's ticket, follow-up work goes to the plan's agent with `hopper plan suggest "<what>" --why "<why>"`, never as a ticket of your own.
- In a retro (the `retro` skill): `hopper retro follow-up` and `hopper retro hopper "<title>" --detail "..."`.
- A task's settings are Ben's: never run `hopper task set`.

## Chats

Ben reads a chat in your terminal, so end each turn with your answer there, in markdown. In a repo that lands on main, land and deploy finished work yourself, as its AGENTS.md says. When every todo is done, run `hopper done` and end the turn. `hopper chat promote --title "<title>" --parent ENG-123 [--plan]` when Ben wants it a ticket or a plan.

## Reference

- `references/events.md`: what hopper's messages are and what they usually lead to
- `references/runs.md`: the run file format, sites and results
- `references/grants.md`: the grant file format and what a grant covers
