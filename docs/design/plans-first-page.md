# Plans first: the page and the briefs

Ben runs hopper as plans now, so the page should open on them. Home lists the
plans in flight. A plan has its own page: its brief, its tickets as a board or
a list, what waits on Ben, what happened since he last looked, and a chat with
its agent. A task's page opens on its brief's fixed fields: what is live, its
checks, and what comes next. Terminals and docs move behind "Details".

This doc is for ENG-39408 §5 (D-9). Its choices are P-1 to P-16. Its build
tickets are in the last section. Where this doc and a ticket differ, the doc
wins. The mockups are shown on the ticket's page.

## Routes

**P-1. A plan gets `/plans/:taskId`. Tasks and chats keep `/tasks/:taskId`.**

| Route | Page |
|---|---|
| `/` | Home |
| `/plans/:taskId` | Plan page |
| `/plans/:taskId/docs/:docId` | Plan page with that doc open (the plan doc, a revision, the retro) |
| `/tasks/:taskId` | Task page, or a chat |
| `/tasks/:taskId/docs/:docId` | Task page with Details open on the doc |
| `/tasks/:taskId/review` | Crit, as now |

`/tasks/:id` for a plan redirects in the page to `/plans/:id`, so old links
and the decided-for-you links keep working. `internal/web/server.go` serves
`index` for `GET /plans/{id}` and `GET /plans/{id}/docs/{doc}`. *Not taken:*
routes by ticket (`/ENG-123`). Chats have no ticket, and every API call already
takes the task ID.

**P-2. Home is full width. The plan and task pages keep a rail.** On `/` the
list of plans and the short list of tasks and chats fill the page. On a plan
or task page, a narrow rail on the left lists the same things in the same
order, for moving between them. In the rail a plan is one row. The plan you
are on, or whose ticket you are on, expands to list its open tickets. Tickets
of other plans don't appear in the rail. *Not taken:* keeping today's queue
rail with home in the right pane. That shows two lists of the same things side
by side. *Not taken:* no rail at all, which loses j/k between things that need
Ben.

Keys: j/k move through the list on home, and through the rail elsewhere, as
the queue does today. Enter opens. On a ticket, `u` goes up to its plan; on a
plan or a standalone task, `u` goes home. The "needs you" auto-select keeps its
rule, over the rail's rows: when the item Ben is on stops needing him, the
next item that needs him takes the selection. A plan needs him when it or any
of its tickets has an open card for him. On home nothing moves by itself: the
list is sorted with what needs him first, and the focus starts on its first
row.

## Home

```
Plans in flight
┌───────────────────────────────────────────────────────────────┐
│ ENG-39408  Plans first                         ● 2 need you   │
│ Where: briefs landed; home is in coding, agent review round 2 │
│ ▮▮▮▮▮▮▯▯▯  6 done · 1 coding · 3 todo     auto · 1 check Dec 19│
└───────────────────────────────────────────────────────────────┘
Tasks and chats
  ENG-39380  Fix the bastion PIN retry          shipping   working
  chat       Why is the WAF rule counting?                 needs you
```

Each plan shows its ticket and title, the first two lines of its brief's
"where it stands" (its goal while that is empty), its counts by step as a bar
and a line, a badge counting the cards waiting on Ben across the plan and its
tickets, "auto" when auto mode is on, and its pending later checks ("1 check
Dec 19", T-7). Below come the tasks under no plan and the chats, one line each,
with the queue's existing actions (new chat, task, plan, parent, later,
settings) at the top of the page.

Home lists the open plans, and a plan that reached done while one of its
tickets is not done: a later check reopened it (T-6, T-7). That plan shows
"done · ENG-123 reopened" and its badge counts the reopened ticket's cards, so
a failed check's card is found from home through its plan. A done plan whose
tickets are all done leaves home the way a closed task leaves the queue.

**P-3. `/api/view` gains `plans`, one summary per plan home lists, computed
by the daemon.**

```go
type PlanSummary struct {
	TaskID        string           `json:"task_id"`
	Ticket        string           `json:"ticket"`
	Title         string           `json:"title"`
	Goal          string           `json:"goal"`
	Where         string           `json:"where"`
	Next          string           `json:"next"`
	Auto          bool             `json:"auto"`
	Steps         []StepCount      `json:"steps"`
	Waiting       int              `json:"waiting"`        // open cards for Ben, plan and tickets
	PendingChecks []time.Time      `json:"pending_checks"` // T-7, soonest first
	Tickets       []string         `json:"tickets"`        // its open tickets' task IDs, for the rail
	Reopened      []string         `json:"reopened"`       // a done plan's tickets a later check reopened
}
```

