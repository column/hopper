# Spike: rate limits with 20 sessions (REQ-18)

What 20 sessions on one login do to rate limits on each harness, and the concurrency cap set from it. The cap counts tasks in `coding` or `review` (D-27); its default of 20 was a guess until this.

## How it was run

On the devbox, with Ben's Claude and Codex logins, from a hopper checkout:

```
scripts/spike-load.sh --sessions 20 --harness claude
scripts/spike-load.sh --sessions 20 --harness codex
```

Each run starts a scratch daemon, 20 throwaway worktrees of `~/hopper` and 20 sessions, sends them the same small read-only task at once, and watches the panes for rate-limit errors for up to 20 minutes. `summary.txt` in each run's `~/spike-results/` directory has the numbers below; the panes are beside it.

## Results

| | Claude | Codex |
|---|---|---|
| Date (PT) | | |
| Harness version | | |
| Plan / login | | |
| Sessions | 20 | 20 |
| Turns ended | | |
| Sessions that hit a rate limit | | |
| Rate-limit lines across panes | | |
| First rate limit (s after the sends) | | |
| What the error said | | |
| Did sessions recover by themselves | | |

## Decision

- `concurrency` in `deploy/devbox/config.yaml`: **TBD**, because ...
- Reviewer sessions: ...
- Run again when: a plan or harness changes, or a day of real use shows limits the spike did not.
