# hopper: conventions for agents

hopper is one Go binary with three roles: `hopper daemon` (the devbox orchestrator), `hopper up` (the laptop client) and the agent subcommands. The design lives in the Henry project on Ben's laptop (`column/.henry/tape-infra-factory/`) and as comments on Linear ENG-39132.

## Done means used

Nobody reviews hopper's code. A ticket is done when you have used the capability end to end, the way Ben will, and the PR description shows the commands you ran and their real output. Tests passing is not proof. If something could not be exercised, say so in the PR.

Try a change on a scratch daemon, never on the live one. The `hopper` unit on `devbox-bdoyle` is Ben's: only `make deploy` of a commit on main changes it, and its tmux sessions are read-only to you.

1. `make scratch PORT=<port>` builds this checkout and starts a scratch daemon on `127.0.0.1:<port>` and a paired `hopper up` on `<port>+1`, under `$TMPDIR/hopper-scratch-<port>`, with its own `HOPPER_HOME`, config, git origin and tmux server, and the fake agent and fake `gh` first on its PATH. It prints the page's link. `scripts/scratch.sh seed <dir>` fills it with two chats carrying cards and a queued task; `eval "$(scripts/scratch.sh env <dir>)"` points your shell's `hopper` at it, and `HOPPER_SESSION=<id> hopper ask ...` speaks as one of its sessions. It also starts a fake Linear on `<port>+2` (`internal/testkit/fakelinear`), with its state in `<dir>/linear.json`, and points the daemon at it with a fake key, so ingest, `hopper ticket`, ticket states, `hopper plan new --under scratch` and plan filing work; it starts with the project `scratch`, tracked as a parent, and the label `repo:scratch`, and polls every 10s. After the `env` eval, `fakelinear issue ls|show|add|state|block|comment` stands in for someone in Linear (`fakelinear` alone lists them). To answer a plan's cards as Ben, `hopper answer <request> 1`. Edit `<dir>/config.yaml` or the fake agent's rules in `<dir>/fakeagent-*.json` and restart when the change needs other ones, or start the daemon by hand as `scripts/scratch.sh` does when it needs the real `gh` or agents. To see the page, `scripts/shot.sh <page url> <out prefix> [text to click]` screenshots it in light and dark with the box's Playwright; read the images.
2. When the change needs the box (its repos, tailnet or access), run the same scratch daemon there instead, with its own port, config, `HOPPER_HOME` and `TMUX_TMPDIR`, never `~/.hopper` or the `hopper` socket. A deploy leaves daemons started with `--dev`, as `make scratch` starts them, running; it stops any other `hopper daemon` outside systemd.
3. Exercise the change through that daemon the way Ben would, with the CLI and the page, and check its tmux sessions with `tmux capture-pane` against its own server. Name that server's socket on every tmux command, `tmux -S $TMUX_TMPDIR/tmux-$(id -u)/hopper ...` (`make scratch` prints it): inside a hopper session `$TMUX` names the live server and wins over `TMUX_TMPDIR`, so a bare `tmux kill-server` kills every one of Ben's sessions.
4. Stop your scratch daemon and client when you are done: `make scratch-down PORT=<port>` stops what `make scratch` started, by PID, and its tmux server. Kill only processes you started, by PID, never by pattern (`pkill -f`), since other agents and Ben's sessions share the machine. Once the change lands, deploy it: `make deploy` on the laptop, or `make deploy-local` when you are an agent on the box, where `make deploy` cannot reach itself over ssh. Neither deploys unlanded code. `hopper doctor` there should say `ok` for every check. Daemon logs: `ssh devbox-bdoyle 'journalctl --user -u hopper'`. `deploy/README.md` has the rest.

## Build and test

- `make build` (or `make install` to put `hopper` on your PATH), `make test`, `make vet`, `make lint`, `make build-all` (linux/amd64 and darwin/arm64, no cgo)
- `make test` runs the packages your branch changes against origin/main, plus `./internal/e2e` when you touch workflow, session, outbox, httpapi, skills or cmd/hopper. It lints those packages with `golangci-lint` (`.golangci.yml`) when it is installed, and type-checks and tests the page when `web/` changes. That is the only gate: there is no CI. `ALL=1` runs every package, `PKGS=` names packages. It runs without `-race`, which makes the suite about eight times slower; `RACE=1` adds it, and `make land` runs the tests that way before it pushes. On macOS it uses Apple's `/usr/bin/git` (about twice as fast as Homebrew's), and `make land` skips `-race` unless `RACE=1`, since its runtime crashes or spins in forked children there. Kill a spinning `.test` you started by its PID.
- `make web` builds the page (`web/`, Vite + React + TypeScript) into `internal/web/dist/page`, which the binary embeds; `build`, `install` and `build-all` run it first, and skip it where npm is missing. `.npmrc` turns off install scripts. Every npm package, direct or transitive, gets the same age and advisory check as a Go module.
- The page's tests are `web/src/**/*.test.mjs` beside the module they test, run by `npm test` against the `.ts` files compiled into `web/.test-out`; a new one is picked up without registering it. Keep logic worth testing in a `.ts` file, out of the `.tsx` component.
- The page's look: sizes come from its type scale (`text-mini` 11px, `text-meta` 12, `text-note` 13, `text-body` 14, `text-heading` 17, `text-page` 20, in `web/src/index.css`), never `text-[13px]`. Components come from the vendored kit in `web/src/ui` (its README says how). Copy is short and plain: a label says what a thing is once, and a hint that repeats the button beside it goes.
- `HOPPER_HOME` points the daemon and the CLI at a different home (default `~/.hopper`). Use a scratch home for anything you try by hand.
- Unix socket paths are capped at 104 bytes on macOS. Tests that open a socket use `os.MkdirTemp("", "hopper")`, not `t.TempDir()`.

