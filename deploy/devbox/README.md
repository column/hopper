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

## Locked out

The box is reachable only from the laptop's tailnet IPs. Its instance profile allows Session Manager's minimum, but `devbox shell` over SSM has not been tried on it.

1. **Laptop re-enrolled or replaced (new tailnet IP).** In the Tailscale admin console, edit the laptop device's IPv4 back to `100.123.180.55`. IPv4 alone is enough to get back in.
2. **That fails, or the box is broken.** Relaunch (above) with the new IPs in the init script. The home volume is reattached, so state is kept. The tailnet IP of the box changes; the name doesn't.

To see why a box isn't joining: `aws --profile app-dev --region us-west-2 ec2 get-console-output --instance-id <id> --latest --output text | tail -40` from the bastion.
