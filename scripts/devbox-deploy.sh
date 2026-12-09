#!/bin/sh
# Builds this checkout, installs it on the laptop and the devbox, restarts the
# devbox daemon and pairs the laptop with it if its token no longer works.
# Afterwards `hopper up` on the laptop talks to the devbox. Restarting the
# daemon leaves tmux sessions running.
# Usage: scripts/devbox-deploy.sh
set -eu

host=${DEVBOX_HOST:-devbox-bdoyle}
url=${DEVBOX_URL:-http://devbox-bdoyle.tail3d4e4.ts.net:7467}
owner=${DEVBOX_OWNER:-bdoyle@column.com}
laptop_home=${HOPPER_HOME:-$HOME/.hopper}

cd "$(dirname "$0")/.."
make build-all install
laptop_bin="$(go env GOPATH)/bin/hopper"

echo "devbox: installing $("$laptop_bin" version) on $host"
scp -q bin/hopper-linux-amd64 "$host:.local/bin/hopper.new"
# shellcheck disable=SC2087 # $owner is expanded here on purpose
ssh -T "$host" sh -s <<EOF
set -eu
mv -f ~/.local/bin/hopper.new ~/.local/bin/hopper
if pkill -TERM -f '^hopper daemon'; then
	i=0
	while pgrep -f '^hopper daemon' >/dev/null; do
		i=\$((i + 1))
		[ "\$i" -le 100 ] || { echo "the old daemon did not stop" >&2; exit 1; }
		sleep 0.1
	done
fi
tmux kill-session -t =hopperd 2>/dev/null || true
addr=\$(tailscale ip -4):7467
# Sessions inherit the daemon's environment, and claude lives in ~/.local/bin.
# PATH is set in the command: the shell tmux starts resets it.
tmux new-session -d -s hopperd \
	"PATH=\$HOME/.local/bin:/usr/local/bin:/usr/bin LANG=C.UTF-8 ~/.local/bin/hopper daemon --listen \$addr --owner $owner 2>&1 | tee -a ~/hopperd.log"
i=0
until ss -ltn | grep -q " \$addr "; do
	i=\$((i + 1))
	[ "\$i" -le 100 ] || { echo "the daemon is not listening on \$addr; see ~/hopperd.log" >&2; tail -5 ~/hopperd.log >&2; exit 1; }
	sleep 0.1
done
echo "devbox: daemon \$(~/.local/bin/hopper version) listening on \$addr"
EOF

token=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("token", ""))' "$laptop_home/client.json" 2>/dev/null || true)
status=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" "$url/v1/view" || true)
if [ "$status" != 200 ]; then
	echo "laptop: pairing with $url (the saved token got $status)"
	token=$(ssh "$host" '~/.local/bin/hopper pair' | head -1)
	HOPPER_HOME=$laptop_home "$laptop_bin" up --pair "$url" "$token"
else
	echo "laptop: already paired with $url"
fi
echo "laptop: $("$laptop_bin" version) at $laptop_bin. Restart hopper up if it is running."
