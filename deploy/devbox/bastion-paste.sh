mkdir -p ~/devbox-bdoyle && cd ~/devbox-bdoyle
cat > devbox-bdoyle-init.sh <<'EOF_devbox-bdoyle-init.sh'
#!/usr/bin/env bash
set -euo pipefail

DEVUSER=bdoyle
DEVHOME=/home/$DEVUSER
TS_AUTHKEY=__TS_AUTHKEY__
TS_HOSTNAME=devbox-bdoyle
TS_TAG=tag:bdoyle-devbox
LAPTOP_IPV4=100.123.180.55
LAPTOP_IPV6=fd7a:115c:a1e0::2801:b4cd
SSH_PUBKEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOjIY1RafhKAZwC+I/R30FwSt597AQvTf1JtkWqvXlJ0 bdoyle@column.com'

TAILSCALE_VERSION=1.104.7
GH_VERSION=2.106.0
GH_SHA256=a476449fa9625413c54a3734eded62e9e480e49f421ff08e7f3b3879c059a033
GO_VERSION=1.27.4
GO_SHA256=7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840
RG_VERSION=16.0.0
RG_SHA256=54268ab4643c00a290a29b0086066d64b3f56236dd805ec64629a86f9bd29fd0
PROTOC_VERSION=32.1
PROTOC_SHA256=e9c129c176bb7df02546c4cd6185126ca53c89e7d2f09511e209319704b5dd7e
COMPOSE_VERSION=v5.8.1
COMPOSE_SHA256=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359
CODEX_VERSION=0.172.0
CODEX_SHA256=a2342a8f7f68f088be30620ccfe9cb84162c93a6b56177855961cda3ed6be392
CLAUDE_VERSION=2.1.333
# The EKS clusters' minor (1.35); hopper doctor --access uses it with ~/.kube/config.
KUBECTL_VERSION=v1.35.11
KUBECTL_SHA256=eeddea383a302f9a633a292af1d886054c7cf152fb407f827f12bfe286dc46d6
GOLANGCI_VERSION=v2.15.0
MIGRATE_VERSION=v4.18.2
ZED_VERSION=v1.2.1

fetch() {
  local url=$1 sha=$2 out=$3
  curl -fsSL "$url" -o "$out"
  echo "$sha  $out" | sha256sum -c -
}

as_user() {
  sudo -u "$DEVUSER" -H bash -lc "$1"
}

# --- Tailnet firewall: loaded before Tailscale joins, so the tagged node is never open to the whole tailnet ---
dnf install -y nftables
mkdir -p /etc/nftables
cat > /etc/nftables/devbox-tailnet.nft <<NFT
table inet devbox_tailnet
flush table inet devbox_tailnet
table inet devbox_tailnet {
  chain input {
    type filter hook input priority filter - 10; policy accept;
    iifname != "tailscale0" accept
    ct state established,related accept
    ip saddr $LAPTOP_IPV4 accept
    ip6 saddr $LAPTOP_IPV6 accept
    ct state new drop
  }
}
NFT
grep -q devbox-tailnet.nft /etc/sysconfig/nftables.conf \
  || echo 'include "/etc/nftables/devbox-tailnet.nft"' >> /etc/sysconfig/nftables.conf
systemctl enable nftables
systemctl restart nftables
nft list table inet devbox_tailnet

# --- Tailscale ---
curl -fsSL https://pkgs.tailscale.com/stable/amazon-linux/2023/tailscale.repo -o /etc/yum.repos.d/tailscale.repo
dnf install -y "tailscale-${TAILSCALE_VERSION}"
systemctl enable --now tailscaled
KEYFILE=$(mktemp)
chmod 600 "$KEYFILE"
printf '%s' "$TS_AUTHKEY" > "$KEYFILE"
tailscale up --auth-key="file:$KEYFILE" --hostname="$TS_HOSTNAME" --advertise-tags="$TS_TAG"
shred -u "$KEYFILE"
tailscale status --self --peers=false

# --- User ---
if ! id "$DEVUSER" &>/dev/null; then
  dnf install -y zsh
  useradd -m -s /bin/zsh "$DEVUSER"
  echo "$DEVUSER ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/$DEVUSER
fi

# --- Home volume (attached as /dev/xvdf after the instance is running; nvme1n1 on Nitro) ---
for _ in {1..150}; do
  lsblk /dev/nvme1n1 &>/dev/null && break
  sleep 2
