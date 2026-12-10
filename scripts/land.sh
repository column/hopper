#!/bin/sh
# Lands HEAD on main as one squash commit on top of origin/main. It refuses
# when HEAD is not on top of origin/main, since the squash takes HEAD's whole
# tree and would undo whatever landed on main since. Afterwards the branch is
# the squash, so `make deploy` finds its CI run. With WAIT=1 it waits for CI on
# the squash and fails if CI does.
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

sq=$(git commit-tree "HEAD^{tree}" -p "$base" -m "$title" -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")
stat=$(git diff --stat "$base" "$sq")
[ -n "$stat" ] || refuse "the squash changes nothing against origin/main"
printf '%s\n' "$stat"

git push origin "$sq:main"
git reset --quiet --soft "$sq"
echo "landed $sq"

[ "${WAIT:-}" = 1 ] || exit 0

echo "waiting for CI on $sq"
tries=0
while :; do
	run=$(gh run list --commit "$sq" --workflow CI --json databaseId --jq '.[0].databaseId // empty')
	[ -n "$run" ] && break
	tries=$((tries + 1))
	[ "$tries" -lt 30 ] || refuse "no CI run started for $sq within 2 minutes"
	sleep 4
done
while [ "$(gh run view "$run" --json status --jq .status)" != completed ]; do
	sleep 10
done
gh run view "$run" --json jobs --jq '.jobs[] | "\(.conclusion)\t\(.name)"'
conclusion=$(gh run view "$run" --json conclusion,url --jq '"\(.conclusion) \(.url)"')
echo "CI: $conclusion"
if [ "${conclusion%% *}" != success ]; then
	printf '\n*** CI FAILED on %s: %s\n*** main is red. Do not deploy; fix it forward now.\n\n' "$sq" "$conclusion" >&2
	exit 1
fi
