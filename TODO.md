# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-15-1234-plan-auto-gc-2026-12-15` — Wave 2 landing (`Phase 2C` landed at `ccbe50bf`; 5 remaining branches built, gated, and reviewer-approved, ready for sequential `fyr land` after resolving `creds` `64 MiB` `search.db` scan ceiling on `phase-1a-2`):

- [ ] Phase 1A-2 — `internal/gc` sweeper, eval-home discovery, status, formatting, and legacy adoption (built & `APPROVE_WITH_NITS` on `work/wave-2b-phase-1a-2`; blocked on `TestScanCredsIgnoresFyrOwnPatterns` `search.db > 64 MiB`)
- [ ] Phase 2A — `isolate` and `eval` producer cleanup & labeling fixes (built & reviewed on `work/wave-2c-2a-phase-2a-isolate` and `work/wave-2c-2a-phase-2a-eval`; ready to `fyr land`)
- [ ] Phase 2B — Gate, compaction ledger cleanup, and workflow `agents/` markers (built & reviewed on `work/wave-2b-phase-2b-hooks` and `work/wave-2b-phase-2b-gate`; ready to `fyr land`; release-doc updates deferred to Phase 4 per D19)
- [x] Phase 2C — `fyr auto` daily GC piggyback and `SessionStart` hook slot (landed `ccbe50bf`)

## Next

- Wave 3 (`Phase 3A`): `cmd/fyr` `fyr gc` CLI verb, help, real-home guard, and uninstall preservation
- Wave 4 (`Phase 3B`): `cmd/fyr` producer, hook, `fyr auto`, and `fyr status` wiring
- Wave 5 & Closing (`Phase 4` + Coordinator Closing): docs/`PRD.md` traces/`SPEC-fyr-gc`/E2E/review/security/DoD + operator legacy sweep

## Backlog

- 2026-12-14 — Gate Turn-0 `buildParallelTurnSections` `allowAutoContinue` with `!compassIsSubagentCtx(ctx, db, convID)` (`internal/hooks/hook_pre_invocation_fast.go:281-298`, `hook_pre_invocation_subagent.go:27-70`) and guard `ctx != nil` in `compassIsSubagentCtx` (`internal/hooks/hook_compass.go:93-111`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Inline redundant single-line forwarding wrapper `cliContProjectDirErr` into `cliContAPIError` call sites (`cmd/fyr/verb_continue.go:195-197`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Tighten `validate_inline_svg_xml` (`skills/architecture-diagrams/scripts/{validate_drawio.py,preview_drawio.py}`) so `href`, `xlink:href`, and `src` inside untrusted inline SVG payloads require empty or fragment-only (`#...`) values (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
