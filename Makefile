VERSION ?= $(shell date +%Y%m%d-%H%M%S)
HOST ?= devbox-bdoyle
LDFLAGS := -X main.version=$(VERSION)

.PHONY: build build-all test vet install web deploy proof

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

test:
	go test -race ./...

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
deploy: build-all install
	deploy/deploy.sh $(HOST)
