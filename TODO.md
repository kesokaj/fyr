# TODO

<!-- Track 3: shared human + agent contract (single active-work index; zero remaining active work when empty; ADR-541/ADR-548, ADR-549, ADR-552).
     One short row per entry; full details live in brain.db (fyr record get <ID>; activity log via fyr record log).
     Planned future epics belong in ROADMAP.md; queued global proposals project into DREAM.md. -->

## Now

**Phase 4 — Coordinator Closeout, Full Verification & Multi-Lens Review (Coordinator-only)** (`PLAN-2027-01-01-1842-plan-audit-fix-2027-01-01`) — Run full verification gate, independent `reviewer` (`--code --docs`) and `security` reviews over `v12.2.1..HEAD`, mark applied global Dream proposals (`#1`, `#2`, `#4`, `#5`), verify living spec parity (`SPEC-fyr-record`, `SPEC-fyr-delivery`, `SPEC-fyr-metrics`), close `PLAN-*`, sync `TODO.md`/`DREAM.md`, and hand off to Phase 5.

- [ ] Run full verification gate (`fyr verify`: `gofmt -l .`, `go vet ./...`, `go test -race -timeout 30m ./...`, `fyr check`) on clean `main`
- [ ] Dispatch independent `reviewer` (`--code --docs`) and `security` subagents over the merged diff (`v12.2.1..HEAD`)
- [ ] Mark applied global Dream code proposals (`#1`, `#2`, `#4`, `#5`) `applied:<sha>` via `fyr record edit --global`, check living specs (`SPEC-fyr-record`, `SPEC-fyr-delivery`, `SPEC-fyr-metrics`) for parity, close this `PLAN-*`, clear `TODO.md` `## Now`, queue deferred items (`D1` v8 `created` col, `D4` `verb_auto`/`verb_gc` split) in `TODO.md` `## Backlog`, run `fyr record sync-todo`, commit, push, and run `/fyr-handoff`

## Next

- Phase 5 (Operator-only): optional `.agents/scratch/` GC + release

## Backlog

- 2027-01-01 · [review] Approve Round 3 fix for 3 security regressions on R1 fixes (`REVIEW-2027-01-01-2202-v1221-phase4-merged`)
