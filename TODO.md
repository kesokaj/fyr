# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 1 — P0 Runtime, Disk Leak & Auto G9 Gate (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`, Phases 1A, 1B, 1C via `/fyr-swarm` `workflows/phase_loop.py`):
- [ ] Phase 1A — Stop `ret-rows-*` leak & expand temp-copy reaping (`internal/search/retention_read.go`, `internal/search/dream.go`, `internal/metrics/ingest/agy.go`, `cmd/fyr/verb_conversations.go`)
- [ ] Phase 1B — Harden `/usage` parser & `fyr auto` G9 gate/outcome (`internal/models/usage.go`, `internal/auto/env.go`, `internal/auto/run.go`, `internal/auto/report.go`)
- [ ] Phase 1C — Fail-closed `fyr gc` sandbox labeling & legacy unlabeled hints (`internal/gc/`, `internal/isolate/worker.go`)

## Next

- Wave 2 (Phases 2A, 2B, 2C): `review_parallel` FINDINGS/FAIL + `phase_loop` instrumentation, spilled-diff `[CLAMPED]` relief + `fyr-review` overhaul, and new `skills/fyr-field-report` skill (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`)
- Wave 3 (Phases 3A, 3B, 3C): skill telemetry/`swarm_skill_loads`/diagnostics/`TopBashVerbs`, headless lineage/DoD/`AgentRoles`, judge pairing diversity & ghost-project pruning (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`)
- Wave 4 (Phase 4): docs/spec parity, full `fyr verify`, multi-lens `review_parallel.py`, and plan close (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`)

## Backlog

