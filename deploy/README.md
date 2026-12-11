# Running hopper on the devbox

The daemon runs on the devbox as a systemd user unit, so it keeps running with the laptop closed or asleep. The laptop runs only `hopper up`. Launching the box itself is in [`devbox/README.md`](devbox/README.md).

| What | Where on the box |
|---|---|
| Binary | `~/.local/bin/hopper` |
| Unit | `~/.config/systemd/user/hopper.service` (from [`hopper.service`](hopper.service)) |
| Owner allowed to call the HTTP API | `~/.config/hopper/daemon.env` (`HOPPER_OWNER`, written by the install) |
| Tokens (`LINEAR_API_KEY`) | `~/.config/hopper/env`, mode 0600. The daemon uses it to ingest tracked parents, move started tickets to In Progress and answer `hopper ticket`; every session inherits it, and uses it with column's `linear-cli` skill. Never `CLAUDE_CODE_OAUTH_TOKEN`: `hopper doctor` fails if it is there |
| Database | `~/.hopper/hopper.db`, on the home volume (hourly snapshots) |
| Agent sessions | tmux server `-L hopper`: `tmux -L hopper ls` |
| AWS and Kubernetes | `~/.aws/config` and `~/.kube/config` (from [`devbox/aws-config`](devbox/aws-config) and [`devbox/kubeconfig`](devbox/kubeconfig)): the laptop's profile and context names, each on the box's `devbox-readonly-<user>` role. The install rewrites them every time; a file it didn't write is kept once as `<file>.before-hopper` |
| Access checks | `~/.config/hopper/access.yaml` (from [`devbox/access.yaml`](devbox/access.yaml)), run by `hopper doctor --access` |
| Agent instructions | `~/.claude/CLAUDE.md` and `~/.codex/AGENTS.md` (from [`devbox/agent-instructions.md`](devbox/agent-instructions.md)) |
| Logs | `journalctl --user -u hopper` |

The daemon writes hopper's hooks and skills into `~/.hopper` each time it starts a session, so nothing else needs installing.

## Setup

1. Launch the box and do its first-launch setup ([`devbox/README.md`](devbox/README.md)). Claude must have been run by hand once, to log in, finish onboarding and accept the bypass-permissions warning; `hopper doctor` checks all three.
2. From this checkout on the laptop:
   ```
   make deploy                  # HOST=devbox-bdoyle by default
   ```
   This builds, installs `hopper` on the laptop, copies the linux build and [`install.sh`](install.sh) to the box over the tailnet and runs it. The install replaces the binary, writes the unit, turns on lingering if it is off, stops any daemon running outside systemd but scratch ones (`--dev`), starts the unit and runs `hopper doctor`. Last, it pairs the laptop with the daemon if the saved token no longer works. One deploy runs at a time: the laptop side waits on `~/.cache/hopper-deploy.lock` and the box's install on `~/.cache/hopper-install.lock`, each for up to 15 minutes. The install fails with `DEPLOY FAILED` unless the new daemon is active, still up 3 seconds later and passes doctor's daemon check.
3. On the laptop: `hopper up`.

Run `make deploy` again for every new build. On the box itself, `make deploy-local` does the box half: it checks the checkout is clean and on origin/main, builds the box binary and the laptop's darwin build (with the page) there and runs the same install. A hopper task's coder runs it after landing, as the repo's `deploy_command`; `hopper up` on the laptop sees the daemon run another commit and updates itself to that commit's darwin build, which the daemon serves from `~/.local/share/hopper/hopper-darwin-arm64`, once no run is in flight; when it can't, the page says why and to restart it. Restarting the daemon leaves the agents running: the unit uses `KillMode=process`, so systemd stops the daemon but not the tmux server, and the new daemon picks the sessions up again.

## Day to day

```
ssh devbox-bdoyle
hopper doctor                        # every check should say ok
hopper doctor --access               # AWS, kube and proxy reads work, and the denied calls are denied
systemctl --user status hopper
journalctl --user -u hopper -f
systemctl --user restart hopper      # agents keep running
tmux -L hopper attach -t =<session>  # the same terminal the page shows
```

