#!/bin/sh
# Runs on the devbox. Installs hopper from the files beside this script
# (hopper, hopper.service, agent-instructions.md), and the box's AWS config,
# kubeconfig and access checks (aws-config, kubeconfig, access.yaml), runs the
# daemon under a systemd user unit and checks the box with hopper doctor. Agent
# sessions keep running through the restart.
# Usage: install.sh <owner>, the tailnet login allowed to call the daemon
set -eu

owner=${1:?usage: install.sh <tailnet login allowed to call the daemon>}
src=$(cd "$(dirname "$0")" && pwd)
bin=$HOME/.local/bin
config=$HOME/.config/hopper
units=$HOME/.config/systemd/user

install -d "$bin" "$units" "$HOME/.claude" "$HOME/.codex"
install -d -m 700 "$config"
install -m 755 "$src/hopper" "$bin/hopper.new"
mv -f "$bin/hopper.new" "$bin/hopper"
printf 'HOPPER_OWNER=%s\n' "$owner" >"$config/daemon.env.tmp"
mv -f "$config/daemon.env.tmp" "$config/daemon.env"
install -m 644 "$src/hopper.service" "$units/hopper.service"
install -m 644 "$src/agent-instructions.md" "$HOME/.claude/CLAUDE.md"
install -m 644 "$src/agent-instructions.md" "$HOME/.codex/AGENTS.md"

# Profiles assume devbox-readonly-$USER. A file this script did not write is
# kept beside the new one once, as <file>.before-hopper.
install_config() {
	dest=$1
	install -d -m 700 "$(dirname "$dest")"
	if [ -f "$dest" ] && ! grep -q 'deploy/install.sh' "$dest" && [ ! -e "$dest.before-hopper" ]; then
		cp -p "$dest" "$dest.before-hopper"
		echo "kept the old $dest as $dest.before-hopper"
	fi
	sed "s/DEVBOX_OWNER/$USER/g" "$2" >"$dest.tmp"
	chmod 600 "$dest.tmp"
	mv -f "$dest.tmp" "$dest"
}
install_config "$HOME/.aws/config" "$src/aws-config"
install_config "$HOME/.kube/config" "$src/kubeconfig"
install_config "$config/access.yaml" "$src/access.yaml"
echo "installed $("$bin/hopper" version) in $bin"

if [ "$(loginctl show-user "$USER" --property=Linger --value)" != yes ]; then
	loginctl enable-linger "$USER" || {
		echo "lingering is off, so the daemon would stop at logout. Run: sudo loginctl enable-linger $USER" >&2
		exit 1
	}
fi

systemctl --user daemon-reload
systemctl --user stop hopper
# A daemon started by hand, or by the tmux session the old deploy script used,
# still holds the home. The tmux server on -L hopper, with the agents, stays.
if pkill -TERM -f '^([^ ]*/)?hopper daemon'; then
	i=0
	while pgrep -f '^([^ ]*/)?hopper daemon' >/dev/null; do
		i=$((i + 1))
		[ "$i" -le 100 ] || { echo "a hopper daemon outside systemd did not stop" >&2; exit 1; }
		sleep 0.1
	done
fi
tmux kill-session -t =hopperd 2>/dev/null || true

systemctl --user enable --now hopper
i=0
until "$bin/hopper" task list >/dev/null 2>&1; do
	i=$((i + 1))
	[ "$i" -le 100 ] || {
		echo "the daemon is not answering on its socket" >&2
		journalctl --user -u hopper -n 20 --no-pager >&2
		exit 1
	}
	sleep 0.1
done
echo "daemon running under systemd: systemctl --user status hopper, journalctl --user -u hopper"
# Find the harnesses where the unit's sessions do, whatever shell ssh started.
PATH=$bin:$HOME/go/bin:/usr/local/go/bin:$PATH "$bin/hopper" doctor
echo "access: run hopper doctor --access to check AWS, Kubernetes and proxy reads and the denied calls"
