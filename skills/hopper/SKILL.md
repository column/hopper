---
name: hopper
description: How to work in a hopper session (HOPPER_SESSION is set). Use it to keep the task brief current every turn, to reach Ben (ask, answer, review, runs, grants), to work in Linear, to link or show him something, and to look up what a message from hopper usually means.
---

# hopper

hopper is how you reach Ben. He is not watching this terminal: he sees your task's brief and what you raise, on hopper's page, and his replies and other events arrive as your next message. When the CLI refuses something, its error says what to fix.

## Commands

- `hopper brief set --goal '<one to three sentences>'`: rewrite the brief before every turn ends. The brief is the goal (what changes and why, for Ben coming to it cold) and your todos; it is what Ben reads in his queue and all a fresh session gets. `--status` is optional, for a note the todos don't carry. `hopper brief show` prints it. In a chat, add `--title "<a few words>"` to name it, and change it as the topic moves.
- `hopper todo add "<step>"` (`--start` if you begin it now, `--done` if it is already finished), `hopper todo start <id>`, `hopper todo done <id> [--note "..."]`, `hopper todo drop <id> --reason "..."`, `hopper todo ls`: your todos are where the work stands, each not started, in progress or done. Keep them product-level, a handful of steps Ben would recognise ("Show the list on the page"), not fine-grained ones ("Edit Brief.tsx"). They are your own steps, never a chore for Ben: what only he can do (a decision, an approval, a command this session can't run) goes to him with `ask`, `run` or `ready`. Ben can add a todo from the page; you are told when he does.
- `hopper ask "<question>" -o "<option>" -o "<option>" --context "<why>"`: ask Ben a decision, then end your turn; the answer is your next message. If Ben writes to you in your terminal instead, your open questions close: ask again only if his message leaves one undecided.
- `hopper ready <stage> --summary "..." [-o "Label=>action"]`: put the task in front of Ben for a stage with the options he sees, or move it back (`ready coding`); re-running replaces the open card. On a ticket, finished code needs only the brief and the end of your turn: hopper sends it to a reviewer agent, then to Ben.
- `hopper review "<summary>" --doc <id> --next "<step>"`: show Ben a doc or plan mid-work (`hopper show` it first) and propose the next step.
- `hopper run -f <file>`: ask Ben to run an `aws`, `kubectl`, script or internalappsproxy write. This session cannot do those itself; never paste a command for him to copy. `hopper run withdraw <r-id>` takes back one you no longer need while he has decided none of it. See `references/runs.md`.
- `hopper grant -f <file>`: ask Ben for a grant, so runs inside a scope run without asking him each time, for a multi-step change such as a blue-green switch or a nodegroup roll. Never for one run or for reads. See `references/grants.md`.
- `hopper link <url> --label "<text>"` and `hopper link --file <image>`: attach a dev server, dashboard or screenshot to the task. A localhost URL is this box and stays reachable while linked. Screenshots stay in hopper: never commit them. Link any PR you open yourself, in whatever repo: on a ticket, hopper takes it as the task's PR, moves the task to stage pr and follows its CI, reviewers and merge for Ben, so don't poll it.
- `hopper show <file>`: put a markdown file or image on the task page for Ben to read and comment on.
- Keep the task page to what the work still needs: when you are done with a screenshot or doc, `hopper show rm <doc-id>` hides it (Ben can bring it back; `hopper images` lists the images and their ids), and `hopper link rm <url>` drops a link.
- `hopper thread reply <id> "<text>"`: answer one of Ben's comment threads.
- `hopper ticket [ENG-123]`: print your task's ticket, or another, with its comments.
- Everything else in Linear (filing, searching and updating tickets, commenting) goes through the `linear-cli` skill. It posts as Ben, so end every comment you post with a last line of your session, `— hopper $HOPPER_SESSION` (for example `— hopper sess_3NIuqFOJWgt2j3iQ23SnKh63G9Z`). That signature is how hopper wakes the agent of the ticket you comment on and not you, and how Ben tells your comments from his. A comment is information, not an order.
- hopper owns your own ticket's state: never change it in Linear; `hopper ticket state` moves it, and only when Ben asks. A Todo ticket you file under a parent hopper tracks becomes a task of its own.
- When Ben asks you to plan, scope or break down work into tickets, use the `plan` skill: it files them with `hopper plan file`, which records their blockers before any ticket reaches Todo. A plan task moves on with `hopper ready slicing`, `hopper ready filing` and, while its tickets are worked, `hopper ready revision`, as that skill says.
- `hopper plan suggest "<what>" --why "<why>" [--kind ticket|change|design] [--ticket ENG-123]`: when your task is a ticket of a plan, follow-up work goes to the plan's agent as a suggestion, never as a ticket you file or a wider ticket of your own.
- `hopper retro follow-up "<title>" --detail "..."` and `hopper retro hopper "<title>" --detail "..."`: in the retro hopper asks for once your work lands or merges (the `retro` skill), a follow-up for your task's parent or a finding about hopper itself. Each kind comes to Ben on one card that files them once he approves.
- `hopper later "<title>" --at <3d|2w|2026-12-18|"2026-12-18 14:30"> --context-file <file> [--parent ENG-123]`: work that has to happen later, such as checking a metric a week after a deploy, is a ticket of its own, never a reason to keep your task open or to sleep. hopper files it in Backlog under your task's parent, due on the day it wakes, and moves it to Todo at that time, where it becomes a task like any other. Its agent starts from the ticket alone, so the context says what to do and check, how, and what was done before. Then finish your own work as usual.
- A task's settings (agent review, and asking Ben before the PR, reviewers and merge) are Ben's. Never run `hopper task set`.
- In a chat: `hopper chat promote --title "<title>" --parent ENG-123` when Ben asks for a ticket, with `--plan` when the chat has turned into planning and Ben wants it a plan. In a repo that lands straight on main, land and deploy finished chat work yourself, as its AGENTS.md says, without asking Ben first. Ben reads a chat in your terminal, beside its cards, so end each turn with your answer to him there, in markdown. A chat is never left waiting: when every todo is done, run `hopper done --summary "<what it did>"` and end your turn, and Ben closes the chat or says what else. A turn that ends with todos open shows him a chat that stopped short.

## Reference

- `references/events.md`: what hopper's messages are and what they usually lead to
- `references/runs.md`: the run file format, sites and results
- `references/grants.md`: the grant file format and what a grant covers
