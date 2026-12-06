# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-06 · [docs] Add `--service-account "${SA}"` to canary `gcloud run deploy` examples, clarify direct-vs-canary blocks, and guard first-deploy backup `cp` in `skills/fyr-init-project/assets/docs/deploy.md` & `skills/cloud-run-deploy/SKILL.md` (`REVIEW-2026-12-06-1620-release-v11-2-0`)
- 2026-12-06 · [docs] Align `AGENTS.md:32` SQLite importer note with `internal/sqliteutil` (`arch_fitness_test.go:32`) and align `SDD.md` `R7` trace/component cells (`M1`, `M2`, `M3`, `M14`) with `SDD.md:274` (`REVIEW-2026-12-06-1620-release-v11-2-0`)
- 2026-12-06 · [docs] Document `fyr record edit MEMORY-<name> [--global] --status retired` cross-project guard in `fyr-retro`/`fyr-dream`, add `~otheruser` to `security-checklist.md:24`, and tolerate padded table separators in `dreamerCandidatesBadTargets` (`REVIEW-2026-12-06-1620-release-v11-2-0`)
- 2026-12-06 · [docs] Sync `Workflow.md:131,157`, `skills/fyr-release/references/verification-and-gates.md:36`, `skills/fyr-retro/references/record-and-apply.md:49`, and `docs/deploy.md:144` (`%h/Workspace/fyr`) with `ADR-547` (`REVIEW-2026-12-06-1620-release-v11-2-0`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-06 · [harness/proposal] Ensure security scans resolve local Go toolchain before govulncheck (PROPOSAL-2026-12-06-1404-auto-harness-ensure-security-scans-resolve-local)
- 2026-12-06 · [project/memory] Use scratch binary and isolated WAL-backup home for pre-install CLI flag/verb checks (PROPOSAL-2026-12-06-1403-dream-project-use-scratch-binary-and-isolated-wa)
- 2026-12-06 · [project/proposal] Modularize production files over 350 lines (PROPOSAL-2026-12-06-1305-auto-project-modularize-production-files-over-35)
- 2026-12-06 · [project/proposal] Add live-bash differential tests for guard and readledger (PROPOSAL-2026-12-06-1305-auto-project-add-live-bash-differential-tests-fo)
- 2026-12-06 · [harness/proposal] Curb redundant reads and forbidden git command patterns (PROPOSAL-2026-12-06-1305-auto-harness-curb-redundant-reads-and-forbidden)
<!-- fyr:auto-proposals:end -->
