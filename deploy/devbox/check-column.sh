#!/usr/bin/env bash
# Runs on the devbox after setup-column.sh. Proves a column session can work
# here: a fresh worktree vendors, tests and lints, and the tools and skills
# every session expects are in place. Prints one PASS, FAIL or WARN line per
# check and exits non-zero on any FAIL; agent-guard, optional on the box for
# now, only warns. Leaves nothing behind.
# Usage: check-column.sh
set -uo pipefail

column=$HOME/column
pkg=./pkg/util/stringutil
gobin=$(go env GOPATH)/bin
hopper_skills=(hopper code pr review review-loop)
failed=0

pass() { printf 'PASS  %s\n' "$*"; }
warn() { printf 'WARN  %s\n' "$*"; }
fail() {
	printf 'FAIL  %s\n' "$*"
	failed=$((failed + 1))
}

# run name cmd...: one line for cmd, with how long it took; its output only
# when it fails.
run() {
	local name=$1 out start secs
	shift
	start=$(date +%s)
	if out=$("$@" 2>&1); then
		secs=$(($(date +%s) - start))
		pass "$name (${secs}s)"
	else
		secs=$(($(date +%s) - start))
		fail "$name (${secs}s)"
		printf '%s\n' "$out" | tail -20 | sed 's/^/      /'
	fi
}

scratch=$(mktemp -d "${TMPDIR:-/tmp}/check-column.XXXXXX")
worktree=$scratch/column
cleanup() {
	git -C "$column" worktree remove --force "$worktree" >/dev/null 2>&1
	git -C "$column" branch -D "check-column-$$" >/dev/null 2>&1
	rm -rf "$scratch"
}
trap cleanup EXIT

git -C "$column" fetch --quiet origin
run "worktree off origin/main" git -C "$column" worktree add -q -b "check-column-$$" "$worktree" origin/main
if [[ -d $worktree ]]; then
	run "go mod vendor" bash -c "cd '$worktree' && go mod vendor"
	run "scripts/go-test $pkg" bash -c "cd '$worktree' && GO_TEST_PREFLIGHT_STRICT=1 scripts/go-test $pkg"
	run "golangci-lint run $pkg" bash -c "cd '$worktree' && '$gobin/golangci-lint' run --allow-parallel-runners $pkg"
else
	fail "go mod vendor, scripts/go-test and golangci-lint: no worktree"
fi
run "gopls version" "$gobin/gopls" version

guard=$HOME/.config/agent-guard/guard.py
if [[ -f $guard ]]; then
	pass "agent-guard at $guard"
else
	warn "agent-guard: no $guard (optional, deferred)"
fi
if grep -qs "agent-guard/guard.py" /etc/claude-code/managed-settings.json; then
	pass "agent-guard wired into Claude (/etc/claude-code/managed-settings.json)"
else
	warn "agent-guard: /etc/claude-code/managed-settings.json does not run it (optional, deferred)"
fi
if grep -qs "agent-guard/guard.py" "$HOME/.codex/config.toml"; then
	pass "agent-guard wired into Codex (~/.codex/config.toml)"
else
	warn "agent-guard: ~/.codex/config.toml does not run it (optional, deferred)"
fi

run "hopper ticket reads Linear through the daemon" hopper ticket "${CHECK_TICKET:-ENG-39216}"
run "linear-cli reads Linear with the session's key" python3 "$column/.agents/skills/linear-cli/scripts/linear_cli.py" issue get "${CHECK_TICKET:-ENG-39216}"

# skills_in dir counts column's skills linked into dir.
skills_in() {
	local dir=$1 linked
	linked=$(find "$dir" -maxdepth 1 -type l -lname "$column/.agents/skills/*" 2>/dev/null | wc -l)
	if [[ $linked -gt 0 ]]; then
		pass "$dir: $linked of column's skills"
	else
		fail "$dir: none of column's skills; run setup-column.sh"
	fi
}
skills_in "$HOME/.claude/skills"
skills_in "$HOME/.agents/skills"

# hopper gives Claude sessions its skills with --add-dir. A user skill of the
# same name, such as tape's code or pr copied from the laptop, would shadow it.
# (Codex's ~/.agents/skills is where hopper writes its own, over any copy.)
clash=()
for name in "${hopper_skills[@]}"; do
	[[ -e $HOME/.claude/skills/$name ]] && clash+=("$name")
done
if [[ ${#clash[@]} -gt 0 ]]; then
	fail "$HOME/.claude/skills has ${clash[*]}, which can shadow hopper's skills of that name: remove them"
else
	pass "$HOME/.claude/skills has none of hopper's skill names"
fi

marketplaces=$(find "$HOME/.claude/plugins/marketplaces" -mindepth 1 -maxdepth 1 -printf '%f ' 2>/dev/null)
if [[ -n $marketplaces ]]; then
	pass "Claude plugin marketplaces: $marketplaces"
else
	fail "Claude plugins: ~/.claude/plugins/marketplaces is empty"
fi

if [[ $failed -gt 0 ]]; then
	printf '%d failed\n' "$failed"
	exit 1
fi
printf 'all passed\n'
