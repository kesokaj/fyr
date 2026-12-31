# Documentation — `fyr`

This directory holds timeless human guides, operational procedures, and command references for `fyr`. Chronological session history and activity logs stay in `brain.db` rather than Git (`ADR-549`).

## Guides and References

Use these files to deploy, inspect commands, and look up core terms.

- [`deploy.md`](deploy.md) — Build, install, update, release, and rollback procedures for source checkouts and binaries.
- [`cli-reference.md`](cli-reference.md) — Generated reference for every `fyr` verb, subverb, and flag.
- [`glossary.md`](glossary.md) — Definitions for SQLite stores, hook terms, workflow concepts, and documentation tracks.

## Related Root Documents

Read the root Markdown files for project scope, architecture, and active queues. `TODO.md`, `ROADMAP.md`, and `DREAM.md` follow one short-row contract (`ADR-552`) triaged through `/fyr-triage [backlog|dream|all]`.

- [`README.md`](../README.md) — Project overview, installation steps, and delivery model link.
- [`PRD.md`](../PRD.md) — Non-negotiable requirements and known limits.
- [`SDD.md`](../SDD.md) — Component boundaries and design decisions.
- [`TDD.md`](../TDD.md) — Technical design and test matrix.
- [`TODO.md`](../TODO.md) — Active work queue (`## Now` checkboxes) and short-row `## Backlog` entries.
- [`ROADMAP.md`](../ROADMAP.md) — Planned future features using the same short-row format (`## Planned`).
- [`DREAM.md`](../DREAM.md) — Deterministic projection of queued global proposals (`<= 80`-rune summaries; details in `brain.db`).
