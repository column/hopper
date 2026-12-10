# hopper: conventions for agents

hopper is one Go binary with three roles: `hopper daemon` (the devbox orchestrator), `hopper up` (the laptop client) and the agent subcommands. The design lives in the Henry project on Ben's laptop (`column/.henry/tape-infra-factory/`) and as comments on Linear ENG-39132.

## Done means used

Nobody reviews hopper's code. A ticket is done when you have used the capability end to end, the way Ben will, and the PR description shows the commands you ran and their real output. Tests passing is not proof. If something could not be exercised, say so in the PR.

"The way Ben will" means on the devbox. A daemon on the laptop (`hopper daemon --dev`, a scratch `HOPPER_HOME`) is for development; it is not proof.

1. `make deploy` builds this checkout, installs it on the laptop and on `devbox-bdoyle`, restarts the daemon's systemd unit there (tmux sessions keep running), runs `hopper doctor` on the box and pairs the laptop if its token stopped working. Every doctor check should say `ok`. Daemon logs: `ssh devbox-bdoyle 'journalctl --user -u hopper'`. `deploy/README.md` has the rest.
2. Make or reuse a task on the box: `ssh devbox-bdoyle '~/.local/bin/hopper task new --title "<what to try>" --dir ~/hopper'`.
3. Exercise the change from the laptop with `hopper up` (default home) against that daemon. Check the box's side over ssh (`tmux -L hopper capture-pane -p -t '=<session>:'`; quote the target, since zsh on the box expands `=word`).
4. Hand over with the box on your build, a task there that shows the change, and no `hopper up` of yours still running (one client per home), so Ben only has to run `hopper up`.

## Build and test

- `make build` (or `make install` to put `hopper` on your PATH), `make test`, `make vet`, `make build-all` (linux/amd64 and darwin/arm64, no cgo)
- `make web` builds the page (`web/`, Vite + React + TypeScript) into `internal/web/dist/page`, which the binary embeds; `build`, `install` and `build-all` run it first, and skip it where npm is missing. `.npmrc` turns off install scripts. Every npm package, direct or transitive, gets the same age and advisory check as a Go module.
- `HOPPER_HOME` points the daemon and the CLI at a different home (default `~/.hopper`). Use a scratch home for anything you try by hand.
- Unix socket paths are capped at 104 bytes on macOS. Tests that open a socket use `os.MkdirTemp("", "hopper")`, not `t.TempDir()`.

## Landing

`make land` is the only way to put a change on main. Rebase onto `origin/main` first, then run `make land TITLE="ENG-123: What the change does"`. It lands HEAD as one squash commit on top of `origin/main`, with the Co-Authored-By trailer, and pushes it to main without force. It refuses when you have uncommitted or untracked files, when HEAD is not on top of `origin/main` (the squash takes HEAD's whole tree, so it would undo whatever landed since), or when the squash changes nothing. Check the `git diff --stat` it prints: it should list only your ticket's files. If the push is rejected, rebase and run it again. Add `WAIT=1` to wait for CI on the squash and fail if CI fails. Afterwards your branch is the squash, so `WAIT=1 make land TITLE="..." && make deploy` ships it once CI passes. TITLE goes through make, so write a `$` in it as `$$`.

`make deploy` refuses unless the checkout is clean and is exactly a commit whose CI run on main passed. `FORCE=1 make deploy` skips that check; use it only for an emergency rollback.

## Dependencies

Prefer the standard library. Before adding or bumping any module, direct or indirect, check that the version is at least 7 days old and has no open advisories on osv.dev, and put both results in the PR. Every module must build without cgo.

## Patterns to follow

- **Errors:** stdlib only. Wrap with `fmt.Errorf("verb noun: %w", err)`; sentinels with `errors.New`; check with `errors.Is`/`errors.As`. When shelling out, put the trimmed combined output in the error: `"<tool> <subcmd>: %s: %w"`.
- **Not found** is `store.ErrNotFound`, wrapped. Over the socket it arrives as an `api.Error` with code `not_found`. Never match error text.
- **Context:** every store method, every network or subprocess call, and every handler takes a `context.Context`. Shelling out goes through one wrapper per tool that sets a timeout and the working directory.
- **Logging:** `log/slog` with key-value attributes (`slog.Info("daemon started", "pid", pid)`). No `log.Printf`, no `fmt.Print` for diagnostics.
- **Store:** `CreateX` / `GetX` / `ListX` / `UpdateX` names. Every write that changes a record appends its event in the same transaction. Updates read and write inside one transaction (`UpdateTask(ctx, id, func(*Task) error)`), never a blind overwrite. A schema change is a new numbered file under `internal/store/migrations/` (`NNNN_name.sql`, the next number, applied once in its own transaction by `internal/dbmigrate`); never edit a file that has shipped. The laptop's file (`cursor`, `approval`, `runlog`) migrates the same way from `internal/client/migrations/`. Opening a database with a migration pending first copies it to `<path>.bak-<n>`.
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