The view reads the tasks with their PRs once (`ListTasksWithPRs`, closed ones
included) and builds every plan's children from that one read, rather than
calling `planChildren` per plan. Home and the board must count the same
tickets, so the merge `PlanView` does today moves into one function,
`planTickets(plan, children)`, that both call: it starts from `Plan.Filed`,
adds tasks under the plan's ticket that the plan didn't file, and gives a filed
ticket with no task yet the step todo, or done once Linear has it finished.
`PlanView` passes it `planChildren`'s result; the view passes the children it
cut from its one batched read. A newly filed plan whose tasks ingest hasn't
made yet counts its tickets as todo on both. Rows of a plan's tickets stay in `rows`, and
the page leaves them out of home's "Tasks and chats" by `Tickets`. *Not taken:*
counting in the page from `rows`. The view has only open tasks, so done tickets
would be missing from the counts. *Not taken:* a separate `/api/plans`. It
would be a second query refreshed on every event, for data the view's refresh
already covers.

## The briefs

Today a brief is `goal` and `status`, for every kind of task, and
`hopper brief set` rewrites both each turn. The new fields are columns on the
same `brief` table (one migration). The brief section, the API's `brief`
object and `hopper brief show` carry them.

**P-4. A task's brief: Goal, Live, Checks and Next. The coder writes Goal,
Live and Next. Checks come from the checks. Who has Next is derived.**

| Field | Written by | Flag | Limit | Kept between turns? |
|---|---|---|---|---|
| Goal | coder | `--goal` | 400 | rewritten every call, as now |
| Live: what is deployed, in Ben's words | coder | `--live` | 300 | kept until set again; `--live ""` clears |
| Next: the next step | coder | `--next` | 300 | rewritten every call |
| Status | coder | `--status` | 400 | rewritten every call, as now |
| Checks | `hopper validate` | none | | the `checks` rows (T-4) |
| Who has Next | hopper | none | | from the row's state |

Who has Next comes from the task's state: "needs you" is Ben, "working" is
the agent, and "waiting" is hopper, with the row's reason ("CI", "the deploy",
"check on Dec 19", "blocked by ENG-39426"). Beside Live the page shows the
deploy record (kind, short SHA linked to `ref`, time), so Live is the coder's
words about what it means and the record is the proof. Before any deploy, Live
reads "Not live yet" unless the coder wrote something. *Not taken:* a
`--next-by` flag. The coder would have to keep it in step with cards and
waits that hopper already knows about, and it would go stale between turns.

`--next` is required on a ticket's task: `brief set` refuses without it,
saying what it is for. A chat doesn't need it. The hidden `--next` refusal
from the todo change (`oldBriefFlags`) goes. An old session that passes
`--next "<step>"` now writes what it meant.

**P-5. A plan's brief: Goal, Where it stands, Decisions and Next. The plan
agent writes all four.**

| Field | Flag | Limit | Kept between turns? |
|---|---|---|---|
| Goal | `--goal` | 400 | rewritten every call |
| Where it stands | `--where` | 400 | rewritten every call; required on a plan |
| Next | `--next` | 300 | rewritten every call; required on a plan |
| Decisions so far | `--decision "D-3: Chain every ticket"`, repeatable | 10 entries, 160 each | kept unless any `--decision` is given; then the list is replaced |

Each decision must start `D-<n>: `, so the page can match it to cards (P-7).
They are stored as a JSON list of `{id, text}`. `--status` stays as an
optional note. *Not taken:* reading the decisions out of the plan doc. hopper
doesn't parse the plan doc's markdown, and the brief is what the agent keeps
current turn by turn.

**P-6. When hopper asks for them.** The Stop hook stays as it is: a turn must
rewrite the brief. On top of that:

- *Task:* the message that tells a coder its deploy was recorded, and the
  `Validating: ...` message, end with "set `--live` to what is now live". The
  failed-check Send back message says to update Live and Next.
