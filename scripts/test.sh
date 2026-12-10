#!/bin/sh
# make test: runs the Go tests of the packages this branch changes against
# origin/main, committed or not, plus the end-to-end suite when the change
# reaches what it drives. ALL=1 runs everything; PKGS
# names packages outright. On macOS it skips -race and uses Apple's git:
# the race runtime crashes or spins in forked children there, and Apple's git
# is about twice as fast as Homebrew's; RACE=1 adds -race back. Elsewhere
# -race stays on unless RACE=0. There is no CI: this is the gate.
set -eu

race=""
if [ "$(uname -s)" = Darwin ]; then
	if [ -x /usr/bin/git ]; then
		d="${TMPDIR:-/tmp}/hopper-test-git"
		mkdir -p "$d" && ln -sf /usr/bin/git "$d/git"
		PATH="$d:$PATH"
		export PATH
	fi
	if [ "${RACE:-}" = 1 ]; then race="-race"; fi
else
	if [ "${RACE:-}" != 0 ]; then race="-race"; fi
fi

pkgs="${PKGS:-}"
base=""
if [ -z "$pkgs" ] && [ "${ALL:-}" != 1 ]; then
	base=$(git merge-base HEAD origin/main 2>/dev/null || true)
	if [ -n "$base" ]; then
		changed=$( (git diff --name-only "$base"; git ls-files --others --exclude-standard) | sort -u)
		pkgs=$(printf '%s\n' "$changed" | grep '\.go$' | xargs -n1 dirname 2>/dev/null | sort -u | sed 's|^|./|' | tr '\n' ' ')
		if printf '%s\n' "$changed" | grep -qE '^(internal/(workflow|session|outbox|httpapi)/|skills/|cmd/hopper/)'; then
			case " $pkgs " in *" ./internal/e2e "*) ;; *) pkgs="$pkgs ./internal/e2e" ;; esac
		fi
		if printf '%s\n' "$changed" | grep -q '^skills/'; then
			case " $pkgs " in *" ./skills "*) ;; *) pkgs="$pkgs ./skills" ;; esac
		fi
	fi
fi
pkgs=$(echo "$pkgs" | xargs)
if [ -z "$pkgs" ] && [ -n "${base:-}" ]; then
	echo "make test: no Go package changed since origin/main; ALL=1 runs everything"
	exit 0
fi
[ -n "$pkgs" ] || pkgs="./..."

echo "go test $race $pkgs with $(git --version)"
# shellcheck disable=SC2086 # race and pkgs are lists
exec go test $race $pkgs
