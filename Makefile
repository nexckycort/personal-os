# Personal OS build system. Production builds need Go and Bun; the resulting
# dist/pc needs neither.

MISE_GO := $(HOME)/.local/share/mise/installs/go/1.27.4/bin/go
GO ?= $(shell command -v go 2>/dev/null || echo $(MISE_GO))
BUN ?= bun

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PKG     := personal-os/internal/buildinfo
LDFLAGS := -s -w -X $(PKG).Version=$(VERSION) -X $(PKG).Commit=$(COMMIT) -X $(PKG).Date=$(DATE)

DASHBOARD_DIR := apps/dashboard

.PHONY: all dev build build-dashboard build-go test test-go test-dashboard \
        test-integration lint format generate install clean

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

lint:
	$(GO) vet ./...
	@out=$$(gofmt -l cmd internal systemd tests skills 2>/dev/null); \
		if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	@if command -v staticcheck >/dev/null; then staticcheck ./...; else echo "staticcheck not installed, skipping"; fi

format:
	gofmt -w cmd internal systemd tests

generate:
	$(GO) generate ./...

install: build
	./dist/pc install

clean:
	$(GO) clean -testcache
	rm -rf dist
