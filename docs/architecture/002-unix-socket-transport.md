# ADR 002 — HTTP over a Unix domain socket

Status: accepted

## Decision
The daemon serves `net/http` on `$XDG_RUNTIME_DIR/personal-os/daemon.sock`
and never opens a TCP port. JSON bodies, versioned paths (`/v1/...`), the
`X-PC-Protocol` header (mismatch → `PROTOCOL_MISMATCH`, HTTP 426) and an
`X-Request-ID` on every response. Events use SSE (`GET /v1/events`).

- Socket file 0600; parent runtime directory created 0700.
- Stale socket detection: if the file exists, the daemon dials it;
  `ECONNREFUSED` means stale → removed; a live answer → refuse to start
  ("another daemon is already listening").
- Paths ≥ 108 bytes are rejected with a clear error.
- Limits: 1 MiB request bodies (`REQUEST_TOO_LARGE`), a concurrency limit
  (`daemon.max_concurrent`, `BUSY`), header read timeout, per-action timeouts.
- The Go client (`internal/client`) maps connection failures to
  `ErrDaemonUnavailable` with instructions; the CLI exits with code 3.

## Why not gRPC/D-Bus/custom framing
HTTP keeps the protocol inspectable (`curl --unix-socket`), gives us
streaming, cancellation (request context) and backpressure (TCP-like flow
control on the socket) from the standard library, and maps directly to the
OpenAPI contract consumed by the dashboard.
