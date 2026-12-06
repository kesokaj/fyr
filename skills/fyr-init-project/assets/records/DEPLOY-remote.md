# Deploy — remote machine

<!-- Agent-only brain.db record (Telegraphic/Structured Markdown; no YAML frontmatter; keep Caution before destructive commands). -->

Canonical remote build, artifact copy/sync, restart, verify, and rollback commands live in Git at `docs/deploy.md` or `README.md` (`## Deploy`) (`ADR-547`). Keep this `brain.db` record strictly for host fleet metadata, target quirks, standing operator policies, and host inspection notes — never duplicate canonical deploy or rollback shell blocks here.

**Not applicable yet:** this project has no remote target. Delete this line and fill the sections when it gets one.

## Target

Record the remote host parameters confirmed by the operator; never guess hostnames or commit credentials.

| Item | Value |
|---|---|
| Host alias | |
| OS / arch | |
| Service user | |
| Install path | |
| Service unit / compose path | |

## Target quirks & prerequisites

<!-- Service manager unit name, firewall ports, runtime environment quirks, and host log paths (canonical deploy steps live in `docs/deploy.md`). -->

## Dependency cadence

<!-- Last run dates and host OS patch notes for `govulncheck ./...`, `npm audit --omit=dev`, and base-image checks. -->

## Operator steps

<!-- Standing manual procedures and operator-managed update policies for this target, never pending tasks (those live in `TODO.md` `## Backlog` only when explicitly requested). -->

## Rollback & operate notes

> **Caution:** Restoring the previous artifact and restarting the remote service reverts live traffic immediately. Read recent `change` records before rolling back across a security fix or schema migration, and run the canonical rollback steps from `docs/deploy.md` (`## Rollback`) or `README.md` (`## Deploy`).

| Row | Host note / inspection command |
|---|---|
| Rollback pointer | Follow `docs/deploy.md` (`## Rollback`) or `README.md` (`## Deploy`); record the change with `fyr record add change`, then inspect logs |
| Service status & metrics | `ssh <host> 'systemctl status <unit> --no-pager'`; check host health with `ss -tlnp`, `df -h`, `free -m` |
| Logs | `ssh <host> 'journalctl -u <unit> -p err -n 100 --no-pager'` (`--since "1 hour ago"` or `-f` while triaging) |
| Uptime & alerting | External HTTP health check on `/healthz` (or systemd `OnFailure=` unit alert) and notification target |
| Incidents | Open `BUG-*` (`fyr record add bug`), fix with `/fyr-bug`, and mark `--status graduated` once covered by a regression test or probe/alert |
