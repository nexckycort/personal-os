# Personal OS build system. Production builds need Go and Bun; the resulting
# dist/pc needs neither.

MISE_GO := $(HOME)/.local/share/mise/installs/go/1.27.4/bin/go
GO ?= $(shell command -v go 2>/dev/null || echo $(MISE_GO))
BUN ?= bun

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PKG     := github.com/nexckycort/personal-os/internal/buildinfo
LDFLAGS := -s -w -X $(PKG).Version=$(VERSION) -X $(PKG).Commit=$(COMMIT) -X $(PKG).Date=$(DATE)

DASHBOARD_DIR := apps/dashboard

GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT := $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK   := $(GO) run golang.org/x/vuln/cmd/govulncheck@latest

.PHONY: all dev build build-dashboard build-go test test-go test-dashboard \
        test-integration lint fmt format vuln generate install clean

all: build

## dev: build the Go binary (placeholder dashboard assets) and run the daemon in the foreground
dev: build-go
	./dist/pc daemon serve --verbose

## build: dashboard -> contracts -> Go binary (dist/pc)
build: build-dashboard generate build-go

build-dashboard:
	@if [ -f $(DASHBOARD_DIR)/package.json ]; then \
		cd $(DASHBOARD_DIR) && $(BUN) install --frozen-lockfile && $(BUN) run build; \
	else \
		echo "build-dashboard: $(DASHBOARD_DIR) not present, skipping (placeholder assets will be embedded)"; \
	fi

build-go:
	@mkdir -p dist
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/pc ./cmd/pc

test: test-go test-dashboard

test-go:
	$(GO) test -race ./...

test-dashboard:
	@if [ -f $(DASHBOARD_DIR)/package.json ]; then \
		cd $(DASHBOARD_DIR) && $(BUN) run typecheck && $(BUN) run test; \
	else \
		echo "test-dashboard: $(DASHBOARD_DIR) not present, skipping"; \
	fi

test-integration:
	$(GO) test -tags integration -count=1 ./tests/integration/...

## lint: golangci-lint (pinned version, config in .golangci.yml) + formatting check
lint:
	$(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) fmt --diff

## fmt: apply gofmt + goimports through golangci-lint
fmt:
	$(GOLANGCI_LINT) fmt

format: fmt

## vuln: report known vulnerabilities in dependencies and the standard library
vuln:
	$(GOVULNCHECK) ./...

## generate: OpenAPI, JSON Schemas and dashboard TS types from internal/protocol
generate:
	$(GO) generate ./...
	$(GO) run ./cmd/gen-contract

install: build
	./dist/pc install

clean:
	$(GO) clean -testcache
	rm -rf dist
