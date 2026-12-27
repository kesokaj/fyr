# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 3A — `PLAN-2026-12-26-2106-plan-backlog-dream-queue-zero-out-2026-12-26` — SPEC Parity, Proposal & Backlog Closure, and Full Verify:

- [ ] Sync `SPEC-fyr-record`, `SPEC-fyr-gc`, `SPEC-fyr-metrics`, `SPEC-fyr-pre-hook-coordinator`, `SPEC-fyr-sim`, and `SPEC-fyr-conversations` in `brain.db` (`fyr check` -> `0 findings`)
- [ ] Close all 27 `DREAM.md` global proposals (`13` `rejected`, `14` `applied:<8-char-sha>`), retire 3 graduated memories, clear `B1`–`B3` from `TODO.md` `## Backlog`, and run `fyr record sync-todo` (`0 open proposals`)
- [ ] Checkpoint — run authoritative `fyr verify` bare (`GOMAXPROCS=8`), tick Phase 3A, advance `TODO.md` `## Now` to Phase 3B, commit & push clean `main`, and run `/fyr-handoff` (auto-spawn Phase 3B)

## Next

- Phase 3B — Multi-Lens Review (`--code --docs --security`), Remediation & Plan Close (`PLAN-2026-12-26-2106-plan-backlog-dream-queue-zero-out-2026-12-26`)

## Backlog

- 2026-12-26 · Consider scoping or anonymizing non-current-repo/host-specific proposal titles in `fyr record sync-todo` (`DREAM.md:21,27-28`, `REVIEW-2026-12-26-1810-release-v11-15-1`, `left: operator`)
- 2026-12-26 · Align `internal/isolate/worker/judge.go` (`RunJudgePrint` / `ZeroTool` comments & names), `skills/fyr-field-report/{SKILL.md:107,152,references/queries.md:482}` (`all generated files`), and `skills/fyr-release/` + `workflows/{release_gate,audit_parallel}.py` budget/read-window/structured-output phrasing (`REVIEW-2026-12-26-1810-release-v11-15-1`, `left: backlog`)
- 2026-12-26 · Log non-`fs.ErrNotExist` `os.Lstat(evalRoot)` errors in `internal/gc/sweep_sandbox.go:404-407 (gcAdoptLegacyDevEvalChild)`, extract `internal/gc/sweep_sandbox_test.go` from `internal/gc/sweep_test.go` (`1,046` LOC), and reject synthetic `"orchestrator("` / `"panel:"` prefixes in `internal/metrics/show/show_health.go:254-267 (ClassifyModelFamily)` (`REVIEW-2026-12-26-1810-release-v11-15-1`, `left: backlog`)

