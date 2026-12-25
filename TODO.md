# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 2 — P0 Review, Loop Instrumentation & Client Field-Report Skill (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`, Phases 2A, 2B, 2C via `/fyr-swarm` `workflows/phase_loop.py`):
- [ ] Phase 2A — `review_parallel` status split (`PASS`/`FINDINGS`/`FAIL`) & `phase_loop` escalation instrumentation (`workflows/review_parallel.py`, `workflows/phase_loop.py`, `workflows/fyr_wf_routing.py`, `workflows_test.go`, `workflows_edges_test.go`)
- [ ] Phase 2B — Spilled-diff `[CLAMPED]` relief & `fyr-review` skill overhaul (`internal/hooks/hook_clamp.go`, `internal/search/hook_clamp_test.go`, `skills/fyr-review/SKILL.md`, `skills/fyr-review/references/lens-briefs.md`)
- [ ] Phase 2C — Add client field-report skill `skills/fyr-field-report` (`skills/fyr-field-report/SKILL.md`, `skills/fyr-field-report/references/queries.md`)

## Next

- Wave 3 (Phases 3A, 3B, 3C): skill telemetry/`swarm_skill_loads`/diagnostics/`TopBashVerbs`, headless lineage/DoD/`AgentRoles`, judge pairing diversity & ghost-project pruning (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`)
- Wave 4 (Phase 4): docs/spec parity, full `fyr verify`, multi-lens `review_parallel.py`, and plan close (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`)

## Backlog

