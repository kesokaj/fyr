# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Active plan:** `PLAN-2026-12-17-1659-plan-maximize-fyr-ast-speed-learning-loop-utiliz` — Phase 3 (Operator Activation: Policy Bench, Cross-Repo Registration, Auto-Loop Check & Release)
- [ ] Benchmark newcomer models (`gemini-4-carbon-high`, `gemini-4-carbon-low`) to resolve `10` `PROBE_NEW` policy suggestions (`who: user`)
- [ ] Register secondary workspaces (`shells`, `dave-bootstrap`) via `fyr index --register` (`who: user`)
- [ ] Verify overnight `fyr auto` / `fyr dream` populated `daily_digests` and `session_ratings` after the first `1h` idle window (`who: user`)
- [x] Cut a versioned release (`/fyr-release v11.8.0`) to deploy the updated harness and binary to real `$HOME` (`who: user`)

## Next

## Backlog

- 2026-12-17 · Extract shell-verb accumulation cluster (`verbs`, `recordSearchVerb`, `recordSQLiteVerb`, `recordASTSubverbs`, `recordGitVerb`, `recordForbiddenGitAdd`) from `internal/metrics/show/show_add.go` (458 LOC) into `internal/metrics/show/show_verbs.go` (`left: operator`, `REVIEW-2026-12-17-2234-release-v11-8-0`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-17 · [project/proposal] Profile and cap PreInvocation turn-vet tail latency and timeouts (PROPOSAL-2026-12-17-2111-auto-project-profile-and-cap-preinvocation-turn)
- 2026-12-17 · [project/proposal] Harden compound bash verb classification and denied-state attribution in metrics (PROPOSAL-2026-12-17-2111-auto-project-harden-compound-bash-verb-classific)
- 2026-12-17 · [project/proposal] Decouple real-home agy -p smoke verification from long-running fyr auto locks (PROPOSAL-2026-12-17-2111-auto-project-decouple-real-home-agy-p-smoke-veri)
- 2026-12-17 · [harness/proposal] Add pre-cold-read checklist for open decisions and output-surface verification (PROPOSAL-2026-12-17-2111-auto-harness-add-pre-cold-read-checklist-for-ope)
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
- … +5 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