done
if lsblk /dev/nvme1n1 &>/dev/null; then
  FIRST_TIME=false
  if [[ -z "$(blkid -o value -s TYPE /dev/nvme1n1 2>/dev/null || true)" ]]; then
    mkfs.ext4 /dev/nvme1n1
    FIRST_TIME=true
  fi
  [[ "$FIRST_TIME" == "true" ]] && cp -a "$DEVHOME" /tmp/devuser-skel
  mount /dev/nvme1n1 "$DEVHOME"
  if [[ "$FIRST_TIME" == "true" ]]; then
    cp -a /tmp/devuser-skel/. "$DEVHOME/"
    rm -rf /tmp/devuser-skel
  fi
  HOME_UUID=$(blkid -o value -s UUID /dev/nvme1n1)
  grep -q "UUID=$HOME_UUID" /etc/fstab || echo "UUID=$HOME_UUID $DEVHOME ext4 defaults,nofail 0 2" >> /etc/fstab
else
  echo "WARNING: home volume not found; /home/$DEVUSER is on the root disk and will not persist" >&2
fi

mkdir -p "$DEVHOME/.ssh"
grep -qxF "$SSH_PUBKEY" "$DEVHOME/.ssh/authorized_keys" 2>/dev/null || echo "$SSH_PUBKEY" >> "$DEVHOME/.ssh/authorized_keys"
chmod 700 "$DEVHOME/.ssh"
chmod 600 "$DEVHOME/.ssh/authorized_keys"
chown -R "$DEVUSER:$DEVUSER" "$DEVHOME"

# --- Memory guardrails ---
SWAP_FILE=/swapfile
if ! swapon --show | grep -q "$SWAP_FILE"; then
  if [[ ! -f "$SWAP_FILE" ]]; then
    dd if=/dev/zero of="$SWAP_FILE" bs=1M count=16384 status=none
    chmod 600 "$SWAP_FILE"
    mkswap "$SWAP_FILE" >/dev/null
  fi
  swapon "$SWAP_FILE"
fi
grep -q "$SWAP_FILE" /etc/fstab || echo "$SWAP_FILE none swap sw 0 0" >> /etc/fstab
echo 'vm.swappiness=10' > /etc/sysctl.d/99-devbox-swappiness.conf
sysctl -q -w vm.swappiness=10
for svc in amazon-ssm-agent.service tailscaled.service; do
  mkdir -p "/etc/systemd/system/${svc}.d"
  printf '[Service]\nOOMScoreAdjust=-900\n' > "/etc/systemd/system/${svc}.d/10-oom.conf"
done
mkdir -p /etc/systemd/system/user-.slice.d
printf '[Slice]\nOOMScoreAdjust=250\n' > /etc/systemd/system/user-.slice.d/10-oom.conf
systemctl daemon-reload

# --- System packages ---
dnf install -y git make gcc tmux htop jq wget unzip socat nmap-ncat openssl mariadb105 python3 python3-pip python3-click docker
systemctl enable --now docker
usermod -aG docker "$DEVUSER"

# --- Binaries, checksum-verified ---
rm -f /etc/yum.repos.d/gh-cli.repo
fetch "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_amd64.tar.gz" "$GH_SHA256" /tmp/gh.tgz
tar -xzf /tmp/gh.tgz -C /tmp && install -m 755 "/tmp/gh_${GH_VERSION}_linux_amd64/bin/gh" /usr/local/bin/gh
rm -rf /tmp/gh.tgz "/tmp/gh_${GH_VERSION}_linux_amd64"

fetch "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" "$GO_SHA256" /tmp/go.tgz
rm -rf /usr/local/go && tar -C /usr/local -xzf /tmp/go.tgz && rm /tmp/go.tgz

fetch "https://github.com/BurntSushi/ripgrep/releases/download/${RG_VERSION}/ripgrep-${RG_VERSION}-x86_64-unknown-linux-musl.tar.gz" \
  "$RG_SHA256" /tmp/rg.tgz
tar -xzf /tmp/rg.tgz --strip-components=1 -C /usr/local/bin "ripgrep-${RG_VERSION}-x86_64-unknown-linux-musl/rg" && rm /tmp/rg.tgz

fetch "https://github.com/protocolbuffers/protobuf/releases/download/v${PROTOC_VERSION}/protoc-${PROTOC_VERSION}-linux-x86_64.zip" \
  "$PROTOC_SHA256" /tmp/protoc.zip
unzip -qo /tmp/protoc.zip -d /usr/local bin/protoc 'include/*' && rm /tmp/protoc.zip

mkdir -p /usr/local/lib/docker/cli-plugins
fetch "https://github.com/docker/compose/releases/download/${COMPOSE_VERSION}/docker-compose-linux-x86_64" \
  "$COMPOSE_SHA256" /usr/local/lib/docker/cli-plugins/docker-compose
