# Testing

```sh
make test-go           # go test -race ./...
make test-integration  # builds pc and drives it end to end (build tag: integration)
make test-dashboard    # TypeScript checks + unit/component tests
make lint              # golangci-lint v2.15.0 (.golangci.yml) + format check
make vuln              # govulncheck
go test -run=x -fuzz=FuzzValidate -fuzztime=30s ./internal/actions
```

## What is covered

- **Core security** (`internal/daemon/daemon_test.go`, in-process API with
  injected identities): permission escalation (MCP write/dangerous denied,
  unknown kind limited to `system.read`), approvals (only humans approve,
  bound to input and requester, single use/replay, rejected, pending),
  grants only from an interactive CLI, dashboard on-behalf-of headers honoured
  only from the dashboard peer, SSE events filtered by permission, oversized
  requests, task cancellation surviving the client request, audit records.
- `internal/approvals`: expiry with an injected clock, binding, replay.
- `internal/tasks`: completed/failed/panic/cancelled/timeout/interrupted,
  reconciliation after restart, pagination.
- `internal/events`: slow consumers never block publishers; filters;
  concurrent close.
- `internal/security`: peer classification against a fixture `/proc`.
- `internal/transport`: permissions, live/stale socket detection.
- `internal/config`: defaults, validation, and that
  `configs/config.example.toml` equals the defaults.
- `tests/integration`: `pc status/capabilities --json`, exit codes (3, 7, 8,
  2), daemon refusal of a second instance, graceful SIGTERM shutdown removing
  the socket, stale socket after SIGKILL, 413 for oversized bodies,
  `PROTOCOL_MISMATCH`, socket mode 0600.

## Linux adapters
Capability packages are tested with fixture `/proc`/`/sys` trees
(`linux.FS`) and fake `linux.Runner` outputs captured from real tools. Tests
never perform destructive or state-changing operations on the host
(no power actions, package operations, volume changes or service changes).

## Installer
`internal/install` is exercised with `HOME` and `XDG_*` pointing to a temp
directory and `PC_SYSTEMCTL` pointing to a fake script; it is never run
against the real user manager during development.

## Continuous integration

GitHub Actions (`.github/workflows/`) run on every push and pull request to
`main`:

- `ci.yml`: `go mod tidy` and `go generate` must leave no diff, `go vet`,
  `go test -race ./...`, integration tests, dashboard typecheck/tests/build,
  and a full `make build`.
- `lint.yml`: golangci-lint v2.15.0 with the repository configuration and
  `golangci-lint fmt --diff`.
- `govulncheck.yml`: on push/PR and weekly.
- `codeql.yml`: Go and TypeScript analysis, on push/PR and weekly.
- `release.yml`: GoReleaser on `v*` tags (linux amd64/arm64 archives with
  checksums).

The integration tests and capability tests must not depend on the host's
desktop session: GitHub runners have no Wayland session, PipeWire or KWin,
so tests rely on fixtures and fake runners, and the integration tests only
assert on the daemon lifecycle and on structure.

