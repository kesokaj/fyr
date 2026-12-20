# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Wave 1 (Phases 1–6) — `BUG-006` and `v11.10.0` release-gate backlog cleanup** (`PLAN-2026-12-20-1743-plan-bug-006-work-waves-evidence-and-v11-10-0-re`, `/fyr-swarm` parallel slices):
- [ ] Phase 1: Fix `BUG-006` (`work_waves` decay, max-dedup stem join, omit `work 0/0 @ 0s` in `--explain`) and rename `TestRootEnvStripsAntigravityVars` (`internal/metrics`, `internal/models`)
- [ ] Phase 2: Validate feedback draft `quote` control chars and delete dead `applyDraftLine` / `readFileMentionsRoot` (`internal/auto`)
- [ ] Phase 3: Harden `verify.lock` hook open (`O_NOFOLLOW|O_NONBLOCK` + `IsRegular`) and add `"verify.lock"` to GC `IsProtectedScratchBase` (`internal/hooks`, `internal/gc`)
- [ ] Phase 4: Pin `verify_lock` `.agents/scratch` via `os.Root` + `SameFile`, unexport internal lock symbols, and tighten `judgeContractsCleanPath` / `judge_test.go` (`internal/gate`)
- [ ] Phase 5: Fix `enclosingJSONObject` boundary budget overshoot and remove `sqlExecQuerier` / propagate coalescing `DELETE` error (`internal/eval`, `internal/readledger`)
- [ ] Phase 6: Sync Track 1 living docs for `60%` (`180k`/`300k`) context knees, `TDD.md:306` `tokens_per_sec`, `fyr auto` Rank piggyback, and `FYR_OFFLINE=1`

## Next

- Wave 2 (Phase 7): Fix quoted `fyr` command stripping (`stripFyrInvocation`) and stale `workflows_artifact_hardening_test.go` comments (`PLAN-2026-12-20-1743-plan-bug-006-work-waves-evidence-and-v11-10-0-re`)
- Wave 3 (Phase 8, Coordinator Closing): Sync `SPEC-fyr-model-routing-policy`, graduate `BUG-006`, run blind `reviewer` + `security` + `fyr verify`, close plan, and clear `TODO.md` to `Auto / Proposals` only (`PLAN-2026-12-20-1743-plan-bug-006-work-waves-evidence-and-v11-10-0-re`)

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
