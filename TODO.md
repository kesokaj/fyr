# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-01 — [left: operator] Split `internal/redact/blocks.go` (`673` LOC > `600`-LOC ceiling) into cohesive orphan-PEM, classifier, and JSONL-walker files (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — [left: operator] Log `_log_redacted` and surface `"home_error"` when `fyr_home`/`home` is invalid in `workflows/audit_parallel.py:913-925` (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — [left: operator] Re-check latest-per-project protection after empty-`updateTime` `RunIngest` refresh in `internal/conversations/{policy,readiness}.go` (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — [left: operator] Tighten `isReadOnlyStopRole` prefix matching, deduplicate sentinel/generation DB helpers (`MarkSessionSentinelOnceCtx`/`CurrentGenerationCtx`), and normalize `ctx` once in `internal/hooks/hook_stop_stamp.go` (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — [left: operator] Guard `Path(f_root).expanduser().resolve()` in `skills/fyr-audit/scripts/validate_audit.py:738-757` (`_digest_blocking_errors`) to match `project-audit` (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — [left: operator] Harden Python workflows: reuse `fyr_workflow_lib` helpers in `workflows/phase_loop.py`, add differential `normalize_fyr_home` parity test, run `_validate_stage_result` on native `agent()` results in `workflows/preflight_gate.py`, and append non-downgrade clause to `skills/fyr-preflight/references/verification-and-gates.md:22` (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — [left: operator] Advisory docs polish: document auto-off empty-`updateTime` defer carve-out in `SPEC-fyr-conversations` rows 75/89, note `--home ~`, Stop read-only allow-list, and 128-line orphan-PEM lookback in `TDD.md`, and add post-cutover disable comment in `skills/terraform/assets/example/main.tf` (source: `REVIEW-2026-12-01-1459-preflight-v9-18-1`).
- 2026-12-01 — Implement Wave 2 pure-Go `±2`-line symbol citation verification in `internal/check/` (source: `PLAN-2026-11-30-2122-plan-dual-track-audit-upgrade-2026-11-30` D8, `ADR-542`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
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
- 2026-12-01 · [harness/procedure] Run fyr verify before dispatching pre-commit review subagents on dirty Go trees (PROPOSAL-2026-12-01-1405-dream-harness-run-fyr-verify-before-dispatching)
- 2026-12-01 · [harness/procedure] Serialize Go verification runs during phase gates to prevent cache contention and stop-hook thrashing (PROPOSAL-2026-12-01-1310-dream-harness-serialize-go-verification-runs-dur)
- 2026-12-01 · [harness/procedure] Check Checkpoint and Cold-reader boxes for who: owners and verify:/expect: clauses in fyr-feature (PROPOSAL-2026-12-01-1310-dream-harness-check-checkpoint-and-cold-reader-b)
- 2026-12-01 · [harness/procedure] Assert raw JSON wire keys in external HTTP/RPC client mock tests (PROPOSAL-2026-12-01-1206-dream-harness-assert-raw-json-wire-keys-in-exter)
- 2026-12-01 · [harness/proposal] Remediate persistent structural regression in large files and co-edits (PROPOSAL-2026-12-01-0807-auto-harness-remediate-persistent-structural-reg)
<!-- fyr:auto-proposals:end -->
