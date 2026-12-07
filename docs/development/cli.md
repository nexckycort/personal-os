# CLI conventions

- Short commands grouped by domain (`pc sys`, `pc ps`, `pc audio`, …). Every
  command has `Example:` help text. Unimplemented commands are not registered.
- Global flags: `--json`, `--verbose`, `--quiet`, `--timeout` (default 30s),
  `--dry-run`, `--socket`, `--config`, `--no-color` (also `NO_COLOR`).
- stdout carries results only. With `--json`, stdout is exactly one JSON
  document; errors become `{"error":{code,message,details}}`. Logs, prompts,
  progress and warnings go to stderr.
- JSON output is the daemon's protocol types (`internal/protocol`) or the
  action's output schema (`pc actions inspect <id>`); within protocol v1 fields
  are only added. Command-specific wrappers (`pc status --json` =
  `{"daemon": Health, "system": system.status output}`) are documented in
  `--help`.
- Dangerous actions: the daemon answers `approval_required`; at an
  interactive terminal the CLI asks `Approve? [y/N]` and resolves the approval;
  otherwise it exits 6 and prints `pc approvals approve <id>`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | generic error; `pc doctor` with failures |
| 2 | usage error (unknown command/flag, wrong arguments) |
| 3 | daemon unavailable |
| 4 | `PERMISSION_DENIED`, `UNAUTHENTICATED`, `PRIVILEGE_REQUIRED` |
| 5 | `CAPABILITY_UNAVAILABLE`; service unit not installed |
| 6 | `APPROVAL_REQUIRED`, `APPROVAL_INVALID`, `APPROVAL_REJECTED` |
| 7 | `NOT_FOUND`, `ACTION_NOT_FOUND` |
| 8 | `INVALID_INPUT`, `INVALID_REQUEST`, `DRY_RUN_UNSUPPORTED`, `AMBIGUOUS_TARGET` |
| 124 | `TIMEOUT` |
| 130 | `CANCELLED` |
