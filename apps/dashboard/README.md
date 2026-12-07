# Personal OS dashboard (SPA)

React 19 + TypeScript (strict) + TanStack Router/Query + Tailwind v4, built
with Vite into `internal/dashboard/web/dist` and embedded into `pc` with
`go:embed`. Bun is only needed to build; the shipped binary serves the static
files itself (`pc dash serve`).

```sh
bun install --frozen-lockfile
bun run build       # tsc --noEmit + vite build → internal/dashboard/web/dist
bun run test        # vitest (happy-dom)
bun run typecheck
```

Without a build, Go embeds `internal/dashboard/web/placeholder/index.html`, so
`go build` / `go test` never depend on Bun.

## Development

```sh
pc daemon serve &          # or pc daemon start
pc dash serve &            # http://127.0.0.1:8080
bun run dev                # Vite on :5173, proxies /api, /login, /pair to :8080
pc dash open --print       # replace 127.0.0.1:8080 with localhost:5173 in the link
```

## Data and types

- All data comes from the daemon through the dashboard's allowlisted `/api/*`
  endpoints. There are no mocks in production code.
- `src/api/types.gen.ts` is generated from the Go wire types (`make generate`,
  `go run ./cmd/gen-contract`); never edit it by hand.
- Pages discover actions at runtime (`/api/actions`) and degrade gracefully
  when an action is missing, not allowed or unavailable.
- Live updates arrive over SSE (`/api/events`): metrics
  (`system.metrics.updated`), approvals, tasks, audit and audio changes.
  Views show "live/polled" and mark data stale when updates stop.

## Security model (browser side)

- Login: `pc dash open` obtains a single-use, 60-second token from the
  dashboard's private control socket (`$XDG_RUNTIME_DIR/personal-os/dashboard.sock`,
  0600, same-UID peers only) and opens `/login?token=…`, which sets an
  HttpOnly, SameSite=Strict session cookie (12 h absolute, 2 h idle).
- The CSRF token is fetched from `/api/session` and kept in memory only; it is
  sent as `X-CSRF-Token` on unsafe requests. Origin and Host are validated
  server-side (DNS-rebinding protection). Nothing sensitive goes to
  localStorage.
- Dangerous actions go through the daemon approval flow: the daemon answers
  `approval_required`, the user confirms in a dialog, the dashboard approves
  and re-executes with the approval ID (single use, bound to action + input +
  session).
- The service worker caches only hashed static assets and icons — never API
  responses, events or HTML.
