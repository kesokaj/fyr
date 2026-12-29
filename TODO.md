# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 13 (Closeout — Benchmark, Review, Security, Eval, Docs & Handoff; `coordinator-only: yes`) of `PLAN-2026-12-29-1742-plan-post-v12-0-0-backlog-remediation-and-test-s`:

- [ ] Idle `GOMAXPROCS=8 fyr verify` benchmark vs `467 s` baseline + `go test -count=1 .` (`who: AI`)
- [ ] Bundled `reviewer` (`--code --docs`) and `security` over `v12.0.0..HEAD` (`who: AI`)
- [ ] Targeted isolated `fyr eval review reviewer fyr-audit` + `python3 -B skills/project-audit/scripts/preflight_scan.py --help` (`who: AI`)
- [ ] Prune resolved Backlog Items 3, 5, 6, 7, run `fyr record sync-todo`, commit & push `main`, and run `/fyr-handoff` (`who: AI`)
- [ ] Real-home install (`fyr install`) and operator-tagged release cutover (`who: user`)

## Next

## Backlog

- 2026-12-28 · [operator] Delete the 4.9 GB scratch copy of `~/.gemini` (holds credentials) made by the speed audit: `rm -rf .agents/scratch/audit-speed/home` (speed audit, conversation b83bde87)
- 2026-12-28 · Triage persistent high `judge_fail_rate` (`61.5%` 7d / `58.8%` 30d; 100% pre-`BUG-008` / pre-`v17` unclassified `FAIL`s) once `>= 10` post-`v17` classified verdicts accumulate (`BUG-012`, `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` D5, `RETRO-2026-12-28-0429-retro-fyr-2026-12-28`)
- 2026-12-29 · Speed audit next floor: parallelize remaining serial `cmd/fyr` tests (`452.2 s`) and `internal/dream` (`250.0 s`) / `internal/auto` (`229.7 s`) / `internal/gate` (`215.8 s`) (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` D22; `impact-api-doc-sync` flake resolved in `PLAN-2026-12-29-0753` Phase 5)
- 2026-12-29 · Evaluate judge-panel 2/3 early cancel once `BUG-012` post-`v17` verdict baseline stabilizes (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11)
- 2026-12-29 · Fix advisory docs restatement drift in `skills/fyr-review/references/lens-briefs.md:15` (`fyr ast --slice <path>:<line>` -> `fyr ast --slice <symbol>`) and note the `## Forks` exclusion patch in `skills/VENDORED.md:20` (`REVIEW-2026-12-29-1613-release-v12-0-0`)
- 2026-12-29 · Replace unanchored `re.sub(r"\s+#+\s*$", ...)` heading-strip regex with linear-time string trimming and skip `## Forks` table rows before the `|---|` separator in both `skills/fyr-audit/scripts/preflight_scan.py:684-707` and `skills/project-audit/scripts/preflight_scan.py:1248-1284` (`REVIEW-2026-12-29-1613-release-v12-0-0`)
- 2026-12-29 · Delete dead unexported helper `suggestSessionModelNudgeForHome` in `internal/hooks/hook_subagent_args.go:74-83` and call `suggestSessionModelNudgeWithCatalog` directly from `TestClassifyModelNudgeReleaseEffortOneShot` (`REVIEW-2026-12-29-1613-release-v12-0-0`)
