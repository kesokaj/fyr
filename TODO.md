# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

Plan: `PLAN-2026-12-06-1230-plan-clean-room-git-sovereignty-vs-fyr-database` — Wave 1 (Phases 2, 3A, 3B, 4A in parallel)

- [ ] Phase 2: Living docs parity (`README.md`, `SDD.md`, `TDD.md`)
- [ ] Phase 3A: Init-project, release, and docs skills/templates (`skills/fyr-init-project/`, `skills/fyr-release/`, `skills/docs-ste100-80/`, `agents/documentation/`, `init_project_test.go`)
- [ ] Phase 3B: Memory-as-Inbox skills, dreamer agent, and skill pins (`skills/fyr-project-memory/`, `skills/fyr-retro/`, `skills/fyr-dream/`, `agents/dreamer/`, `skills_text_test.go`)
- [ ] Phase 4A: `internal/check` `clean-room-deploy-note` advisory (`internal/check/clean_room.go`, `internal/check/clean_room_test.go`, `internal/check/check.go`)

## Next

- Phase 4B: Trace pins (`PRD.md` R7, `TDD.md`, `SPEC-fyr-docs-harness`), bare-clone clean-room E2E, full `fyr verify`, `reviewer` (`--code --docs`) + `security`
- Phase 4C: Sequential isolated `fyr eval` (`init-project`, `release`, `retro`, `dream`, `dreamer`, `project-memory`, `documentation`), push, local reinstall, and `/fyr-handoff`

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
