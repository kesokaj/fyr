# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 3 — P1/P2 Telemetry, Judge Diversity & Ghost Registry (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`, Phases 3A, 3B, 3C via `/fyr-swarm` `workflows/phase_loop.py`):
- [ ] Phase 3A — Fix skill telemetry, `swarm_skill_loads`, diagnostic deltas & `TopBashVerbs` (`internal/metrics/trigger_coverage.go`, `internal/metrics/trigger_coverage_test.go`, `internal/metrics/diagnostics.go`, `internal/metrics/diagnostics_test.go`, `internal/metrics/show/show_waves.go`, `internal/metrics/show/show_columns.go`)
- [ ] Phase 3B — Headless worker lineage, `commit | ambiguous` DoD attribution & `AgentRoles` join (`internal/metrics/ingest/agy.go`, `internal/metrics/ingest/agy_conversation.go`, `internal/metrics/events_join.go`, `internal/metrics/show/show_add.go`, `internal/metrics/show/show_cohorts.go`, `internal/metrics/agy_test.go`)
- [ ] Phase 3C — Judge pairing diversity & ghost project pruning (`internal/metrics/judge_verdicts.go`, `internal/metrics/judge_verdicts_test.go`, `internal/metrics/report/report_sections.go`, `internal/dream/ephemeral.go`, `internal/dream/targets.go`, `internal/dream/refused_roots_and_fit_test.go`)

## Next

- Wave 4 (Phase 4): docs/spec parity, full `fyr verify`, multi-lens `review_parallel.py`, and plan close (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`)

## Backlog

- [ ] 2026-12-25 `BUG-008`: Fix `agy --agent fyr-judge` concatenated double-JSON `response` causing `ParseJudgeVerdict` `unexpected trailing tokens in judge JSON` (`internal/isolate/worker/judge_parse.go`, `internal/isolate/worker/judge.go`) — source: `BUG-008` (Wave 2)

