# ADR 003 — Typed Action Registry

Status: accepted

## Decision
Every capability is an action with a stable ID (`domain.noun[.verb]`)
registered from trusted Go code at start-up:

```go
actions.Register[In, Out](registry, actions.Definition{...}, handler)
```

- Input/output JSON Schemas are inferred from the Go types once at
  registration (`google/jsonschema-go`); unknown input fields are rejected.
  Inputs may implement `Validate() error` for semantic rules. Reflection is
  confined to registration and validation; handlers receive concrete types.
- Definitions carry name, description, category, capability, risk,
  permissions, privileged, timeout, dependencies, confirmation, dry-run,
  idempotency and mode (`sync` or `task`).
- Capabilities group actions under an availability check
  (`available|unavailable|degraded|permission_required`).
- One dispatcher (`daemon.Dispatcher.Execute`) serves the CLI, dashboard,
  MCP and automations: permission check → validation → dry-run check →
  availability → approval → run with timeout (or as a task) → audit + events.
- The registry is the single source for `pc actions`, MCP tools (ID with dots
  → underscores), dashboard capabilities and generated documentation.

Actions cannot be registered from requests; adding one requires code and a build.
