# Evaluated once, so the laptop and box builds of one deploy share a version.
ifeq ($(origin VERSION),undefined)
VERSION := $(shell date +%Y%m%d-%H%M%S)
endif
HOST ?= devbox-bdoyle
# COMMIT lets hopper up on the laptop see that the box runs another build.
COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

.PHONY: build build-all test vet install web deploy deploy-local proof land

# The page is built into internal/web/dist/page and embedded in the binary.
# Without npm (the devbox) hopper builds without it: the daemon does not need
# it, and `hopper up` says it is missing.
web:
	@if command -v npm >/dev/null; then \
		cd web && npm ci && npm test && npm run build; \
	else \
		echo "npm not found: building hopper without the page, which only hopper up needs"; \
	fi

build: web
	go build -ldflags "$(LDFLAGS)" -o bin/hopper ./cmd/hopper

build-all: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o bin/hopper-linux-amd64 ./cmd/hopper
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o bin/hopper-darwin-arm64 ./cmd/hopper

# On macOS the tests run Apple's /usr/bin/git, which runs the git-heavy
# packages about twice as fast as Homebrew's. PKGS narrows the run; RACE=
# drops -race, whose runtime now and then crashes or spins in a forked child
# on macOS before it execs. CI runs everything with -race on Linux.
RACE ?= 1
test:
	@if [ "$$(uname -s)" = Darwin ] && [ -x /usr/bin/git ]; then \
		d="$${TMPDIR:-/tmp}/hopper-test-git"; mkdir -p "$$d" && ln -sf /usr/bin/git "$$d/git"; \
		PATH="$$d:$$PATH"; export PATH; \
	fi; \
	echo "go test $(if $(RACE),-race )$(or $(PKGS),./...) with $$(git --version)"; \
	go test $(if $(RACE),-race )$(or $(PKGS),./...)

vet:
	go vet ./...

# Drives a scratch daemon end to end with the fake agent. It fails if any test
# in it was skipped (tmux missing fails rather than skips here) or none ran.
proof:
	@log=$$(mktemp); \
	HOPPER_E2E_REQUIRED=1 go test -race -v -count=1 ./internal/e2e > $$log 2>&1; status=$$?; \
	cat $$log; \
	if grep -q -- '--- SKIP' $$log; then echo "make proof: a test was skipped"; status=1; fi; \
	if ! grep -q -- '--- PASS' $$log; then echo "make proof: no test passed"; status=1; fi; \
	rm -f $$log; exit $$status

install: web
	go install -ldflags "$(LDFLAGS)" ./cmd/hopper

# Installs this checkout on the laptop and on the devbox, where the daemon runs
# under systemd, and pairs the laptop with it. deploy/README.md has the details.
# One deploy at a time from this laptop: the laptop install and the box's run
# under a lock (the box takes its own as well).
# deploy refuses a commit whose CI on main did not pass; FORCE=1 skips that,
# for an emergency rollback only.
deploy: export FORCE := $(FORCE)
deploy:
	scripts/deploy-check.sh
	$(MAKE) build-all VERSION=$(VERSION)
	python3 deploy/with-lock.py "$(HOME)/.cache/hopper-deploy.lock" \
		sh -c 'go install -ldflags "$(LDFLAGS)" ./cmd/hopper && deploy/deploy.sh $(HOST)'

# Installs this checkout on the devbox it runs on, as make deploy's box half
# does: what a coder on the box runs after landing a hopper change. It builds
# without the page, which only the laptop's hopper up serves, and leaves the
# laptop's hopper as it is until the next make deploy there.
deploy-local: export FORCE := $(FORCE)
deploy-local:
	@[ "$$(uname -s)" = Linux ] || { echo "deploy-local runs on the devbox; on the laptop, run make deploy"; exit 1; }
	scripts/deploy-check.sh
	@owner=$$(sed -n 's/^HOPPER_OWNER=//p' "$(HOME)/.config/hopper/daemon.env" 2>/dev/null); \
	[ -n "$$owner" ] || { echo "no HOPPER_OWNER in ~/.config/hopper/daemon.env: run make deploy from the laptop once"; exit 1; }; \
	stage=$$(mktemp -d); \
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o "$$stage/hopper" ./cmd/hopper && \
	cp deploy/install.sh deploy/hopper.service deploy/devbox/agent-instructions.md \
		deploy/devbox/aws-config deploy/devbox/kubeconfig deploy/devbox/access.yaml "$$stage/" && \
	sh "$$stage/install.sh" "$$owner"; rc=$$?; rm -rf "$$stage"; exit $$rc

# Lands this branch on main as one squash: make land TITLE="ENG-123: What it does"
# WAIT=1 waits for CI on it. AGENTS.md has the rules.
land: export TITLE := $(TITLE)
land: export WAIT := $(WAIT)
land:
	scripts/land.sh "$$TITLE"