- *Plan:* hopper wakes the plan agent on three things, and each message ends
  with "update the plan brief: `--where`, `--next`, and `--decision` if a
  decision changed":
  - a ticket reached done or was dropped (today's `planLanded`; its text
    changes from "landed" to "done" to match T-1a);
  - a check of one of its tickets passed, failed or was accepted. This is a
    new message, `planCheckFinished`, queued in the transaction that resolves
    the check. Checks of one task and deploy that finish together make one
    message;
  - Ben decided something on the plan: a revision approved
    (`planRevisionApproved`), auto mode turned on or off (`planAutoChanged`),
    or an answer to one of the plan's own cards.

*Not taken:* waking the plan agent on every step change. That is five turns
per ticket, and it would spend them restating what the counts already show
live. A ticket moving from coding to shipping changes nothing the plan agent
has to decide.

The hopper skill gets a line for each task field. The plan skill gets a line
for each plan field and says to cite D-n in a card's context when one
applies.

## The plan page

```
┌ rail ─────────┐ ┌ ENG-39408 Plans first ──────── auto ● ── Details ┐ ┌ Plan agent ──────┐
│ Plans          │ │ Goal ...                                          │ │ Ben: why is home │
│ ▸ Plans first 2│ │ Where it stands ...      Next ...                 │ │ before the plan  │
│   ENG-39426    │ │ Decisions: D-9 ... D-10 ... (+3)                  │ │ page?            │
│   ENG-39427    │ │                                                   │ │ agent: because...│
│ ▸ WAF batch    │ │ Waiting on you (2)                                │ │                  │
│ Tasks          │ │  Decide   ENG-39427 question ...      D-9 ...     │ │ hopper: ENG-39426│
│   ENG-39380    │ │  Approve  ENG-39428 run: terraform plan           │ │ is done          │
│ Chats          │ │ Since you last looked (yesterday 18:40)           │ │                  │
│   Why is ...   │ │  shipped ENG-39426 · validated 1 · decided 4      │ │ [message]        │
│                │ │ Tickets            [Board | List]                 │ └──────────────────┘
│                │ │  todo | coding | shipping | validating | done     │
│                │ │ Plan doc · revisions · changes · suggestions      │
└────────────────┘ └───────────────────────────────────────────────────┘
```

Top to bottom in the main column: the header, the brief, Waiting on you,
Since you last looked, the tickets, and the plan doc. The chat with the plan
agent is a column on the right. Details (key `i`) swaps the chat column for
the plan agent's terminal, its shell and its approved commands, as the task
page does (P-14).

The header has the ticket, the title, the counts by step, the auto mode
toggle (moved from Plan.tsx) and Details.

Data: the page reads `/api/tasks/:id` (the brief, `plan`, `docs`,
`conversation`, `sessions`) and `/api/view` (the open cards). Which tasks
belong to the plan comes from the plan detail (`plan.tickets[].task_id`),
never from `plans[]`, so a done plan's page, opened from a link or a
decided-for-you row, still finds a reopened ticket's card. Waiting on you is
the open cards on the view's rows for the plan task and those task IDs. Both
queries refresh over SSE as now. The only new endpoint is the last-looked
write (P-11).

### Waiting on you

Every open card for Ben on the plan task or on any of its tickets, actionable
in place with the same `RequestCard` the task page uses. Answering goes
through `useAnswer`, so it works exactly as on the task. An answered card
leaves when the daemon closes it, and the page stays put. The first card is
active, and keys work on it as on the task page's action bar.

**P-7. The decision beside a card is the D-n its text cites.** The page scans
the card's title, question, context and summary for `D-<n>` and shows those
decisions from the plan brief beside it. A card that cites none shows none.
*Not taken:* a `--decision D-n` flag on `hopper ask`, `review` and `run`. It
adds a flag to three commands for what a citation in the context already says,
and the plan skill asks agents to cite.

**P-8. Cards are grouped by what Ben does with them.** The groups are Decide
(questions, reviews, revisions, look-first), Approve (runs and grants), Failed
checks, and Stuck (agent stopped, problems, reviewbot stuck). Each card names
its ticket. Empty groups don't show. *Not taken:* grouping by ticket. Ben
batches like with like, such as approving the read-only runs together, and
the ticket is on each card anyway.

### The tickets: board or list

**P-9. The board's columns are the five steps. Its swimlanes are repos, and
only when the plan spans more than one.** Columns: todo, coding, shipping,
validating, done. In a column, tickets are in the plan's order. A ticket card
shows its identifier, title, a dot when it has a card for Ben, a pause mark,
its blockers while todo, its PR or landed SHA while shipping, its check line
("2 checks, 1 failed"; "1 check on Dec 19"), and the who-has-Next line from
its brief. A plan in one repo, like this one, has one unlabelled lane. *Not
taken:* lanes by blocked_by chain. Chains merge and split, so a ticket would
belong to two lanes, and the plan's order within a column already shows the
chain.

