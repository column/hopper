#!/bin/sh
# Runs on the devbox. Installs hopper from the files beside this script
# (hopper, hopper.service, agent-instructions.md), and the box's AWS config,
# kubeconfig and access checks (aws-config, kubeconfig, access.yaml), runs the
# daemon under a systemd user unit and checks the box with hopper doctor. Agent
# sessions keep running through the restart. It fails, saying DEPLOY FAILED,
# unless the new daemon is active, stays up and passes doctor's daemon check.
# Usage: install.sh <owner>, the tailnet login allowed to call the daemon
set -eu

owner=${1:?usage: install.sh <tailnet login allowed to call the daemon>}
src=$(cd "$(dirname "$0")" && pwd)
bin=$HOME/.local/bin
config=$HOME/.config/hopper
units=$HOME/.config/systemd/user

# One install at a time: two deploys at once can swap each other's binary in
# half-written, or restart the daemon under the other's checks.
install -d "$HOME/.cache"
exec 9>"$HOME/.cache/hopper-install.lock"
if ! flock -n 9; then
	echo "another deploy is installing; waiting for it"
	flock -w 900 9 || { echo "DEPLOY FAILED: another deploy held the install lock for 15 minutes" >&2; exit 1; }
fi

fail() {
	echo "DEPLOY FAILED: $1" >&2
	journalctl --user -u hopper -n 20 --no-pager >&2 || true
	exit 1
}

install -d "$bin" "$units" "$HOME/.claude" "$HOME/.codex"
install -d -m 700 "$config"
new=$(mktemp "$bin/.hopper.XXXXXX")
cp "$src/hopper" "$new"
chmod 0755 "$new"
# A config the new build cannot read would stop its daemon from starting, so
# refuse before anything changes and leave the running daemon as it is.
if ! check=$("$new" daemon --check-config 2>&1); then
	rm -f "$new"
	echo "DEPLOY FAILED: this build cannot read the config; the running daemon is unchanged: $check" >&2
	exit 1
fi
mv -f "$new" "$bin/hopper"
[ -x "$bin/hopper" ] || fail "$bin/hopper is not executable"
# The laptop build of the same commit, which the daemon serves to hopper up.
if [ -f "$src/hopper-darwin-arm64" ]; then
	share=$HOME/.local/share/hopper
	install -d "$share"
	newmac=$(mktemp "$share/.hopper-darwin-arm64.XXXXXX")
	cp "$src/hopper-darwin-arm64" "$newmac"
	chmod 0755 "$newmac"
	mv -f "$newmac" "$share/hopper-darwin-arm64"
fi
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
# Scratch daemons (--dev, under their own HOPPER_HOME) are agents' tests in
# progress and keep running.
stale=$(pgrep -af '^([^ ]*/)?hopper daemon' | grep -v -e ' --dev' | cut -d' ' -f1 || true)
if [ -n "$stale" ]; then
	# shellcheck disable=SC2086 # one PID a word
	kill -TERM $stale 2>/dev/null || true
	i=0
	for pid in $stale; do
		while kill -0 "$pid" 2>/dev/null; do
			i=$((i + 1))
			[ "$i" -le 100 ] || { echo "a hopper daemon outside systemd did not stop" >&2; exit 1; }
			sleep 0.1
		done
	done
fi
tmux kill-session -t =hopperd 2>/dev/null || true

systemctl --user enable --now hopper
i=0
until [ "$(systemctl --user is-active hopper)" = active ] && "$bin/hopper" task list >/dev/null 2>&1; do
	i=$((i + 1))
	[ "$i" -le 300 ] || fail "the daemon is not active and answering on its socket after 30s"
	sleep 0.1
done
# A daemon that starts and then exits comes back under a new PID, or not at all.
pid=$(systemctl --user show hopper --property=MainPID --value)
sleep 3
[ "$(systemctl --user is-active hopper)" = active ] || fail "the daemon stopped within 3s of starting"
[ "$(systemctl --user show hopper --property=MainPID --value)" = "$pid" ] || fail "the daemon restarted within 3s of starting"
echo "daemon running under systemd: systemctl --user status hopper, journalctl --user -u hopper"
# Find the harnesses where the unit's sessions do, whatever shell ssh started.
report=$(PATH=$bin:$HOME/go/bin:/usr/local/go/bin:$PATH "$bin/hopper" doctor 2>&1) && doctor=0 || doctor=$?
echo "$report"
echo "$report" | grep -q '^ok  *daemon ' || fail "doctor's daemon check did not pass"
[ "$doctor" -eq 0 ] || { echo "DEPLOY FAILED: hopper doctor failed; the daemon is running" >&2; exit 1; }
echo "access: run hopper doctor --access to check AWS, Kubernetes and proxy reads and the denied calls"
