# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-01 — [left: operator] Align `skills/project-audit/scripts/validate_audit.py:1162-1176` `--digest` error filter with `fyr-audit` `_digest_blocking_errors` for missing/symlinked `findings.json` (source: `REVIEW-2026-12-01-0850-preflight-security-v9-18-0-r4-b34fae3a-80a3d1ac`).
- 2026-12-01 — Implement Wave 2 pure-Go `±2`-line symbol citation verification in `internal/check/` (source: `PLAN-2026-11-30-2122-plan-dual-track-audit-upgrade-2026-11-30` D8, `ADR-542`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — [left: operator] Update headless gate rule in `skills/fyr-feature/SKILL.md:20` to name `TODO.md` `Backlog` alongside handoff `Next Steps` (source: `REVIEW-2026-11-30-1813-preflight-reviewer-v9-17-0-shard-3-v9-16-2-226b2`).
- 2026-11-30 — [left: operator] Add `/LOG` to `skills/fyr-init-project/SKILL.md:3` frontmatter description (source: `REVIEW-2026-11-30-1813-preflight-reviewer-v9-17-0-shard-4-v9-16-2-226b2`).
- 2026-11-30 — [left: operator] Split missing-`LOG.md` condition in `skills/fyr-preflight/references/ship-procedure.md:16` and qualify `handoff Next Steps` in `skills/fyr-preflight/SKILL.md:76` (source: `REVIEW-2026-11-30-1813-preflight-reviewer-v9-17-0-shard-4-v9-16-2-226b2`).
- 2026-11-30 — [left: operator] Parameterize flag name (`OpenInputFile`) in `internal/brain/file_io.go` and `readTitleFile` (`cmd/fyr/record_write.go:326-328`) so `--title-file` refusals print `--title-file` instead of `--body-file` (source: `REVIEW-2026-11-30-2019-preflight-reviewer-v9-17-0-r2-226b2017-15306d40`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-01 · [project/memory] Use trail.Dirty instead of git status for programmatic repo cleanliness checks (BUG-164) (PROPOSAL-2026-12-01-1310-dream-project-use-trail-dirty-instead-of-git-sta)
- 2026-12-01 · [project/memory] Respect the 35-prod-file package ceiling and internal/trail stdlib-only leaf constraint (PROPOSAL-2026-12-01-1310-dream-project-respect-the-35-prod-file-package-c)
- 2026-12-01 · [harness/skill] skills/fyr-feature/SKILL.md (8e843641…) (PROPOSAL-2026-12-01-1310-dream-harness-skills-fyr-feature-skill-md-8e8436)
- 2026-12-01 · [harness/procedure] Serialize Go verification runs during phase gates to prevent cache contention and stop-hook thrashing (PROPOSAL-2026-12-01-1310-dream-harness-serialize-go-verification-runs-dur)
- 2026-12-01 · [harness/procedure] Check Checkpoint and Cold-reader boxes for who: owners and verify:/expect: clauses in fyr-feature (PROPOSAL-2026-12-01-1310-dream-harness-check-checkpoint-and-cold-reader-b)
- 2026-12-01 · [harness/procedure] Assert raw JSON wire keys in external HTTP/RPC client mock tests (PROPOSAL-2026-12-01-1206-dream-harness-assert-raw-json-wire-keys-in-exter)
- 2026-12-01 · [harness/proposal] Remediate persistent structural regression in large files and co-edits (PROPOSAL-2026-12-01-0807-auto-harness-remediate-persistent-structural-reg)
- 2026-12-01 · [project/proposal] Fix SessionDigest request, outcome, and zero-failure error extraction (PROPOSAL-2026-12-01-0411-auto-project-fix-sessiondigest-request-outcome-a)
- 2026-12-01 · [project/proposal] Exempt read-only subagents from dirty-tree stop blocks and prevent retry bypass (PROPOSAL-2026-12-01-0411-auto-project-exempt-read-only-subagents-from-dir)
- 2026-12-01 · [harness/proposal] Clarify sharded preflight security verdict handling for out-of-shard findings (PROPOSAL-2026-12-01-0411-auto-harness-clarify-sharded-preflight-security)
- 2026-12-01 · [project/proposal] Standardize non-shell home directory expansion in subprocess callers (PROPOSAL-2026-12-01-0008-auto-project-standardize-non-shell-home-director)
- 2026-11-30 · [harness/procedure] Document loopback environment requirement for fyr conversations prune (PROPOSAL-2026-11-30-1505-dream-harness-document-loopback-environment-requ)
<!-- fyr:auto-proposals:end -->
