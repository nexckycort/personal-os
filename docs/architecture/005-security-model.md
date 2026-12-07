# ADR 005 — Security model

Status: accepted. Full description: [docs/security/model.md](../security/model.md).

## Decision
- Security is enforced only in the daemon.
- Identity = `SO_PEERCRED` uid/pid + `/proc/<pid>/exe` inode equality with the
  daemon binary + subcommand → client kind (`cli`, `dashboard`,
  `dashboard_remote`, `mcp`, `automation`, `unknown`).
- Permissions are per client kind: built-in defaults plus persisted grants,
  changeable only from an interactive CLI.
- Risk (`read/write/dangerous`) and privilege elevation are independent
  dimensions.
- Dangerous actions need single-use approvals bound to action, input hash,
  requester, execution and expiry; only humans approve.
- Every attempt is audited with input hashes, not inputs.

## Consequences
This is an authorization layer, not a sandbox: same-UID processes can
impersonate the CLI by executing `pc`. The documentation says so and
recommends OS isolation for untrusted agents.
