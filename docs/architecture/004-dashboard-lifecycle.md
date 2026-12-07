# ADR 004 — Independent, optional dashboard

Status: accepted

## Decision
The dashboard is a separate process (`pc dash serve`, unit
`pc-dashboard.service`) that is a client of the daemon socket like the CLI.
The daemon never starts it. Defaults: `127.0.0.1:8080`, autostart off,
remote access off.

- `pc-dashboard.service` has `Wants=`/`After=pc-daemon.service` but no
  `Requires=`/`BindsTo=`, so stopping or crashing the dashboard never stops the
  daemon, and when stopped no TCP port is listening.
- Tasks run under the daemon's lifetime context, not the request context, so
  closing the dashboard does not cancel tasks, automations or workspaces.
- `pc dash start --port/--remote` must affect the systemd-managed process
  without rewriting `config.toml`: the CLI writes a **runtime** drop-in
  (`$XDG_RUNTIME_DIR/systemd/user/pc-dashboard.service.d/`) that disappears on
  logout and is removed by `pc dash stop`. Starting an already running
  dashboard with different settings is an error asking for `pc dash restart`.
- The dashboard serves a restricted web API that forwards to the daemon with
  `X-PC-On-Behalf-Of`/`X-PC-Remote`; the daemon trusts those headers only from a
  peer classified as the dashboard process.
