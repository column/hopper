VERSION ?= $(shell date +%Y%m%d-%H%M%S)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: build build-all test vet install

build:
	go build -ldflags "$(LDFLAGS)" -o bin/hopper ./cmd/hopper

build-all:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o bin/hopper-linux-amd64 ./cmd/hopper
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o bin/hopper-darwin-arm64 ./cmd/hopper

test:
	go test -race ./...

vet:
	go vet ./...

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/hopper
