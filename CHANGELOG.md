# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
adheres to [Semantic Versioning](https://semver.org/) (pre-1.0: minor
versions may break compatibility).

## [Unreleased]

## [0.1.0] - 2026-12-07

### Added

- Single `pc` binary with CLI, daemon (`pc daemon serve`), dashboard server
  (`pc dash serve`) and MCP stdio server (`pc mcp serve`).
- Daemon on a private Unix socket with SO_PEERCRED client classification,
  per-client-kind permissions, input-bound single-use approvals, audit log,
  background tasks, event bus (SSE) and SQLite persistence with migrations.
- Typed Action Registry with JSON Schemas; OpenAPI and TypeScript types
  generated from the Go protocol types.
- Linux capabilities: system, CPU, memory, temperatures, battery, telemetry,
  processes, storage, services, packages (pacman, polkit), power (logind),
  network and Wi-Fi (NetworkManager), audio (PipeWire), media (MPRIS),
  notifications, clipboard, displays and brightness, applications, windows
  and virtual desktops on KWin, screenshots, Bluetooth (BlueZ), files
  (openat2-contained, FreeDesktop trash) and containers (Docker/Podman API).
- Workspaces as systemd transient user units, declarative automations and a
  scheduler (at/every/cron with time zones).
- Embedded React dashboard (PWA) with one-time-token login, CSRF and
  Origin/Host protection, runtime port/remote overrides and device pairing
  for HTTPS remote access.
- MCP tools generated from allowed actions, Codex registration and 16
  embedded Agent Skills with `pc skill install`.
- `pc install`/`uninstall`/`upgrade`, `pc doctor`, systemd user units,
  shell completion.
- Repository tooling: golangci-lint configuration, CI (tests with race
  detector, integration tests, lint, govulncheck, CodeQL), Dependabot,
  GoReleaser, MIT license and contribution/security policies.

[Unreleased]: https://github.com/nexckycort/personal-os/commits/main

[Unreleased]: https://github.com/nexckycort/personal-os/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/nexckycort/personal-os/releases/tag/v0.1.0
