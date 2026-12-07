# ADR 006 — Linux capability adapters

Status: accepted

## Decision
Each domain lives in `internal/capabilities/<domain>` and registers its
capability and actions through `Register(*actions.Registry, capabilities.Deps)`.

- Prefer structured interfaces: `/proc`, `/sys`, D-Bus (godbus), JSON output
  modes; parse human-oriented text only when no structured interface exists.
- External tools run through `linux.Runner` (no shell, controlled env,
  timeouts, bounded output). Tests inject a fake runner and fixture `/proc`,
  `/sys` roots (`linux.FS`).
- Every capability detects availability (tools in PATH, D-Bus names,
  session variables) and never installs anything. Unavailable capabilities
  return `CAPABILITY_UNAVAILABLE` with a reason.
- Discovery (`internal/discovery`) detects distribution, kernel, session type,
  desktop and compositor, graphical environment variables and tools; results
  are cached for one minute.
- The reference environment is CachyOS (Arch-based) with KDE Plasma on
  Wayland (KWin); compositor-specific adapters start there and other
  compositors (Hyprland, Sway, GNOME, i3/X11) are added progressively.

## Graphical session environment
systemd user services do not automatically see `WAYLAND_DISPLAY`, `DISPLAY`,
`XDG_CURRENT_DESKTOP` or `DBUS_SESSION_BUS_ADDRESS`; the session must import
them (`dbus-update-activation-environment --systemd …` or
`systemctl --user import-environment …`). KDE Plasma does this (verified on
the reference machine with `systemctl --user show-environment`). The daemon
unit is `WantedBy=graphical-session.target` and ordered after it so it starts
with the imported environment; `pc doctor` warns when the variables are missing.
