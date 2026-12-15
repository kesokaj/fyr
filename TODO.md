# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-15-1234-plan-auto-gc-2026-12-15` — Wave 1 (`Phase 1A-1` ∥ `Phase 1B`): core `internal/gc` config/locks/labels/safety guards + `search.db` `v16` incremental `auto_vacuum`, bounded tables, and `CompactDB`.

- [ ] Phase 1A-1 — Core `internal/gc` config, locks, labels, and safety guards (`internal/gc/{config,files,label,safety*}.go`)
- [ ] Phase 1B — SQLite `search.db` `v16` migration, incremental `auto_vacuum`, bounded tables, and `CompactDB`

## Next

- Wave 2 (`Phase 1A-2` ∥ `Phase 2A` ∥ `Phase 2B` ∥ `Phase 2C`): `internal/gc` sweeper/adopt + `isolate`/`eval` fixes + `gate`/compaction/release + `auto`/`SessionStart` slots
- Wave 3–4 (`Phase 3A` -> `Phase 3B`): `cmd/fyr` `fyr gc` CLI verb + producer/hook/auto/status wiring
- Wave 5 & Closing (`Phase 4` + Coordinator Closing): docs/`PRD.md` traces/`SPEC-fyr-gc`/E2E/review/security/DoD + operator legacy sweep

## Backlog

- 2026-12-14 — Gate Turn-0 `buildParallelTurnSections` `allowAutoContinue` with `!compassIsSubagentCtx(ctx, db, convID)` (`internal/hooks/hook_pre_invocation_fast.go:281-298`, `hook_pre_invocation_subagent.go:27-70`) and guard `ctx != nil` in `compassIsSubagentCtx` (`internal/hooks/hook_compass.go:93-111`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Inline redundant single-line forwarding wrapper `cliContProjectDirErr` into `cliContAPIError` call sites (`cmd/fyr/verb_continue.go:195-197`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Tighten `validate_inline_svg_xml` (`skills/architecture-diagrams/scripts/{validate_drawio.py,preview_drawio.py}`) so `href`, `xlink:href`, and `src` inside untrusted inline SVG payloads require empty or fragment-only (`#...`) values (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