## Landing

Land and deploy a change as soon as it is done and used; don't stop to ask Ben whether to. That holds in a chat as much as on a ticket: a ticket's coder still waits for hopper's "Use the `land` skill", which comes once Ben's card approves, but a chat has no such card, so its agent lands and deploys finished work itself and tells Ben what shipped.

`make land` is the only way to put a change on main. Rebase onto `origin/main` first, then run `make land TITLE="ENG-123: What the change does"`. It lands HEAD as one squash commit on top of `origin/main`, with the Co-Authored-By trailer, and pushes it to main without force. It first runs `make test` with `-race` (on Linux), and refuses when that fails, when you have uncommitted or untracked files, when HEAD is not on top of `origin/main` (the squash takes HEAD's whole tree, so it would undo whatever landed since), or when the squash changes nothing. Check the `git diff --stat` it prints: it should list only your ticket's files. On a ticket, the `land` skill runs `hopper land check` between the rebase and `make land`: when it refuses, don't land or deploy, since the rebased change goes back to the reviewer first. If the push is rejected, rebase and run it again. Afterwards your branch is the squash, so `make land TITLE="..." && make deploy` ships it. If something you landed breaks, fix it forward at once. TITLE goes through make, so write a `$` in it as `$$`.

`make deploy` refuses unless the checkout is clean and its commit is on origin/main. A change that adds a config key ships before anyone uses it: land and deploy the code, then edit `~/.config/hopper/config.yaml` on the box. The daemon stops on a key it doesn't know, and a deploy refuses a build that cannot read the box's config. `FORCE=1 make deploy` skips that check; use it only for an emergency rollback.

## Dependencies

Prefer the standard library. Before adding or bumping any module, direct or indirect, check that the version is at least 7 days old and has no open advisories on osv.dev, and put both results in the PR. Every module must build without cgo.

## Patterns to follow

- **Errors:** stdlib only. Wrap with `fmt.Errorf("verb noun: %w", err)`; sentinels with `errors.New`; check with `errors.Is`/`errors.As`. When shelling out, put the trimmed combined output in the error: `"<tool> <subcmd>: %s: %w"`.
- **Not found** is `store.ErrNotFound`, wrapped. Over the socket it arrives as an `api.Error` with code `not_found`. Never match error text.
- **Context:** every store method, every network or subprocess call, and every handler takes a `context.Context`. Shelling out goes through one wrapper per tool that sets a timeout and the working directory.
- **Logging:** `log/slog` with key-value attributes (`slog.Info("daemon started", "pid", pid)`). No `log.Printf`, no `fmt.Print` for diagnostics.
- **Store:** `CreateX` / `GetX` / `ListX` / `UpdateX` names. Every write that changes a record appends its event in the same transaction. Updates read and write inside one transaction (`UpdateTask(ctx, id, func(*Task) error)`), never a blind overwrite. A schema change is a new numbered file under `internal/store/migrations/` (`NNNN_name.sql`, the next number, applied once in its own transaction by `internal/dbmigrate`); never edit a file that has shipped. The laptop's file (`cursor`, `approval`, `runlog`) migrates the same way from `internal/client/migrations/`. Opening a database with a migration pending first copies it to `<path>.bak-<n>`.
- **Speed:** the store has one connection, so a transaction blocks every other read, the page's among them. Never shell out, call the network or wait on a session inside a transaction callback: read, do the slow work, then write. The daemon logs `slow transaction` (held over 100ms, with the store method) and `slow read` (a GET over 250ms); `journalctl --user -u hopper | grep slow` is where to start when the page feels slow. Reads on real data take about a millisecond.
- **Socket API:** handlers are `func(ctx context.Context, params json.RawMessage) (any, error)`, registered in `registerMethods` under a `noun.verb` name. Decode into an anonymous `var p struct{...}` with `decode`, then check fields with `required` or `invalidf`, which return `invalid_params`.
- **CLI:** one package-level `var xCmd = &cobra.Command{Use, Short, RunE}` per command, registered in `init()`. Commands other than `daemon` are thin clients of the socket (`internal/client`).
- **Daemon surface:** public methods take an ID and re-read the record. Internal step functions take the loaded record and return `bool` "handled". Name tick steps `maybeX` / `processX` / `handleX`.
- **Pollers:** expose `Run(ctx) error` (a ticker loop that returns on cancel) and a synchronous `Poll()` that tests call.
- **Seams:** tmux, git, gh, HTTP and the clock are function fields on the struct, defaulted in the constructor and swapped in tests. No mock libraries.
- **Enums** are typed strings (`type Stage string`).
- **Files another process reads** are written to `path + ".tmp"` and renamed.
- **Tests:** `<name>_test.go` beside the source, stdlib `testing` only, a real store in a temp dir, `t.Helper()` and `t.Cleanup()` in helpers. For a unit with several seams, a small harness struct that records calls and fixes the clock. HTTP clients are tested with `httptest`.
- **Comments:** only for a non-obvious why. Prefer a better name.

## Must not copy from tape

- Discarded store errors (`_ = store.UpdateTask(...)`). Handle or return every error.
- Not-found detection with `strings.Contains(err.Error(), "not found")`.
- Domain packages taking a store record (`*store.Task`) as their parameter. Pass a small value with the fields they need.
- Prompts as inline string literals in the scheduler. Keep them in one place, next to the workflow.
- Shared mutable config guarded in one consumer only.
- No `context.Context` below the `Run(ctx)` loops.
