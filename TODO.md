# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 11 — Closeout of `PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la`: measure, review, eval, docs, handoff (coordinator-only, S3 session on `main`).

- [ ] Coordinator-only: `fyr verify --if-fresh` on `main` after Wave 2
- [x] Measure `go test -race -count=1 ./...` on the idle machine (`.agents/scratch/audit-speed/gotest-race-after.txt`: `467 s` wall / `452.2 s` `cmd/fyr`, D22)
- [x] Record Wave 2 land cache evidence (20/32 `internal/*` `(cached)` in `.agents/scratch/audit-speed/land-phase-10-cache.log`; `internal/harness` root cause in D21)
- [ ] `reviewer` (diff since plan commit, `--code --docs`) and `security` (Phase 4 guard parsing)
- [ ] `fyr eval review reviewer reviewer-cold feature feature-recon` in sequence vs `.agents/scratch/audit-speed/evals-before.json`
- [x] Docs: `SPEC-fyr-pre-hook-coordinator` grep-guard rule, `TDD.md` T8/T20 notes, and `BUG-013` for Phase 1 flake
- [ ] Close plan, sync `TODO.md` Backlog (always-on routing dedupe, `internal/dream`/`internal/auto` next floor, judge-panel early cancel after `BUG-012`, `internal/harness` scratch-dir cache-buster), then `/fyr-handoff`

## Next

(none — Phase 11 is the final AI phase; operator real-home install and minor release are tracked in Backlog)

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
- 2026-12-29 · Deduplicate always-on feature routing between `context/AGENTS.md` and `rules/fyr-features.md` (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11)
- 2026-12-29 · Speed audit next floor: parallelize remaining serial `cmd/fyr` tests (`452.2 s`) and `internal/dream` (`250.0 s`) / `internal/auto` (`229.7 s`) / `internal/gate` (`215.8 s`), plus harden `TestSuiteChecks/impact-api-doc-sync` against 16-way `-race` hook-deadline CPU contention (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` D20, D22)
- 2026-12-29 · Fix `internal/harness` test cache-buster by building temporary test binaries outside `<repo>/.agents/scratch/` (`t.TempDir()`) so `fyr land` Go test cache hits on `internal/harness` (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` D21)
- 2026-12-29 · Evaluate judge-panel 2/3 early cancel once `BUG-012` post-`v17` verdict baseline stabilizes (`PLAN-2026-12-28-1512-plan-speed-audit-follow-through-faster-verify-la` Phase 11)


