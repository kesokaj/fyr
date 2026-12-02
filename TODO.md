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
- 2026-12-02 · [project/memory] retNeedsPrePartitionIngest intentionally filters retSafetyReason only, not retPickLatestPerGroup (PROPOSAL-2026-12-02-0504-dream-project-retneedsprepartitioningest-intenti)
- 2026-12-02 · [project/memory] retNeedsPrePartitionIngest intentionally does not pre-filter latest-in-project (PROPOSAL-2026-12-02-0407-dream-project-retneedsprepartitioningest-intenti)
- 2026-12-02 · [project/memory] fyr-audit SKILL.md diet budget ceiling and ADR-542 D1 project-audit validator pin (PROPOSAL-2026-12-02-0407-dream-project-fyr-audit-skill-md-diet-budget-cei)
- 2026-12-02 · [harness/proposal] Verify CLI tool and helper-script paths up front in preflight and handoff skills (PROPOSAL-2026-12-02-0313-auto-harness-verify-cli-tool-and-helper-script-p)
- 2026-12-02 · [harness/proposal] Graduate Go time layout, GFM pipe escaping, fail-closed workflow, and empty-diff review memories (PROPOSAL-2026-12-02-0313-auto-harness-graduate-go-time-layout-gfm-pipe-es)
- 2026-12-02 · [harness/proposal] Batch trail lookups instead of chained echo/export and repeated fyr record calls (PROPOSAL-2026-12-02-0313-auto-harness-batch-trail-lookups-instead-of-chai)
- 2026-12-02 · [project/memory] Match stripped env keys by line prefix in tests run under Antigravity shells (PROPOSAL-2026-12-02-0307-dream-project-match-stripped-env-keys-by-line-pr)
- 2026-12-02 · [project/memory] Load fyr_workflow_lib via spec_from_file_location without mutating sys.path or sys.modules (PROPOSAL-2026-12-02-0307-dream-project-load-fyr-workflow-lib-via-spec-fro)
- 2026-12-02 · [project/memory] Keep validate_audit.py, audit_parallel.py, and schemas.md contract-synced via parity tests (PROPOSAL-2026-12-02-0307-dream-project-keep-validate-audit-py-audit-paral)
- 2026-12-02 · [project/memory] Keep skills/project-audit/scripts/validate_audit.py frozen (ADR-542 D1) and place fyr-audit schema docs in references/schemas.md (PROPOSAL-2026-12-02-0307-dream-project-keep-skills-project-audit-scripts)
- 2026-12-02 · [project/memory] Keep retNeedsPrePartitionIngest conservative for latest-in-project threads (PROPOSAL-2026-12-02-0307-dream-project-keep-retneedsprepartitioningest-co)
- 2026-12-02 · [project/memory] Account for dotfiles $HOME/.git excluding ~/.local/bin/{fyr,agy} in workflow resolve_bin (PROPOSAL-2026-12-02-0307-dream-project-account-for-dotfiles-home-git-excl)
- 2026-12-02 · [project/memory] Set explicit Options.HookDeadline in internal/search parallel hook tests (PROPOSAL-2026-12-02-0209-dream-project-set-explicit-options-hookdeadline)
- 2026-12-02 · [project/memory] [redacted by fyr] (PROPOSAL-2026-12-02-0209-dream-project-redacted-by-fyr)
- 2026-12-02 · [project/memory] Order agy CLI flags before -p and avoid pipefail head SIGPIPE in real-home smoke scripts (PROPOSAL-2026-12-02-0209-dream-project-order-agy-cli-flags-before-p-and-a)
- 2026-12-02 · [harness/procedure] Wait for idle fyr-auto.service and allow 900s verifier timeout in preflight gates (PROPOSAL-2026-12-02-0209-dream-harness-wait-for-idle-fyr-auto-service-and)
- 2026-12-02 · [project/proposal] Prepend local bin and Go bin to PATH in preflight and review subagent shells (PROPOSAL-2026-12-02-0113-auto-project-prepend-local-bin-and-go-bin-to-pat)
- 2026-12-02 · [project/proposal] Block git add -A, git add ., and test-chained commits in PreToolUse hook (PROPOSAL-2026-12-02-0113-auto-project-block-git-add-a-git-add-and-test-ch)
- 2026-12-02 · [harness/proposal] Embed exact verdict enums, artifact path format, and full SHAs in preflight briefs (PROPOSAL-2026-12-02-0113-auto-harness-embed-exact-verdict-enums-artifact)
- 2026-12-02 · [harness/proposal] Add symlink hashing, git flag bypass, slug traversal, and stat-order checks to review-standards (PROPOSAL-2026-12-02-0113-auto-harness-add-symlink-hashing-git-flag-bypass)
- 2026-12-02 · [project/memory] Workflow fyr_workflow_lib excludes git-ancestor fyr binaries and appends ~/.local/bin to PATH (PROPOSAL-2026-12-02-0108-dream-project-workflow-fyr-workflow-lib-excludes)
- 2026-12-02 · [project/memory] Account for hourly fyr-auto.timer main sync commits during /fyr-preflight (PROPOSAL-2026-12-02-0108-dream-project-account-for-hourly-fyr-auto-timer)
- 2026-12-02 · [harness/skill] skills/review-standards/SKILL.md (0b179cec…) (PROPOSAL-2026-12-02-0108-dream-harness-skills-review-standards-skill-md-0)
- 2026-12-02 · [harness/rule] Reject Python Path.expanduser and Path.home on CLI or untrusted paths (PROPOSAL-2026-12-02-0108-dream-harness-reject-python-path-expanduser-and)
- 2026-12-02 · [project/proposal] Update fyr auto docs to remove stale DraftsOnly claim for missing-skill (PROPOSAL-2026-12-02-0007-auto-project-update-fyr-auto-docs-to-remove-stal)
- 2026-12-02 · [project/proposal] Track pre-tool read deduplication by file and line range rather than whole file (PROPOSAL-2026-12-02-0007-auto-project-track-pre-tool-read-deduplication-b)
- 2026-12-02 · [harness/proposal] Graduate swarm slice sizing and large-diff judge model selection into fyr-swarm (PROPOSAL-2026-12-02-0007-auto-harness-graduate-swarm-slice-sizing-and-lar)
- 2026-12-02 · [harness/proposal] Graduate recurring review and preflight rules into reviewer and security checklists (PROPOSAL-2026-12-02-0007-auto-harness-graduate-recurring-review-and-prefl)
- 2026-12-02 · [project/memory] Use --body-file scratch files when record bodies mention restricted shell commands (PROPOSAL-2026-12-02-0002-dream-project-use-body-file-scratch-files-when-r)
- 2026-12-02 · [project/memory] Update MEMORY-non-shell-fyr-home-tilde-expansion for v9.18.1 expandHomeFlag behavior (PROPOSAL-2026-12-02-0002-dream-project-update-memory-non-shell-fyr-home-t)
- 2026-12-02 · [project/memory] Python AST checks on workflows/*.py require PyCF_ALLOW_TOP_LEVEL_AWAIT (PROPOSAL-2026-12-02-0002-dream-project-python-ast-checks-on-workflows-py)
- 2026-12-02 · [project/memory] Proposal applied status requires a 7 to 40 hex commit SHA (PROPOSAL-2026-12-02-0002-dream-project-proposal-applied-status-requires-a)
- 2026-12-01 · [project/memory] Update --home and fyr_home tilde expansion memory to reflect Go/Python fail-closed parity (PROPOSAL-2026-12-01-2307-dream-project-update-home-and-fyr-home-tilde-exp)
- 2026-12-01 · [project/memory] Regenerate docs/cli-reference.md via cmd/fyr/docgen_test.go instead of hand-editing (PROPOSAL-2026-12-01-2307-dream-project-regenerate-docs-cli-reference-md-v)
- 2026-12-01 · [project/memory] Keep paired Python twins in validate_audit.py and workflows/ in sync (PROPOSAL-2026-12-01-2307-dream-project-keep-paired-python-twins-in-valida)
- 2026-12-01 · [harness/skill] skills/fyr-swarm/SKILL.md (a6b2e686…) (PROPOSAL-2026-12-01-2307-dream-harness-skills-fyr-swarm-skill-md-a6b2e686)
- 2026-12-01 · [harness/procedure] Prefer phase_loop.py check_intent=true over fyr gate --judge for scoped worktree slices (PROPOSAL-2026-12-01-2307-dream-harness-prefer-phase-loop-py-check-intent)
- 2026-12-01 · [project/procedure] Stop queueing remote Mac host updates in TODO.md via DEPLOY-remote and ADR-541 memory (PROPOSAL-2026-12-01-2203-dream-project-stop-queueing-remote-mac-host-upda)
- 2026-12-01 · [project/memory] Run root-package ratchet tests inside Go builder slices before fyr gate (PROPOSAL-2026-12-01-2203-dream-project-run-root-package-ratchet-tests-ins)
- 2026-12-01 · [project/memory] docs/cli-reference.md is generated from cmd/fyr/help_text.go via tests (PROPOSAL-2026-12-01-2203-dream-project-docs-cli-reference-md-is-generated)
- 2026-12-01 · [harness/procedure] Account for file line/chunk counts in preflight review sharding and read scope (PROPOSAL-2026-12-01-2203-dream-harness-account-for-file-line-chunk-counts)
- 2026-12-01 · [project/procedure] Shard preflight review and security workers by line budget as well as file count (PROPOSAL-2026-12-01-2108-dream-project-shard-preflight-review-and-securit)
- 2026-12-01 · [project/memory] Keep security, redaction, and fingerprint hardening synchronized across all audit scripts (PROPOSAL-2026-12-01-2108-dream-project-keep-security-redaction-and-finger)
- 2026-12-01 · [project/memory] Check fyr-auto.timer before preflight gates and isolated fyr eval on dave (PROPOSAL-2026-12-01-2108-dream-project-check-fyr-auto-timer-before-prefli)
- 2026-12-01 · [project/memory] workflows_test.go AST-extracts named helpers from workflows/audit_parallel.py (PROPOSAL-2026-12-01-2005-dream-project-workflows-test-go-ast-extracts-nam)
- 2026-12-01 · [project/memory] Weight preflight_gate.py shards by line/byte volume and include PATH preamble (PROPOSAL-2026-12-01-2005-dream-project-weight-preflight-gate-py-shards-by)
- 2026-12-01 · [project/memory] PreToolUse read-ledger deduplication blocks second-range reads on large files (PROPOSAL-2026-12-01-2005-dream-project-pretooluse-read-ledger-deduplicati)
- 2026-12-01 · [project/rule] Anchor eval conversations/*.db greps to tool output, not prompt text (PROPOSAL-2026-12-01-2005-dream-project-anchor-eval-conversations-db-greps)
- 2026-12-01 · [harness/procedure] Cross-check skill prompt JSON schemas and ScriptPath expansion against workflow callees (PROPOSAL-2026-12-01-2005-dream-harness-cross-check-skill-prompt-json-sche)
- 2026-12-01 · [project/memory] Keep standalone dual-track audit schemas, redaction, and validators in sync (PROPOSAL-2026-12-01-1910-dream-project-keep-standalone-dual-track-audit-s)
- 2026-12-01 · [project/memory] Avoid prompt-matching literal assertions in GUIDE-eval.md transcript checks (PROPOSAL-2026-12-01-1910-dream-project-avoid-prompt-matching-literal-asse)
- 2026-12-01 · [harness/skill] skills/fyr-preflight/SKILL.md (cd12ba50…) (PROPOSAL-2026-12-01-1910-dream-harness-skills-fyr-preflight-skill-md-cd12)
- 2026-12-01 · [harness/procedure] Scope repo-wide --docs lens to one shard in sharded preflight reviews (PROPOSAL-2026-12-01-1910-dream-harness-scope-repo-wide-docs-lens-to-one-s)
- 2026-12-01 · [harness/procedure] Provide installed fyr binary PATH in preflight shard prompts and forbid go run fallback (PROPOSAL-2026-12-01-1910-dream-harness-provide-installed-fyr-binary-path)
- 2026-12-01 · [harness/procedure] Pre-size review shard files and read large files in strictly non-overlapping slices (PROPOSAL-2026-12-01-1910-dream-harness-pre-size-review-shard-files-and-re)
- 2026-12-01 · [project/memory] Use python3 -B when running repo Python scripts and probes (PROPOSAL-2026-12-01-1801-dream-project-use-python3-b-when-running-repo-py)
- 2026-12-01 · [project/memory] phase_loop.py branch-name fyr gate --judge reads main's stale verify.stamp (PROPOSAL-2026-12-01-1801-dream-project-phase-loop-py-branch-name-fyr-gate)
- 2026-12-01 · [project/memory] Keep audit security guards in parity across fyr-audit, project-audit, audit_parallel.py, and isolate/guard.go (PROPOSAL-2026-12-01-1801-dream-project-keep-audit-security-guards-in-pari)
- 2026-12-01 · [harness/procedure] Add untrusted-repo git isolation and structured JSON/PEM redaction checklist to fyr-review (PROPOSAL-2026-12-01-1801-dream-harness-add-untrusted-repo-git-isolation-a)
- 2026-12-01 · [project/memory] Register new ~/.config/fyr/ state directories in internal/isolate/guard.go sandboxDirs (PROPOSAL-2026-12-01-1703-dream-project-register-new-config-fyr-state-dire)
- 2026-12-01 · [project/memory] Pair GUIDE-eval.md row edits with internal/eval/suite_outcomes_test.go (PROPOSAL-2026-12-01-1703-dream-project-pair-guide-eval-md-row-edits-with)
- 2026-12-01 · [project/memory] ADR-542 Dual-Track Audit skill ownership and external state store (PROPOSAL-2026-12-01-1703-dream-project-adr-542-dual-track-audit-skill-own)
- 2026-12-01 · [harness/procedure] Use wc -l and explicit line ranges for large files in budgeted review subagents (PROPOSAL-2026-12-01-1703-dream-harness-use-wc-l-and-explicit-line-ranges)
- 2026-12-01 · [harness/skill] skills/fyr-review/SKILL.md (d41bbf3e…) (PROPOSAL-2026-12-01-1703-dream-harness-skills-fyr-review-skill-md-d41bbf3)
- 2026-12-01 · [harness/skill] skills/fyr-feature/SKILL.md (39671b86…) (PROPOSAL-2026-12-01-1703-dream-harness-skills-fyr-feature-skill-md-39671b)
- 2026-12-01 · [harness/skill] skills/fyr-preflight/references/verification-and-gates.md (4796bc4b…) (PROPOSAL-2026-12-01-1601-dream-harness-skills-fyr-preflight-references-ve)
- 2026-12-01 · [harness/procedure] Check preflight-before-mutate ordering and symmetric security boundaries in Go reviews (PROPOSAL-2026-12-01-1601-dream-harness-check-preflight-before-mutate-orde)
- 2026-12-01 · [harness/procedure] Batch discovery, split diffs by package, and use ranged reads in budgeted sharded reviews (PROPOSAL-2026-12-01-1601-dream-harness-batch-discovery-split-diffs-by-pac)
- 2026-12-01 · [harness/procedure] Assign repo-wide dependency vulnerability scans once in sharded preflight security audits (PROPOSAL-2026-12-01-1601-dream-harness-assign-repo-wide-dependency-vulner)
- 2026-12-01 · [project/memory] fyr record sync-todo updates only TODO.md while LOG.md is written by close, proposal-closing edits, auto, and dream (PROPOSAL-2026-12-01-1510-dream-project-fyr-record-sync-todo-updates-only)
- 2026-12-01 · [project/memory] Close PLAN records by ticking all checklist boxes rather than passing --status to fyr record edit (PROPOSAL-2026-12-01-1510-dream-project-close-plan-records-by-ticking-all)
- 2026-12-01 · [harness/procedure] Ensure fyr-review subagent shells prepend ~/.local/bin to PATH before invoking fyr (PROPOSAL-2026-12-01-1510-dream-harness-ensure-fyr-review-subagent-shells)
- 2026-12-01 · [harness/proposal] Remediate persistent structural regression in large files and co-edits (PROPOSAL-2026-12-01-0807-auto-harness-remediate-persistent-structural-reg)
<!-- fyr:auto-proposals:end -->
