# Personal OS

[![CI](https://github.com/nexckycort/personal-os/actions/workflows/ci.yml/badge.svg)](https://github.com/nexckycort/personal-os/actions/workflows/ci.yml)
[![Lint](https://github.com/nexckycort/personal-os/actions/workflows/lint.yml/badge.svg)](https://github.com/nexckycort/personal-os/actions/workflows/lint.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/nexckycort/personal-os.svg)](https://pkg.go.dev/github.com/nexckycort/personal-os)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Personal OS is a local-first, AI-first programmable layer over Linux (Arch
Linux first). It exposes your computer's capabilities — system information,
processes, audio, network, desktop, packages, services, workspaces,
automations — as typed, permissioned **actions** that humans, scripts,
dashboards and AI agents use through one daemon.

It ships as a single binary, `pc`:

| Mode | Command | Role |
|---|---|---|
| CLI | `pc status`, `pc sys memory`, … | Human/script client |
| Daemon | `pc daemon serve` | Owns the Action Registry, permissions, SQLite, Linux adapters |
| Dashboard | `pc dash serve` | Optional web UI/PWA (independent process) |
| MCP | `pc mcp serve` | MCP stdio server for AI agents (Codex, Claude Code, …) |

Everything works offline, without Docker, without cloud services and without
any runtime besides the binary. Clients talk to the daemon over HTTP on a
private Unix socket (`$XDG_RUNTIME_DIR/personal-os/daemon.sock`); the daemon
authenticates them with kernel peer credentials and applies per-client
permissions, approvals for dangerous actions and an audit log.

## Install

### Quick install

```sh
curl -fsSL https://raw.githubusercontent.com/nexckycort/personal-os/main/install.sh | bash
```

[`install.sh`](install.sh) downloads the latest release binary for your
architecture (x86_64 or aarch64), verifies it against `checksums.txt`, installs
it to `~/.local/bin/pc` and runs `pc install` (systemd user units, XDG
directories). It never uses sudo and does not enable the daemon; start it with
`pc daemon start` or `pc daemon enable`. Update later with `pc upgrade`.

Options go in the environment of `bash`, e.g.
`curl -fsSL …/install.sh | PC_VERSION=v0.1.1 bash`: `PC_VERSION` (a specific
release), `PC_INSTALL_DIR` (default `~/.local/bin`), `PC_NO_SETUP=1` (binary
only) and `PC_NO_SYSTEMD=1`.

### From a release

Every pushed `v*` tag publishes a release built by GoReleaser on
[GitHub Releases](https://github.com/nexckycort/personal-os/releases), with
`linux_amd64` and `linux_arm64` builds of each:

- `pc_<version>_linux_<arch>`: the bare binary.
- `personal-os_<version>_linux_<arch>.tar.gz`: the binary plus LICENSE,
  README, CHANGELOG and the systemd units.
- `checksums.txt`: SHA-256 of every asset.

```sh
v=0.1.1  # example version
curl -LO "https://github.com/nexckycort/personal-os/releases/download/v$v/pc_${v}_linux_amd64"
curl -LO "https://github.com/nexckycort/personal-os/releases/download/v$v/checksums.txt"
sha256sum --check --ignore-missing checksums.txt
install -m 0755 "pc_${v}_linux_amd64" ~/.local/bin/pc && pc install
```

Release binaries are static (no CGO) and embed the full dashboard.

### With `go install`

```sh
go install github.com/nexckycort/personal-os/cmd/pc@latest
```

This builds the CLI, daemon and MCP server, but **the dashboard is only a
placeholder page**: its compiled assets are not committed to the repository,
so `go install` cannot embed them. Use a release or build from source for the
web dashboard.

### From source

Requirements to **build**: Go 1.27 and Bun (dashboard only). Requirements to
**run**: Linux with systemd user sessions. Nothing runs as root.

```sh
make build            # dashboard → contracts → dist/pc
./dist/pc install     # ~/.local/bin/pc + systemd user units (asks to enable the daemon)
pc daemon start
pc status
pc dash start         # optional web dashboard on http://127.0.0.1:8080
pc dash open
```

`pc install` never installs distribution packages, never edits dotfiles,
never enables lingering and keeps the dashboard disabled. Missing optional
tools (wpctl, nmcli, bluetoothctl, …) are reported; the related capabilities
then answer `CAPABILITY_UNAVAILABLE`.

- `pc uninstall` stops services and removes the units and binary; data and
  configuration are kept. `pc uninstall --purge` also deletes them (asks first).
- `pc upgrade` updates to the latest GitHub release: it downloads the binary
  for your architecture, verifies it against `checksums.txt`, atomically
  replaces the installed binary and restarts running services (never sudo).
  `pc upgrade --check` only reports; `--version v0.2.0` picks a release;
  development builds need `--force`. `./dist/pc upgrade --local` installs a
  local build instead and downloads nothing.
- `pc doctor` diagnoses the installation read-only, also with the daemon stopped.

Without systemd you can always run the processes in the foreground:
`pc daemon serve`, `pc dash serve`, `pc mcp serve`.

## Use with AI agents (MCP)

Install `pc`, start the daemon and register the MCP server in your agent:

```sh
curl -fsSL https://raw.githubusercontent.com/nexckycort/personal-os/main/install.sh | bash
pc daemon enable && pc daemon start

pc mcp install codex      # Codex: codex mcp add personal-os -- ~/.local/bin/pc mcp serve
pc mcp install claude     # Claude Code (all projects): claude mcp add --scope user personal-os -- ~/.local/bin/pc mcp serve
pc skill install          # optional: Agent Skills that teach agents the pc commands
```

Each `install` shows the config change and asks first (`--yes` skips the
prompt). Other MCP clients: `pc mcp config --client generic` prints the
`mcpServers` JSON. Verify with `codex mcp get personal-os` or
`claude mcp get personal-os` (or `/mcp` inside Claude Code).

Agents start with **read-only** permissions. Grant writes from a terminal, one
by one, and see what is exposed with `pc mcp tools`:

```sh
pc permissions inspect mcp
pc permissions grant mcp applications.launch   # open apps, folders, settings panels
pc permissions grant mcp files.read            # with the above: pc fs open
pc permissions grant mcp display.write         # brightness
pc permissions grant mcp audio.write           # volume
pc permissions grant mcp power.profile         # power profile
```

Dangerous actions (power off, packages, battery charge limit…) still need a
human approval (`pc approvals approve <id>` or the dashboard); agents can never
approve their own requests. See [docs/capabilities/mcp.md](docs/capabilities/mcp.md).

## Quickstart (MVP)

```sh
pc status --json          # daemon + host summary
pc capabilities --json    # what this machine supports right now
pc sys memory
pc sys cpu
pc ps list
pc audio status
pc audio volume set 30
pc mcp tools              # tools exposed to AI agents
pc dash start && pc dash status && pc dash open && pc dash stop
pc status                 # the daemon keeps running after the dashboard stops
```

Discover everything else from the daemon itself:

```sh
pc actions list                      # every registered action, risk, availability
pc actions inspect audio.volume.set  # schemas and metadata
pc action run audio.volume.set --input '{"volume":50}'
```

`pc help` and `pc <command> --help` list only implemented commands, each with
examples.

## Security in short

- Client identity comes from `SO_PEERCRED` and the peer executable, never from
  the payload. Client kinds: `cli`, `dashboard`, `dashboard_remote`, `mcp`,
  `automation`, `unknown`.
- MCP agents get non-sensitive read permissions only; grant more explicitly:
  `pc permissions grant mcp audio.write` (interactive terminal only).
- Dangerous actions require an approval bound to the exact action, input,
  requester and expiry, usable once. Agents can never approve.
- Every execution is audited (`pc audit list`); inputs are stored as hashes.
- Personal OS is an authorization layer, **not a sandbox**: see
  [docs/security/model.md](docs/security/model.md).

## Output and exit codes

Every data command accepts `--json`. JSON goes to stdout only; logs, prompts
and progress go to stderr. JSON shapes are the protocol types in
`internal/protocol` (documented in `api/openapi.yaml`); fields are only added,
never renamed or removed within protocol v1. Errors with `--json` print
`{"error":{"code":"…","message":"…","details":{…}}}` on stdout.

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | generic error (also: `pc doctor` found failures) |
| 2 | usage error |
| 3 | daemon unavailable |
| 4 | permission denied / privilege required |
| 5 | capability unavailable |
| 6 | approval required, invalid or rejected |
| 7 | not found (action, task, approval, …) |
| 8 | invalid input / dry-run unsupported / ambiguous target |
| 124 | timeout |
| 130 | cancelled |

Global flags: `--json --verbose --quiet --timeout --dry-run --socket --config --no-color`.

## Shell completion

```sh
pc completion bash > ~/.local/share/bash-completion/completions/pc
pc completion zsh  > "${fpath[1]}/_pc"
pc completion fish > ~/.config/fish/completions/pc.fish
```

## Configuration

`~/.config/personal-os/config.toml` — optional; see
[configs/config.example.toml](configs/config.example.toml) for every key and
its default. Data lives in `~/.local/share/personal-os/personal-os.db`
(SQLite, owned by the daemon), state in `~/.local/state/personal-os/`.

## Development

See [AGENTS.md](AGENTS.md), [docs/development/setup.md](docs/development/setup.md),
[docs/development/testing.md](docs/development/testing.md) and the ADRs in
[docs/architecture/](docs/architecture/). Status per phase: [ROADMAP.md](ROADMAP.md).

```sh
make dev               # Go-only build + daemon in the foreground
make test              # go test -race ./... + dashboard tests
make test-integration  # end-to-end tests of the real binary
make lint
```

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md) and [CHANGELOG.md](CHANGELOG.md).
Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE) © Nestor Cortina
