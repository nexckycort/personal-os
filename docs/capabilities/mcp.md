# MCP server and Agent Skills

## MCP server (`pc mcp serve`)

- Transport: stdio. stdout carries only MCP JSON-RPC; logs go to stderr (`-v` for debug).
- Implemented with the Go standard library only (`internal/mcp/jsonrpc.go`,
  `server.go`): newline-delimited JSON-RPC 2.0, no batches, messages up to 8 MiB.
- Protocol versions: `2025-11-25` (preferred), `2025-06-18`, `2025-03-26`,
  `2024-11-05`. A client asking for a supported version gets it echoed back; any
  other version gets `2025-11-25`.
- Methods: `initialize`, `ping`, `tools/list`, `tools/call`; notifications
  `notifications/initialized` and `notifications/cancelled` (cancels the in-flight
  daemon call). Server emits `notifications/tools/list_changed`. Errors: `-32700`
  parse, `-32600` invalid request, `-32601` unknown method, `-32602` invalid params
  (including non-object `arguments` or unknown tool), `-32002` tools used before
  `initialize`. Up to 16 requests run concurrently; each call times out at the
  action timeout + 5 s.
- It is a **client of the daemon** (`internal/mcp`, `internal/client`). The daemon
  classifies the process as client kind `mcp` from `SO_PEERCRED` + `/proc/<pid>/exe` +
  argv (`pc mcp ...`); nothing in the payload can change that.
- Fails at startup (exit 3, message on stderr) if the daemon is not running.

### Tool generation

- Source: `GET /v1/actions?allowed=true` as seen by the `mcp` client kind.
- One tool per action that is **allowed** and **not unavailable** (degraded actions are
  exposed, with the state in the description).
- Name: action ID with `.` → `_` (`audio.volume.set` → `audio_volume_set`).
- Description: action description + action ID, risk, permissions, availability,
  privilege, task mode and approval requirement.
- `inputSchema`: the action's input JSON Schema (unknown fields rejected by the daemon).
- `outputSchema`: the action's output schema when it is an object and the action is
  synchronous; results then carry `structuredContent` plus the same JSON as text.
- Annotations: `readOnlyHint` (risk `read`), `destructiveHint` (true for `dangerous`,
  false for `write`), `idempotentHint`, `openWorldHint: false`.
- The tool set is refreshed every 30 s; changes emit `notifications/tools/list_changed`
  (e.g. after `pc permissions grant mcp audio.write`).
- There is no generic shell tool.

### Errors

Failures are tool results with `isError: true` and the daemon's structured error:
`{"error":{"code":"CAPABILITY_UNAVAILABLE","message":"...","details":{...}}}`.
Per-call deadline = action timeout + 5 s; MCP cancellation cancels the daemon request.

### Approvals

1. Calling a dangerous tool returns `isError: true` with `status: approval_required`,
   `approval_id`, a summary and the expiry. The action has **not** run.
2. A human approves it: `pc approvals approve <id>` (interactive terminal) or the dashboard.
   MCP clients can never resolve approvals (enforced by the daemon).
3. The agent calls `personal_os_execute_approved {"approval_id": "..."}`. The MCP server
   re-sends the exact original action and input (cached in-process for this session);
   the daemon verifies action, input hash, requesting client (`mcp:<pid>`), expiry and
   single use. A pending approval returns an error saying it is still pending.

Because the binding includes the requesting process, approvals do not survive an MCP
server restart; request again.

### Permissions for agents

`mcp` clients get non-sensitive read permissions by default. Writes must be granted by
the user from a terminal: `pc permissions grant mcp audio.write`. `pc mcp tools` shows
every action, its tool name and whether it is exposed, with the missing grants.

## Registering in Codex and Claude Code

Both use the agent's official command after showing the change and asking for
confirmation (`--yes` only skips that prompt; it grants no permission).

### Codex

Verified with codex-cli 0.174.0 in a temporary `CODEX_HOME`:

```sh
pc mcp config                 # prints the snippet below
pc mcp install codex          # runs `codex mcp add personal-os -- <pc> mcp serve`
```

```toml
[mcp_servers.personal-os]
command = "/home/<user>/.local/bin/pc"
args = ["mcp", "serve"]
```

`codex mcp add` overwrites an existing entry, so re-running updates the path.

### Claude Code

Verified with Claude Code 2.1.337 in a temporary `CLAUDE_CONFIG_DIR`:

```sh
pc mcp config --client claude # prints the snippet below
pc mcp install claude         # runs `claude mcp add --scope user personal-os -- <pc> mcp serve`
```

User scope makes the server available in every project; `~/.claude.json` gets:

```json
{
  "mcpServers": {
    "personal-os": {
      "type": "stdio",
      "command": "/home/<user>/.local/bin/pc",
      "args": ["mcp", "serve"],
      "env": {}
    }
  }
}
```

`claude mcp add` refuses duplicates, so `pc mcp install claude` first runs
`claude mcp get personal-os` and leaves an existing entry untouched (replace it
with `claude mcp remove --scope user personal-os`).

### Other clients

`pc mcp config --client generic` prints the common JSON `mcpServers` shape.

## Agent Skills (`pc skill ...`)

Skills live in `skills/<name>/SKILL.md` (+ `references/*.md`), are embedded in the
binary, and are documentation, not authorization.

Install targets (verified on this machine):

| Agent | Directory |
|-------|-----------|
| `codex` | `$CODEX_HOME/skills` (default `~/.codex/skills`) |
| `claude` | `~/.claude/skills` |
| `agents` | `~/.agents/skills` (shared Agent Skills location, also read by Codex) |

Without `--agent`/`--dir`, every agent whose home directory exists is targeted.
Each installed skill gets `.personal-os-skill.json` (version, content hash, files) so
`pc skill status` reports `up-to-date`, `outdated`, `modified`, `foreign` or `missing`.
Foreign (user-owned) or locally modified skills are never overwritten or removed without
interactive confirmation or `--force`.
