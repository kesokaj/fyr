# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 13 (Closeout — Benchmark, Review, Security, Eval, Docs & Handoff; `coordinator-only: yes`) of `PLAN-2026-12-29-1742-plan-post-v12-0-0-backlog-remediation-and-test-s`:

- [x] Idle `GOMAXPROCS=8 fyr verify` benchmark vs `467 s` baseline + `go test -count=1 .` (`who: AI`)
- [x] Bundled `reviewer` (`--code --docs`) and `security` over `v12.0.0..HEAD` (`who: AI`)
- [x] Targeted isolated `fyr eval review reviewer fyr-audit` + `python3 -B skills/project-audit/scripts/preflight_scan.py --help` (`who: AI`)
- [x] Prune resolved Backlog Items 3, 5, 6, 7, run `fyr record sync-todo`, commit & push `main`, and run `/fyr-handoff` (`who: AI`)
- [ ] Real-home install (`fyr install`) and operator-tagged release cutover (`who: user`)

## Next

## Backlog

- 2026-12-28 · [operator] Delete the 4.9 GB scratch copy of `~/.gemini` (holds credentials) made by the speed audit: `rm -rf .agents/scratch/audit-speed/home` (speed audit, conversation b83bde87)
- 2026-12-28 · Triage persistent high `judge_fail_rate` (`61.5%` 7d / `58.8%` 30d; 100% pre-`BUG-008` / pre-`v17` unclassified `FAIL`s) once `>= 10` post-`v17` classified verdicts accumulate (`BUG-012`, `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` D5, `RETRO-2026-12-28-0429-retro-fyr-2026-12-28`)
- 2026-12-29 · Evaluate judge-panel 2/3 early cancel once `BUG-012` post-`v17` verdict baseline stabilizes (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11)
