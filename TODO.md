# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 1 (Phases 1-6) of `PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la`: speed-audit follow-through, run via `/fyr-swarm` (`workflows/phase_loop.py`, 6 slices; Phase 1 lands first, D7).

- [ ] Phase 11 pre-step: eval baseline `fyr metrics evals --json` -> `.agents/scratch/audit-speed/evals-before.json`
- [ ] Phase 1 — Fix the SQLITE_BUSY flake in TestSlashCompactPromptDelimiter
- [ ] Phase 2 — Stable land worktree path so the Go test cache hits
- [ ] Phase 3 — `fyr verify --if-fresh` and concurrent vet/test
- [ ] Phase 4 — GREP_GUARD identical-retry fix and fixed-string pass
- [ ] Phase 5 — fyr-review: conditional references, settled findings, clean round, "not run" lenses
- [ ] Phase 6 — fyr-feature and reviewer: risk-keyed cold-read rule, paraphrase-first

## Next

- Wave 2 (Phases 7-10): workflows `--if-fresh` and release concurrency; `cmd/fyr` test speed (TestPlaceMatrix, Setenv removal, shared install fixture) — `PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la`
- Phase 11 closeout: re-measure (full `-race` run <= 400 s), reviewer + security, `fyr eval` rows, docs, handoff — same plan

## Backlog

- 2026-12-28 · [operator] Delete the 4.9 GB scratch copy of `~/.gemini` (holds credentials) made by the speed audit: `rm -rf .agents/scratch/audit-speed/home` (speed audit, conversation b83bde87)
- 2026-12-28 · [operator] After Phase 11: install the updated harness and workflows to the real home from clean pushed `main`, then cut a minor release (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11, `who: user`)

- 2026-12-28 · Triage persistent high `judge_fail_rate` (`61.5%` 7d / `58.8%` 30d; 100% pre-`BUG-008` / pre-`v17` unclassified `FAIL`s) once `>= 10` post-`v17` classified verdicts accumulate (`BUG-012`, `PLAN-2026-12-27-2335-plan-audit-fix-2026-12-27` D5, `RETRO-2026-12-28-0429-retro-fyr-2026-12-28`)
- 2026-12-28 · Fix `workflows/fyr_wf_redact.py` orphan-PEM edge cases: slice before `.upper()` in `_has_matching_non_private_pem_open` (avoid Unicode offset drift & `O(N*M)` copy) and handle escaped CRLF (`\\r\\n`), short tails after prefixed lines, and unquoted `=` padding in `_orphan_pem_escaped_nl_start` (`REVIEW-2026-12-28-1252-release-v11-18-0`)
- 2026-12-28 · Align `internal/graph/assets/graph.html` + `graph.js` (`physicsBtn`, `themeBtn`) `aria-label` / `aria-pressed` state with swapped visible labels (WCAG 2.5.3) and give `"No matches"` a non-interactive CSS class (`REVIEW-2026-12-28-1252-release-v11-18-0`)
- 2026-12-28 · Replace compile-time Slack token string concatenation in `internal/redact/needles_test.go` with runtime `strings.Join` construction per `.agents/rules/customizations-and-redact.md` (`REVIEW-2026-12-28-1252-release-v11-18-0`)
- 2026-12-28 · Deduplicate preloaded-catalog nudge and context-knee helpers between `internal/hooks/hook_pre_invocation_fast.go`, `internal/hooks/hook_subagent_args.go`, and `internal/hooks/telemetry/process_artifact.go` (`REVIEW-2026-12-28-1252-release-v11-18-0`)
- 2026-12-28 · Honor `skills/VENDORED.md` verbatim-fork doc exclusions in `preflight_scan.py` (for `skills/frontend-slate-ui/references/README.md` -> deleted `CONTRIBUTING.md`) and remove pre-existing `Path.home()` fallback in `resolve_fyr_bin` (`REVIEW-2026-12-28-1252-release-v11-18-0`)
- 2026-12-28 · Sync advisory docs parity: add `bug-trail` (`internal/check/bug_trail.go`) to `TDD.md` § T14 & `SPEC-fyr-docs-harness` § Interfaces, note `SD8` non-fyr ADR conflict scoping in `SPEC-fyr-pre-hook-coordinator`, and refresh `TDD.md` date (`REVIEW-2026-12-28-1252-release-v11-18-0`)
- 2026-12-28 · Review `vet-question-and-bypass` `namedGrants` ergonomics (model-chosen `rm`/`command`/`true` auto-denials) and reinforce `python3 -B` in reviewer/security prompts so shards never write `__pycache__/*.pyc` into tracked `skills/` (`REVIEW-2026-12-28-1252-release-v11-18-0`)


