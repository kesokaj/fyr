# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 1 (Phases 1A, 1B, 2, 4, 5A, 7; `workers: yes`) of `PLAN-2026-12-30-1235-plan-workflow-speed-release-triage-testing-strat` (`ADR-551`):

- [ ] Phase 1A — Tier 1 Release & Review 3-bucket triage, delta Round 2, eval reuse (`who: AI`)
- [ ] Phase 1B — Tier 1 Modularity rule, wave-review guidance, and `testing-strategy` CLI/SQLite tiers (`who: AI`)
- [ ] Phase 2 — Tier 3.1 Verify package-concurrency cap `-p` (`internal/gate/verify.go`, `who: AI`)
- [ ] Phase 4 — Tier 3.5 `DailyDigest` operator-rejected signal suppression (`internal/metrics/diagnostics*.go`, `who: AI`)
- [ ] Phase 5A — Tier 2.1a Bash guard & readledger Go `Fuzz*` targets (`who: AI`)
- [ ] Phase 7 — Tier 3.4 `release_gate.py` security-weighted shards (`workflows/fyr_wf_shards.py`) & `delta_from` (`who: AI`)

## Next

- Wave 2 (Phases 3, 5B, 8A, 9A, 10A, 11) of `PLAN-2026-12-30-1235-plan-workflow-speed-release-triage-testing-strat` (`LandWave`, redact/gate/boundary fuzz, hermetic `PATH=""`, migration round-trips, golden `agy` envelopes; `who: AI`)
- Wave 3 (Phases 6, 8B, 9B, 10B) + Wave 4 (Phase 12) (`fyr land --wave-file` CLI, `preflight_scan.py` AST parity, gate/hooks e2e, state bundle double-import, `phase_loop.py` wave-staging; `who: AI`)
- Phase 13A & 13B Closeout (unthrottled `fyr verify`, fuzz smoke, docs/SPEC sync, independent `reviewer` + `security`, targeted `fyr eval`, handoff -> operator real-home install & release cutover)

## Backlog