chmod +x /usr/local/lib/docker/cli-plugins/docker-compose

fetch "https://github.com/openai/codex/releases/download/rust-v${CODEX_VERSION}/codex-x86_64-unknown-linux-musl.tar.gz" \
  "$CODEX_SHA256" /tmp/codex.tgz
tar -xzf /tmp/codex.tgz -C /tmp && install -m 755 /tmp/codex-x86_64-unknown-linux-musl /usr/local/bin/codex
rm -f /tmp/codex.tgz /tmp/codex-x86_64-unknown-linux-musl

fetch "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/amd64/kubectl" "$KUBECTL_SHA256" /tmp/kubectl
install -m 755 /tmp/kubectl /usr/local/bin/kubectl && rm /tmp/kubectl

# --- Shell profile (home volume) ---
for rc in .zshrc .bashrc; do
  touch "$DEVHOME/$rc"
  grep -q '# >>> devbox >>>' "$DEVHOME/$rc" || cat >> "$DEVHOME/$rc" <<'PROFILE'
# >>> devbox >>>
export GOPATH=$HOME/go
export GOMODCACHE=$GOPATH/mod
export GOCACHE=$GOPATH/cache
export GOBIN=$GOPATH/bin
export GOTOOLCHAIN=local
export PATH=$HOME/.local/bin:$PATH:/usr/local/go/bin:$GOBIN
export DISABLE_AUTOUPDATER=1
# <<< devbox <<<
PROFILE
  chown "$DEVUSER:$DEVUSER" "$DEVHOME/$rc"
done

# --- Go tools (home volume) ---
as_user "go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_VERSION}"
as_user "go install github.com/authzed/zed/cmd/zed@${ZED_VERSION}"
as_user "go install -tags mysql github.com/golang-migrate/migrate/v4/cmd/migrate@${MIGRATE_VERSION}"

# --- Claude Code (home volume, auto-update off via DISABLE_AUTOUPDATER) ---
as_user "curl -fsSL https://claude.ai/install.sh | bash -s ${CLAUDE_VERSION}"

# --- Boot services, SSH ---
loginctl enable-linger "$DEVUSER"
sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication no/' /etc/ssh/sshd_config
sed -i 's/^#*PermitRootLogin.*/PermitRootLogin no/' /etc/ssh/sshd_config
systemctl restart sshd

touch /var/lib/devbox-init.done
echo "devbox-init: done"
EOF_devbox-bdoyle-init.sh
cat > devbox-bdoyle-launch.sh <<'EOF_devbox-bdoyle-launch.sh'
#!/usr/bin/env bash
set -euo pipefail

REGION=us-west-2
AZ=us-west-2a
APP_DEV_ACCOUNT=017428941925
OWNER=bdoyle
NAME=devbox-bdoyle
INSTANCE_TYPE=m7i.4xlarge
HOME_GB=200
# devbox-instance-<owner> (terraform/prodv2/devbox-readonly.tf): the box's only AWS credentials, which can assume
# devbox-readonly-<owner> in each account and nothing else.
INSTANCE_PROFILE=${INSTANCE_PROFILE:-}
INIT_SCRIPT=${INIT_SCRIPT:-$(dirname "$0")/devbox-bdoyle-init.sh}

AWS=(aws --region "$REGION")

[[ -n "$INSTANCE_PROFILE" ]] || {
  echo "Set INSTANCE_PROFILE to the box's instance profile (devbox-instance-$OWNER) and retry." >&2
  exit 1
}

account=$("${AWS[@]}" sts get-caller-identity --query Account --output text)
if [[ "$account" != "$APP_DEV_ACCOUNT" ]]; then
  echo "Credentials are for account $account, not app-dev ($APP_DEV_ACCOUNT). Set AWS_PROFILE and retry." >&2
  exit 1
fi
[[ -f "$INIT_SCRIPT" ]] || { echo "Missing $INIT_SCRIPT" >&2; exit 1; }

existing=$("${AWS[@]}" ec2 describe-instances \
  --filters "Name=tag:devbox-owner,Values=$OWNER" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text)
if [[ -n "$existing" ]]; then
  echo "A devbox for $OWNER already exists: $existing" >&2
  exit 1
fi

vpc=$("${AWS[@]}" ec2 describe-vpcs --filters Name=is-default,Values=true --query 'Vpcs[0].VpcId' --output text)
subnet=$("${AWS[@]}" ec2 describe-subnets \
  --filters "Name=vpc-id,Values=$vpc" "Name=availability-zone,Values=$AZ" "Name=map-public-ip-on-launch,Values=true" \
  --query 'Subnets[0].SubnetId' --output text)
