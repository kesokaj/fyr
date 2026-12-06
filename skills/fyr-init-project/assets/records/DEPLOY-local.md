# Deploy — local

<!-- Agent-only brain.db record (Telegraphic/Structured Markdown; no YAML frontmatter; keep Caution before destructive commands). -->

Canonical local build, run, test, compose/migration, cleanup, and rollback commands live in Git at `README.md` (`## Deploy`) or `docs/deploy.md` (`ADR-547`). Keep this `brain.db` record strictly for workstation quirks, standing permissions, local runtime overrides, and agent-only verification notes — never duplicate canonical shell blocks here.

## Workstation & tool paths

<!-- Host OS/arch, SDK/toolchain paths, Colima/Docker socket quirks, and non-discoverable local state paths outside the repo. -->

## Local runtime overrides

<!-- Non-secret local env vars, ephemeral verification ports (e.g. PORT=18094), and local database policy (canonical compose/migrate commands stay in Git; never store secret values here). -->

| Variable | Value / source | Purpose |
|---|---|---|
| `<VARIABLE>` | `<local value or secret source>` | `<what it sets>` |

## Dependency cadence

<!-- Record last run dates and known reachable/unreachable advisories for `govulncheck ./...`, `npm audit --omit=dev`, and base-image checks. -->

## Operator steps

<!-- Standing manual procedures and standing `sudo -n` permissions on this workstation, never pending tasks (those live in `TODO.md` `## Backlog`).
     Always place `> **Caution:**` before any privileged or destructive host-specific command recorded here. -->

> **Caution:** Standing workstation cleanup or `sudo -n` permissions apply only when explicitly requested by the operator and authorized here; confirm target paths and local DB state before running destructive resets documented in `README.md` (`## Deploy`) or `docs/deploy.md`.

## Verify & rollback notes

Canonical local verification and cleanup/rollback commands live in `README.md` (`## Deploy`) and `docs/deploy.md`; extended test tiers and e2e logs follow `GUIDE-testing`.
