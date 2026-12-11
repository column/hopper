#!/bin/sh
# Lands HEAD on main as one squash commit on top of origin/main. It refuses
# when HEAD is not on top of origin/main, since the squash takes HEAD's whole
# tree and would undo whatever landed on main since. Afterwards the branch is
# the squash, so `make deploy` deploys exactly what landed.
# Usage: scripts/land.sh "ENG-123: What the change does"
set -eu

refuse() {
	echo "land: $*" >&2
	exit 1
}

title=${1:-}
printf '%s\n' "$title" | grep -Eq '^[A-Z][A-Z0-9]*-[0-9]+: [^ ]' ||
	refuse "the title must look like \"ENG-123: What the change does\", got \"$title\""

[ -z "$(git status --porcelain)" ] || refuse "there are uncommitted or untracked files; commit or remove them first"
git fetch --quiet origin main
# One commit for the whole run: other worktrees share origin/main and can move it.
base=$(git rev-parse --verify "origin/main^{commit}")
git merge-base --is-ancestor "$base" HEAD ||
	refuse "HEAD is not on top of origin/main; run git rebase origin/main first"

# In a hopper session, hopper says whether this is the change that was
# approved: the guard is here, not only in the land skill, so a refusal hidden
# by a pipe or a chain still stops the land.
if [ -n "${HOPPER_SESSION:-}" ]; then
	hopper land check || refuse "hopper land check refused; do not land or deploy, and end your turn"
fi

# make test skips -race for speed, so the race detector runs here, on what
# lands. On macOS its runtime crashes or spins in forked children, so it runs
# there only with RACE=1.
if [ "$(uname -s)" != Darwin ] || [ "${RACE:-}" = 1 ]; then
	echo "land: make test with -race first"
	RACE=1 scripts/test.sh || refuse "the tests failed with -race; fix them, or the race, and land again"
fi

sq=$(git commit-tree "HEAD^{tree}" -p "$base" -m "$title" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")
stat=$(git diff --stat "$base" "$sq")
[ -n "$stat" ] || refuse "the squash changes nothing against origin/main"
printf '%s\n' "$stat"

git push origin "$sq:main"
git reset --quiet --soft "$sq"
echo "landed $sq"