The list is today's ticket list from Plan.tsx: one line per ticket in plan
order, with its step chip, PR, checks and pause. A ticket on either opens its
task page.

**P-10. The toggle is remembered in the browser's `localStorage`**
(`hopper-plan-tickets`: `board` or `list`, default `board`), read and written
in a try/catch. *Not taken:* a daemon setting. It is one viewer's preference,
not hopper's state.

### Since you last looked

**P-11. The plan row gets `looked_seq`: the event sequence of the last
snapshot the plan page showed Ben.** A migration adds `looked_seq` to the
`plan` table, and `PlanView` returns it. The task detail already carries
`seq`, the last event its snapshot includes. When the page has rendered a
snapshot of `/api/tasks/:id`, it posts that snapshot's `seq` to
`POST /api/plans/:id/looked` (relayed to `/v1/plans/{id}/looked`), which sets
`looked_seq = max(looked_seq, seq)` and appends a `plan.looked` event in the
same transaction. A deploy recorded after that snapshot has a higher seq, so it
is still new on the next visit even if Ben left before the refresh, and a
stale tab or a retry never moves the mark back. The page posts after its first
snapshot and after each refreshed one while the tab is visible, at most every
30 seconds. The section's anchor is the `looked_seq` the first snapshot of the
visit returned, kept for the whole visit, so the section doesn't empty while
Ben reads it. Opening a ticket of the plan doesn't count as looking at the
plan. *Not taken:* a time set to now by the POST. Activity between the read
and the write would be acknowledged without ever being shown. *Not taken:*
`localStorage`. It is lost with the browser's data, and hopper should know it.
*Not taken:* writing it when Ben leaves the page. A closed tab or a lost
connection sends nothing.

**P-12. `PlanView` gains `recent`: the plan's events of the last 14 days,
newest first, read from the event log. The page keeps those with a seq after
the anchor.**

```go
type PlanEvent struct {
	Seq    int64     `json:"seq"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"` // shipped, validated, failed, done, dropped
	Ticket string    `json:"ticket"`
	TaskID string    `json:"task_id"`
	Text   string    `json:"text"` // "deploy a1b2c3d", "check passed: the home page lists ...", evidence first line
}
```

They come from the events of the plan's tickets (its task IDs from
`planTickets`), because each records the outcome when it happened, with its
seq:
- `deploy.recorded`: `shipped`.
- `check.updated` whose payload's state is `passed`: `validated`; `failed`:
  `failed`, with the evidence's first line. This is the coder's report, so a
  failure shows at once, while its card waits on Ben, and stays listed after
  Accept or Send back. Ben's answer is added to the line ("accepted",
  "sent back") from the check's current state. The stored row can't serve:
  `decided_at` is unset while a check is failed, and Accept turns the same
  row into `accepted`.
- `task.updated` whose payload moves the task to `closed`: `done`, or
  `dropped` when Linear has the ticket canceled.

The section shows them grouped by kind with counts, and
"Decided for you: 4" for the decided rows after the anchor, which expands in
place. With nothing after the anchor it reads "Nothing new since <time>".
*Not taken:* the stored rows (deploys, checks, `closed_at`). A check's row
keeps only its latest state, as above. *Not taken:* a `since` parameter on
the task API. The page already refreshes
`/api/tasks/:id` on every event, and filtering 14 days in the page keeps one
cached query.

### Chat with the plan agent

**P-13. The chat is the plan task's own main session, the way a chat's is.**
Sending uses `POST /api/tasks/:id/actions/say` (`Service.Say`), which already
queues Ben's text for any task's main session and delivers it once the agent
is idle. Two things widen from chats to plans: `KeepReply` keeps the plan
agent's last message of each turn, and `Conversation` is filled for a plan in
the task detail. hopper's own messages that started a turn (`plan_landed`,
`plan_check_finished`, `plan_suggested` and the rest) show as one muted line
each ("hopper: ENG-39426 is done"), so the agent's reply has its context. The
full text is behind a click. `raiseReview` doesn't change: a plan that is
implementing raises no review when a turn ends, and one still shaping its
plan raises one as now. *Not taken:* a separate chat session beside the plan
agent. Two agents would hold diverging pictures of one plan, and only the plan
agent can act on what Ben says.

### The plan doc

**P-15. The plan doc section is the doc, its revisions, the changelog,
suggestions and decided for you.** The current plan doc opens in place
(`/plans/:id/docs/:docId`, the existing DocView). Its revisions are the plan
task's other markdown docs with the same title, newest first, from
`detail.docs`. Below come the tickets doc, the retro once there is one, the
changelog (`ListPlanChanges`), the suggestions, and the full decided-for-you
list. These are Plan.tsx's parts, moved. *Not taken:* a tab per part. Ben
reads the plan top to bottom, and the section is below everything he acts on.

## The task page

**P-14. A task opens on its brief. Terminal, docs and commands sit behind
Details.**

```
ENG-39426  Task brief fixed fields      ‹ Plans first     validating · Details
[ card on the action bar, as now ]
Goal      ...
Live      Briefs with Live/Next on main, deployed 14:02 (deploy a1b2c3d)
Checks    ✓ brief set --live shows on the page      passed 14:20  "curl ..."
          ○ plan wakes ask for --where              due Dec 19
