#!/bin/sh
# Runs before `make deploy` builds anything. It refuses unless this checkout is
# exactly a commit whose CI run on main passed, so a red commit never reaches
# the box. FORCE=1 skips it, for an emergency rollback only.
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
[ -n "$run" ] || refuse "no CI run on main for $sha; land it with make land first"
# shellcheck disable=SC2086 # split into status, conclusion and url
set -- $run
[ "$1" = completed ] || refuse "CI on $sha is still running; deploy when it passes: $3"
[ "$2" = success ] || refuse "CI on $sha concluded $2: $3"
echo "deploy: CI passed on $sha"
