#!/bin/sh
# make scratch: a scratch daemon and a paired `hopper up`, with the fake agent
# as Claude and Codex, the fake gh first on PATH and a fake Linear, all under
# one directory and on their own tmux server. Nothing here touches ~/.hopper,
# the live daemon's tmux server, GitHub or Linear.
#
#   scripts/scratch.sh up [dir]      build, start, pair; prints the page's URL
#   scripts/scratch.sh env [dir]     the exports that point the CLI at it
#   scripts/scratch.sh seed [dir]    two chats with cards, a queued task, and two plans
#                                    with tickets at several steps, for the page
#   scripts/scratch.sh down [dir]    stop what up started, by PID, and remove dir
#
# dir defaults to $TMPDIR/hopper-scratch-<port>; up prints it. PORT picks the
# daemon's port (default 7600), the page's is PORT+1 and the fake Linear's
# PORT+2. The fake Linear keeps its state in $dir/linear.json; `fakelinear`
# (on the env's PATH) adds issues, moves them and comments, as someone in
# Linear would. It starts with the project "scratch", tracked as a parent,
# and the label repo:scratch. The fake agent answers
# every prompt by setting a brief, by the rules in
# $dir/fakeagent-<dialect>.json; edit them and start a new chat to change that.
# Speak as a session with `HOPPER_SESSION=<id> hopper ask ...` to raise cards.
set -eu

cmd=${1:-}
port=${PORT:-7600}
dir=${2:-${TMPDIR:-/tmp}/hopper-scratch-$port}
# A dir that is up keeps its port, so seed and the rest restart the daemon
# where up started it, whatever PORT says.
if [ -z "${PORT:-}" ] && [ -f "$dir/port" ]; then port=$(cat "$dir/port"); fi
root=$(cd "$(dirname "$0")/.." && pwd)

envs() {
	cat <<EOF
export HOPPER_HOME=$dir/home
export TMUX_TMPDIR=$dir/tmux
export FAKEGH_STATE=$dir/fakegh.json
export FAKELINEAR_URL=http://127.0.0.1:$((port + 2))
export PATH=$dir/bin:\$PATH
unset TMUX TMUX_PANE HOPPER_SESSION
EOF
}

# start_daemon starts the scratch daemon and waits for it to answer.
start_daemon() {
	eval "$(envs)"
	CLAUDE_CONFIG_DIR="$dir/claude" CODEX_HOME="$dir/codex" HOME="$dir/user" \
		LINEAR_API_KEY=lin_api_scratch env -u GH_TOKEN -u GITHUB_TOKEN \
		nohup "$dir/bin/hopper" daemon --dev --listen "127.0.0.1:$port" --config "$dir/config.yaml" \
		--linear-url "$FAKELINEAR_URL/graphql" \
		--harness "claude=$dir/bin/fakeagent --script $dir/fakeagent-claude.json" \
		--harness "codex=$dir/bin/fakeagent --script $dir/fakeagent-codex.json" \
		>>"$dir/daemon.log" 2>&1 &
	echo "daemon $!" >>"$dir/pids"
	i=0
	until "$dir/bin/hopper" events --limit 1 >/dev/null 2>&1; do
		i=$((i + 1))
		if [ $i -gt 50 ]; then
			echo "scratch: the daemon did not answer within 10s; $dir/daemon.log:" >&2
			tail -20 "$dir/daemon.log" >&2
			exit 1
		fi
		sleep 0.2
	done
}

# start_linear starts the fake Linear over $dir/linear.json and waits until
# the process it started answers, not some other fake already on the port.
start_linear() {
	eval "$(envs)"
	nohup "$dir/bin/fakelinear" serve --state "$dir/linear.json" --listen "127.0.0.1:$((port + 2))" \
		>>"$dir/fakelinear.log" 2>&1 &
	pid=$!
	echo "fakelinear $pid" >>"$dir/pids"
	i=0
	until [ "$("$dir/bin/fakelinear" info 2>/dev/null | tr '\n' ' ')" = "$dir/linear.json $pid " ]; do
		i=$((i + 1))
		if ! kill -0 "$pid" 2>/dev/null || [ $i -gt 50 ]; then
			echo "scratch: the fake Linear did not start on 127.0.0.1:$((port + 2)); $dir/fakelinear.log:" >&2
			tail -20 "$dir/fakelinear.log" >&2
			exit 1
		fi
		sleep 0.2
	done
}

