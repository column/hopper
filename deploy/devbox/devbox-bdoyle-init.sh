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
# Crit serves Ben's reviews on loopback, reached only through hopper's tunnel.
# v0.24.0 built from source with its deps bumped past their advisories
# (x/net, x/image, gorilla/websocket), checked 2026-12-09.
CRIT_COMMIT=f28f95bea6aa3a37e1a05ca0293a35a474ce93a3
CRIT_BUMPS="golang.org/x/net@v0.62.0 golang.org/x/image@v0.45.0 github.com/gorilla/websocket@v1.5.4-0.20240701034025-d67f41855da4"
CRIT_SHA256=0cf1a245bb5dfa3ccf52cc4624e39b8540b3f7af00f81507d68718c403a4717f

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
as_user "set -e; src=\$(mktemp -d); git clone -q https://github.com/tomasz-tomczyk/crit.git \$src; cd \$src; git checkout -q ${CRIT_COMMIT}
  export GOFLAGS=-mod=mod CGO_ENABLED=0; go get ${CRIT_BUMPS}; go mod tidy
  go build -trimpath -ldflags '-s -w -X main.version=0.24.0+hopper -X main.commit=${CRIT_COMMIT:0:7} -X main.date=2026-11-20' -o \$HOME/go/bin/crit ./cmd/crit
  cd /; rm -rf \$src"
echo "$CRIT_SHA256  $DEVHOME/go/bin/crit" | sha256sum -c -

# --- Claude Code (home volume, auto-update off via DISABLE_AUTOUPDATER) ---
as_user "curl -fsSL https://claude.ai/install.sh | bash -s ${CLAUDE_VERSION}"

# --- Boot services, SSH ---
loginctl enable-linger "$DEVUSER"
sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication no/' /etc/ssh/sshd_config
sed -i 's/^#*PermitRootLogin.*/PermitRootLogin no/' /etc/ssh/sshd_config
systemctl restart sshd

touch /var/lib/devbox-init.done
echo "devbox-init: done"
