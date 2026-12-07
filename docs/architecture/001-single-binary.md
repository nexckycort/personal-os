# ADR 001 — Single binary, multiple processes

Status: accepted

## Context
Personal OS must install without Docker, Node or other runtimes, run under
systemd, and keep the daemon independent from optional interfaces.

## Decision
One Go binary, `pc`, with execution modes selected by subcommand:
`pc <command>` (CLI), `pc daemon serve`, `pc dash serve`, `pc mcp serve`.
Each mode runs as its own process; systemd manages the persistent ones
(`pc-daemon.service`, `pc-dashboard.service`). The `serve` modes run in the
foreground, handle SIGINT/SIGTERM and shut down gracefully; there is no
self-daemonization.

The dashboard SPA is built by Bun at build time and embedded with `go:embed`
(`internal/dashboard/web/dist`). When it has not been built, a placeholder
page is embedded instead so `go build`/`go test` never depend on Bun.
systemd units are embedded too (`systemd/embed.go`) and written by `pc install`.
Builds are `CGO_ENABLED=0 -trimpath` with version info injected through
`-ldflags` (`internal/buildinfo`); SQLite uses the pure-Go `modernc.org/sqlite`.

## Consequences
- One artifact to install, upgrade (`pc upgrade`) and audit.
- The process kind is also an identity signal (see ADR 005).
- The binary is ~20 MB; acceptable.
