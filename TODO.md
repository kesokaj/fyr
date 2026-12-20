# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

- **Wave 2: Phase 1 || Phase 2** (`PLAN-2026-12-20-2242-plan-continuous-dep-mapping-2026-12-20`): execute Phase 1 (`search.db` `v17` & pure-stdlib `internal/cochange`) and Phase 2 (pure-Go virtual boundary & doc-link extractors in `internal/symgraph`) in parallel via `/fyr-swarm`
  - [ ] Phase 1: Create pure-stdlib `internal/cochange/` (`miner.go`, `score.go`, `miner_test.go`) with `MineIncremental` (`Delta.Reset`), `DirectionalProb`, bulk/ignored filtering, and shallow/non-git skip
  - [ ] Phase 1: Bump `search.db` `v16 -> v17` (`git_cochange_files`, `git_cochange`, `git_cochange_state`) preserving all 6 behavioral tables and wire `reconcile.go` + `co_activity_hints.go` union merge
  - [ ] Phase 1: Checkpoint (`go test -count=1 . && go test -race -count=1 ./internal/cochange ./internal/search`)
  - [ ] Phase 2: Implement normalized HTTP route extractor (`internal/symgraph/boundary_routes.go`) with negative prose/comment corpus tests
  - [ ] Phase 2: Implement env-var key & SQL-table extractor (`internal/symgraph/boundary_env_sql.go`) and Markdown/OpenAPI doc-reference extractor (`internal/symgraph/boundary_docs.go`), wired into `symbols_code.go` and `sym_graph.go`
  - [ ] Phase 2: Checkpoint (`go test -count=1 . && go test -race -count=1 ./internal/symgraph`)

## Next

- Phase 3 — Detached Continuous Re-Mapping (`fyr index --from-hook` & `fyr auto`) (`PLAN-2026-12-20-2242-plan-continuous-dep-mapping-2026-12-20`, Wave 3)
- Phase 4 — Weighted `fyr ast --impact` / `--impact-diff`, `fyr graph --md`, & `fyr check` Route Drift (`PLAN-2026-12-20-2242-plan-continuous-dep-mapping-2026-12-20`, Wave 4)
- Phase 5A — Hook `[IMPACT]` & `[IMPACT_GAP]` Surfacing (`PLAN-2026-12-20-2242-plan-continuous-dep-mapping-2026-12-20`, Wave 5)

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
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
- 2026-12-20 · [harness/skill] skills/fyr-handoff/SKILL.md (3c168ec0…) (PROPOSAL-2026-12-20-0502-dream-harness-skills-fyr-handoff-skill-md-3c168e)
- 2026-12-20 · [harness/procedure] Serialize fyr land on an idle workspace outside parallel builder waves (PROPOSAL-2026-12-20-0502-dream-harness-serialize-fyr-land-on-an-idle-work)
- 2026-12-20 · [harness/procedure] Read branch-diff review files from the target git ref instead of main checkout (PROPOSAL-2026-12-20-0502-dream-harness-read-branch-diff-review-files-from)
- 2026-12-20 · [harness/procedure] Keep work/ branch tokens out of Standing-approvals handoff Kickoffs (PROPOSAL-2026-12-20-0502-dream-harness-keep-work-branch-tokens-out-of-sta)
- 2026-12-20 · [project/memory] Lease cross-package session_meta writers/fixtures and use non-destructive opens in search.db changes (PROPOSAL-2026-12-20-0408-dream-project-lease-cross-package-session-meta-w)
- 2026-12-20 · [project/proposal] Graduate pre-release scratch-binary landing and live agy -p smoke procedures into GUIDE-testing (PROPOSAL-2026-12-20-0317-auto-project-graduate-pre-release-scratch-binary)
- 2026-12-20 · [project/proposal] Eliminate intermittent Linux ETXTBSY fork/exec race in internal/dream/call_test.go (PROPOSAL-2026-12-20-0317-auto-project-eliminate-intermittent-linux-etxtbs)
- 2026-12-20 · [harness/proposal] Inject untruncated shard file counts and unexamined-schema fields into release_gate.py prompts (PROPOSAL-2026-12-20-0317-auto-harness-inject-untruncated-shard-file-count)
- 2026-12-20 · [harness/proposal] Graduate PLAN-* cold-reader readiness checklist into skills/fyr-feature/references (PROPOSAL-2026-12-20-0317-auto-harness-graduate-plan-cold-reader-readiness)
- 2026-12-20 · [harness/proposal] Codify POSIX set -C noclobber locks over mkdir mutexes in skills/bash for rust-coreutils (PROPOSAL-2026-12-20-0317-auto-harness-codify-posix-set-c-noclobber-locks)
- … +5 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
