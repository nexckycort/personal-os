# Contributing to Personal OS

Thanks for your interest! Personal OS is a single Go binary (`pc`) plus an
embedded React dashboard. Read [AGENTS.md](AGENTS.md) first: it describes the
architecture and how to add a capability — it applies to humans too.

## Toolchain

- Go (version pinned in `.mise.toml`; `mise install` sets it up).
- Bun (canary, pinned in `.mise.toml`), only for the dashboard. The repo is a
  Bun workspace: the root `package.json` lists `apps/*` and owns the single
  `bun.lock`. Run `bun install` at the root.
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
| `make hooks` | enable the git hooks in `.githooks` (`bun install` already does it) |
| `make lint` | golangci-lint (pinned) + format check, dashboard `bun lint`/`bun fmt --check`, file-size limit |
| `make fmt` | apply gofmt/goimports (golangci-lint) and `bun fmt` |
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

## Git hooks

`bun install` at the repository root enables them through the root
`prepare` script (`git config core.hooksPath .githooks`), like husky does.
Without Bun, run `make hooks` once after cloning; Go has no install hooks.

- **pre-commit**
  - `check-staged-size`: rejects staged text files over 5000 tokens (~20 KB).
    Generated files marked `linguist-generated` in `.gitattributes` are exempt.
    Split big files by responsibility instead (same package for Go).
  - `lint-format-staged`: `golangci-lint fmt` + `golangci-lint run` on the
    staged Go files and their packages; `bun lint --staged --fix` and
    `bun fmt --staged` in `apps/dashboard`. Fixed files are re-staged; files
    with unstaged edits are refused.
  - `typecheck-staged`: `go build ./...` + `go vet` on touched packages;
    `bun run typecheck` for the dashboard.
- **commit-msg**: rejects AI-assistant attribution (co-author trailers or
  "Generated with" footers naming Claude/Anthropic).

Bypass once with `git commit --no-verify`; CI runs the same checks anyway.
