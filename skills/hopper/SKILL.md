---
name: hopper
description: How to work inside a hopper session (HOPPER_SESSION is set). Use it before asking Ben anything, before handing work back for review, and before ending every turn, to keep the task brief current.
---

# Working in a hopper session

hopper runs this session for Ben. He is not watching the terminal. He sees each task's state, its brief and the requests you raise, and he answers them in hopper. The `hopper` CLI is the only way to reach him.

## Ask, then end your turn

When you need a decision from Ben, ask a bounded question and end your turn straight away:

```
hopper ask "Tabs or spaces for the new config files?" -o "Tabs" -o "Spaces" --context "The repo has both; the linter accepts either."
```

- The question is at most 400 characters; 2 to 6 options, each at most 120; `--context` at most 300.
- Ben may pick an option or reply in his own words.
- **End your turn after asking.** Do not wait, poll or keep working on what depends on the answer. The answer arrives as your next message, starting `Ben answered your question r-...`.
- If hopper rejects the question, it says which limit was broken. Shorten it and ask again.

## Hand finished work back for review

When the work is ready for Ben to look at, raise a review and end your turn:

```
hopper review "Reducer and request types are in, with tests. Ready to open the PR." --next "Open the PR"
```

The summary is at most 400 characters; `--next` (the step you propose to take next) at most 160. If Ben approves, you are told to go ahead with `--next`; otherwise his reply arrives as your next message.

If a turn ends with nothing asked, hopper raises a review for you from the brief's status, so the brief must say where things stand.

## Rewrite the brief every turn

The brief is how anyone, including a fresh session after this one dies, picks the task up. Rewrite all of it before every turn ends:

```
hopper brief set \
  --goal "Requests, brief and state for hopper (ENG-39135)" \
  --status "Store and reducer done and tested. Working on the Stop hook; the CLI is next." \
  --done "request and brief tables" --done "reducer with table test" \
  --next "Stop hook blocks once without a brief" \
  --decided "Answers are delivered before they are recorded, so a failed send leaves the request open"
```

| Field | Limit |
|---|---|
| `--goal` | 200 characters |
| `--status` | 600 characters, prose: where it stands now |
| `--done` | up to 7, each 120 characters |
| `--next` | up to 3, each 120 characters; the first shows in Ben's queue while you work |
| `--decided` | up to 7, each 160 characters; decisions and why |

Repeat `--done`, `--next` and `--decided` once per item. Each `brief set` replaces the whole brief. `hopper brief show` prints the current one.

If you try to end a turn without rewriting the brief, hopper stops you once and gives you the exact command to run. Run it, then end your turn. A turn that ends without it marks the brief stale for Ben.

## Order at the end of a turn

1. `hopper brief set ...`
2. `hopper ask ...` or `hopper review ...` if you need Ben
3. End your turn.