case "$cmd" in
env)
	envs
	;;
up)
	if [ -e "$dir/pids" ]; then
		echo "scratch: $dir is already up; run scripts/scratch.sh down $dir first" >&2
		exit 1
	fi
	mkdir -p "$dir/bin" "$dir/home" "$dir/client" "$dir/tmux" "$dir/worktrees" "$dir/claude" "$dir/user"
	echo "$port" >"$dir/port"
	chmod 700 "$dir/tmux"
	cd "$root"
	echo "scratch: building into $dir/bin"
	make -s web >"$dir/web-build.log" 2>&1 || { cat "$dir/web-build.log" >&2; exit 1; }
	go build -o "$dir/bin/hopper" ./cmd/hopper
	go build -o "$dir/bin/fakeagent" ./internal/testkit/fakeagent/cmd/fakeagent
	go build -o "$dir/bin/gh" ./internal/testkit/fakegh/cmd/gh
	go build -o "$dir/bin/crit" ./internal/testkit/fakecrit/cmd/fakecrit
	go build -o "$dir/bin/seedplans" ./internal/testkit/planseed/cmd/seedplans
	go build -o "$dir/bin/fakelinear" ./internal/testkit/fakelinear/cmd/fakelinear

	# A bare origin and the main checkout the config names, as gitorigin makes.
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
	export GIT_AUTHOR_NAME=scratch GIT_AUTHOR_EMAIL=scratch@hopper.invalid
	export GIT_COMMITTER_NAME=scratch GIT_COMMITTER_EMAIL=scratch@hopper.invalid
	git init -q --bare --initial-branch=main "$dir/origin.git"
	git clone -q "$dir/origin.git" "$dir/work" 2>/dev/null
	git -C "$dir/work" symbolic-ref HEAD refs/heads/main
	echo hello >"$dir/work/README.md"
	git -C "$dir/work" add -A && git -C "$dir/work" commit -qm initial && git -C "$dir/work" push -q origin main
	git clone -q "$dir/origin.git" "$dir/repo"

	printf '{"repo":"column/scratch","prs":[],"calls":[]}\n' >"$dir/fakegh.json"
	cat >"$dir/config.yaml" <<EOF
worktrees_dir: $dir/worktrees
default_repo: scratch
linear: {poll: 10s}
repos:
  scratch: {path: $dir/repo, github: column/scratch}
EOF
	for dialect in claude codex; do
		cat >"$dir/fakeagent-$dialect.json" <<EOF
{"dialect": "$dialect", "hopper": "$dir/bin/hopper", "log": "$dir/fakeagent.log",
 "rules": [{"when": "", "steps": [{"hopper": ["brief", "set", "--goal", "Scratch goal: {{text}}", "--next", "Scratch next: {{text}}"]}],
            "reply": "Set the brief."}]}
