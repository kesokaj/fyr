# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

Wave 4 (Phase 4) — `PLAN-2026-12-21-1814-plan-final-todo-zero-dream-md-proposal-split-202`: Coordinator closing: specs, proposal closeout, empty `TODO.md`, E2E, review, and handoff
- [ ] Sync `SPEC-fyr-{pre-hook-coordinator,docs-harness,metrics,ast-retrieval,record}` in `brain.db` (B5, B7, `DREAM.md`), bind new `PRD.md` `enforced by:` test names, update `skills/fyr-release/references/verification-and-gates.md:11,12,20`, and mark completed proposals (`P04`, `P05`, `P07`, `P11`, `P15`, `P23`, `P27`, `P30`) `applied:<sha>` in `brain.db`
- [ ] Run `fyr record sync-todo` (updates `DREAM.md` to `0` proposals and strips legacy `## Auto / Proposals` from `TODO.md`) and clear all `8` completed Backlog items from `TODO.md`
- [ ] Run live E2E criteria 1–3 (`DREAM.md` legacy migration + symlink refusal in `.agents/scratch/e2e-dream`), solo-CPU `fyr verify --home .agents/scratch/verify-check-home`, and closing bundled `reviewer` (`--code --docs`) + `security` review
- [ ] Checkpoint — plan closed, `TODO.md` empty, commits pushed on `main`, and `/fyr-handoff` stored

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
- 2026-12-21 · [harness/proposal] Separate negative judge smoke checks and oversized-diff preflights from F.judge_failed (PROPOSAL-2026-12-21-0118-auto-harness-separate-negative-judge-smoke-check)
- 2026-12-21 · [harness/proposal] Block single-agent reviewer APPROVE when --docs hunks are unexamined or range is unpinned (PROPOSAL-2026-12-21-0118-auto-harness-block-single-agent-reviewer-approve)
- 2026-12-20 · [harness/proposal] Scope $HOME-rooted remote-control transcripts to explicit Project kickoff targets (PROPOSAL-2026-12-20-0815-auto-harness-scope-home-rooted-remote-control-tr)
- 2026-12-20 · [project/proposal] Sniff binary prefixes before size cutoffs in PreToolRead and expand test templates (PROPOSAL-2026-12-20-0614-auto-project-sniff-binary-prefixes-before-size-c)
- 2026-12-20 · [harness/procedure] Read branch-diff review files from the target git ref instead of main checkout (PROPOSAL-2026-12-20-0502-dream-harness-read-branch-diff-review-files-from)
- 2026-12-20 · [project/proposal] Eliminate intermittent Linux ETXTBSY fork/exec race in internal/dream/call_test.go (PROPOSAL-2026-12-20-0317-auto-project-eliminate-intermittent-linux-etxtbs)
- 2026-12-20 · [harness/proposal] Codify POSIX set -C noclobber locks over mkdir mutexes in skills/bash for rust-coreutils (PROPOSAL-2026-12-20-0317-auto-harness-codify-posix-set-c-noclobber-locks)
<!-- fyr:auto-proposals:end -->
