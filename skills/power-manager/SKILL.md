---
name: power-manager
description: Lock the screen, suspend, reboot or shut down the machine through Personal OS (logind). Use only when the user explicitly asks for a power action.
---

# Power manager

```sh
pc lock        # lock the session
pc suspend     # dangerous: approval required
pc reboot      # dangerous: approval required
pc shutdown    # dangerous: approval required
```

## Rules

- Only perform power actions on explicit user request, never as a side effect.
- Before suspend/reboot/shutdown, warn about running tasks (`pc task list --status running`)
  and active workspaces (`pc ws list`), since they will be interrupted.
- These actions always need human approval; you will receive an `approval_id` — ask the
  user to approve it. Rebooting or shutting down ends your own session too.
