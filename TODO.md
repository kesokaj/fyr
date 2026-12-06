# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

Plan: `PLAN-2026-12-06-1230-plan-clean-room-git-sovereignty-vs-fyr-database` — Phase 4B (Trace Pins, Bare-Clone Clean-Room E2E, Full Verify & Reviews)

- [ ] Pin `TestCleanRoomDeployAdvisory` in `PRD.md` R7, `TDD.md` `## Trace`, and `SPEC-fyr-docs-harness`
- [ ] Run bare-clone clean-room E2E under empty temp `HOME` (zero `fyr`/`brain.db`)
- [ ] Run full `fyr verify`, `reviewer` (`--code --docs`), and `security` over `v11.1.2..HEAD`
- [ ] Commit clean `main` ready for Phase 4C

## Next

- Phase 4C: Sequential isolated `fyr eval` (`init-project`, `release`, `retro`, `dream`, `dreamer`, `project-memory`, `documentation`), push, local reinstall, and `/fyr-handoff`

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
