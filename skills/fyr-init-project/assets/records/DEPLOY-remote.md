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
| Uptime & alerting | External HTTP health check on `/health` (or systemd `OnFailure=` unit alert) and notification target |
| Incidents | Open `BUG-*` (`fyr record add bug`), fix with `/fyr-bug`, and mark `--status graduated` once covered by a regression test or probe/alert |

## Archetype checklists (non-GCP; delete unused)

Keep canonical release, publish, and rollback commands in `docs/deploy.md` or `README.md` (`## Deploy`); record host-specific target IDs, probe URLs, and verification notes below.

- **Static SPA / CDN:** Confirm immutable hashed build output, CDN origin/distribution ID, cache-invalidation target, post-deploy HTTP 200 + asset-integrity probe, and rollback pointer to the prior immutable release prefix or deployment ID.
- **Non-GCP DB / VM service:** Confirm pre-cutover DB backup snapshot and down-migration reversibility, target service unit or compose project name, `/health` + error-log inspection command, disk/memory headroom check, and rollback pointer in `docs/deploy.md`.
- **Local timer / CLI script:** Confirm tagged binary or script checksum, non-interactive `systemd`/`launchd`/`cron` unit status and log tail command, dry-run smoke check, and previous-version binary/unit revert pointer in `docs/deploy.md`.
