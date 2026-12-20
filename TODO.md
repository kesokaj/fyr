# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-19 · Docs freshness (`v11.9.0`): add optional `DESIGN.md` to `docs/glossary.md:41` Track 1, update `--out ui-mockups/` → `.agents/scratch/ui-mockups/round-<n>` in `skills/frontend-ui-modern/references/workflow.md:96,110,116,136,156`, and note optional `DESIGN.md` / `fyr resume` summary in `README.md:104,127,262` and `SPEC-fyr-record` (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-18 · Docs freshness: bump `Last updated` and `T10`/`T26`/`T29` details in `TDD.md:4,110,240,262`, `SDD.md:4`, and `SPEC-fyr-metrics` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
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
- 2026-12-20 · [project/memory] Split worker slices from coordinator closing (PROPOSAL-2026-12-20-0106-dream-project-split-worker-slices-from-coordinat)
- 2026-12-20 · [project/memory] Embedded skill bytecode and vendored licenses (PROPOSAL-2026-12-20-0106-dream-project-embedded-skill-bytecode-and-vendor)
- 2026-12-20 · [project/memory] CLI JSON preflight errors and Printable lines (PROPOSAL-2026-12-20-0106-dream-project-cli-json-preflight-errors-and-prin)
- 2026-12-20 · [harness/procedure] Scope sharded review diffs and use native read/fyr tools within the 30-call budget (PROPOSAL-2026-12-20-0001-dream-harness-scope-sharded-review-diffs-and-use)
- 2026-12-19 · [project/proposal] Decompose >350-LOC hotspot files and replace implicit schema/CLI co-edits with AST contracts (PROPOSAL-2026-12-19-0517-auto-project-decompose-350-loc-hotspot-files-and)
- 2026-12-19 · [project/proposal] Codify go 1.24.4 no-toolchain pin and GO-2026-5024 wontfix rationale in ADR-029 and go.mod test (PROPOSAL-2026-12-19-0318-auto-project-codify-go-1-24-4-no-toolchain-pin-a)
<!-- fyr:auto-proposals:end -->
