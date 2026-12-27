# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

**Wave 1 (`Phase 1A`–`1F`) — Post-v11.16.0 Backlog, Dream Queue & PreInvocation Hardening** (`PLAN-2026-12-27-1311-plan-post-v11-16-0-backlog-dream-queue-preinvoca`)
- [ ] Phase 1A — `__global__` / relative / `$HOME` path-guard parity in `brain` and `auto` (`B1` core)
- [ ] Phase 1B — Gate scanner unclosed-fence, double-negation & prompt-budget hardening (`B2`)
- [ ] Phase 1C — Canary JSONL symmetry (`B3`) & `judge_test.go` parse-test extraction (`B4`)
- [ ] Phase 1D — Forbid `tools: []` in agent frontmatter via `harness` and `fyr check` (`P1` Part 1)
- [ ] Phase 1E — `metrics.db` `v17` `failure_cause` column, `MaxMetricsSchema = 17` & judge cause telemetry (`P1` Part 2 core)
- [ ] Phase 1F — Harness skills, agents & rules graduation (`B4` docs/rules + `P3` + `P4` + `P5`)

## Next

- Wave 2 (`Phase 2A`–`2B`) — Wire `FailureCause` in `gate`/`cmd/fyr` + `cliTodoSyncProposalBelongsToRepo` guard (`B1`/`P1`), and bound `PreInvocation` hook SQLite contention under `250ms` (`P2`) (`PLAN-2026-12-27-1311-plan-post-v11-16-0-backlog-dream-queue-preinvoca`)
- Phase 3A — SPEC parity, 5 procedural project memories (`P6`–`P11`), queue zero-out, HEAD E2E checks & full `fyr verify` (`PLAN-2026-12-27-1311-plan-post-v11-16-0-backlog-dream-queue-preinvoca`, coordinator-only)
- Phase 3B — Multi-lens review (`--code --docs --security`), remediation & plan close (`PLAN-2026-12-27-1311-plan-post-v11-16-0-backlog-dream-queue-preinvoca`, coordinator-only)

## Backlog

- 2026-12-27 · Guard `search.GlobalWorkspace` (`__global__`), relative paths, and `$HOME` (`trail.SameDir`) before `SameDir`/`HasHarnessTree` across `internal/brain/export_sync.go:551-563 (syncTodoProjectMatch)`, `internal/auto/tasks.go:570-590 (missingSkillProposal)`, `internal/auto/proposal_consolidate.go:78-88 (resolveConsolidateHarnessRoot)`, `cmd/fyr/record_write.go:225-240 (cliTodoSyncProposalBelongsToRepo)`, and `internal/brain/export.go:324-352 (proposalAllocTitle, anonymizeProjectPathAndBase)` (`REVIEW-2026-12-27-1200-release-v11-16-0`, `left: backlog`)
- 2026-12-27 · Flush unclosed EOF fences and switch `checkOpenPlansEarliest` to `spawnGuardablePlans` in `internal/gate/close_guard.go:39-61,243-292`, trim opening punctuation before negation lookback in `internal/gate/spawn_plan_guards.go:156-167,215-240`, adopt `spawnFenceState` in `internal/gate/checkpoint_plan.go:36-46`, and fail closed / trim `ast-contracts` before shrinking `git-diff` in `internal/gate/judge.go:414-441` / `judge_panel_exec.go:180-192` (`REVIEW-2026-12-27-1200-release-v11-16-0`, `left: backlog`)
- 2026-12-27 · Validate `canaryStepHasTool` + `canaryCleanPlainLines` on `canaryIsSystemRole` steps and join all non-empty string fields in `internal/dream/collect_canary.go:61-105` (`REVIEW-2026-12-27-1200-release-v11-16-0`, `left: backlog`)
- 2026-12-27 · Update `.agents/rules/delivery-map.md:1-4,16` frontmatter/CLI flag globs, align `skills/review-standards/SKILL.md:107` checkpoint call counts with the 30/40 budget, add `internal/auto/{tasks,learning_input_sections}.go` to `SPEC-fyr-sim` `Primary code surfaces:`, and extract `judge_parse_test.go` from `internal/isolate/worker/judge_test.go` (`778` LOC) (`REVIEW-2026-12-27-1200-release-v11-16-0`, `left: backlog`)

