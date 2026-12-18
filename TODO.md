# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Active plan:** `PLAN-2026-12-18-1148-plan-v11-8-1-proposal-triage-code-hardening-harn` — Phase 2 (Proposal Status Sync, Review `--code --docs`, Scratch E2E & Full Verify)
- [ ] Mark the `15` landed `INCLUDE-v11.8.1` proposals as `applied:<sha>` (`8` `DROP` proposals already rejected) and run `fyr record sync-todo` (`who: AI`)
- [ ] Dispatch unconditional `reviewer` (`--code --docs`) over `47c6aa4c..HEAD`, resolve findings within 2-round cap (`fyr eval` deferred to `/fyr-release v11.8.1` per `D8`) (`who: AI`)
- [ ] Run scratch-home E2E check in `.agents/scratch/e2e-v11-8-1` (install `drift none` + seeded single-family `models.json` panel stdout/stderr fallback) (`who: AI`)
- [ ] Checkpoint — run bare `fyr verify` (`GOMAXPROCS=6` if needed) + `GOOS=darwin GOARCH=arm64 go build ./...`, update `TODO.md` + `LOG.md`, commit, push `main`, and stop via `/fyr-handoff` before Phase 3 (`who: AI`)

## Next

- Phase 3 — Cut patch release `/fyr-release v11.8.1` (`PLAN-2026-12-18-1148-plan-v11-8-1-proposal-triage-code-hardening-harn`, `who: user`)

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-18 · [harness/proposal] Prefer fyr JSON subcommands and heredoc/jq over raw sqlite3 guesses and binary string dumps (PROPOSAL-2026-12-18-0611-auto-harness-prefer-fyr-json-subcommands-and-her)
- 2026-12-18 · [harness/proposal] Guard portable Bash timeout poll loop in skills/bash/SKILL.md against zombie processes (PROPOSAL-2026-12-18-0611-auto-harness-guard-portable-bash-timeout-poll-lo)
- 2026-12-18 · [project/proposal] Decouple remaining co-edited file pairs persisting after live co_activity GC (PROPOSAL-2026-12-18-0312-auto-project-decouple-remaining-co-edited-file-p)
- 2026-12-18 · [project/proposal] Add explicit flag example to quick start block from v11.8.0 docs review (PROPOSAL-2026-12-18-0312-auto-project-add-explicit-flag-example-to-quick)
- 2026-12-17 · [project/proposal] Profile and cap PreInvocation turn-vet tail latency and timeouts (PROPOSAL-2026-12-17-2111-auto-project-profile-and-cap-preinvocation-turn)
- 2026-12-17 · [project/proposal] Harden compound bash verb classification and denied-state attribution in metrics (PROPOSAL-2026-12-17-2111-auto-project-harden-compound-bash-verb-classific)
- 2026-12-17 · [project/proposal] Decouple real-home agy -p smoke verification from long-running fyr auto locks (PROPOSAL-2026-12-17-2111-auto-project-decouple-real-home-agy-p-smoke-veri)
- 2026-12-17 · [harness/proposal] Add pre-cold-read checklist for open decisions and output-surface verification (PROPOSAL-2026-12-17-2111-auto-harness-add-pre-cold-read-checklist-for-ope)
- 2026-12-17 · [harness/procedure] Add search-first fyr CLI guidance to sharded review and release-gate briefs (PROPOSAL-2026-12-17-1803-dream-harness-add-search-first-fyr-cli-guidance)
- 2026-12-17 · [project/memory] internal/metrics schema migrations must bump MaxMetricsSchema in internal/state/manifest.go (PROPOSAL-2026-12-17-1706-dream-project-internal-metrics-schema-migrations)
- 2026-12-17 · [project/memory] fyr verify and fyr land run go test -race exclusively so !race guards are unexecuted (PROPOSAL-2026-12-17-1706-dream-project-fyr-verify-and-fyr-land-run-go-tes)
- 2026-12-17 · [harness/procedure] Sweep existing flag and verb mentions across feature docs, usage synopses, and skills before closing review (PROPOSAL-2026-12-17-1706-dream-harness-sweep-existing-flag-and-verb-menti)
- 2026-12-17 · [harness/procedure] Keep coupled contracts in slice leases and handle self-hosted CLI vocabulary lag on land (PROPOSAL-2026-12-17-1706-dream-harness-keep-coupled-contracts-in-slice-le)
- 2026-12-17 · [harness/procedure] Add hardened installer, download, and privilege-hygiene checklist to bash skill (PROPOSAL-2026-12-17-1706-dream-harness-add-hardened-installer-download-an)
- 2026-12-17 · [project/proposal] Surface Ubuntu AppArmor userns guidance on fyr isolate mount denial (PROPOSAL-2026-12-17-1621-auto-project-surface-ubuntu-apparmor-userns-guid)
- 2026-12-17 · [project/proposal] Split high-churn production files exceeding the 350-line modularity limit (PROPOSAL-2026-12-17-1621-auto-project-split-high-churn-production-files-e)
- 2026-12-17 · [project/proposal] Diagnose 53.6% judge fail rate and cover intent denied_actions precedence (PROPOSAL-2026-12-17-1621-auto-project-diagnose-53-6-judge-fail-rate-and-c)
- 2026-12-17 · [project/proposal] Close v11.3.0 release-gate nits in fyr-release notes flow and panel model pick (PROPOSAL-2026-12-17-1621-auto-project-close-v11-3-0-release-gate-nits-in)
- 2026-12-17 · [harness/proposal] Trigger planned compaction before 300k token knee and tighten subagent budgets (PROPOSAL-2026-12-17-1621-auto-harness-trigger-planned-compaction-before-3)
- 2026-12-17 · [harness/proposal] Stop chaining git commit onto test commands in delivery skills (PROPOSAL-2026-12-17-1621-auto-harness-stop-chaining-git-commit-onto-test)
- … +2 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
