#!/bin/sh
# Stands in for Claude Code in tests. Reports SessionStart, then treats each
# non-empty line typed into it as a prompt and reports UserPromptSubmit and Stop.
# With --drop-first it loses the confirmation of the first prompt.
# Usage: fakeharness.sh <hopper binary> [--drop-first]
set -u
hopper=$1
drop_first=${2:-}

hook() {
	printf '{"session_id":"fake-%s"%s}' "$HOPPER_SESSION" "$2" | "$hopper" hook "$1"
}

hook SessionStart ',"source":"startup"'
while IFS= read -r line; do
	[ -n "$line" ] || continue
	echo "got: $line"
	if [ "$drop_first" = --drop-first ]; then
		drop_first=
		continue
	fi
	hook UserPromptSubmit ",\"prompt\":\"$line\""
	hook Stop ''
done
