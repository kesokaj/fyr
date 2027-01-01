# TODO

<!-- Track 3: shared human + agent contract (single active-work index; zero remaining active work when empty; ADR-541/ADR-548, ADR-549, ADR-552).
     One short row per entry; full details live in brain.db (fyr record get <ID>; activity log via fyr record log).
     Planned future epics belong in ROADMAP.md; queued global proposals project into DREAM.md. -->

## Now

**Wave 2 — Phases 2A, 2B, 2C, 2D (Parallel Swarm)** (`PLAN-2027-01-01-1842-plan-audit-fix-2027-01-01`) — Run four disjoint parallel slices via `/fyr-swarm` (`workflows/phase_loop.py`) and land via `fyr land --wave-file`: gate/land isolation & wave-landing fixes (`IN6`, `IN7`, `IN8`), judge failure buckets + `phase_loop` halt codes (Dream `#2`, Field Report), auto signal filter + `SessionDigest` hardening (`SD14`, Dream `#1`/`#4`), and `brain.Edit` immutability + dream rating noise filter (`TR4`, Dream `#5`).

- [ ] Phase 2A — Gate/Land Isolation & Wave Landing Fixes (`IN6`, `IN7`, `IN8`) (`internal/gate/{land,land_wave,land_wave_test}.go`, `cmd/fyr/{verb_gate,verb_gate_test}.go`)
- [ ] Phase 2B — Judge Failure Buckets (Dream `#2`) & `phase_loop` Halt Codes (Field Report) (`internal/gate/{judge,judge_test,judge_attribution_test}.go`, `workflows/phase_loop.py`, `workflows_phase_loop_test.go`)
- [ ] Phase 2C — Auto Signal Filter (`SD14`) & `SessionDigest` Hardening (Dream `#1`+`#4`) (`internal/auto/{diagnostics,diagnostics_test,session_digest,session_digest_test}.go`)
- [ ] Phase 2D — `brain.Edit` Immutability (`TR4`) & Dream Rating Noise Filter (Dream `#5`) (`internal/brain/{brain,brain_test,watch_test}.go`, `internal/dream/{ratings_write,proposals_write,ratings_proposals_test}.go`)

## Next

- Wave 3 (Phases 3A, 3B, 3C — parallel swarm): `project-audit` parity (`WS3`/`WS4`), `TS3` + `F-01`, `F-02` + `IN4` (`flags_ast.go` split)
- Phase 4 (Coordinator-only): full `fyr verify`, `reviewer`/`security` review, living spec parity, close `PLAN-*`, then Phase 5 (Operator)

## Backlog
