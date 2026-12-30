# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 2 (Phases 3, 5B, 8A, 9A, 10A, 11; `workers: yes`) of `PLAN-2026-12-30-1235-plan-workflow-speed-release-triage-testing-strat` (`ADR-551`):

- [ ] Phase 3 — Tier 3.2a Multi-stack Wave-Staging Integration Branch (`internal/gate/land_wave.go`, `after: Phase 2`, `who: AI`)
- [ ] Phase 5B — Tier 2.1a Redactor & plan-fence Go `Fuzz*` targets (`internal/redact`, `internal/gate`, `who: AI`)
- [ ] Phase 8A — Tier 2.1b Boundary & route-drift Go `Fuzz*` targets (`internal/symgraph`, `internal/check`, `who: AI`)
- [ ] Phase 9A — Tier 2.2 Stripped-`PATH` (`PATH=""`) hermeticity suite (`internal/auto`, `internal/dream`, `who: AI`)
- [ ] Phase 10A — Tier 2.3 Schema migration & double-import contracts (`metrics` `v16->v17`, `brain` `v6->v7`, `who: AI`)
- [ ] Phase 11 — Tier 2.4a Live-`agy` sanitized golden CLI envelope fixtures (`internal/isolate/worker`, `internal/models`, `who: AI`)

## Next

- Wave 3 (Phases 6, 8B, 9B, 10B) of `PLAN-2026-12-30-1235-plan-workflow-speed-release-triage-testing-strat` (`fyr land --wave-file` CLI, `preflight_scan.py` AST parity, gate/hooks e2e, state bundle double-import; `who: AI`)
- Wave 4 (Phase 12) (`workflows/phase_loop.py` wave-staging, `ready_branches` & `skills/fyr-swarm/SKILL.md` via direct `builder` + `fyr land`; `who: AI`)
- Phase 13A & 13B Closeout (unthrottled `fyr verify`, fuzz smoke, docs/SPEC sync, independent `reviewer` + `security`, targeted `fyr eval`, handoff -> operator real-home install & release cutover)

## Backlog
