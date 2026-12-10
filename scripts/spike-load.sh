#!/usr/bin/env bash
# The rate-limit spike (REQ-18): starts N sessions of one harness at once
# against a scratch hopper daemon, each in a throwaway worktree with the same
# small read-only task, and records every rate-limit error the sessions show
# and when the first came. It uses the box's real Claude or Codex login, so
# Ben runs it; it touches no live daemon or ticket, and deletes the worktrees
# and branches it makes in --repo.
#
# Usage: scripts/spike-load.sh --sessions N --harness claude|codex
#          [--repo DIR] [--minutes M] [--dry-run]
#
# --repo is the checkout the worktrees come from (default ~/hopper); --minutes
# is how long to watch (default 20). Results, with every pane, go to
# ~/spike-results/<time>-<harness>-<N>/.
set -euo pipefail

sessions=
harness=
repo=$HOME/hopper
minutes=20
dry_run=false

usage() {
	sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
}

while [[ $# -gt 0 ]]; do
	case $1 in
	--sessions) sessions=${2:-} && shift 2 ;;
	--harness) harness=${2:-} && shift 2 ;;
	--repo) repo=${2:-} && shift 2 ;;
	--minutes) minutes=${2:-} && shift 2 ;;
	--dry-run) dry_run=true && shift ;;
	-h | --help) usage ;;
	*) echo "spike-load: unknown argument $1" >&2 && usage ;;
	esac
done
[[ $sessions =~ ^[1-9][0-9]*$ ]] || { echo "spike-load: --sessions must be a positive number" >&2 && usage; }
[[ $harness == claude || $harness == codex ]] || { echo "spike-load: --harness must be claude or codex" >&2 && usage; }
[[ $minutes =~ ^[1-9][0-9]*$ ]] || { echo "spike-load: --minutes must be a positive number" >&2 && usage; }

# The task: small, read-only, and a few model calls long, so the sessions
# overlap. hopper holds each turn's end once for the brief, as in real use.
task="Spike: do not change any file. Read README.md, then find the five Go packages in this worktree with the most lines of Go and give one sentence on what each does. Then end your turn."
# What Claude Code and Codex print when the API refuses for a limit.
limit_pattern='API Error: (429|529)|rate.?limit|usage limit|too many requests|overloaded'

stamp=$(date -u +%Y%m%dT%H%M%SZ)
results=$HOME/spike-results/$stamp-$harness-$sessions
scratch=/tmp/spike-$$
tmux_server=spike-$$
config=$scratch/config.yaml

plan() {
	cat <<EOF
spike: $sessions $harness sessions, watched for $minutes minutes
scratch daemon: HOPPER_HOME=$scratch, tmux server $tmux_server, config $config:
  concurrency: $sessions
  worktrees_dir: $scratch/worktrees
  agents: {coder: {harness: $harness}}
  default_repo: spike
  repos: {spike: {path: $repo, reviewers: skip}}
each session: hopper task new --repo spike --title "spike <i>" (the daemon makes its worktree and
  branch off origin/HEAD and starts $harness), then hopper send <session> "$task"
rate limits: panes matched against /$limit_pattern/ (case-insensitive) every 5s
results: $results
EOF
}

if $dry_run; then
	plan
	for i in $(seq 1 "$sessions"); do
		echo "would queue: spike $i"
	done
	exit 0
fi

command -v hopper >/dev/null || { echo "spike-load: no hopper on PATH" >&2 && exit 1; }
command -v "$harness" >/dev/null || { echo "spike-load: no $harness on PATH" >&2 && exit 1; }
git -C "$repo" rev-parse --git-dir >/dev/null 2>&1 || { echo "spike-load: $repo is not a git checkout" >&2 && exit 1; }

