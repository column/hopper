# devbox-bdoyle (ENG-39145)

`devbox-bdoyle.tail3d4e4.ts.net`, app-dev, `tag:bdoyle-devbox`. Home volume `devbox-bdoyle-home` (200 GB, hourly snapshots) holds everything that matters and outlives the instance.

- `devbox-bdoyle-launch.sh`: run on the bastion. Security group with no inbound rules, home volume, instance with IMDSv2 required and the `devbox-instance-bdoyle` instance profile, user-data from the init script.
- `devbox-bdoyle-init.sh`: user-data. Tailnet firewall, Tailscale join, home volume, pinned and checksum-verified tools.
- `bastion-paste.sh`: both scripts as one paste for the bastion. After editing either, regenerate it:
  ```
  (echo 'mkdir -p ~/devbox-bdoyle && cd ~/devbox-bdoyle'; for f in devbox-bdoyle-init.sh devbox-bdoyle-launch.sh; do echo "cat > $f <<'EOF_$f'"; cat $f; echo "EOF_$f"; done; echo 'chmod +x devbox-bdoyle-launch.sh && sha256sum devbox-bdoyle-init.sh devbox-bdoyle-launch.sh') > bastion-paste.sh
  ```
- `agent-instructions.md`: the box's `~/.claude/CLAUDE.md` and `~/.codex/AGENTS.md`, installed by `make deploy`. The GitHub token cannot run workflows, so agents hand Ben the command instead.

## Launch or relaunch

1. **Tailscale auth key** (admin console → Settings → Keys): reusable off, ephemeral off, pre-approved on, 1-day expiry, tag `tag:bdoyle-devbox`.
2. **If the laptop's tailnet IPs changed**, update `LAPTOP_IPV4` / `LAPTOP_IPV6` in `devbox-bdoyle-init.sh` (`tailscale ip` on the laptop).
3. **On the bastion**, paste `bastion-paste.sh`. It writes `~/devbox-bdoyle/` and prints checksums:
   ```
   6dd0e6f9bd3f696635f51103a7ebc97921aa51a2abd5cfe7f60b4f6e4d28023c  devbox-bdoyle-init.sh
   8747a9fcb43f78355ffcf109c5470b716384e54fa379f3731ad4f1ba83a45285  devbox-bdoyle-launch.sh
   ```
   (They change if you edit the IPs.) Then:
   ```
   AWS_PROFILE=app-dev INSTANCE_PROFILE=devbox-instance-bdoyle ~/devbox-bdoyle/devbox-bdoyle-launch.sh
   ```
   `INSTANCE_PROFILE` is required: it is the box's only AWS credentials, which can assume `devbox-readonly-bdoyle` in each account and nothing else (`terraform/prodv2/devbox-readonly.tf` in the monorepo; apply it first). The script prompts for the auth key, reuses the security group and home volume, and refuses if a `devbox-owner=bdoyle` instance exists (terminate it first).

   A box launched before the instance profile existed gets it from the bastion, without a relaunch:
   ```
   AWS_PROFILE=app-dev aws --region us-west-2 ec2 associate-iam-instance-profile --instance-id <id> --iam-instance-profile Name=devbox-instance-bdoyle
   ```
4. Follow init with `ssh devbox-bdoyle 'sudo tail -f /var/log/cloud-init-output.log'` until `devbox-init: done`.

A relaunch keeps logins, tokens, repos and Go tools (all on the home volume). Only first launch needs the steps below.

## First-launch setup (on the box)

```
ssh -L 1455:localhost:1455 devbox-bdoyle

install -d -m 700 ~/.config/hopper && install -m 600 /dev/null ~/.config/hopper/env
echo 'set -a; . ~/.config/hopper/env; set +a' >> ~/.zshrc
claude                           # /login, Claude account; open the URL in the laptop browser and paste the code back
codex login                      # open the URL in the laptop browser; callback goes over the tunnel
read -rs LK && echo "LINEAR_API_KEY=$LK" >> ~/.config/hopper/env && unset LK
read -rs "GT?GitHub token: " && echo "$GT" | gh auth login --with-token && unset GT
gh auth setup-git
git config --global user.name "Ben Doyle"
git config --global user.email bdoyle@column.com
git clone https://github.com/column/column.git ~/column
git clone https://github.com/column/hopper.git ~/hopper
infocmp -x xterm-ghostty | ssh devbox-bdoyle -- tic -x -   # from the laptop
```

Run `claude` once more after `/login` and accept the bypass-permissions warning (hopper starts sessions in that mode). Then install hopper with `make deploy` from the laptop ([`../README.md`](../README.md)).

Claude logs in with your claude.ai account, not `claude setup-token`, so sessions get Slack and the other claude.ai connectors; a setup token only covers inference. Never put `CLAUDE_CODE_OAUTH_TOKEN` in `~/.config/hopper/env`: hopper drops it from sessions anyway, and every other Claude on the box would lose its connectors.

GitHub token: fine-grained at github.com/settings/personal-access-tokens/new, resource owner `column`, all repositories, Contents and Pull requests read/write, Actions read, nothing else.

## Column dev environment (ENG-39216)

After hopper is installed, on the box from `~/hopper`:

```
deploy/devbox/setup-column.sh      # repos, Go tools, test DBs, column's skills for every session
deploy/devbox/check-column.sh      # one PASS/FAIL/WARN line per check; paste the output on the ticket
```

`setup-column.sh` is safe to rerun: it fast-forwards `~/column` (when clean, on main) and relinks column's skills into `~/.claude/skills` and `~/.agents/skills`, so a session gets them whatever repo its task runs in. It leaves out `linear-cli`: sessions use `hopper ticket` and `hopper comment`. It reads the repos from `~/.config/hopper/config.yaml`; pass another config, such as `deploy/devbox/config.yaml`, as its argument.

The test databases' images come through prod's ECR. Until devbox-readonly in prod can get an ECR login token, the script says FALLBACK and pulls the same tags from Docker Hub's official images, through a compose override in `~/.cache/hopper`. A rerun leaves the databases alone when all are running, since column's local migrations drop and recreate each schema; `RESET_DBS=1` recreates them at column's latest.

By hand, once:
- Copy Claude plugins from the laptop, and only the user skills that are not tape's or named like hopper's (`code`, `pr`, `review`, `review-loop`, `hopper`): those would shadow hopper's own. The check fails if one is there.

agent-guard on the box is optional and deferred; `check-column.sh` only warns about it.

Then the rate-limit spike, one run per harness, and fill in [`docs/spike-rate-limits.md`](../../docs/spike-rate-limits.md):
```
scripts/spike-load.sh --sessions 20 --harness claude
scripts/spike-load.sh --sessions 20 --harness codex
```

## Locked out

The box is reachable only from the laptop's tailnet IPs. Its instance profile allows Session Manager's minimum, but `devbox shell` over SSM has not been tried on it.

1. **Laptop re-enrolled or replaced (new tailnet IP).** In the Tailscale admin console, edit the laptop device's IPv4 back to `100.123.180.55`. IPv4 alone is enough to get back in.
2. **That fails, or the box is broken.** Relaunch (above) with the new IPs in the init script. The home volume is reattached, so state is kept. The tailnet IP of the box changes; the name doesn't.

To see why a box isn't joining: `aws --profile app-dev --region us-west-2 ec2 get-console-output --instance-id <id> --latest --output text | tail -40` from the bastion.
