# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

- **Wave 6: Phase 5B — Root Docs Parity & `impact-api-doc-sync` Eval Fixture** (`PLAN-2026-12-20-2242-plan-continuous-dep-mapping-2026-12-20`): sync `PRD.md` `enforced by:` traces, `SDD.md`, `TDD.md`, `README.md`, `docs/cli-reference.md`, `features/hooks-and-ast-graph.md`, and add `impact-api-doc-sync` eval row/fixture/outcomes
  - [ ] Sync `PRD.md` `enforced by:` test lists (`R0`, `R3`, `R4`, `R6`, `R7`), `SDD.md`, `TDD.md`, `README.md`, `docs/cli-reference.md`, `features/hooks-and-ast-graph.md`, and `TODO.md`
  - [ ] Add `impact-api-doc-sync` behavioural row in `.agents/eval/GUIDE-eval.md`, `.agents/eval/fixture.sh`, and `internal/eval/suite_outcomes_test.go`
  - [ ] Checkpoint (`fyr verify` PASS, `0 findings`)

## Next

- Phase 6 — Coordinator Closing: Spec Sync, Blind Review/Security & Live Eval (`PLAN-2026-12-20-2242-plan-continuous-dep-mapping-2026-12-20`, Closing)

## Backlog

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
