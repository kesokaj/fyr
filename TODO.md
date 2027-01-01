# TODO

<!-- Track 3: shared human + agent contract (single active-work index; zero remaining active work when empty; ADR-541/ADR-548, ADR-549, ADR-552).
     One short row per entry; full details live in brain.db (fyr record get <ID>; activity log via fyr record log).
     Planned future epics belong in ROADMAP.md; queued global proposals project into DREAM.md. -->

## Now

**Phase 0 — Dream Triage Apply & Wave Prep (Coordinator-only)** (`PLAN-2027-01-01-1842-plan-audit-fix-2027-01-01`) — Apply approved Dream skill/procedure/memory items, mark rejections + SIM `not_kept`, refresh pins `#23`–`#24`, sync `DREAM.md`, and advance `TODO.md` to Wave 1.

- [ ] Apply `/fyr-triage dream` approved skill/procedure edits (`#3` `skills/review-standards/references/go-review.md`, `#7` `skills/golang/SKILL.md`, `#10` `skills/fyr-swarm/references/slice-leases-and-landing.md`) via `/fyr-retro --harness` pre-triaged apply handoff
- [ ] Store `#8` project memory (`MEMORY-work-waves-catalog-evidence-merge`), mark `#3`/`#7`/`#8`/`#10` `applied:<sha>` and `#6`/`#9` `rejected` (+ SIM `not_kept`), refresh `DREAM.md` pins on `#23` & `#24`, store `Triage Dream — fyr (2027-01-01)`, sync `DREAM.md` and commit `TODO.md` `## Now` pointing at Wave 1
- [ ] Checkpoint — verify: `go test -count=1 ./internal/harness . && fyr check`, who: AI

## Next

- Wave 1 (Phases 1A, 1B, 1C — parallel swarm): P0 redaction parity (`SD16`, `SD15`, `SD17`), `AG4`, and `reconcileHookScopeView` `SIGSEGV` + `-race` stability (`F-05`)
- Wave 2 (Phases 2A, 2B, 2C, 2D — parallel swarm): `IN6`/`IN7`/`IN8`, Dream `#2` + `phase_loop` halt codes, `SD14` + Dream `#1`/`#4`, `TR4` + Dream `#5`
- Wave 3 (Phases 3A, 3B, 3C — parallel swarm): `project-audit` parity (`WS3`/`WS4`), `TS3` + `F-01`, `F-02` + `IN4` (`flags_ast.go` split), then Phase 4 AI Closeout

## Backlog
