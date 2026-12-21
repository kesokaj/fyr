# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-21 · Clean up v11.11.0 shard 1 low nits: backslash-before-pipe escaping in `internal/graph/markdown.go`, `NaN`-safe sort guards in `internal/graph/build.go`, redundant read-only check in `internal/metrics/policy_evidence.go`, and `ctx` on `loadShowMemories` in `internal/brain/store.go` (`REVIEW-2026-12-21-0945-release-v11-11-0`, `REVIEW-2026-12-21-1148-release-v11-11-0`)
- 2026-12-21 · Clean up v11.11.0 shard 3 low nits in `cmd/fyr/verb_search_memory.go`: include `Impact`/`ImpactDiff` in `isGraphSearchMode` and deduplicate `formatReprimeOpenPlans` with `reprimeOpenPlansSection` (`REVIEW-2026-12-21-0945-release-v11-11-0`, `REVIEW-2026-12-21-1148-release-v11-11-0`)
- 2026-12-21 · Clean up v11.11.0 shard 5 low nits in `internal/symgraph/`: leading non-path OpenAPI `x-*` key under `paths:` in `boundary_docs.go`, whitespace-only target usage error in `impact_query.go`, and checked `db.Exec` in `boundary_test.go` (`REVIEW-2026-12-21-0945-release-v11-11-0`, `REVIEW-2026-12-21-1148-release-v11-11-0`)
- 2026-12-21 · Clean up v11.11.0 shard 6 low nits in `internal/search/`: pre-filter `LIMIT` and empty-slice guard in `co_activity_hints.go`/`export.go`, fail-open comment in `reconcile.go`, whitespace `--impact-diff` validation in `search.go`, and `ctx` propagation in `RefreshRegisteredProjects` (`REVIEW-2026-12-21-0945-release-v11-11-0`, `REVIEW-2026-12-21-1148-release-v11-11-0`)
- 2026-12-21 · Sync v11.11.0 advisory doc labels: update `LoadGraphSnapshot` -> `LoadGraphSnapshotWithExtras` and cite `hook_impact_query.go` in `features/hooks-and-ast-graph.md`, and add `TestPreToolImpactCrossPackageGoCallers`/`TestHookImpactBudgetOptionsPropagation` to `SPEC-fyr-pre-hook-coordinator` (`REVIEW-2026-12-21-0945-release-v11-11-0`, `REVIEW-2026-12-21-1037-review-dd20f13f-4fa7d6f1-code-docs`, `REVIEW-2026-12-21-1148-release-v11-11-0`)
- 2026-12-21 · Clean up v11.12.0 low security/code nits: skip `harness.SecretShaped(path.Base(p))` in `shouldSkipBoundaryCheckPath` (`internal/check/boundary_drift.go:196-206`), reject empty root `"/"` matching `"/{param}"` in `routePathMatchesPattern` (`internal/check/boundary_drift.go:246-261`), strip trailing `#` comments on retained triple-quoted closing lines in `stripPyCommentsAndDocstrings` (`internal/symgraph/boundary_py.go:180-189`), and support parameterized subrouter prefix mounts (`REVIEW-2026-12-21-1731-release-v11-12-0`)
- 2026-12-21 · Sync v11.12.0 advisory living docs/specs: document `client-route-drift`, Go 1.22 method-verb prefix mounts, `--impact`/`--impact-diff` in `ExtractASTSubverbs`, `fyr graph` in `IsSQLiteVerb`, `impact_advisory`/`impact_gap`/`route_drift` events, `Dependency impact` report row, nested-git rollups, `boundary_py.go`, and `appendColocatedTestImpacts` across `SPEC-fyr-docs-harness`, `SPEC-fyr-metrics`, `SPEC-fyr-ast-retrieval`, `TDD.md` (T8/T10/T14), and `features/metrics-and-reports.md` (`REVIEW-2026-12-21-1731-release-v11-12-0`)
- 2026-12-21 · Size `TestRetrievalQualityAndTokenBudget` `WarmP95Latency` budget (`internal/search/retrieval_bench_test.go:404`) for full-suite `-race` CPU contention (`REVIEW-2026-12-21-1731-release-v11-12-0`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-21 · [project/proposal] Resolve qualified Go symbols in fyr ast to reduce Read retries and redundant reads (PROPOSAL-2026-12-21-0118-auto-project-resolve-qualified-go-symbols-in-fyr)
- 2026-12-21 · [project/proposal] Bound PreInvocation hook SQLite and AST pivot deadlines under contention (PROPOSAL-2026-12-21-0118-auto-project-bound-preinvocation-hook-sqlite-and)
- 2026-12-21 · [project/proposal] Add URL userinfo rejection and EqualFold JSON key checks to feed memory and review standards (PROPOSAL-2026-12-21-0118-auto-project-add-url-userinfo-rejection-and-equa)
- 2026-12-21 · [harness/proposal] Separate negative judge smoke checks and oversized-diff preflights from F.judge_failed (PROPOSAL-2026-12-21-0118-auto-harness-separate-negative-judge-smoke-check)
- 2026-12-21 · [harness/proposal] Enforce fyr checkpoint save or handoff when orchestrator sessions cross the 300k token knee (PROPOSAL-2026-12-21-0118-auto-harness-enforce-fyr-checkpoint-save-or-hand)
- 2026-12-21 · [harness/proposal] Eliminate chained test-commit and echo-diff shell idioms in builder and close workflows (PROPOSAL-2026-12-21-0118-auto-harness-eliminate-chained-test-commit-and-e)
- 2026-12-21 · [harness/proposal] Block single-agent reviewer APPROVE when --docs hunks are unexamined or range is unpinned (PROPOSAL-2026-12-21-0118-auto-harness-block-single-agent-reviewer-approve)
- 2026-12-21 · [project/memory] phased-lease-ratchets-and-consumer-sweep (PROPOSAL-2026-12-21-0106-dream-project-phased-lease-ratchets-and-consumer)
- 2026-12-21 · [project/memory] model-policy-hook-and-workflow-invariants (PROPOSAL-2026-12-21-0106-dream-project-model-policy-hook-and-workflow-inv)
- 2026-12-21 · [project/memory] fyr gc run lacks --producer filtering; isolate live gc smoke tests (PROPOSAL-2026-12-21-0007-dream-project-fyr-gc-run-lacks-producer-filterin)
- 2026-12-20 · [harness/proposal] Scope $HOME-rooted remote-control transcripts to explicit Project kickoff targets (PROPOSAL-2026-12-20-0815-auto-harness-scope-home-rooted-remote-control-tr)
- 2026-12-20 · [harness/proposal] Count ingested auto-drafts proposals in H.background_runs.auto.proposals_written (PROPOSAL-2026-12-20-0815-auto-harness-count-ingested-auto-drafts-proposal)
- 2026-12-20 · [harness/procedure] Dereference annotated tag SHAs and bound shard diff reads in release gate (PROPOSAL-2026-12-20-0804-dream-harness-dereference-annotated-tag-shas-and)
- 2026-12-20 · [project/proposal] Unify CLI verb and flag metadata in a shared internal registry package (PROPOSAL-2026-12-20-0614-auto-project-unify-cli-verb-and-flag-metadata-in)
- 2026-12-20 · [project/proposal] Sniff binary prefixes before size cutoffs in PreToolRead and expand test templates (PROPOSAL-2026-12-20-0614-auto-project-sniff-binary-prefixes-before-size-c)
- 2026-12-20 · [project/proposal] Bound PreInvocation SQLite lock waits to stop 4.18% hook timeout regression (PROPOSAL-2026-12-20-0614-auto-project-bound-preinvocation-sqlite-lock-wai)
- 2026-12-20 · [harness/proposal] Gate fyr-handoff auto-spawn on /fyr-release and non-AI kickoff markers (PROPOSAL-2026-12-20-0614-auto-harness-gate-fyr-handoff-auto-spawn-on-fyr)
- 2026-12-20 · [project/memory] Stub os.Executable detached hook spawners in cmd/fyr TestMain (PROPOSAL-2026-12-20-0607-dream-project-stub-os-executable-detached-hook-s)
- 2026-12-20 · [project/memory] Stage new cmd/fyr files and sync deleted-file SPEC paths before fyr check (PROPOSAL-2026-12-20-0607-dream-project-stage-new-cmd-fyr-files-and-sync-d)
- 2026-12-20 · [harness/skill] skills/fyr-review/SKILL.md (389939ae…) (PROPOSAL-2026-12-20-0502-dream-harness-skills-fyr-review-skill-md-389939a)
- … +15 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
