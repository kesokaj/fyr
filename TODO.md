# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

- `PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and` — Phase 5A: Coordinator cleanup (`git rm LOG.md`, `PRD.md` test bindings, `SPEC-*` sync & live E2E)
  - [ ] Remove root `LOG.md` (`git rm LOG.md`), bind all 5 new `PRD.md` `enforced by:` test names (`TestRecordLogCLI` on `R0`, `TestBrainSchemaV6ToV7AndActivityLog` on `R4`, `TestMissingScaffoldDocs`, `TestIsEnforcedScaffoldRepo`, `TestScaffoldDocsCheck` on `R7`), and sync living specs `SPEC-fyr-record`, `SPEC-fyr-docs-harness`, `SPEC-fyr-delivery`, and `SPEC-fyr-sim` in `brain.db`
  - [ ] Run live E2E criteria 1–3 against a scratch-built binary (`go build -o .agents/scratch/fyr-head ./cmd/fyr`) using `--home .agents/scratch/e2e-root-docs-v2-home` and temp repos under `.agents/scratch/e2e-root-docs-v2/`, then clean up scratch binary/temp repos
  - [ ] Checkpoint — `go run ./cmd/fyr check && git status --short`, commit and push on `main` ready for Phase 5B

## Next

- Phase 5B: solo-CPU full verify, bundled `reviewer`/`security`, closeout, and handoff (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)

## Backlog

- 2026-12-22 · Sync v11.13.0 advisory living-doc/skill nits: add the `readGateJudgeDiff` `96 KiB` preflight refusal and tests to `SPEC-fyr-delivery`, add `M2`/`M20` to `SDD.md:278` `ADR-548` trace and `DREAM.md` sync / `96 KiB` preflight to `SDD.md:132`, add `DREAM` to `skills/fyr-init-project/SKILL.md:3` frontmatter, and mention `DREAM.md`/`LOG.md` in `skills/fyr-feature/SKILL.md:89` (`REVIEW-2026-12-22-0040-release-v11-13-0`)
- 2026-12-22 · Clean up v11.13.0 low code/test nits: return error via channel instead of calling `t.Fatalf` off-goroutine in `internal/search/hook_clamp_binary_test.go:160-173`, allow 1-char qualified bare names in `internal/symgraph/sym_graph_bounded_seed.go:105-115,377-393`, simplify always-nil error return in `internal/hooks/hook_clamp_binary.go:84-110` / `hook_pretool.go:169`, and preserve symlinked companion error in `internal/metrics/policy_evidence.go:130-143` (`REVIEW-2026-12-22-0040-release-v11-13-0`)
- 2026-12-22 · Phase 1B low nits (`activity_log`): redact/sanitize invalid `Date`/`Time`/`Since` error strings in `internal/brain/activity_log.go:246-264` (`validateActivityDate`, `validateActivityTime`) and add a rune-240 boundary redaction regression test in `internal/brain/activity_log_test.go` (`HANDOFF-2026-12-22-1313-wave1-root-docs-v2-complete`)
- 2026-12-22 · Wave 2 low nits (`dream`/`check`): update stale `"DREAM/TODO/LOG"` log string in `internal/dream/proposals_write.go:172`, align `internal/dream/todo_log_sync_guards_test.go:267-289` comment/non-main case, split `internal/dream/todo_log_sync_test.go` (694 LOC > 600 guideline), keep absent-`README.md` table cases unwrapped in `internal/check/clean_room_test.go:228-235`, and consolidate 3x `os.OpenRoot` calls in `internal/check/scaffold.go:18-39` (`HANDOFF-2026-12-22-1454-wave2-root-docs-v2-complete`)
- 2026-12-22 · Wave 4 low nits (`4B-r2`/`4D`): restore `(vetted/`crypto/*`; else stdlib)` wording in `context/AGENTS.md:43` (+6 B, verify `<= 15,000 B` ratchet) and cite `ADR-549` on the `TODO.md` row in `TDD.md:280` (`HANDOFF-2026-12-22-1744-wave4-root-docs-v2-complete`)
