# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Active plan:** `PLAN-2026-12-17-1921-plan-metrics-proof-layer-legacy-co-activity-gc-2` — Wave 1 (`Phase 1A` + `Phase 1B`, `workers: yes`)
- [ ] Phase 1A: Legacy ignored-path `co_activity` purge in `internal/search/inserter.go` (`GLOB`/`INSTR`) + unit tests (`who: AI`)
- [ ] Phase 1B: Metrics proof layer in `internal/metrics` (`Numbers()`/`deltas.metrics`, `RollingKPIDeltas`, `Day`, `AgentRoles`, `TagCohort`, `ASTSubverbs`) + unit tests (`who: AI`)

## Next

- Phase 2A: Docs sync (`features/`, `SDD.md`, `TDD.md`, `SPEC-fyr-*`), `reviewer --code --docs`, `fyr verify`, push (`PLAN-2026-12-17-1921`, coordinator-only)
- Phase 2B: Local reinstall clean `main`, live `fyr gc --vacuum` (`0` ignored `co_activity` rows), real-home `agy -p` smoke & `--since-tag v11.7.6` proof (`PLAN-2026-12-17-1921`, coordinator-only)
- `PLAN-2026-12-17-1659-plan-maximize-fyr-ast-speed-learning-loop-utiliz` Phase 3 (`who: user`): model benchmarks (`gemini-4-carbon-high`/`low`), `fyr index --register` (`shells`, `dave-bootstrap`), overnight `fyr auto`/`dream` check, `/fyr-release v11.8.0`

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-17 · [harness/skill] skills/fyr-release/SKILL.md (bd117b8f…) (PROPOSAL-2026-12-17-1803-dream-harness-skills-fyr-release-skill-md-bd117b)
- 2026-12-17 · [harness/procedure] Add search-first fyr CLI guidance to sharded review and release-gate briefs (PROPOSAL-2026-12-17-1803-dream-harness-add-search-first-fyr-cli-guidance)
- 2026-12-17 · [project/memory] internal/metrics schema migrations must bump MaxMetricsSchema in internal/state/manifest.go (PROPOSAL-2026-12-17-1706-dream-project-internal-metrics-schema-migrations)
- 2026-12-17 · [project/memory] fyr verify and fyr land run go test -race exclusively so !race guards are unexecuted (PROPOSAL-2026-12-17-1706-dream-project-fyr-verify-and-fyr-land-run-go-tes)
- 2026-12-17 · [harness/procedure] Sweep existing flag and verb mentions across feature docs, usage synopses, and skills before closing review (PROPOSAL-2026-12-17-1706-dream-harness-sweep-existing-flag-and-verb-menti)
- 2026-12-17 · [harness/skill] skills/fyr-feature/SKILL.md (ddaa48f9…) (PROPOSAL-2026-12-17-1706-dream-harness-skills-fyr-feature-skill-md-ddaa48)
- 2026-12-17 · [harness/procedure] Keep coupled contracts in slice leases and handle self-hosted CLI vocabulary lag on land (PROPOSAL-2026-12-17-1706-dream-harness-keep-coupled-contracts-in-slice-le)
- 2026-12-17 · [harness/procedure] Add hardened installer, download, and privilege-hygiene checklist to bash skill (PROPOSAL-2026-12-17-1706-dream-harness-add-hardened-installer-download-an)
- 2026-12-17 · [project/proposal] Surface Ubuntu AppArmor userns guidance on fyr isolate mount denial (PROPOSAL-2026-12-17-1621-auto-project-surface-ubuntu-apparmor-userns-guid)
- 2026-12-17 · [project/proposal] Split high-churn production files exceeding the 350-line modularity limit (PROPOSAL-2026-12-17-1621-auto-project-split-high-churn-production-files-e)
- 2026-12-17 · [project/proposal] Schedule structural debt burn-down for co-edit and large-file regression (PROPOSAL-2026-12-17-1621-auto-project-schedule-structural-debt-burn-down)
- 2026-12-17 · [project/proposal] Reduce hidden co-edit coupling across CLI, gate, and workflow layers (PROPOSAL-2026-12-17-1621-auto-project-reduce-hidden-co-edit-coupling-acro)
- 2026-12-17 · [project/proposal] Diagnose 53.6% judge fail rate and cover intent denied_actions precedence (PROPOSAL-2026-12-17-1621-auto-project-diagnose-53-6-judge-fail-rate-and-c)
- 2026-12-17 · [project/proposal] Close v11.3.0 release-gate nits in fyr-release notes flow and panel model pick (PROPOSAL-2026-12-17-1621-auto-project-close-v11-3-0-release-gate-nits-in)
- 2026-12-17 · [harness/proposal] Trigger planned compaction before 300k token knee and tighten subagent budgets (PROPOSAL-2026-12-17-1621-auto-harness-trigger-planned-compaction-before-3)
- 2026-12-17 · [harness/proposal] Stop chaining git commit onto test commands in delivery skills (PROPOSAL-2026-12-17-1621-auto-harness-stop-chaining-git-commit-onto-test)
- 2026-12-17 · [harness/proposal] Reduce redundant file reads and Read retry loops via AST slices (PROPOSAL-2026-12-17-1621-auto-harness-reduce-redundant-file-reads-and-rea)
- 2026-12-17 · [harness/procedure] Portable Bash command timeout watchdog without GNU timeout (PROPOSAL-2026-12-17-1605-dream-harness-portable-bash-command-timeout-watc)
- 2026-12-17 · [harness/memory] Honor ~/.config/shells/env.sh dot-directory paths to keep $HOME clean (PROPOSAL-2026-12-17-1605-dream-harness-honor-config-shells-env-sh-dot-dir)
- 2026-12-17 · [harness/procedure] Gate wave ordering on baseline fyr check and commit LOG.md after fyr close (PROPOSAL-2026-12-17-1605-dream-harness-gate-wave-ordering-on-baseline-fyr)
- … +1 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
