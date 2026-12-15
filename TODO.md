# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-15-1234-plan-auto-gc-2026-12-15` — Wave 5 (`Phase 4` — Docs, release-doc cleanup, and `PRD.md` `enforced by:` test citation sync; Wave 1, Wave 2, Wave 3 Phase 3A, and Wave 4 Phase 3B landed on `main`):

- [ ] Update `SDD.md` (`M5` command count, `M29` `internal/gc`), `TDD.md` (`T5`, `T8` `search.db` v16, `T29`), `docs/cli-reference.md` (document `fyr gc`, `fyr status` `gc` field, `fyr eval --keep-sandboxes`, `fyr record --rm-body-file`), `docs/glossary.md`, `docs/deploy.md`, `skills/fyr-release/SKILL.md`, `skills/fyr-release/references/ship-procedure.md` (mark `.agents/scratch/release-vX.Y.Z`, `zipcheck*`, and `release-notes-vX.Y.Z.md` via `fyr gc mark --ttl 24h` and clean up post-upload + real-home smoke, moved from Phase 2B per D19), and `PRD.md` (restore backticked `fyr gc` references + `enforced by:` test names for R0/R3/R4/R6/R7/R10)
- [ ] Checkpoint — `go run ./cmd/fyr check --home .agents/scratch/check-home && go test -count=1 .`

## Next

- Coordinator Closing: `SPEC-fyr-gc`/`SPEC-fyr-delivery`, live E2E, review/security, DoD, and operator legacy sweep (`who: user`)

## Backlog

- 2026-12-14 — Gate Turn-0 `buildParallelTurnSections` `allowAutoContinue` with `!compassIsSubagentCtx(ctx, db, convID)` (`internal/hooks/hook_pre_invocation_fast.go:281-298`, `hook_pre_invocation_subagent.go:27-70`) and guard `ctx != nil` in `compassIsSubagentCtx` (`internal/hooks/hook_compass.go:93-111`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Inline redundant single-line forwarding wrapper `cliContProjectDirErr` into `cliContAPIError` call sites (`cmd/fyr/verb_continue.go:195-197`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Tighten `validate_inline_svg_xml` (`skills/architecture-diagrams/scripts/{validate_drawio.py,preview_drawio.py}`) so `href`, `xlink:href`, and `src` inside untrusted inline SVG payloads require empty or fragment-only (`#...`) values (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
