# Security Policy

## Reporting a vulnerability

Please **do not open public issues** for security problems.

Report vulnerabilities privately through GitHub Security Advisories:
<https://github.com/nexckycort/personal-os/security/advisories/new>

Include the affected version (`pc version --json`), your distribution and
desktop session, reproduction steps and the impact you observed. You should
receive an acknowledgement within 7 days. Fixes are released as soon as
possible and credited in the advisory unless you prefer otherwise.

## Supported versions

Personal OS is pre-1.0. Only the latest release and `main` receive security
fixes.

| Version | Supported |
|---|---|
| `main` / latest release | yes |
| older releases | no |

## Scope

In scope: the `pc` daemon and its Unix-socket API, client authentication
(SO_PEERCRED classification), the permission and approval engine, the
dashboard server (sessions, CSRF, Origin/Host checks, pairing, remote mode),
the MCP server, file-path containment, command execution and the installer.

The local trust model has documented limits — notably, any process running
as your UID can execute `pc` itself, so Personal OS permissions are an
authorization layer, **not** a sandbox for agents with shell access. Reports
that only restate these documented limits are out of scope. Read
[docs/security/model.md](docs/security/model.md) before reporting.
