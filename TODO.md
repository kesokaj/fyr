# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 2 (Phases 2A–2F) — `PLAN-2026-12-26-2106-plan-backlog-dream-queue-zero-out-2026-12-26` — Run 6 parallel disjoint `/fyr-swarm` builder slices (`workflows/phase_loop.py`), gate, land sequentially, and verify:

- [ ] Phase 2A — Scope `fyr continue` `release_guard` negative caveats & pin `guard` invariants (`D1` + `D7`)
- [ ] Phase 2B — Filter 1-turn canary/smoke transcripts from `dream` & `auto` learning cohorts (`D2` dream/auto)
- [ ] Phase 2C — Rename `ZeroTool` judge symbols & comments to `StructuredJudge` (`B2` Go)
- [ ] Phase 2D — Add `phase_loop.py` judge infra/diff-cap circuit-breaker & align release/audit workflow phrasing (`D5` workflow + `B2` workflows)
- [ ] Phase 2E — Update review, release, and field-report skills (`B2` skills + `D4/D11` + `D14` + `D2` smoke doc)
- [ ] Phase 2F — Update handoff, swarm, and feature skills (`D9/D16` + `D17`)

## Next

- Phase 3A — SPEC Parity, Proposal & Backlog Closure (`0 open proposals`), and Full Verify (`PLAN-2026-12-26-2106-plan-backlog-dream-queue-zero-out-2026-12-26`)
- Phase 3B — Multi-Lens Review (`--code --docs --security`), Remediation & Plan Close (`PLAN-2026-12-26-2106-plan-backlog-dream-queue-zero-out-2026-12-26`)

## Backlog

- 2026-12-26 · Consider scoping or anonymizing non-current-repo/host-specific proposal titles in `fyr record sync-todo` (`DREAM.md:21,27-28`, `REVIEW-2026-12-26-1810-release-v11-15-1`, `left: operator`)
- 2026-12-26 · Align `internal/isolate/worker/judge.go` (`RunJudgePrint` / `ZeroTool` comments & names), `skills/fyr-field-report/{SKILL.md:107,152,references/queries.md:482}` (`all generated files`), and `skills/fyr-release/` + `workflows/{release_gate,audit_parallel}.py` budget/read-window/structured-output phrasing (`REVIEW-2026-12-26-1810-release-v11-15-1`, `left: backlog`)
- 2026-12-26 · Log non-`fs.ErrNotExist` `os.Lstat(evalRoot)` errors in `internal/gc/sweep_sandbox.go:404-407 (gcAdoptLegacyDevEvalChild)`, extract `internal/gc/sweep_sandbox_test.go` from `internal/gc/sweep_test.go` (`1,046` LOC), and reject synthetic `"orchestrator("` / `"panel:"` prefixes in `internal/metrics/show/show_health.go:254-267 (ClassifyModelFamily)` (`REVIEW-2026-12-26-1810-release-v11-15-1`, `left: backlog`)

