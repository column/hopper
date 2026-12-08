#!/bin/sh
# Sends messages to a live session one after another and reports whether each
# was confirmed by the session's prompt-submit hook.
# Usage: scripts/send-proof.sh <session> [count]
set -u
session=$1
count=${2:-20}

echo "os: $(uname -srm)"
echo "hopper: $(hopper version)"
echo "session: $session"
failed=0
i=1
while [ "$i" -le "$count" ]; do
	if out=$(hopper send "$session" "Proof message $i of $count. Reply with just the number $i." 2>&1); then
		echo "$i: $out"
	else
		echo "$i: FAILED: $out"
		failed=$((failed + 1))
	fi
	i=$((i + 1))
done
echo "$((count - failed))/$count confirmed"
[ "$failed" -eq 0 ]
