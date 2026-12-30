# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 3 (Phases 6, 8B, 9B, 10B; `workers: yes`) of `PLAN-2026-12-30-1235-plan-workflow-speed-release-triage-testing-strat` (`ADR-551`):

- [ ] Phase 6 — Tier 3.2b CLI `fyr land --wave-file` wiring, help & docs lockstep (`cmd/fyr`, `docs/cli-reference.md`, `after: Phase 3`, `who: AI`)
- [ ] Phase 8B — Tier 2.4c `preflight_scan.py` shared-helper AST parity pin (`internal/harness/audit_parity_test.go`, `who: AI`)
- [ ] Phase 9B — Tier 2.2b/2.4b Gate hermeticity & full template + binary read-hook e2e (`internal/gate`, `internal/hooks`, `who: AI`)
- [ ] Phase 10B — Tier 2.3b End-to-end migrated state bundle double-import contract (`internal/state/migration_roundtrip_test.go`, `who: AI`)

## Next

- Wave 4 (Phase 12) (`workflows/phase_loop.py` wave-staging, `ready_branches` & `skills/fyr-swarm/SKILL.md` via direct `builder` + `fyr land`; `who: AI`)
- Phase 13A Closeout Part 1 (unthrottled `fyr verify`, fuzz smoke, living docs/SPEC sync; `who: AI`, coordinator-only)
- Phase 13B Closeout Part 2 (independent `reviewer` + `security`, targeted `fyr eval`, handoff -> operator real-home install & release cutover)

## Backlog
