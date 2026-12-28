# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

- Active plan: `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` (approved 2026-12-28 with defaults D1–D5)
- [ ] Phase 1 — Security & AI-Runtime Hardening (`SD11`, `SD8`, `SD9`, `SD12`, `SD13`)
- [ ] Phase 2 — Metrics & Daily-Digest Provenance (`SD1`, `SD2`, `SD3`, `SD4`, `SD5`, `SD6`, `SD7`, `SD10`)
- [ ] Phase 3 — Harness Rules, Audit Scripts & Test Hygiene (`AG1`, `WS1`, `IN5`, `TR1`, `TS1`, `IN3`, `AG2`, `AG3`, `TR3`)

## Next

- Phase 4 — Docs, CLI Help, Web UI & Learning Loop (`C1..C4`, `G1..G2`, `IN1..IN2`, `F-03`, `F-04`, `TR2`) (`PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27`)

## Backlog

- 2026-12-27 · Update `features/metrics-and-reports.md:27,59` to document the `metrics.db` `v17` `judge_verdicts.failure_cause` split (`JudgeError`/`JudgeDenied`/`JudgeSemantic`) and remove the stale `(no metrics.db schema bump)` parenthetical (`REVIEW-2026-12-27-2302-release-v11-17-0`, `left: backlog`)
- 2026-12-27 · Update `features/workflows-and-build-control.md:77` bullet 3 (`## Drift and trace checking`) to include `agentFrontmatterRule` (`agents/<name>/agent.md` non-empty known `tools:` per `BUG-008`) alongside `SKILL.md` frontmatter linting (`REVIEW-2026-12-27-2302-release-v11-17-0`, `left: backlog`)


