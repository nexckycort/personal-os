# System commands

| Command | Action |
|---------|--------|
| `pc status` | `system.status` + daemon health |
| `pc sys info` / `pc info` | `system.info` / daemon info |
| `pc sys memory` | `system.memory` |
| `pc sys cpu` | `system.cpu` |
| `pc sys temperatures` | `system.temperatures` |
| `pc sys battery` | `system.battery` |
| `pc sys metrics` | `system.metrics` |
| `pc sys health` | `system.health` |
| `pc uptime` | `system.uptime` |

Verify with `pc actions list --category system --json`; schemas via `pc actions inspect <id>`.
