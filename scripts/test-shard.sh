#!/bin/sh
# Runs one CI shard of `go test -race ./...`. The shards together are every
# test: "rest" is whatever package the named shards leave out, so a new
# package lands there, and workflow-1 and workflow-2 take alternate tests of
# internal/workflow. CI's test matrix must list every shard here.
# Usage: scripts/test-shard.sh e2e|workflow-1|workflow-2|session|store-httpapi|rest
set -eu
mod=github.com/column/hopper
e2e="$mod/internal/e2e"
workflow="$mod/internal/workflow"
session="$mod/internal/session"
store_httpapi="$mod/internal/store $mod/internal/httpapi"

shard=${1:-}
shift $#
case "$shard" in
e2e) pkgs=$e2e ;;
workflow-1 | workflow-2)
	half=${shard#workflow-}
	tests=$(go test -race -list . "$workflow" | grep -v '^ok ' | awk -v h="$half" 'NR % 2 == h % 2' | paste -sd '|' -)
	set -- -run "^($tests)\$"
	pkgs=$workflow
	;;
session) pkgs=$session ;;
store-httpapi) pkgs=$store_httpapi ;;
rest)
	pkgs=$(go list ./... | grep -vxF "$(printf '%s\n' $e2e $workflow $session $store_httpapi)")
	;;
*)
	echo "usage: $0 e2e|workflow-1|workflow-2|session|store-httpapi|rest" >&2
	exit 2
	;;
esac

# -count=1: CI keeps GOCACHE, and the test cache cannot see a change to the
# hopper binary that the e2e and session tests build and run. -parallel 8: the
# e2e and workflow tests mostly wait on other processes, so more of them run
# at once than the runner has cores.
# shellcheck disable=SC2086
exec go test -race -count=1 -parallel 8 "$@" $pkgs
