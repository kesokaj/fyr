# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 1 (Phases 1–6) of `PLAN-2026-12-29-0753-plan-backlog-and-proposal-triage-remediation-202`: security, correctness, active flakes & cache-buster (`workers: yes`, builder `gemini-4-neon-high`, `judge: none`).

- [ ] Phase 1 — Redaction security (`workflows/fyr_wf_redact.py`), `PYTHONDONTWRITEBYTECODE=1` (`workflows/fyr_wf_env.py`), runtime `strings.Join` (`internal/redact/needles_test.go`)
- [ ] Phase 2 — `[GREP_GUARD]` short-flag cluster parser (`internal/hooks/guard/hook_pretool_nudge.go`, `guard_grep_test.go`) & `tryLockLandWorktree` `*os.Root` (`internal/gate/land.go`)
- [ ] Phase 3 — Metrics `judge_fail_rate` legacy-unclassified downgrade (`internal/metrics/diagnostics.go`) & R4 shape-only `RetryPattern.Denied` (`internal/metrics/dream_digest.go`)
- [ ] Phase 4 — `internal/harness` build-dir test override + `.fyr-gc.json` (`internal/harness/repo.go`) & `preflight_scan.py` `VENDORED.md`/R6 fixes
- [ ] Phase 5 — `TestSuiteChecks/impact-api-doc-sync` `-race` flake fix (`internal/eval/suite_{checks,outcomes}_test.go`) & `vet-question-and-bypass` prompt tightening (`.agents/eval/GUIDE-eval.md`)
- [ ] Phase 6 — `cmd/fyr` test hygiene (`/tmp/fyr-install-fixture-*` `TestMain` cleanup, dead `convEnv`/`convSpawnDetachedPrune`, fail-fast `FYR=` stub)

## Next

- Wave 2 (Phases 7–10) of `PLAN-2026-12-29-0753`: context routing dedupe (~700 B freed) + `--if-fresh`, review/audit/release/AST skills & CLI help, hooks dedup & Graph WCAG 2.5.3 a11y, advisory docs parity
- Phase 11 (Coordinator-only Closeout) of `PLAN-2026-12-29-0753`: `SPEC-*` sync, global `PROPOSAL-*` closeout, `fyr verify --if-fresh`, `reviewer --code --docs`, `security`, sequential `fyr eval` (9 rows), sync `TODO.md`/`DREAM.md`, handoff (stop before `who: user` real-home install/release)

## Backlog

- 2026-12-28 · [operator] Delete the 4.9 GB scratch copy of `~/.gemini` (holds credentials) made by the speed audit: `rm -rf .agents/scratch/audit-speed/home` (speed audit, conversation b83bde87)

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
- 2026-12-29 · Fix `[GREP_GUARD]` short-flag cluster mid-cluster `-e`/`-f` optarg parsing (`internal/hooks/guard/hook_pretool_nudge.go:369-395,449-462`), unlisted value-taking `grep` flags (`--label`, `--binary-files`, `-d`/`-D`, `--exclude-from`), and `guard_grep_test.go:186` `wantPat` expectation (`REVIEW-2026-12-29-0137-release-v11-19-0`)
- 2026-12-29 · Fix `skills/fyr-review/references/fix-and-record.md:7-9,30-33` Round 2 `Settled findings:` / `Clean round` contradiction (exclude unverified current-round `fixed` items from `Settled findings:` and add operator-escalation carve-out on `security` medium+ `Churn stop`) plus broaden `skills/fyr-review/SKILL.md:13` load trigger to acting on findings (`REVIEW-2026-12-29-0137-release-v11-19-0`)
- 2026-12-29 · Clean up process-wide `/tmp/fyr-install-fixture-*` template dir (`cmd/fyr/fixture_install_test.go:22-75`) in `cmd/fyr/testmain_test.go` `TestMain`, remove unused `convEnv`/`convSpawnDetachedPrune` and move `setConvTestOverride` to test file (`cmd/fyr/verb_conversations.go`), and use a fail-fast `FYR=` stub in `cmd/fyr/mock_scenarios_test.go:120-123` (`REVIEW-2026-12-29-0137-release-v11-19-0`)
- 2026-12-29 · Harden `tryLockLandWorktree` (`internal/gate/land.go:274-292`) to open `landWorktreeLockName` via `openScratchRoot(root)` (`*os.Root`) matching `acquireVerifyLock` (`REVIEW-2026-12-29-0137-release-v11-19-0`)
- 2026-12-29 · Sync advisory docs parity: align single-phase cold-read risk-key restatements in `context/AGENTS.md:29`, `skills/fyr-feature/references/plan-template.md:35`, and `Workflow.md:85-90`, and update `features/{workflows-and-build-control,hooks-and-ast-graph}.md` for `--if-fresh`, persistent `land-wt`, and `[GREP_GUARD]` (`REVIEW-2026-12-29-0137-release-v11-19-0`)


