# Evaluated once, so the laptop and box builds of one deploy share a version.
ifeq ($(origin VERSION),undefined)
VERSION := $(shell date +%Y%m%d-%H%M%S)
endif
HOST ?= devbox-bdoyle
# COMMIT lets hopper up on the laptop see that the box runs another build.
COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null)
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT)

.PHONY: build build-all test vet lint install web deploy deploy-local proof land scratch scratch-down

# The page is built into internal/web/dist/page and embedded in the binary.
# Without npm (the devbox) hopper builds without it: the daemon does not need
# it, and `hopper up` says it is missing.
web:
	@if command -v npm >/dev/null; then \
		cd web && npm ci && npm run build; \
	else \
		echo "npm not found: building hopper without the page, which only hopper up needs"; \
	fi

build: web
	go build -ldflags "$(LDFLAGS)" -o bin/hopper ./cmd/hopper

build-all: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o bin/hopper-linux-amd64 ./cmd/hopper
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o bin/hopper-darwin-arm64 ./cmd/hopper

# Tests the packages this branch changes; scripts/test.sh has the rules.
# ALL=1 runs everything, PKGS names packages, RACE=1 adds -race (make land does).
test: export PKGS := $(PKGS)
test: export ALL := $(ALL)
test: export RACE := $(RACE)
test:
	@scripts/test.sh

vet:
	go vet ./...

# .golangci.yml is the config; make test lints the packages it tests.
lint:
	@command -v golangci-lint >/dev/null || { echo "install golangci-lint v2: brew install golangci-lint, or see golangci-lint.run"; exit 1; }
	golangci-lint run ./...

# A scratch daemon and paired hopper up with the fake agent and fake gh, on
# their own tmux server: make scratch PORT=7600, then make scratch-down PORT=7600.
scratch: export PORT := $(PORT)
scratch:
	@scripts/scratch.sh up

scratch-down: export PORT := $(PORT)
scratch-down:
	@scripts/scratch.sh down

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
# deploy refuses a dirty tree or a commit not on origin/main; FORCE=1 skips
# that, for an emergency rollback only.
deploy: export FORCE := $(FORCE)
deploy:
	scripts/deploy-check.sh
	$(MAKE) build-all VERSION=$(VERSION)
	python3 deploy/with-lock.py "$(HOME)/.cache/hopper-deploy.lock" \
		sh -c 'go install -ldflags "$(LDFLAGS)" ./cmd/hopper && deploy/deploy.sh $(HOST)'

# Installs this checkout on the devbox it runs on, as make deploy's box half
# does: what a coder on the box runs after landing a hopper change. The box
# daemon builds without the page, which only the laptop's hopper up serves; the
# darwin build beside it has the page, and hopper up updates itself from it.
deploy-local: export FORCE := $(FORCE)
deploy-local:
	@[ "$$(uname -s)" = Linux ] || { echo "deploy-local runs on the devbox; on the laptop, run make deploy"; exit 1; }
	scripts/deploy-check.sh
	@owner=$$(sed -n 's/^HOPPER_OWNER=//p' "$(HOME)/.config/hopper/daemon.env" 2>/dev/null); \
	[ -n "$$owner" ] || { echo "no HOPPER_OWNER in ~/.config/hopper/daemon.env: run make deploy from the laptop once"; exit 1; }; \
	stage=$$(mktemp -d); \
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o "$$stage/hopper" ./cmd/hopper && \
	(cd web && npm ci --silent && npm run build --silent) && \
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o "$$stage/hopper-darwin-arm64" ./cmd/hopper && \
	cp deploy/install.sh deploy/hopper.service deploy/devbox/agent-instructions.md \
		deploy/devbox/aws-config deploy/devbox/kubeconfig deploy/devbox/access.yaml "$$stage/" && \
	sh "$$stage/install.sh" "$$owner"; rc=$$?; rm -rf "$$stage"; exit $$rc

# Lands this branch on main as one squash: make land TITLE="ENG-123: What it does"
# AGENTS.md has the rules.
land: export TITLE := $(TITLE)
land: export RACE := $(RACE)
land:
	scripts/land.sh "$$TITLE"