echo "VPC $vpc, subnet $subnet"

sg=$("${AWS[@]}" ec2 describe-security-groups \
  --filters "Name=vpc-id,Values=$vpc" "Name=group-name,Values=$NAME" \
  --query 'SecurityGroups[0].GroupId' --output text)
if [[ "$sg" == "None" ]]; then
  sg=$("${AWS[@]}" ec2 create-security-group --vpc-id "$vpc" --group-name "$NAME" \
    --description "$NAME: no inbound rules, reached over the tailnet" \
    --tag-specifications "ResourceType=security-group,Tags=[{Key=Name,Value=$NAME},{Key=devbox-owner,Value=$OWNER}]" \
    --query GroupId --output text)
  echo "Created security group $sg (no inbound rules)"
else
  echo "Using security group $sg"
fi

vol=$("${AWS[@]}" ec2 describe-volumes \
  --filters "Name=tag:Name,Values=$NAME-home" "Name=tag:devbox-owner,Values=$OWNER" \
  --query 'Volumes[0].VolumeId' --output text)
if [[ "$vol" == "None" ]]; then
  vol=$("${AWS[@]}" ec2 create-volume --availability-zone "$AZ" --size "$HOME_GB" --volume-type gp3 --encrypted \
    --tag-specifications "ResourceType=volume,Tags=[{Key=Name,Value=$NAME-home},{Key=devbox-owner,Value=$OWNER},{Key=devbox-snapshot,Value=hourly}]" \
    --query VolumeId --output text)
  echo "Created home volume $vol (${HOME_GB} GB)"
else
  "${AWS[@]}" ec2 create-tags --resources "$vol" --tags Key=devbox-snapshot,Value=hourly
  echo "Using home volume $vol"
fi

read -rsp "Tailscale auth key for $NAME (one-off, tag:bdoyle-devbox): " ts_authkey
echo
[[ "$ts_authkey" =~ ^tskey-auth-[A-Za-z0-9-]+$ ]] || { echo "That does not look like an auth key." >&2; exit 1; }

userdata=$(mktemp)
trap 'rm -f "$userdata"' EXIT
sed "s|^TS_AUTHKEY=.*|TS_AUTHKEY=$ts_authkey|" "$INIT_SCRIPT" > "$userdata"
unset ts_authkey

id=$("${AWS[@]}" ec2 run-instances \
  --image-id resolve:ssm:/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64 \
  --instance-type "$INSTANCE_TYPE" \
  --subnet-id "$subnet" \
  --security-group-ids "$sg" \
  --iam-instance-profile "Name=$INSTANCE_PROFILE" \
  --metadata-options "HttpTokens=required,HttpEndpoint=enabled,HttpPutResponseHopLimit=1" \
  --block-device-mappings 'DeviceName=/dev/xvda,Ebs={VolumeSize=50,VolumeType=gp3,Encrypted=true,DeleteOnTermination=true}' \
  --user-data "file://$userdata" \
  --tag-specifications \
    "ResourceType=instance,Tags=[{Key=Name,Value=$NAME},{Key=devbox-owner,Value=$OWNER}]" \
    "ResourceType=volume,Tags=[{Key=Name,Value=$NAME-root},{Key=devbox-owner,Value=$OWNER}]" \
  --query 'Instances[0].InstanceId' --output text)
echo "Launched $id; waiting for it to run"
"${AWS[@]}" ec2 wait instance-running --instance-ids "$id"

"${AWS[@]}" ec2 wait volume-available --volume-ids "$vol"
"${AWS[@]}" ec2 attach-volume --volume-id "$vol" --instance-id "$id" --device /dev/xvdf >/dev/null
echo "Attached $vol as /dev/xvdf (DeleteOnTermination=false: it outlives the instance)"

"${AWS[@]}" ec2 describe-instances --instance-ids "$id" \
  --query 'Reservations[0].Instances[0].{Id:InstanceId,State:State.Name,Imds:MetadataOptions.HttpTokens,Tags:Tags}' --output json
"${AWS[@]}" ec2 describe-volumes --volume-ids "$vol" \
  --query 'Volumes[0].{Id:VolumeId,Size:Size,DeleteOnTermination:Attachments[0].DeleteOnTermination,Tags:Tags}' --output json

cat <<EOF

Init takes several minutes. Follow it with:
  aws --region $REGION ec2 get-console-output --instance-id $id --latest --output text | tail -40
The box joins the tailnet as $NAME once the Tailscale step finishes.
EOF
EOF_devbox-bdoyle-launch.sh
chmod +x devbox-bdoyle-launch.sh && sha256sum devbox-bdoyle-init.sh devbox-bdoyle-launch.sh
