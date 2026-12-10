#!/bin/sh
# Runs before `make deploy` and `make deploy-local` build anything. It refuses
# unless the checkout is clean and its commit is on origin/main, so only landed
# code reaches the box. FORCE=1 skips it, for an emergency rollback only.
set -eu

refuse() {
	printf '\n*** DEPLOY REFUSED: %s\n*** FORCE=1 make deploy skips this check, for an emergency rollback only.\n\n' "$*" >&2
	exit 1
}

if [ "${FORCE:-}" = 1 ]; then
	echo "deploy: FORCE=1, deploying without checking the commit" >&2
	exit 0
fi
[ -z "$(git status --porcelain)" ] || refuse "there are uncommitted or untracked files"
git fetch -q origin main || refuse "could not fetch origin/main"
sha=$(git rev-parse HEAD)
git merge-base --is-ancestor "$sha" origin/main || refuse "$sha is not on origin/main; land it with make land first"
echo "deploy: $sha is on origin/main"
