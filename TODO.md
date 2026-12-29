# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 11 (Closeout — all 4 `who: AI` boxes complete; awaiting operator `who: user` real-home install & release) of `PLAN-2026-12-29-0753-plan-backlog-and-proposal-triage-remediation-202`:

- [ ] Real-home install from clean pushed `main` (`fyr install` -> `drift none`) and cut patch/minor release when ready (`who: user`)

## Next

## Backlog

- 2026-12-28 · [operator] Delete the 4.9 GB scratch copy of `~/.gemini` (holds credentials) made by the speed audit: `rm -rf .agents/scratch/audit-speed/home` (speed audit, conversation b83bde87)
- 2026-12-28 · Triage persistent high `judge_fail_rate` (`61.5%` 7d / `58.8%` 30d; 100% pre-`BUG-008` / pre-`v17` unclassified `FAIL`s) once `>= 10` post-`v17` classified verdicts accumulate (`BUG-012`, `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` D5, `RETRO-2026-12-28-0429-retro-fyr-2026-12-28`)
- 2026-12-29 · Speed audit next floor: parallelize remaining serial `cmd/fyr` tests (`452.2 s`) and `internal/dream` (`250.0 s`) / `internal/auto` (`229.7 s`) / `internal/gate` (`215.8 s`) (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` D22; `impact-api-doc-sync` flake resolved in `PLAN-2026-12-29-0753` Phase 5)
- 2026-12-29 · Evaluate judge-panel 2/3 early cancel once `BUG-012` post-`v17` verdict baseline stabilizes (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11)
