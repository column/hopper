#!/bin/sh
# Stands in for Claude Code in tests. Reports SessionStart, then treats each
# non-empty line typed into it as a prompt and reports UserPromptSubmit and Stop.
# A line "ask <question>" runs hopper ask with options yes and no; a line
# "brief <status>" runs hopper brief set. A blocked Stop is reported again, as
# Claude Code does once the model has answered the block.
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
	escaped=$(printf '%s' "$line" | sed 's/\\/\\\\/g; s/"/\\"/g')
	hook UserPromptSubmit ",\"prompt\":\"$escaped\""
	case "$line" in
	"ask "*) "$hopper" ask "${line#ask }" -o yes -o no ;;
	"brief "*) "$hopper" brief set --goal "fake goal" --status "${line#brief }" --next "fake next" ;;
	esac
	blocked=$(hook Stop '')
	if [ -n "$blocked" ]; then
		echo "blocked: $blocked" | cut -c1-60
		hook Stop ',"stop_hook_active":true'
	fi
done
