# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

## Next

## Backlog

- 2026-12-26 · Consider scoping or anonymizing non-current-repo/host-specific proposal titles in `fyr record sync-todo` (`DREAM.md:21,27-28`, `REVIEW-2026-12-26-1810-release-v11-15-1`, `left: operator`)
- 2026-12-26 · Align `internal/isolate/worker/judge.go` (`RunJudgePrint` / `ZeroTool` comments & names), `skills/fyr-field-report/{SKILL.md:107,152,references/queries.md:482}` (`all generated files`), and `skills/fyr-release/` + `workflows/{release_gate,audit_parallel}.py` budget/read-window/structured-output phrasing (`REVIEW-2026-12-26-1810-release-v11-15-1`, `left: backlog`)
- 2026-12-26 · Log non-`fs.ErrNotExist` `os.Lstat(evalRoot)` errors in `internal/gc/sweep_sandbox.go:404-407 (gcAdoptLegacyDevEvalChild)`, extract `internal/gc/sweep_sandbox_test.go` from `internal/gc/sweep_test.go` (`1,046` LOC), and reject synthetic `"orchestrator("` / `"panel:"` prefixes in `internal/metrics/show/show_health.go:254-267 (ClassifyModelFamily)` (`REVIEW-2026-12-26-1810-release-v11-15-1`, `left: backlog`)

