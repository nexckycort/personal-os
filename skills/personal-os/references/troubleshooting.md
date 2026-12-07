# Troubleshooting

- **Exit 3 / DAEMON_UNAVAILABLE** — `pc daemon status`; start with `pc daemon start`
  (systemd user service) or, for debugging, `pc daemon serve` in a terminal.
- **CAPABILITY_UNAVAILABLE** — `pc capabilities --json` shows the reason, often a missing
  tool (`details.missing_*`) or no graphical session (`WAYLAND_DISPLAY`/`DISPLAY` not set
  for the systemd user service). `pc doctor` diagnoses installation and environment.
  Do not install packages yourself; tell the user what is missing.
- **PERMISSION_DENIED** — `details.missing` lists the permissions. MCP agents only get
  non-sensitive read permissions by default; the user decides grants with
  `pc permissions grant mcp <permission>` from a terminal.
- **APPROVAL_INVALID** — the approval does not match the exact action/input, expired,
  was already used, or belongs to another client. Request again.
- **PROTOCOL_MISMATCH** — CLI and daemon versions differ; `pc daemon restart` after upgrading.
- Audit trail of what ran: `pc audit list --json`.
