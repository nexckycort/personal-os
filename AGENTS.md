# AGENTS.md — working on Personal OS

Personal OS is a local-first, AI-first programmable layer over Linux (Arch
first), shipped as one Go binary named `pc`. Read this before changing code.

## Toolchain

- Go 1.27 (pinned in `.mise.toml`; if `go` is not on PATH use
  `~/.local/share/mise/installs/go/1.27.4/bin/go`).
- Bun only for building the dashboard (`apps/dash`). Never needed at runtime.
- Single Go module: `github.com/nexckycort/personal-os`. Prefer the standard library. Already
  vendored-in dependencies: cobra (CLI + completions), BurntSushi/toml (config),
  modernc.org/sqlite (CGO-free SQLite), godbus/dbus/v5 (D-Bus),
  golang.org/x/sys (openat2, unix). JSON Schema (`internal/schema`), MCP
  (`internal/mcp`) and self-update (`internal/selfupdate`) are own code.
  Do not add dependencies without a concrete reason documented in the PR/ADR.

## Architecture in one screen

```
pc (CLI) ─┐
pc dash serve (dashboard server) ─┼─ HTTP over Unix socket ─► pc daemon serve
pc mcp serve (MCP stdio) ─┘          $XDG_RUNTIME_DIR/personal-os/daemon.sock
```

- The **daemon** is the only component that executes capabilities or opens
  SQLite. Clients never touch the DB or run OS commands for capabilities.
- Every capability call goes through `daemon.Dispatcher.Execute`:
  permission check → schema validation → dry-run check → availability →
  approval (dangerous/confirm) → run (sync with timeout, or task) → audit + events.
- **Client identity** comes from `SO_PEERCRED` + `/proc/<pid>/exe` +
  argv (`internal/security`). Never trust identifiers in payloads.
  Kinds: `cli`, `dashboard`, `dashboard_remote`, `mcp`, `automation`, `unknown`.
- **Permissions** per client kind: defaults in `internal/permissions/engine.go`
  (`Known`, `Defaults`) + persisted grants. New permissions must be added to `Known`.

## Adding a capability (the common task)

1. Create `internal/capabilities/<domain>/` with
   `func Register(r *actions.Registry, d capabilities.Deps)`.
2. In `Register`: `r.AddCapability(actions.Capability{ID, Description, Check})`
   where `Check` detects tools/D-Bus services (never install anything).
3. Register typed actions with `actions.Register[In, Out](r, def, handler)`.
   - IDs: `domain.noun[.verb]` (e.g. `audio.volume.set`). MCP tool names are the
     ID with dots → underscores.
   - Input/Output are Go structs with `json` tags; `jsonschema:"..."` tags give
     descriptions. Optional fields use `omitempty`. Inputs implementing
     `Validate() error` get semantic validation. Unknown input fields are rejected.
   - Set Risk (`read|write|dangerous`), Permissions, Timeout, Idempotent,
     DryRun (only if a real simulation exists), RequiresConfirmation,
     Privileged, Mode (`task` for long operations), Dependencies, Summarize.
   - Return `*protocol.Error` (e.g. `protocol.ErrUnavailable`, `protocol.Errorf(protocol.CodeInvalidInput, ...)`).
4. Add one line to `internal/daemon/register.go`.
5. Add CLI commands in `internal/cli/<domain>.go` using
   `func init() { addCommand(newXCmd) }` and `RunAction(app, cmd, id, input, humanPrinter)`.
   Every command: `Example:` text, `--json` support via `app.Output`.
6. Tests: parse fixtures (`tests/fixtures/` or `testdata/`) and a fake
   `linux.Runner`; never run destructive commands in tests.

## External commands

Use `linux.Runner` (`internal/platform/linux/exec.go`): no shell, separate
args, controlled env, timeouts, process-group kill, bounded output. Never
`sh -c`. Never `sudo`. Privileged operations go through `pkexec`/polkit and are
marked `Privileged: true`.

## Rules

- Do not mark roadmap items done if only scaffolding exists. Do not invent
  command outputs or APIs — verify on this machine (CachyOS, KDE Plasma Wayland/KWin).
- Do not modify the host system during development (no installs, no service
  changes, no power actions, no package operations). Read-only probing is fine.
- English for code, identifiers and technical docs.
- Commands that are not implemented must not appear in `pc help`.
- Run `go vet ./...` and `go test ./...` for the packages you touch.

## Layout

- `cmd/pc` — entry point. `internal/cli` — cobra commands.
- `internal/daemon` — API server, dispatcher, wiring. `internal/client` — Go client.
- `internal/protocol` — wire types (single source of truth for OpenAPI/TS).
- `internal/actions` registry · `internal/permissions` · `internal/approvals` ·
  `internal/audit` · `internal/tasks` · `internal/events` · `internal/security`.
- `internal/database` + `migrations/NNNN_name.sql` (append-only, numbered).
- `internal/capabilities/<domain>` — Linux adapters + actions.
- `internal/dashboard` (Go server) · `apps/dash` (React SPA).
- `internal/mcp` · `skills/` · `systemd/` · `docs/` · `tests/`.