h() { HOPPER_HOME=$scratch hopper "$@"; }
daemon_pid=
cleanup() {
	[[ -n $daemon_pid ]] && kill "$daemon_pid" 2>/dev/null && wait "$daemon_pid" 2>/dev/null
	tmux -L "$tmux_server" kill-server 2>/dev/null
	local wt branch real
	real=$(cd "$scratch" 2>/dev/null && pwd -P) || real=$scratch
	while read -r wt branch; do
		git -C "$repo" worktree remove --force "$wt" 2>/dev/null || true
		[[ -z $branch ]] || git -C "$repo" branch -D --quiet "$branch" 2>/dev/null || true
	done < <(git -C "$repo" worktree list --porcelain | awk -v dir="$real/worktrees/" '
		/^worktree / { wt = substr($0, 10) }
		/^branch / && index(wt, dir) == 1 { sub("refs/heads/", "", $2); print wt, $2 }')
	git -C "$repo" worktree prune
	rm -rf "$scratch"
}
trap cleanup EXIT

mkdir -p "$scratch/worktrees" "$results/panes"
plan | tee "$results/plan.txt"
cat >"$config" <<EOF
concurrency: $sessions
worktrees_dir: $scratch/worktrees
default_repo: spike
repos:
  spike: {path: $repo, reviewers: skip}
agents:
  coder: {harness: $harness}
EOF

git -C "$repo" fetch --quiet origin

# The scratch daemon must not ingest from Linear or answer over HTTP.
env -u LINEAR_API_KEY HOPPER_HOME="$scratch" hopper daemon --tmux-server "$tmux_server" --config "$config" \
	>"$results/daemon.log" 2>&1 &
daemon_pid=$!
for _ in $(seq 1 100); do
	h events --limit 1 >/dev/null 2>&1 && break
	sleep 0.2
done
h events --limit 1 >/dev/null || { echo "spike-load: the scratch daemon did not start; see $results/daemon.log" >&2 && exit 1; }

# events prints every event line, paging past event.list's 1000 a call.
events() {
	local after=0 page n
	while :; do
		page=$(h events --after "$after" --limit 1000 | tail -n +2)
		[[ -n $page ]] || return 0
		printf '%s\n' "$page"
		n=$(wc -l <<<"$page")
		after=$(tail -1 <<<"$page" | awk '{ print $1 }')
		[[ $n -ge 1000 ]] || return 0
	done
}

tasks=()
for i in $(seq 1 "$sessions"); do
	out=$(h task new --repo spike --title "spike $i")
	tid=$(grep -o '^Queued [^:]*' <<<"$out" | cut -d' ' -f2)
	[[ -n $tid ]] || { echo "spike-load: hopper task new printed: $out" >&2 && exit 1; }
	tasks+=("$tid")
done

# The daemon starts each queued task's session on the configured harness.
ids=()
for tid in "${tasks[@]}"; do
	id=
	for _ in $(seq 1 300); do
		id=$(h session ls --task "$tid" | awk '$3 == "main" { print $1; exit }')
		[[ -n $id ]] && break
		sleep 1
	done
	[[ -n $id ]] || { echo "spike-load: task $tid has no session after 5 minutes; see $results/daemon.log" >&2 && exit 1; }
	ids+=("$id")
done
started=$(events | grep 'session.started' || true)
for id in "${ids[@]}"; do
	grep -q "session=$id harness=$harness " <<<"$started" ||
		{ echo "spike-load: $id is not a $harness session: $(grep "session=$id " <<<"$started" | head -1)" >&2 && exit 1; }
done

start=$(date +%s)
echo "started $(date -u +%H:%M:%SZ): sending the task to ${#ids[@]} sessions at once"
sends=()
for id in "${ids[@]}"; do
	h send --timeout 5m "$id" "$task" >"$results/panes/$id.send" 2>&1 &
	sends+=($!)
done

# first_hit and hits are indexed like ids.
first_hit=()
hits=()
deadline=$((start + minutes * 60))
while :; do
	now=$(date +%s)
	ended=$(events | grep -c 'session.turn_ended' || true)
	for i in "${!ids[@]}"; do
		id=${ids[$i]}
		pane=$(tmux -L "$tmux_server" capture-pane -p -S - -t "=$id:" 2>/dev/null || true)
		printf '%s\n' "$pane" >"$results/panes/$id.txt"
		n=$(grep -Eic "$limit_pattern" <<<"$pane" || true)
		hits[i]=$n
		if [[ $n -gt 0 && -z ${first_hit[i]:-} ]]; then
			first_hit[i]=$((now - start))
			echo "rate limit in $id after $((now - start))s: $(grep -Eim1 "$limit_pattern" <<<"$pane" | cut -c1-160)"
		fi
	done
	[[ $ended -ge ${#ids[@]} || $now -ge $deadline ]] && break
	sleep 5
done
for pid in "${sends[@]}"; do
	wait "$pid" 2>/dev/null || true
done

events >"$results/events.txt"
limited=0
first=
total=0
for i in "${!ids[@]}"; do
	total=$((total + ${hits[i]:-0}))
	if [[ -n ${first_hit[i]:-} ]]; then
		limited=$((limited + 1))
		[[ -z $first || ${first_hit[i]} -lt $first ]] && first=${first_hit[i]}
	fi
done
turns=$(grep -c 'session.turn_ended' "$results/events.txt" || true)
{
	echo "harness: $harness ($("$harness" --version 2>/dev/null | head -1))"
	echo "sessions: ${#ids[@]}"
	echo "watched: $(($(date +%s) - start))s of ${minutes}m"
	echo "turns ended: $turns"
	echo "sessions that hit a rate limit: $limited"
	echo "rate-limit lines across panes: $total"
	echo "first rate limit: ${first:-none}${first:+s after the sends}"
} | tee "$results/summary.txt"
echo "results: $results"
