# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-15-1234-plan-auto-gc-2026-12-15` — Wave 3 (`Phase 3A` — `cmd/fyr` `fyr gc` CLI verb, help, real-home guard, and uninstall preservation; Wave 1 and Wave 2 landed on `main` through `da8cb979b013`):

- [ ] Merge `cmd/fyr/eval_home.go` into `cmd/fyr/eval_flags.go` (holding `cmd/fyr` at `35/35` prod files), implement thin `cmd/fyr/verb_gc.go` (`run|status|on|off|mark|keep|adopt|log`, `sessionStartGC` detached `--from-hook` spawner, `search.CompactDB` + `CheckpointWALOnly` adapter), and register `gc` in `main.go`, `ctx_verbs.go`, and `help_text.go` (also updating `uninstall` preserved paths at `help_text.go:143` to include `gc.json` and `gc/`)
- [ ] Checkpoint — `go test -race ./cmd/fyr && go test -count=1 .`

## Next

- Wave 4 (`Phase 3B`): `cmd/fyr` producer, hook, `fyr auto`, and `fyr status` wiring
- Wave 5 (`Phase 4`): Docs, release-doc cleanup, and `PRD.md` `enforced by:` test citation sync
- Coordinator Closing: `SPEC-fyr-gc`/`SPEC-fyr-delivery`, live E2E, review/security, DoD, and operator legacy sweep (`who: user`)

## Backlog

- 2026-12-14 — Gate Turn-0 `buildParallelTurnSections` `allowAutoContinue` with `!compassIsSubagentCtx(ctx, db, convID)` (`internal/hooks/hook_pre_invocation_fast.go:281-298`, `hook_pre_invocation_subagent.go:27-70`) and guard `ctx != nil` in `compassIsSubagentCtx` (`internal/hooks/hook_compass.go:93-111`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Inline redundant single-line forwarding wrapper `cliContProjectDirErr` into `cliContAPIError` call sites (`cmd/fyr/verb_continue.go:195-197`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Tighten `validate_inline_svg_xml` (`skills/architecture-diagrams/scripts/{validate_drawio.py,preview_drawio.py}`) so `href`, `xlink:href`, and `src` inside untrusted inline SVG payloads require empty or fragment-only (`#...`) values (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
