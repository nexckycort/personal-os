# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
adheres to [Semantic Versioning](https://semver.org/) (pre-1.0: minor
versions may break compatibility).

## [Unreleased]

## [0.2.1] - 2026-12-07

### Added

- `pc mcp install claude` registers the MCP server in Claude Code (user scope)
  with `claude mcp add`, after confirmation; `pc mcp config --client claude`
  prints the `~/.claude.json` entry. README documents agent setup.

## [0.2.0] - 2026-12-07

### Added

- One-line installer: `curl -fsSL https://raw.githubusercontent.com/nexckycort/personal-os/main/install.sh | bash`
  downloads and verifies the latest release binary and runs `pc install`.
- `pc fs open` (`files.open`): open a file or folder inside the allowed roots
  with its default application; executables, launchers and symlinks are refused.
- `pc settings open|panels` (`settings.*`): open KDE System Settings on a panel
  by id or by name in English or the session language.
- `pc power profile` (`power.profile.get|set`): power-saver, balanced or
  performance via power-profiles-daemon.
- `pc power charge-limit` (`power.battery.charge_limit.get|set`): battery
  charge thresholds; setting them needs an approval and polkit (pkexec).
- Permissions `power.profile` and `power.battery`.

## [0.1.1] - 2026-12-07

### Added

- `pc upgrade` updates `pc` from GitHub Releases: it downloads the binary for
  this platform (latest stable release or `--version`), verifies its SHA-256
  against `checksums.txt`, atomically replaces the installed binary and
  restarts running services. `--check` only reports; development builds
  require `--force`.
- Every `v*` tag release publishes the bare `pc_<version>_linux_<arch>`
  binaries (amd64, arm64) next to the tar.gz archives.
- Git hooks in `.githooks` (file size limit, Go and dashboard lint/format,
  typecheck, commit message checks), enabled by `bun install` at the root.

### Changed

- `pc upgrade` installs a local build only with `--local`
  (`./dist/pc upgrade --local`).
- The repository is a Bun workspace; the dashboard app moved to `apps/dash`
  (package `@personal-os/dash`) and the lockfile to the root.
- Dependencies reduced and updated: own JSON Schema and MCP implementations
  replace google/jsonschema-go and the MCP Go SDK.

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


[Unreleased]: https://github.com/nexckycort/personal-os/compare/v0.2.1...HEAD
[0.2.1]: https://github.com/nexckycort/personal-os/releases/tag/v0.2.1
[0.2.0]: https://github.com/nexckycort/personal-os/releases/tag/v0.2.0
[0.1.1]: https://github.com/nexckycort/personal-os/releases/tag/v0.1.1
[0.1.0]: https://github.com/nexckycort/personal-os/releases/tag/v0.1.0
