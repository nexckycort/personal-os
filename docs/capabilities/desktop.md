# Desktop capabilities

Verified on CachyOS, KDE Plasma 6 (KWin, Wayland), PipeWire 1.6, BlueZ.

| Capability | Backend | Status on KDE Wayland |
|---|---|---|
| `audio` | `pw-dump` (read, JSON) + `wpctl` (set-volume/-mute/-default) | Verified live |
| `media` | MPRIS on the session bus (godbus); no playerctl needed | Read verified live; controls unit-tested |
| `notifications` | `org.freedesktop.Notifications.Notify` | Verified live |
| `clipboard` | `wl-paste`/`wl-copy` (Wayland), `xclip` (X11) | Read verified live; set/clear unit-tested |
| `display` | `kscreen-doctor -j`, else `/sys/class/drm` | Verified live |
| `brightness` | `org.kde.ScreenBrightness`; else sysfs + logind `Session.SetBrightness`; `ddcutil` | Read verified live; set unit-tested |
| `applications` | XDG desktop entries; launch via `systemd-run --user --scope -- gio launch` | List/search/running verified live; launch/close unit-tested |
| `windows` | KWin scripting over D-Bus (see below) | List verified live; focus/close/minimize/maximize/move unit-tested |
| `desktop` | `org.kde.KWin.VirtualDesktopManager` | Info/list verified live; switch unit-tested |
| `screenshot` | `spectacle -b -n` (KDE), `grim` (wlroots) | Verified live (fullscreen) |
| `bluetooth` | BlueZ `org.bluez` on the system bus | Status/devices verified live; scan/connect/pair/power unit-tested |
| `settings` | `kcmshell6 --list` (English and session language) + `systemsettings <kcm>` in a user scope | Panels verified live; open unit-tested |
| `files.open` | `xdg-open` in a user scope, after the files sandbox check; executables, launchers and symlinks refused | Refusals verified live; open unit-tested |
| `power_profiles` | `powerprofilesctl` (power-profiles-daemon; polkit allows the active session) | Get verified live; set unit-tested |
| `battery_charge` | `charge_control_{start,end}_threshold` in sysfs; written as root by `pkexec pc helper charge-limit` | Get verified live; set unit-tested (sysfs fixtures) |

## Windows on KWin

KWin has no D-Bus method to enumerate or manipulate windows. The adapter:

1. writes a generated script to the daemon cache dir (0600),
2. loads it with `org.kde.kwin.Scripting.loadScript(path, "personal-os-<token>")` and runs `/Scripting/Script<N>.run`,
3. the script calls back `callDBus(<daemon unique name>, /org/personalos/KWinBridge, Result, token, json)` on a private session-bus connection,
4. the script is unloaded and the file removed.

All values from requests (window ids, desktop numbers) are embedded as JSON literals, so inputs cannot inject script code. Calls are serialized; each takes ~50–150 ms.

Window targets resolve by exact id, app id / desktop-file id (case-insensitive, also the last dotted segment, e.g. `konsole`), then title substring. Ambiguous targets return `AMBIGUOUS_TARGET` with candidates, except `windows.focus`, which picks the first window when all matches belong to the same app. `windows.close` and `applications.close` require confirmation; close is a *request* — apps may prompt to save.

Other compositors (Hyprland, Sway, GNOME, i3) report `windows` as `unavailable` with reason `unsupported compositor`.

## Screenshots

KWin only grants `org.kde.KWin.ScreenShot2` to authorized applications, so Personal OS runs Spectacle in background mode. Files go to `~/.cache/personal-os/screenshots` (default) or `~/Pictures/Screenshots` (`--to pictures`); arbitrary paths are not accepted. Permission `desktop.screenshot` is not granted to MCP agents by default.

## Applications

- Index precedence: `$XDG_DATA_HOME/applications`, then each `$XDG_DATA_DIRS/applications`. `Hidden=true` masks lower entries; `OnlyShowIn`/`NotShowIn` honour `XDG_CURRENT_DESKTOP`; `TryExec` must resolve; names are localized from `LANG`.
- Launch runs inside a transient `app-personalos-<id>-<rand>.scope`, so apps are not in `pc-daemon.service`'s cgroup and survive daemon restarts. Launched apps inherit the daemon environment.
- Running apps merge KWin windows (desktop file id + pid) with a `/proc` scan by executable name. `applications.close --force` sends SIGTERM (never SIGKILL) after re-checking each PID's start time to avoid acting on reused PIDs.

## Session environment for the systemd service

The daemon needs `WAYLAND_DISPLAY`/`DISPLAY`, `XDG_CURRENT_DESKTOP` and `DBUS_SESSION_BUS_ADDRESS`. Plasma exports these to the systemd user manager at login; on other setups run `systemctl --user import-environment WAYLAND_DISPLAY DISPLAY XDG_CURRENT_DESKTOP` (or `dbus-update-activation-environment --systemd --all`). Without them `desktop` reports `degraded`, and `windows`/`clipboard`/`screenshot` report `unavailable` with a reason. `pc desktop info` lists which variables the daemon sees.

## Known limitations

- Brightness writes through sysfs require logind (the daemon must belong to the active session); DDC/CI needs access to `/dev/i2c-*`. On KDE both are handled by PowerDevil through `org.kde.ScreenBrightness`.
- `clipboard.set` uses `wl-copy`, whose serving process lives in the daemon's cgroup: stopping the daemon drops a selection it set.
- `bluetooth.pair` works for devices that pair without a PIN/passkey (no BlueZ agent is registered); others must be paired from the desktop.
- Remote input (keyboard/mouse) is not implemented (Phase 9).
