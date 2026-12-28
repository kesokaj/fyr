# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

- Active plan: `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` — Phase 4 (Phases 1–3 complete & verified)
- [ ] **4.1 (`C1..C4`, P2):** Fix `features/metrics-and-reports.md`, `features/workflows-and-build-control.md`, `README.md:253`, and `TDD.md:303`; clear `TODO.md` backlog items
- [ ] **4.2 (`IN1`, `IN2`, P2):** Refresh stale schema ceilings in `cmd/fyr/help_text.go` and `docs/cli-reference.md`; add missing `gate`/`land` synopsis flags and `auto sim` usage strings
- [ ] **4.3 (`F-03`, `F-04`, P2):** Add ARIA labels/keyboard controls to `internal/graph/assets/graph.html` and offline CSP parity to `internal/metrics/report/report_template.go`
- [ ] **4.4 (`G1`, `G2`, P2):** Add `features/*.md` schema/check-rule coupling check and non-GCP/SPA/script checklists in `DEPLOY-remote.md`
- [ ] **4.5 (`TR2`, P1, D5):** Run `/fyr-retro` to graduate recurring prose-only prevention rules and triage live `judge_fail_rate`
- [ ] **4.V:** Run `GOMAXPROCS=8 fyr verify`

## Next

## Backlog

- 2026-12-27 · Update `features/metrics-and-reports.md:27,59` to document the `metrics.db` `v17` `judge_verdicts.failure_cause` split (`JudgeError`/`JudgeDenied`/`JudgeSemantic`) and remove the stale `(no metrics.db schema bump)` parenthetical (`REVIEW-2026-12-27-2302-release-v11-17-0`, `left: backlog`)
- 2026-12-27 · Update `features/workflows-and-build-control.md:77` bullet 3 (`## Drift and trace checking`) to include `agentFrontmatterRule` (`agents/<name>/agent.md` non-empty known `tools:` per `BUG-008`) alongside `SKILL.md` frontmatter linting (`REVIEW-2026-12-27-2302-release-v11-17-0`, `left: backlog`)