EOF
	done

	: >"$dir/pids"
	start_linear
	"$dir/bin/fakelinear" project add --slug scratch --name scratch >/dev/null
	"$dir/bin/fakelinear" label add repo:scratch >/dev/null
	start_daemon
	"$dir/bin/hopper" parent track scratch --repo scratch >/dev/null
	token=$("$dir/bin/hopper" pair | head -1)
	HOPPER_HOME="$dir/client" "$dir/bin/hopper" up --pair "http://127.0.0.1:$port" -- "$token" >/dev/null
	HOPPER_HOME="$dir/client" nohup "$dir/bin/hopper" up --no-window --listen "127.0.0.1:$((port + 1))" >"$dir/up.log" 2>&1 &
	echo "up $!" >>"$dir/pids"
	i=0
	until grep -q '^The page: ' "$dir/up.log" 2>/dev/null; do
		i=$((i + 1))
		if [ $i -gt 50 ]; then
			echo "scratch: hopper up printed no link within 10s; $dir/up.log:" >&2
			cat "$dir/up.log" >&2
			exit 1
		fi
		sleep 0.2
	done
	echo "scratch: up in $dir"
	echo "  page:     $(sed -n 's/^The page: //p' "$dir/up.log" | head -1)"
	echo "  linear:   $FAKELINEAR_URL (state $dir/linear.json; fakelinear issue ls)"
	echo "  logs:     $dir/daemon.log, $dir/up.log, $dir/fakeagent.log, $dir/fakelinear.log"
	echo "  tmux:     tmux -S $dir/tmux/tmux-$(id -u)/hopper ls"
	echo "  CLI:      eval \"\$(scripts/scratch.sh env $dir)\""
	echo "  stop:     scripts/scratch.sh down $dir"
	;;
seed)
	eval "$(envs)"
	session() { hopper session ls | awk -v t="$1" '$2 == t { print $1 }'; }
	first=$(hopper chat new --repo scratch | awk '{ print $2 }')
	second=$(hopper chat new --repo scratch | awk '{ print $2 }')
	s1=$(session "$first")
	s2=$(session "$second")
	HOPPER_SESSION=$s1 hopper brief set --title "Speed up CI" --status "Measured the slow steps" \
		--goal "CI takes 14 minutes; cut it under 5 by caching the Go build and splitting the e2e suite."
	HOPPER_SESSION=$s1 hopper todo add "Measure where CI spends its time" --done
	HOPPER_SESSION=$s1 hopper todo add "Cache the Go build" --start
	HOPPER_SESSION=$s1 hopper todo add "Split the e2e suite"
	HOPPER_SESSION=$s1 hopper link http://localhost:3000 --label "dev server"
	printf '# Plan\n\n- Cache the Go build\n- Split e2e into 4 shards\n\n| step | time |\n|---|---|\n| build | 4m |\n| e2e | 8m |\n' >"$dir/plan.md"
	HOPPER_SESSION=$s1 hopper show "$dir/plan.md"
	HOPPER_SESSION=$s1 hopper ask "Split e2e by package or by test name?" -o "By package" -o "By test name" \
		--context "By package is simpler but unbalanced: workflow is 60% of the time."
	HOPPER_SESSION=$s2 hopper brief set --title "Fix flaky land test" --goal "TestLand fails 1 in 20 runs on a race between the push and the fetch."
	HOPPER_SESSION=$s2 hopper todo add "Reproduce the race" --done
	HOPPER_SESSION=$s2 hopper done --summary "Fixed the race: the fetch now waits for the push."
	hopper task new --repo scratch --title "Add a dark mode toggle"
	# The store takes one writer, so the plans go in while the daemon is down.
	daemon=$(awk '$1 == "daemon" { pid = $2 } END { print pid }' "$dir/pids")
	kill "$daemon"
	while kill -0 "$daemon" 2>/dev/null; do sleep 0.2; done
	grep -v '^daemon ' "$dir/pids" >"$dir/pids.tmp" && mv "$dir/pids.tmp" "$dir/pids"
	"$dir/bin/seedplans" "$dir/home/hopper.db" scratch
	start_daemon
	;;
down)
	if [ -f "$dir/pids" ]; then
		while read -r name pid; do
			kill "$pid" 2>/dev/null && echo "scratch: stopped $name ($pid)" || true
		done <"$dir/pids"
	fi
	sock="$dir/tmux/tmux-$(id -u)/hopper"
	if [ -S "$sock" ]; then
		tmux -S "$sock" kill-server 2>/dev/null || true
	fi
	case "$dir" in
	*hopper-scratch*) rm -rf "$dir" ;;
	*) echo "scratch: left $dir in place: it is not a hopper-scratch directory" ;;
	esac
	;;
*)
	sed -n '2,21p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac
