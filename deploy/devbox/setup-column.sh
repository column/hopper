#!/usr/bin/env bash
# Runs on the devbox, as its user. Prepares the box to build column tickets:
# the config's repos cloned, column's Go toolchain, golangci-lint and gopls at
# the versions column pins, the containers `make go_test` needs, and column's
# skills where every Claude and Codex session finds them, whatever repo its
# task runs in. Safe to run again: each step checks before it acts.
# Usage: setup-column.sh [hopper config], default ~/.config/hopper/config.yaml
# Running databases are left alone: column's local migrations drop and
# recreate each schema. RESET_DBS=1 recreates them at column's latest.
set -euo pipefail

# Pinned. golangci-lint and gopls are the versions in column's
# download-golangci-lint.sh and download-gopls.sh; Go is column's go.mod.
GO_VERSION=1.27.4
GOLANGCI_VERSION=v2.15.0
GOPLS_VERSION=v0.21.1

config=${1:-$HOME/.config/hopper/config.yaml}
column=$HOME/column
gobin=$(go env GOPATH)/bin

step() { printf '==> %s\n' "$*"; }
skip() { printf '    %s\n' "$*"; }
die() {
	printf 'setup-column: %s\n' "$*" >&2
	exit 1
}

[[ -f $config ]] || die "no hopper config at $config"

# repos prints "<path> <github>" for each repo in the config's repos block,
# written one per line as `name: {path: ..., github: ...}`.
repos() {
	awk '
		/^repos:/ { in_repos = 1; next }
		in_repos && /^[^ #]/ { in_repos = 0 }
		in_repos && /^  [a-z0-9_-]+: *\{/ {
			path = ""; gh = ""
			if (match($0, /path: *[^,}]+/)) { path = substr($0, RSTART, RLENGTH); sub(/path: */, "", path) }
			if (match($0, /github: *[^,}]+/)) { gh = substr($0, RSTART, RLENGTH); sub(/github: */, "", gh) }
			gsub(/ +$/, "", path); gsub(/ +$/, "", gh)
			if (path != "") print path, gh
		}
	' "$config"
}

step "Repos in $config"
while read -r path github; do
	path=${path/#\~/$HOME}
	if [[ -d $path/.git ]]; then
		skip "$path: cloned"
		continue
	fi
	[[ -n $github ]] || die "$path is missing and the config names no github repo to clone"
	git clone "https://github.com/$github.git" "$path"
done < <(repos)
[[ -d $column/.git ]] || die "$column is not a clone; add column to the config's repos"

step "$column at origin/main"
git -C "$column" fetch --quiet origin
branch=$(git -C "$column" rev-parse --abbrev-ref HEAD)
if [[ $branch != main ]]; then
	skip "on $branch, not main: left alone, so its skills may be stale"
elif [[ -n $(git -C "$column" status --porcelain) ]]; then
	skip "has local changes: left alone, so its skills may be stale"
else
	git -C "$column" merge --quiet --ff-only origin/main
	skip "at $(git -C "$column" log --oneline -1)"
fi

step "Go $GO_VERSION"
want=$(awk '$1 == "go" { print $2; exit }' "$column/go.mod")
[[ $want == "$GO_VERSION" ]] || die "column's go.mod wants Go $want; this script pins $GO_VERSION: update GO_VERSION and the box's Go"
have=$(go env GOVERSION)
[[ $have == "go$GO_VERSION" ]] || die "go is $have; the box's init script installs Go: update GO_VERSION there and relaunch, or install go$GO_VERSION"
if [[ -n $(go env GOEXPERIMENT) ]]; then
	die "GOEXPERIMENT is $(go env GOEXPERIMENT); column wants Go's defaults: go env -u GOEXPERIMENT"
fi
skip "$have"

# go_tool installs module@version unless bin already reports version.
go_tool() {
	local bin=$1 module=$2 version=$3 have
	have=$("$gobin/$bin" version 2>/dev/null | head -1 || true)
	if [[ $have == *"${version#v}"* ]]; then
		skip "$bin: $version"
		return
	fi
	GOROOT=$(go env GOROOT) PATH=$(go env GOROOT)/bin:$PATH go install "$module@$version"
	skip "$bin: installed $version"
}

step "Go tools"
go_tool golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint "$GOLANGCI_VERSION"
go_tool gopls golang.org/x/tools/gopls "$GOPLS_VERSION"

# link_skills links each of column's skills into dir, replacing links an
# earlier run made, and leaves anything else there alone.
link_skills() {
	local dir=$1 src name
	mkdir -p "$dir"
	for link in "$dir"/*; do
		[[ -L $link && $(readlink "$link") == "$column/.agents/skills/"* ]] && rm "$link"
	done
	for src in "$column"/.agents/skills/*/; do
		name=$(basename "$src")
		if [[ -e $dir/$name ]]; then
			skip "$dir/$name exists and is not column's: left alone"
			continue
		fi
		ln -s "${src%/}" "$dir/$name"
	done
	skip "$dir: $(find "$dir" -maxdepth 1 -type l -lname "$column/.agents/skills/*" | wc -l) of column's skills"
}

# linear-cli runs on the system python3 (3.9), with Amazon Linux's click and
# requests: dnf patches them, and PyPI's fixed requests and urllib3 need 3.10.
step "linear-cli's Python packages"
if rpm -q python3-click python3-requests >/dev/null; then
	skip "python3-click and python3-requests installed"
else
	sudo dnf install -y python3-click python3-requests
fi

step "Column skills for every session"
link_skills "$HOME/.claude/skills"
link_skills "$HOME/.agents/skills"

# DB_SERVICES are the containers column's db-up-local starts.
DB_SERVICES=(api_db card_db dashboard_db fakefed_db alerts_db goldsky_db)

# dockerhub_override writes a compose file that pulls DB_SERVICES' images,
# at the tags column pins, from Docker Hub's official library instead of
# prod's ECR pull-through cache, and prints its path. It lives outside
# ~/column so the checkout stays clean.
dockerhub_override() {
	local dir=${XDG_CACHE_HOME:-$HOME/.cache}/hopper file service image
	file=$dir/column-dockerhub.yml
	command -v jq >/dev/null || die "the Docker Hub fallback needs jq"
	mkdir -p "$dir"
	printf 'services:\n' >"$file.tmp"
	for service in "${DB_SERVICES[@]}"; do
		image=$(ECR_REGISTRY=ecr.invalid docker compose --project-directory "$column" -f "$column/docker-compose.yml" config --format json |
			jq -r --arg s "$service" '.services[$s].image // ""')
		[[ $image == ecr.invalid/ecr-public/docker/library/* ]] || die "$service's image is ${image:-missing}, not a Docker library image"
		printf '  %s:\n    image: docker.io/library/%s\n' "$service" "${image#ecr.invalid/ecr-public/docker/library/}" >>"$file.tmp"
	done
	mv -f "$file.tmp" "$file"
	printf '%s\n' "$file"
}

step "Test databases"
stopped=()
for service in "${DB_SERVICES[@]}"; do
	[[ $(docker inspect -f '{{.State.Running}}' "$service" 2>/dev/null || true) == true ]] || stopped+=("$service")
done
if [[ ${#stopped[@]} -eq 0 && ${RESET_DBS:-} != 1 ]]; then
	skip "all running: left alone; RESET_DBS=1 recreates them at column's latest, dropping their data"
else
	[[ ${#stopped[@]} -eq 0 ]] || skip "not running: ${stopped[*]}; bringing all up, which recreates every schema"
	# The images come through prod's ECR, which the box reads with its
	# read-only prod profile. The token lasts 12 hours, so log in each time.
	# shellcheck disable=SC2016
	registry=$(grep -o '\${ECR_REGISTRY:-[^}]*}' "$column/docker-compose.yml" | head -1 | sed 's/.*:-//; s/}//')
	compose_file=
	if [[ -z $registry ]]; then
		skip "column's compose names no ECR registry"
	elif token=$(aws --profile prod ecr get-login-password 2>/dev/null); then
		docker login --username AWS --password-stdin "$registry" <<<"$token" >/dev/null
		skip "logged in to $registry"
	else
		override=$(dockerhub_override)
		compose_file=$column/docker-compose.yml:$override
		skip "FALLBACK: the prod profile can't get an ECR login token, so the images come from Docker Hub"
		skip "at column's pinned tags, through $override:"
		awk '/^  [a-z_]+:$/ { service = $1 } /^    image:/ { print "      " service, $2 }' "$override"
	fi
	[[ -z $compose_file ]] || export COMPOSE_FILE=$compose_file
	# db-containers starts with rm -rf .tmp, which fails on Linux once MySQL
	# owns the data under it. MYSQL_CACHE_HIT=true skips only that rm;
	# migrate-local still recreates every schema.
	cache_hit=false
	[[ ! -d $column/.tmp ]] || cache_hit=true
	make -C "$column" --no-print-directory MYSQL_CACHE_HIT=$cache_hit db-up-local
fi
# db-up-local points column's configs at the containers, which flips a
# tracked symlink and leaves ~/column dirty. Tests run on the host.
make -C "$column" --no-print-directory link-host-configs
[[ -z $(git -C "$column" status --porcelain) ]] || skip "$column has local changes after the databases came up"

step "Done. Next: deploy/devbox/check-column.sh"
