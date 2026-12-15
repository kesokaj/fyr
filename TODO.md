# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-15-1234-plan-auto-gc-2026-12-15` — Coordinator Closing (all `who: AI` phases and Coordinator Closing boxes landed on `main`; only the `who: user` operator legacy sweep remains):

- [x] Store `SPEC-fyr-gc` and update `SPEC-fyr-delivery` (`uninstall` preserved `gc.json`/`gc/`) + `SPEC-fyr-eval` (drop merged `cmd/fyr/eval_home.go`) + add `SPEC-fyr-gc` link in `SDD.md`/`TDD.md`, execute live E2E verification against a scratch `--home` and scratch git checkout proving both E2E criteria, and run `fyr verify`
- [x] Dispatch `reviewer` (`--code --docs`) and `security` subagents over the full diff, resolve findings on the coordinator, sync `TODO.md` (`fyr record sync-todo`), close plan, and hand off
- [ ] Operator-only legacy cleanup on this workstation (`who: user`): after installing the updated `fyr` binary (`docs/deploy.md`), run `fyr gc adopt --dry-run`, then run approved `fyr gc adopt && fyr gc --scope project,eval,db,tmp --vacuum --force` to reclaim ~10.96 GiB

## Next

## Backlog

- 2026-12-14 — Gate Turn-0 `buildParallelTurnSections` `allowAutoContinue` with `!compassIsSubagentCtx(ctx, db, convID)` (`internal/hooks/hook_pre_invocation_fast.go:281-298`, `hook_pre_invocation_subagent.go:27-70`) and guard `ctx != nil` in `compassIsSubagentCtx` (`internal/hooks/hook_compass.go:93-111`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Inline redundant single-line forwarding wrapper `cliContProjectDirErr` into `cliContAPIError` call sites (`cmd/fyr/verb_continue.go:195-197`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Tighten `validate_inline_svg_xml` (`skills/architecture-diagrams/scripts/{validate_drawio.py,preview_drawio.py}`) so `href`, `xlink:href`, and `src` inside untrusted inline SVG payloads require empty or fragment-only (`#...`) values (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