The daemon listens on the box's tailnet IPv4 address, port 7467 (`--listen tailnet:7467`), looked up each time it starts, so it follows the box to a new address after a relaunch. At boot it may start before tailscale has an address; it exits and systemd starts it again five seconds later.

## Restoring the home volume from a snapshot

Data Lifecycle Manager snapshots every volume tagged `devbox-snapshot=hourly`: hourly, keeping 48, and daily, keeping 7. The home volume holds the database, the worktrees and the harness transcripts, so a restore brings all three back together as of the snapshot. Pushed commits, PRs, Linear and the laptop's run log are not on it.

Run these on the bastion, as for a launch:

```
export AWS_PROFILE=app-dev AWS_REGION=us-west-2
id=$(aws ec2 describe-instances --filters Name=tag:devbox-owner,Values=bdoyle Name=instance-state-name,Values=running,stopped --query 'Reservations[].Instances[].InstanceId' --output text)
old=$(aws ec2 describe-volumes --filters Name=tag:Name,Values=devbox-bdoyle-home --query 'Volumes[0].VolumeId' --output text)

# The latest completed snapshot, or pick an older one from the list.
aws ec2 describe-snapshots --owner-ids self --filters Name=volume-id,Values=$old Name=status,Values=completed \
  --query 'reverse(sort_by(Snapshots,&StartTime))[:5].[SnapshotId,StartTime]' --output table
snap=<snapshot id>

# Stop the box and set the old volume aside. Keep it until the restore checks out.
aws ec2 stop-instances --instance-ids $id && aws ec2 wait instance-stopped --instance-ids $id
aws ec2 detach-volume --volume-id $old && aws ec2 wait volume-available --volume-ids $old
aws ec2 create-tags --resources $old --tags Key=Name,Value=devbox-bdoyle-home-replaced
aws ec2 delete-tags --resources $old --tags Key=devbox-snapshot

# A new volume from the snapshot, under the name the launch script looks for.
new=$(aws ec2 create-volume --snapshot-id $snap --availability-zone us-west-2a --volume-type gp3 --encrypted \
  --tag-specifications 'ResourceType=volume,Tags=[{Key=Name,Value=devbox-bdoyle-home},{Key=devbox-owner,Value=bdoyle},{Key=devbox-snapshot,Value=hourly}]' \
  --query VolumeId --output text)
aws ec2 wait volume-available --volume-ids $new
aws ec2 attach-volume --volume-id $new --instance-id $id --device /dev/xvdf
aws ec2 start-instances --instance-ids $id
```

The filesystem keeps its UUID, so `/etc/fstab` mounts it at `/home/bdoyle` as before, and lingering starts the daemon. If the instance is gone, skip the stop, detach and attach steps and run the launch script instead; it finds the new volume by its name.

Then, from the laptop:

```
ssh devbox-bdoyle '~/.local/bin/hopper doctor'
hopper up
```

The snapshot is crash-consistent; SQLite recovers its write-ahead log on open. tmux sessions do not survive the stop, so the daemon records the sessions that were running as ended ("tmux session gone"). Restarting them is not automatic yet (REQ-17); start a new task for work that should go on. Once the box checks out, delete the old volume: `aws ec2 delete-volume --volume-id $old`.

## Rotating the pairing token

The laptop calls the daemon with a pairing token, saved in `~/.hopper/client.json` on the laptop; the daemon keeps only its hash. Rotate it when the laptop is replaced or the token may have leaked. A new token replaces the old one at once.

```
hopper up --pair http://devbox-bdoyle.tail3d4e4.ts.net:7467 -- "$(ssh devbox-bdoyle '~/.local/bin/hopper pair' | head -1)"
```

Restart `hopper up` if it is running. `make deploy` also pairs, but only when the saved token stops working.
