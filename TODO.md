# TODO

<!-- Track 3: shared human + agent contract (single active-work index; zero remaining active work when empty; ADR-541/ADR-548, ADR-549, ADR-552).
     One short row per entry; full details live in brain.db (fyr record get <ID>; activity log via fyr record log).
     Planned future epics belong in ROADMAP.md; queued global proposals project into DREAM.md. -->

## Now

**Wave 3 — Phases 3A, 3B, 3C (Parallel Swarm)** (`PLAN-2027-01-01-1842-plan-audit-fix-2027-01-01`) — Run three disjoint parallel slices via `/fyr-swarm` (`workflows/phase_loop.py`) and land via `fyr land --wave-file`: `project-audit` remaining parity sync & `files.txt` protocol (`WS3`, `SD15`, `WS4`), vendored skill trim & graph JS Node behavioral tests (`TS3`, `F-01`), and `*_test.go` LOC ratchet + `internal/check/flags_ast.go` split (`F-02`, `IN4`).

- [ ] Phase 3A — `project-audit` Remaining Parity Sync (`WS3`, `SD15`) & `files.txt` Protocol (`WS4`) (`skills/project-audit/scripts/{save_evidence,validate_audit}.py`, `skills/fyr-audit/{SKILL.md,references/disprover-and-ranking.md}`, `internal/harness/audit_parity_test.go`)
- [ ] Phase 3B — Vendored Skill Trim (`TS3`) & Graph JS Node Behavioral Tests (`F-01`) (`skills/frontend-slate-ui/references/{README.md,package.json}`, `skills/VENDORED.md`, `internal/graph/graph_test.go`)
- [ ] Phase 3C — `*_test.go` LOC Ratchet (`F-02`) & `flags_ast.go` Split (`IN4` safe subset) (`arch_fitness_test.go`, `internal/check/{flags_ast,flags_ast_helpers}.go`)

## Next

- Phase 4 (Coordinator-only): full `fyr verify`, `reviewer`/`security` review, living spec parity (`SPEC-fyr-metrics` + `SPEC-fyr-record`/`SPEC-fyr-delivery`), Dream `#1`/`#2`/`#4`/`#5` applied sync, close `PLAN-*`
- Phase 5 (Operator-only): optional `.agents/scratch/` GC + release

## Backlog
