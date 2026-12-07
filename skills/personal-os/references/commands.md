# Command map

Discovery is authoritative: `pc --help`, `pc <group> --help` and `pc actions list`
show what this build actually implements.

| Area | CLI group | Action prefix |
|------|-----------|---------------|
| Core | `pc status`, `pc info`, `pc health`, `pc uptime`, `pc capabilities`, `pc doctor` | `system.*` |
| System | `pc sys info|cpu|memory|temperatures|battery|metrics|health` | `system.*` |
| Processes | `pc ps list|top|inspect|kill` | `processes.*` |
| Services | `pc svc list|status|start|stop|restart|logs` | `services.*` |
| Packages | `pc pkg list|search|info|updates|orphans|install|remove|update` | `packages.*` |
| Storage | `pc disk list|usage|health|mounts` | `storage.*` |
| Files | `pc fs list|search|stat|mkdir|copy|move|rename|trash|restore` | `files.*` |
| Audio | `pc audio status|devices|volume|mute|unmute|output|input` | `audio.*` |
| Media | `pc media status|play|pause|next|previous|stop` | `media.*` |
| Network | `pc net ...`, `pc wifi ...` | `network.*` |
| Bluetooth | `pc bt ...` | `bluetooth.*` |
| Desktop | `pc desktop ...`, `pc windows ...`, `pc display ...` | `desktop.*`, `windows.*`, `display.*` |
| Apps | `pc apps list|running|search|open|close` | `applications.*` |
| Clipboard | `pc clip get|set|clear` | `clipboard.*` |
| Notifications | `pc notify send` | `notifications.*` |
| Containers | `pc docker ...` | `containers.*` |
| Workspaces | `pc ws ...` | `workspace.*` |
| Automations | `pc auto ...` | `automation.*` |
| Power | `pc lock`, `pc suspend`, `pc reboot`, `pc shutdown` | `power.*` |
| Security | `pc approvals`, `pc audit`, `pc permissions` | — |
| Tasks | `pc task list|status|cancel|logs` | — |
| Generic | `pc actions list|inspect`, `pc action run` | any |
