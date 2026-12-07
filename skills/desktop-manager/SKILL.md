---
name: desktop-manager
description: Inspect and control the graphical desktop through Personal OS — windows, compositor workspaces, displays, brightness, screenshots, clipboard and notifications. Use for window management, "take a screenshot", brightness, or desktop notifications.
---

# Desktop manager

Start with `pc desktop info --json` (session type, compositor) and
`pc capabilities --json`: desktop features depend on the compositor (e.g. KWin on KDE
Plasma Wayland) and on the daemon having the graphical environment
(`WAYLAND_DISPLAY`, `DBUS_SESSION_BUS_ADDRESS`).

```sh
pc windows list --json
pc windows focus <window>
pc windows close <window>        # write; confirm the exact window first
pc desktop workspaces --json
pc desktop workspace switch <n>
pc display list --json
pc display brightness get / set <0-100>
pc desktop screenshot            # desktop.screenshot permission
pc clip get / set / clear        # clipboard.read is sensitive and separate
pc notify send "Title" --body "Text"
```

## Rules

- Windows, processes and applications are different things; resolve which window the
  user means (title, app id) before modifying it.
- Screenshots and clipboard contents may contain secrets: only capture/read when the user
  asked, and do not store them.
- Wayland restricts input injection and capture; respect consent prompts, never try to
  bypass them.
