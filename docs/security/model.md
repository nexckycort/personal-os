# Security model

All security decisions are made in the daemon. The CLI, dashboard server,
MCP server and skills are untrusted clients: they may be buggy or driven by an
agent, so they never enforce anything on their own.

## Concepts kept separate

| Concept | Where |
|---|---|
| Identity | `internal/security` — who the peer process is |
| Authentication | Unix socket (0600, same UID) + `SO_PEERCRED` |
| Authorization / permissions | `internal/permissions` — per client kind |
| Risk | action metadata: `read`, `write`, `dangerous` |
| Approval | `internal/approvals` — human confirmation of one invocation |
| Privilege elevation | action metadata `privileged`; polkit/`pkexec` only, never sudo |
| Audit | `internal/audit` — every attempt, inputs hashed |

## Identity

1. The socket lives in `$XDG_RUNTIME_DIR/personal-os/` (0700) and is created
   0600. Other users cannot connect.
2. On every connection the daemon reads `SO_PEERCRED` (pid, uid, gid). A uid
   different from the daemon's is rejected (`UNAUTHENTICATED`).
3. The peer's `/proc/<pid>/exe` is compared by inode with the daemon's own
   executable. If it is the `pc` binary, the first non-flag argument selects the
   kind: `mcp` → `mcp`, `dash` → `dashboard`, anything else → `cli`. Any other
   executable (curl, scripts, other programs) is `unknown` and may only use
   `system.read`.
4. `interactive` is true when the peer's stdin is a terminal
   (`/proc/<pid>/fd/0` → `/dev/pts/*` or `/dev/tty*`).
5. The dashboard server may refine identity per request with
   `X-PC-On-Behalf-Of` (web session/device) and `X-PC-Remote: 1`
   (→ `dashboard_remote`). These headers are ignored from any other peer.

Identifiers in request bodies are never trusted.

## Default permissions per client kind

| Kind | Default |
|---|---|
| `cli` | all permissions (dangerous actions still require approval) |
| `dashboard` (local) | all except `permissions.write` |
| `dashboard_remote` | non-sensitive reads + `approvals.read` |
| `mcp` | non-sensitive reads only (no clipboard, files, screenshots, input) |
| `automation` | none; automations carry explicit grants |
| `unknown` | `system.read` |

Extra permissions are granted per kind with `pc permissions grant <kind>
<permission>` and revoked with `pc permissions revoke`. Grants can only be
changed from the CLI at an interactive terminal.

## Approvals

Actions with risk `dangerous` (when `security.require_dangerous_action_approval`
is on) or `requires_confirmation` return `approval_required` with an approval
ID. An approval is bound to:

- the action ID,
- SHA-256 of the canonical (key-sorted) JSON input,
- the requesting client ID (`kind:pid` or dashboard subject),
- the execution ID that created it,
- an expiry (`security.approval_ttl`, default 5 minutes),
- the approver identity, recorded on resolution.

It can be consumed exactly once (atomic `UPDATE … WHERE status='approved'`),
so it cannot be replayed or reused for another input. Only humans approve:
the CLI at an interactive terminal or a dashboard session (remote dashboards
need the explicit `approvals.resolve` grant). `mcp`, `automation` and
`unknown` clients can never approve, so an agent cannot approve its own
request. There is no `--yes` that bypasses this. `--dry-run` is rejected by
actions that cannot simulate (`DRY_RUN_UNSUPPORTED`).

## Process execution and files

External tools run through `linux.Runner`: no shell, separate arguments,
`PATH` lookup, a controlled environment, timeouts, process-group kill and
bounded output. File operations are restricted to `files.allowed_roots`.

## Privileges

Personal OS never runs as root (`pc daemon serve` refuses), never uses sudo
and installs no sudoers rules. Privileged operations go through polkit
(`pkexec`), which prompts the user. For this reason the systemd unit does not
set `NoNewPrivileges=` or options that imply it in user units
(`SystemCallFilter=`, `LockPersonality=`, `MemoryDenyWriteExecute=`,
`RestrictRealtime=`): they would prevent the setuid `pkexec` helper.
Access to the Docker socket is root-equivalent and is treated as a high-impact
capability.

## Local trust model — limits

Be explicit about what this does **not** provide:

- A Unix socket restricted to your user does not isolate processes running
  as your user from each other. Any process with your UID can execute `pc`
  (and be classified as `cli`), read your files, or ptrace your processes.
- In particular, an AI agent with arbitrary shell access as your user can run
  `pc` commands directly. Personal OS permissions constrain what the agent can
  do **through MCP**; they are not a sandbox for the agent itself.
- The `interactive` check (stdin is a terminal) raises the bar for scripted
  approvals but an agent that controls a pseudo-terminal can satisfy it.
- PIDs can be reused; identity is evaluated when the connection is accepted.

If you need isolation from an agent, run the agent under OS-level isolation
(a different user, a container/VM, bubblewrap, or the agent's own sandbox
with network/filesystem restrictions) and expose only `pc mcp serve` to it.

## Audit

Each execution attempt records time, request ID, execution ID, client ID and
kind, action, risk, status, error code, duration, dry-run and the input
hash. Inputs and outputs are not stored, to avoid persisting secrets.
Retention: `security.audit_retention` (default 90 days).
