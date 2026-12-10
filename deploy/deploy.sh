#!/bin/sh
# Runs on the laptop, from `make deploy` once the build is done. Copies the
# linux build to the devbox over the tailnet, runs install.sh there, and pairs
# the laptop with the daemon if its saved token no longer works. Afterwards
# `hopper up` on the laptop talks to the devbox.
# Usage: deploy/deploy.sh <host>
set -eu

host=${1:?usage: deploy/deploy.sh <host>}
laptop_home=${HOPPER_HOME:-$HOME/.hopper}
cd "$(dirname "$0")/.."
laptop_bin="$(go env GOPATH)/bin/hopper"

# The owner is the tailnet login the daemon will see when this laptop calls it.
tailnet=$(tailscale status --json --peers=false)
owner=$(printf '%s' "$tailnet" | python3 -c 'import json,sys; s=json.load(sys.stdin); print(s["User"][str(s["Self"]["UserID"])]["LoginName"])')
suffix=$(printf '%s' "$tailnet" | python3 -c 'import json,sys; print(json.load(sys.stdin)["MagicDNSSuffix"])')
url=${DEVBOX_URL:-http://$host.$suffix:7467}

stage=$(ssh "$host" 'mktemp -d')
scp -q bin/hopper-linux-amd64 "$host:$stage/hopper"
scp -q bin/hopper-darwin-arm64 "$host:$stage/hopper-darwin-arm64"
scp -q deploy/install.sh deploy/hopper.service deploy/devbox/agent-instructions.md \
	deploy/devbox/aws-config deploy/devbox/kubeconfig deploy/devbox/access.yaml "$host:$stage/"
echo "$host: installing $("$laptop_bin" version) for $owner"
# shellcheck disable=SC2029 # $stage and $owner are expanded here on purpose
ssh "$host" "sh $stage/install.sh '$owner'; rc=\$?; rm -rf $stage; exit \$rc"

token=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("token", ""))' "$laptop_home/client.json" 2>/dev/null || true)
status=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" "$url/v1/view" || true)
if [ "$status" != 200 ]; then
	echo "laptop: pairing with $url (the saved token got $status)"
	# shellcheck disable=SC2088 # the devbox's shell expands ~
	token=$(ssh "$host" '~/.local/bin/hopper pair' | head -1)
	HOPPER_HOME=$laptop_home "$laptop_bin" up --pair "$url" -- "$token"
else
	echo "laptop: already paired with $url"
fi
echo "laptop: $("$laptop_bin" version) at $laptop_bin. Restart hopper up if it is running."
