# Development setup

- Go 1.27 and Bun canary (pinned in `.mise.toml`: `mise install`).
- `bun install` at the repository root installs the `apps/*` workspace and
  enables the git hooks (`core.hooksPath .githooks`).
- `make dev` builds `dist/pc` without the dashboard and runs the daemon in the
  foreground with debug logs.
- Use a throwaway environment to avoid touching your real installation:

```sh
export XDG_CONFIG_HOME=/tmp/pcdev/cfg XDG_DATA_HOME=/tmp/pcdev/data \
       XDG_STATE_HOME=/tmp/pcdev/state XDG_CACHE_HOME=/tmp/pcdev/cache
./dist/pc daemon serve --socket /tmp/pcdev/d.sock &
./dist/pc --socket /tmp/pcdev/d.sock status
```

Keep socket paths short (< 108 bytes).

- Client classification compares the peer's executable with the daemon's
  by inode: run the CLI from the **same** binary as the daemon
  (`./dist/pc`). A `go run` CLI against a `dist/pc` daemon is classified
  `unknown` (system.read only).
- `pc install` can be tried safely with `HOME`/`XDG_*` pointed at a temp dir and
  `--no-systemd`, or with `PC_SYSTEMCTL=/path/to/fake-systemctl`.

## Dashboard assets in development and tests
`internal/dashboard` embeds `web/dist` (filled by `make build-dashboard`) and
falls back to an embedded placeholder page when it is empty, so `go build` and
`go test` never require Bun. `pc doctor` reports which one is embedded.

## Generated contracts
`make generate` (`go generate ./...`) regenerates `api/openapi.yaml` and the
dashboard TypeScript types from `internal/protocol`. Do not edit generated files.
