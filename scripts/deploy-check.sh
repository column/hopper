#!/bin/sh
# Runs before `make deploy` builds anything. It waits for CI on this commit,
# then refuses unless the checkout is exactly a commit whose CI run on main
# passed, so a red commit never reaches the box. FORCE=1 skips it, for an emergency rollback only.
set -eu

refuse() {
	printf '\n*** DEPLOY REFUSED: %s\n*** FORCE=1 make deploy skips this check, for an emergency rollback only.\n\n' "$*" >&2
	exit 1
}

if [ "${FORCE:-}" = 1 ]; then
	echo "deploy: FORCE=1, deploying without checking CI" >&2
	exit 0
fi
[ -z "$(git status --porcelain)" ] || refuse "there are uncommitted or untracked files, and CI never saw them"
sha=$(git rev-parse HEAD)
run=$(gh run list -R column/hopper --commit "$sha" --workflow CI --event push --json status,conclusion,url \
	--jq '.[0] // empty | "\(.status) \(if (.conclusion // "") == "" then "none" else .conclusion end) \(.url)"')
tries=0
while [ -z "$run" ]; do
	[ "$tries" -lt 8 ] || refuse "no CI run on main for $sha; land it with make land first"
	tries=$((tries + 1))
	sleep 15
	run=$(gh run list -R column/hopper --commit "$sha" --workflow CI --event push --json status,conclusion,url \
		--jq '.[0] // empty | "\(.status) \(if (.conclusion // "") == "" then "none" else .conclusion end) \(.url)"')
done
# shellcheck disable=SC2086 # split into status, conclusion and url
set -- $run
tries=0
while [ "$1" != completed ]; do
	[ "$tries" -lt 60 ] || refuse "CI on $sha is still running after 15 minutes: $3"
	[ "$tries" -gt 0 ] || echo "deploy: waiting for CI on $sha: $3" >&2
	tries=$((tries + 1))
	sleep 15
	run=$(gh run list -R column/hopper --commit "$sha" --workflow CI --event push --json status,conclusion,url \
		--jq '.[0] // empty | "\(.status) \(if (.conclusion // "") == "" then "none" else .conclusion end) \(.url)"')
	# shellcheck disable=SC2086
	set -- $run
done
[ "$2" = success ] || refuse "CI on $sha concluded $2: $3"
echo "deploy: CI passed on $sha"
