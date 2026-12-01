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

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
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
