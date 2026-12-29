# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 1 (Phases 1–6 — Quick Fixes Bundle, `cmd/fyr` Eval & Core IO/runCLIWithErr, `internal/gate` Judge/Spawn/Verify, `internal/auto` `Ports.Readable` + 9 Serial Files) of `PLAN-2026-12-29-1742-plan-post-v12-0-0-backlog-remediation-and-test-s`:

- [ ] Phase 1 — Quick Fixes Bundle (`lens-briefs.md`, `VENDORED.md`, `preflight_scan.py` ReDoS/table, dead `suggestSessionModelNudgeForHome`) (`who: AI`)
- [ ] Phase 2 — `cmd/fyr` Eval Family Parallelization (`who: AI`)
- [ ] Phase 3 — `cmd/fyr` Core IO, Flags, Record, Check, Memory, and `runCLIWithErr` Parallelization (`who: AI`)
- [ ] Phase 4 — `internal/gate` Judge, Panel, and Intent Parallelization (`who: AI`)
- [ ] Phase 5 — `internal/gate` Spawn, Verify, Worktree, and Gate Subtest Parallelization (`who: AI`)
- [ ] Phase 6 — `internal/auto` `Ports.Readable` Seam & 9 Serial Files Parallelization (`who: AI`)

## Next

- Wave 2 (Phases 7, 8, 9A, 10A, 11, 12): `cmd/fyr` zip/place, gate/gc, auto/mocks + `internal/dream` Options/run/agy & timer/sync + `internal/auto` heavy `t.Run` subtests
- Wave 3 (Phases 9B, 10B): `cmd/fyr` report/ops/json/install + `internal/dream` collect/proposals/ratings/sim
- Phase 13 (Closeout): idle `-race` benchmark, bundled `reviewer`/`security`, targeted `fyr eval`, docs/TODO sync, and handoff before operator release cutover

## Backlog

- 2026-12-28 · [operator] Delete the 4.9 GB scratch copy of `~/.gemini` (holds credentials) made by the speed audit: `rm -rf .agents/scratch/audit-speed/home` (speed audit, conversation b83bde87)
- 2026-12-28 · Triage persistent high `judge_fail_rate` (`61.5%` 7d / `58.8%` 30d; 100% pre-`BUG-008` / pre-`v17` unclassified `FAIL`s) once `>= 10` post-`v17` classified verdicts accumulate (`BUG-012`, `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` D5, `RETRO-2026-12-28-0429-retro-fyr-2026-12-28`)
- 2026-12-29 · Speed audit next floor: parallelize remaining serial `cmd/fyr` tests (`452.2 s`) and `internal/dream` (`250.0 s`) / `internal/auto` (`229.7 s`) / `internal/gate` (`215.8 s`) (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` D22; `impact-api-doc-sync` flake resolved in `PLAN-2026-12-29-0753` Phase 5)
- 2026-12-29 · Evaluate judge-panel 2/3 early cancel once `BUG-012` post-`v17` verdict baseline stabilizes (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11)
- 2026-12-29 · Fix advisory docs restatement drift in `skills/fyr-review/references/lens-briefs.md:15` (`fyr ast --slice <path>:<line>` -> `fyr ast --slice <symbol>`) and note the `## Forks` exclusion patch in `skills/VENDORED.md:20` (`REVIEW-2026-12-29-1613-release-v12-0-0`)
- 2026-12-29 · Replace unanchored `re.sub(r"\s+#+\s*$", ...)` heading-strip regex with linear-time string trimming and skip `## Forks` table rows before the `|---|` separator in both `skills/fyr-audit/scripts/preflight_scan.py:684-707` and `skills/project-audit/scripts/preflight_scan.py:1248-1284` (`REVIEW-2026-12-29-1613-release-v12-0-0`)
- 2026-12-29 · Delete dead unexported helper `suggestSessionModelNudgeForHome` in `internal/hooks/hook_subagent_args.go:74-83` and call `suggestSessionModelNudgeWithCatalog` directly from `TestClassifyModelNudgeReleaseEffortOneShot` (`REVIEW-2026-12-29-1613-release-v12-0-0`)
