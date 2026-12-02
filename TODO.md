# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-01 — Implement Wave 2 pure-Go `±2`-line symbol citation verification in `internal/check/` (source: `PLAN-2026-11-30-2122-plan-dual-track-audit-upgrade-2026-11-30` D8, `ADR-542`).
- 2026-12-01 — Stabilize load-sensitive `TestScanTranscriptStateExactTokensResetAndColdRebuild` (`internal/search/hook_guard_test.go:1036`, observed cold-rebuild deadline expiry under full `-race` CPU load during Wave 3 `w3-3` landing; source: Wave 3 swarm `PLAN-2026-12-01-1953-triage-post-v9-18-2-backlog-2026-12-01`).
- 2026-12-01 — Stop-hook file-stamp fallback single-slot alternation & polish: store a bounded keyed set (or separate verify/intent stamp files) in `.agents/scratch/stop-nudge.stamp` so `[VERIFY_STAMP]` and `[INTENT_DRIFT]` do not overwrite each other under sustained DB errors (`internal/hooks/hook_stop_stamp.go:205-228`), optionally replace context-value telemetry writer with `Deps.Stderr`, reject non-ASCII bytes before `strings.ToLower` in `isReadOnlyStopRole`, and handle stamp write errors (`left: operator`, source: `REVIEW-2026-12-01-2145-preflight-v9-18-3` #1).
- 2026-12-01 — Workflow native-fallback fail-closed parity & `$HOME/.git` diagnostic: validate native `agent(...)` fallback results fail-closed in `workflows/review_parallel.py:258-261` (matching `preflight_gate.py`), surface a distinct excluded-by-git-repo diagnostic when `$HOME/.git` excludes `~/.local/bin/{fyr,agy}` (+ 1-line note in `features/workflows-and-build-control.md` or `DEPLOY-local`), deduplicate the 5-line `spec_from_file_location` loader across workflow scripts (including `audit_parallel.py`), and rename `TestWorkflowPreflightGateLoaderNoSysPathMutation` (`left: operator`, source: `REVIEW-2026-12-01-2145-preflight-v9-18-3` #2).
- 2026-12-01 — Match `GIT_*=` by line prefix (`^GIT_DIR=`) instead of substring across the full env dump in `TestWorkflowScriptsPhaseLoopFyrHomeNormalization` (`workflows_phase_loop_test.go:867`) so `ANTIGRAVITY_SOURCE_METADATA` command text cannot cause false positives (`left: operator`, source: `REVIEW-2026-12-01-2145-preflight-v9-18-3` #3).
- 2026-12-01 — Audit scripts parity & control-char hardening: share `_expand_tilde`/`_normalize_path` in `skills/fyr-audit/scripts/audit_guard.py` `load_redact_patterns`, extend `_has_control_chars` in `validate_audit.py` to C1 (`U+0080–U+009F`) and `U+2028`/`U+2029`, and evaluate preserving intentional leading/trailing whitespace on `--root` (`left: operator`, source: `REVIEW-2026-12-01-2145-preflight-v9-18-3` #4).
- 2026-12-02 — Deterministically block `git add -A`, `git add .`, and test-chained commits (`&& git commit`) in `PreToolUse` bash guard (`internal/hooks/guard/hook_bash_guard.go:201`, backed by `C.forbidden` `34` violations incl. `git add .` `3 -> 12`; source: `RETRO-2026-12-02-0739-retro-fyr-2026-12-02`, `PROPOSAL-2026-12-02-0113-auto-project-block-git-add-a-git-add-and-test-ch`).
- 2026-12-02 — Track `PreToolUse` read-ledger deduplication cleanly across non-overlapping file line ranges (`internal/hooks/hook_pretool.go:376`, `internal/hooks/hook_clamp.go:134`) so follow-up ranged reads on large files are not denied as whole-file duplicates (source: `RETRO-2026-12-02-0739-retro-fyr-2026-12-02`, `PROPOSAL-2026-12-01-2005-dream-project-pretooluse-read-ledger-deduplicati`).
- 2026-12-02 — Weight `workflows/preflight_gate.py` shards (`_build_file_shards`, `workflows/preflight_gate.py:112-140`) by line/byte volume in addition to `SHARD_FILE_THRESHOLD = 20` so large test files stay within the 30-call shard budget (source: `RETRO-2026-12-02-0739-retro-fyr-2026-12-02`, `PROPOSAL-2026-12-01-2005-dream-project-weight-preflight-gate-py-shards-by`).
- 2026-12-02 — Evaluate resolving `~/.local/bin/go` and `$(go env GOPATH)/bin` cleanly for headless subagents in `workflows/fyr_workflow_lib.py:179-180` `headless_env()` while strictly preserving `resolve_bin` `$HOME/.git` untrusted-repo binary isolation (source: `RETRO-2026-12-02-0739-retro-fyr-2026-12-02`, `PROPOSAL-2026-12-02-0113-auto-project-prepend-local-bin-and-go-bin-to-pat`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-02 · [harness/skill] skills/agy-daemon-update/SKILL.md (b7cc6485…) (PROPOSAL-2026-12-02-1202-dream-harness-skills-agy-daemon-update-skill-md)
- 2026-12-02 · [harness/proposal] draft skills for agy-headless-mode (PROPOSAL-2026-12-02-1202-dream-harness-draft-skills-for-agy-headless-mode)
- 2026-12-02 · [project/memory] Pin Python workflow AST-extraction and audit test-import invariants (PROPOSAL-2026-12-02-1103-dream-project-pin-python-workflow-ast-extraction)
- 2026-12-02 · [project/memory] Stage new embedded harness files before running root package tests (PROPOSAL-2026-12-02-1006-dream-project-stage-new-embedded-harness-files-b)
- 2026-12-02 · [project/memory] Filter non-AST docs, rules, and ledger files from hidden-coupling metrics (PROPOSAL-2026-12-02-0903-dream-project-filter-non-ast-docs-rules-and-ledg)
<!-- fyr:auto-proposals:end -->
