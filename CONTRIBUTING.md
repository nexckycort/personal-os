# Contributing to Personal OS

Thanks for your interest! Personal OS is a single Go binary (`pc`) plus an
embedded React dashboard. Read [AGENTS.md](AGENTS.md) first: it describes the
architecture and how to add a capability — it applies to humans too.

## Toolchain

- Go (version pinned in `.mise.toml`; `mise install` sets it up).
- Bun, only to build and test the dashboard in `apps/dashboard`.
- Linux with systemd user sessions to run the daemon. Development happens on
  Arch-based systems; other distributions may report capabilities as
  unavailable.

## Common tasks

| Command | What it does |
|---|---|
| `make build` | dashboard → contracts → `dist/pc` |
| `make build-go` | Go binary only (placeholder dashboard assets) |
| `make dev` | build and run the daemon in the foreground |
| `make test` | `go test -race ./...` + dashboard typecheck/tests |
| `make test-integration` | daemon lifecycle tests (`-tags integration`) |
| `make lint` | golangci-lint (pinned) + format check |
| `make fmt` | apply gofmt/goimports via golangci-lint |
| `make vuln` | govulncheck |
| `make generate` | regenerate OpenAPI, JSON Schemas and TS types |

Generated files (`api/`, `apps/dashboard/src/api/types.gen.ts`) must be
regenerated with `make generate` and committed; CI fails when they are stale.

## Ground rules

- Every capability goes through the daemon's dispatcher; clients never run
  OS commands or open SQLite.
- Never use a shell (`sh -c`) or `sudo`; use `linux.Runner` with separate
  arguments. Privileged operations go through polkit/`pkexec`.
- Tests must not modify the host: use fixtures and fake runners for
  anything destructive (power, packages, services, windows, files outside
  temp dirs).
- Don't announce commands in `pc help` that aren't implemented, and don't
  mark roadmap items done when only scaffolding exists.
- Code, identifiers and technical docs are in English.

## Commits and pull requests

- Use [Conventional Commits](https://www.conventionalcommits.org/)
  (`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`, `deps:`); the
  release changelog is generated from them.
- Keep PRs focused; include tests and update docs/ROADMAP when behaviour
  changes.
- CI (tests with `-race`, integration, lint, govulncheck, CodeQL, dashboard
  build) must pass.
- Security issues: see [SECURITY.md](SECURITY.md) — never in public issues.

By contributing you agree that your contributions are licensed under the
[MIT License](LICENSE).
