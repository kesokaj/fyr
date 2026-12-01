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
- 2026-12-01 — Stop-hook DB-error fallback & sentinel dedup cleanup: fall back to file-stamp + log telemetry on ledger DB error in `markStopNudgeOnceWithDB` (`internal/hooks/hook_stop_stamp.go:365-376`) and drop post-`Exec` `ctx.Err()` check in `MarkSessionSentinelOnceCtx` (`internal/hooks/hook_dedup.go:18-44`) (`left: operator`, source: `REVIEW-2026-12-01-1902-preflight-v9-18-2` #1).
- 2026-12-01 — Gate `retNeedsPrePartitionIngest` (`internal/conversations/policy.go:55-83`) to ignore protected conversations (`retSafetyReason`) so stale empty-`updateTime` protected threads do not over-trigger `RunIngest` (`left: operator`, source: `REVIEW-2026-12-01-1902-preflight-v9-18-2` #2).
- 2026-12-01 — `fyr-audit` `validate_audit.py` parity & redaction cleanup: restore optional `preflight-summary.json` `repo_root` compatibility for older `--reaudit` state dirs (or document tightening in `references/schemas.md`), include `warnings`/`counts` on invalid `--home` JSON output, share one `_expand_tilde` helper across `--home`/`--root`/`repo_root`, and redact validation error payloads (`left: operator`, source: `REVIEW-2026-12-01-1902-preflight-v9-18-2` #3).
- 2026-12-01 — Workflow test & loader cleanup: clarify `assertPythonWorkflowHomeParity`, gate `assertGoFyrHomeParity` `go build` on `-short` or reuse a built binary (`workflows_edges_test.go`), harmonize `_load_workflow_lib` across `phase_loop.py`/`preflight_gate.py`, and document dotfiles-`$HOME` git exclusion in `fyr_workflow_lib` (`left: operator`, source: `REVIEW-2026-12-01-1902-preflight-v9-18-2` #4).
- 2026-12-01 — Stabilize timing-sensitive `TestRunHookPreInvocationAutoInitsUnindexedDir` (`internal/search/hook_test.go:493-520`) against concurrent CPU-load deadline expiry (`left: operator`, source: `REVIEW-2026-12-01-1902-preflight-v9-18-2` #5).
- 2026-12-01 — Docs, modularity & sanitizer polish: split `internal/hooks/hook_stop_stamp.go` (`447` LOC) when next touched; document `readOnlyStopRoles` suffix grammar + no-DB fail-open matrix in `TDD.md:92`, verify `PREVENT` value in `skills/terraform/references/resources-gcp.md:105`, document `audit_parallel.py` `home_error` key, and strip zero-width chars (`U+200B–U+200D`, `U+FEFF`) in `internal/trail/todo_log.go:535-554` (`left: operator`, source: `REVIEW-2026-12-01-1902-preflight-v9-18-2` #6).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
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