Next      Run the deploy+0 check on the plan brief.   · Code agent
Steps     3 of 5 done  ▸
Links     PR #412 · CI passing · dev server :5173
```

In order: the header (ticket, title, the plan it belongs to as a link, the
step chip, Details), the cards on the action bar as now, then Goal, Live,
Checks, Next with who has it, the todos folded to a line ("3 of 5 done",
expands), and the links: the PR with its CI, and dev-server and other links.
Each check shows its text, state, evidence (first line, expands) and its due
time or when it was decided. Status shows under Next when set.

Details (key `i`, or the button) opens today's right side beside the brief:
the agent terminals, shell, approved commands, docs and clips. The split is
remembered in `localStorage` like the queue split. A doc route
(`/tasks/:id/docs/:docId`), and a review card's doc link, open Details on that
doc. Cards, keys and the close flow are unchanged.

A chat keeps its view: the conversation and its terminal, with no brief
fields, since a chat has no deploy or checks. *Not taken:* tabs (Brief,
Terminal, Docs). Ben would lose the brief while he types to the agent, and
cards would have to live outside every tab anyway.

## Look

**P-16. The page uses the vendored kit in `web/src/ui` and the type scale,
with no new colours.** Step colours are the stage chip's. The "needs you"
badge is the queue's. Board columns are plain panels with the step name and
count in `text-meta`. *Not taken:* a board library. Five fixed columns need
none, and every npm package costs an age and advisory check.

## What each ticket builds

- **briefs (ENG-39426):** the migration for `live`, `next`, `where_stands` and
  `decisions` on `brief`; `hopper brief set --live --next --where --decision`
  with the limits and the required rules (P-4, P-5); `brief show`; the API's
  brief; the deploy and validating messages' Live line, `planCheckFinished`,
  and the brief line on the plan wakes (P-6); the hopper and plan skills; and
  the existing brief section showing the new fields. Wakes are those in P-6,
  not every step change.
- **home (ENG-39427):** `planTickets` and `View.plans` (P-3), with done plans
  that have a reopened ticket; home at `/` (P-2) with plans,
  then tasks and chats, and the queue's actions; the rail on the other pages,
  with plans as rows that expand; j/k, Enter, `u` and the needs-you rule over
  the rail; the `/plans/:id` route in the router and `server.go`, rendering
  today's plan pane (TaskPane with Plan.tsx) until the plan page lands; and
  the `/tasks/:id` redirect for plans. scripts/scratch.sh seed gains a second
  plan with tickets in several steps.
- **plan-page (ENG-39428):** the plan page's header, brief, Waiting on you
  (P-7, P-8) and the tickets as board and list with the toggle (P-9, P-10),
  replacing the plan pane from home's ticket.
- **plan-page-2 (ENG-39429):** `plan.looked_seq`, the `looked` endpoint and
  Since you last looked (P-11, P-12); the plan chat (P-13) with `KeepReply`
  and `Conversation` for plans; Details on the plan page; and the plan doc
  section with decided for you (P-15). Plan.tsx goes once nothing uses it.
- **task-page (ENG-39430):** the task page opening on the brief's fields with
  checks and links, Details, and the doc routes opening it (P-14). Chats keep
  their view.
