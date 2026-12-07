# Roadmap

Status legend: **done** = implemented and verified (tests and/or manual run
on the reference machine: CachyOS, KDE Plasma 6 Wayland); **in progress** =
code exists but is not yet verified end to end; **planned** = not started.
Scaffolding alone never counts as done.

## Phase 1 — Foundation

| Item | Status | Verification |
|---|---|---|
| Go module, single binary `pc` | done | `make build-go` |
| CLI (cobra, global flags, `--json`, exit codes, completion) | done | integration tests (`tests/integration`) |
| Daemon (`pc daemon serve`, graceful shutdown, timeouts, concurrency limit, request size limit, protocol version header) | done | integration + `internal/daemon` tests |
| Unix socket transport (0600, stale socket detection, single instance) | done | `internal/transport` tests, integration lifecycle test |
| Client | done | `internal/client` tests |
| Protocol (versioned wire types, structured errors, request/execution IDs) | done | |
| Action Registry (typed handlers, JSON Schema inference + validation) | done | `internal/actions` tests + fuzz |
| Permission Engine (per client kind, persisted grants) | done | `internal/permissions`, `internal/daemon` tests |
| Authentication (SO_PEERCRED + exe inode + argv) | done | `internal/security` fixture tests; manual |
| Approvals (bound, single-use, expiring) | done | `internal/approvals`, `internal/daemon` tests |
| Configuration (XDG, TOML, validation) | done | `internal/config` tests |
| Capability Discovery | done | `pc capabilities --env` on the reference machine |
| SQLite (migrations, WAL, busy timeout, backup) | done | `internal/database` tests |
| Audit log | done | `internal/audit`, `internal/daemon` tests |
| Task Manager (detached from clients, cancel, reconcile interrupted) | done | `internal/tasks` tests |
| Event Bus (bounded, non-blocking, filtered, permission-filtered SSE) | done | `internal/events`, `internal/daemon` tests |
| systemd user units + `pc install/uninstall/upgrade` | done | sandboxed HOME + fake systemctl; not run against the real user manager |
| `pc doctor` | done | manual run (daemon stopped and running) |

First vertical slice `pc status --json → socket → daemon → auth → permissions →
dispatcher → system capability → /proc` — **done** (integration test).

## Phase 2 — System Control — **done** (read paths verified live; state-changing paths unit-tested)

| Item | Status | Verification |
|---|---|---|
| System info, CPU (deltas), memory, temperatures, battery, metrics, health | done | live on CachyOS |
| Storage: disks, usage, mounts | done | live; `storage.health` returns PRIVILEGE_REQUIRED (smartctl needs root) |
| Processes: list, inspect | done | live |
| Processes: terminate (PID-reuse check, SIGTERM default, approval) | done | unit test on a spawned child + dashboard approval smoke |
| Telemetry collector (on demand / history + retention) | done | live SSE + history |
| Services: list/status/logs (user + system) | done | live |
| Services: start/stop/restart | implemented | command construction tests only |
| Packages: list/search/info/updates/orphans | done | live |
| Packages: install/remove/update (pkexec, full upgrades only, approval) | implemented | `--dry-run` via `pacman --print` live; real path not run |
| Network: status/interfaces/routes/connections, Wi-Fi status/scan | done | live |
| Wi-Fi connect/disconnect/on/off, power lock/suspend/reboot/shutdown | implemented | fakes only (never run on the host) |
| Audio (PipeWire: pw-dump + wpctl) | done | live, incl. `volume set` to the current value |
| Bluetooth status/devices | done | live (BlueZ D-Bus); write actions unit-tested |

## Phase 3 — Desktop Control — **mostly done** (KWin/KDE Wayland)

| Item | Status | Verification |
|---|---|---|
| Session/compositor detection | done | live |
| Windows list (KWin script over D-Bus), desktops info/list | done | live |
| Window focus/close/min/max/move, desktop switch | implemented | unit tests only |
| Applications list/search/running | done | live |
| Applications launch/close | implemented | unit tests only |
| Displays list, brightness get | done | live (kscreen-doctor, org.kde.ScreenBrightness) |
| Brightness set, clipboard set/clear, media control | implemented | unit tests only |
| Clipboard get, notifications send, screenshots (Spectacle) | done | live |
| Settings panels list (KDE, bilingual search), power profile get, battery charge limit get | done | live |
| Settings open, files open (xdg-open), power profile set, battery charge limit set (pkexec helper) | implemented | unit tests only |
| Other compositors (Hyprland, Sway, GNOME, i3) | planned | report CAPABILITY_UNAVAILABLE |

## Phase 4 — AI Integration — **done**

| Item | Status | Verification |
|---|---|---|
| MCP stdio server, dynamic tools from allowed actions | done | stdio smoke + in-process e2e |
| Approval workflow for agents (`personal_os_execute_approved`, agents never approve) | done | e2e test |
| Agent-specific permissions (`mcp` kind, read-only defaults, grants) | done | tests |
| Codex config (`pc mcp config`, `pc mcp install codex` via `codex mcp add`) | done | verified against codex-cli 0.174.0 in a temp CODEX_HOME |
| Claude Code config (`pc mcp install claude` via `claude mcp add --scope user`) | done | verified against Claude Code 2.1.337 in a temp CLAUDE_CONFIG_DIR |
| Agent Skills (16, embedded) + `pc skill` install/status | done | temp-dir install tests |

## Phase 5 — Dashboard — **done locally** (browser/PWA not visually verified)

| Item | Status | Verification |
|---|---|---|
| Independent server, embedded SPA, restricted `/api` allowlist, SSE relay | done | smoke + tests |
| Local auth (one-time token via private socket → HttpOnly cookie), CSRF, Origin/Host checks | done | tests + smoke |
| `pc dash start/stop/restart` with runtime drop-in overrides | implemented | drop-in tests; real systemd path not run |
| Overview, processes, services, audio, activity, actions explorer, settings | done | build + unit tests; not opened in a browser |
| PWA manifest + service worker (static assets only) | implemented | served; not installed in a browser |

## Phase 6 — Productivity — **done**

| Item | Status | Verification |
|---|---|---|
| Workspaces via systemd transient user units | done | live throwaway workspace, cleaned up |
| Automation engine (declarative, same dispatcher, `automation` kind) | done | live + tests |
| Scheduler (at/every/cron+TZ, missed-run policy) | done | tests |
| Files (openat2 RESOLVE_BENEATH, FreeDesktop trash) | done | live in temp roots + security tests |
| Containers (Docker/Podman API over unix socket) | done | read live; writes against a fake engine |

## Phase 7 — Remote Access — **partial**

Device pairing, HTTPS-only remote mode, revocation and the read-only
`dashboard_remote` kind are implemented and tested over loopback with a
self-signed cert. Not verified with Tailscale or a phone; no Tailscale
autodetection yet; TLS paths come from flags/env, not config.toml.

## Phase 8 — Advanced Agent Control — **planned**

Conversational agent UI, Codex sessions, streaming, tool visibility.

## Phase 9 — Remote Desktop — **planned**

Portal/PipeWire-based streaming, input control with consent.
