# TODO

<!-- Track 3: shared human + agent contract (single active-work index; zero remaining active work when empty; ADR-541/ADR-548, ADR-549, ADR-552).
     One short row per entry; full details live in brain.db (fyr record get <ID>; activity log via fyr record log).
     Planned future epics belong in ROADMAP.md; queued global proposals project into DREAM.md. -->

## Now

**Wave 1 — Phases 1A, 1B, 1C (Parallel Swarm)** (`PLAN-2027-01-01-1842-plan-audit-fix-2027-01-01`) — Run three disjoint parallel slices via `/fyr-swarm` (`workflows/phase_loop.py`) and land via `fyr land --wave-file`: P0 workflow & audit-guard redaction parity (`SD16`, `SD15`, `SD17`), `AG4` diagnostics, and `reconcileHookScopeView` `SIGSEGV` + `-race` stability (`F-05`).

- [ ] Phase 1A — Workflow Redactor Parity (`SD16`) & AG4 Subprocess Diagnostics (`workflows/fyr_wf_redact.py`, `workflows_test.go`, `workflows_phase_loop_test.go`)
- [ ] Phase 1B — Audit Guard Redaction Parity (`SD15`), Preflight Sync & Payload Cap (`SD17`) (`skills/fyr-audit/scripts/{audit_guard,save_evidence,validate_audit}.py`, `skills/project-audit/scripts/preflight_scan.py`, `internal/harness/{fyr_audit_test,audit_parity_test}.go`)
- [ ] Phase 1C — `reconcileHookScopeView` `SIGSEGV` Fix & `-race` Test Stability (`F-05`) (`internal/hooks/hook_pre_invocation_{dirty,fast}.go`, `internal/hooks/{hook_pre_invocation_fast,hook_impact}_test.go`, `internal/metrics/ingest_health_regressions_test.go`, `internal/search/schema_migration_ast_test.go`)

## Next

- Wave 2 (Phases 2A, 2B, 2C, 2D — parallel swarm): `IN6`/`IN7`/`IN8`, Dream `#2` + `phase_loop` halt codes, `SD14` + Dream `#1`/`#4`, `TR4` + Dream `#5`
- Wave 3 (Phases 3A, 3B, 3C — parallel swarm): `project-audit` parity (`WS3`/`WS4`), `TS3` + `F-01`, `F-02` + `IN4` (`flags_ast.go` split)
- Phase 4 (Coordinator-only): full `fyr verify`, `reviewer`/`security` review, living spec parity, close `PLAN-*`, then Phase 5 (Operator)

## Backlog
