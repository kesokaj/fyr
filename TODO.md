# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Wave 1 (`PLAN-2026-12-14-1248-plan-v11-4-0-backlog-remediation-2026-12-14`, parallel disjoint slices — Phases 1, 2, 3a, 3b):**
- [ ] Phase 1 — Gate test split (`internal/gate/judge_panel_test.go` -> 3 files `<= 600` LOC) & `workflows_edges_test.go` `3/3` -> `2/2` mock fix
- [ ] Phase 2 — Eval `SkillChecked` tri-state, delete dead `recordTrial` & retarget `eval_home_test.go`, metrics label-scoped `Show`
- [ ] Phase 3a — Auto disk-tree Kickoff pointer priority (`> 8 KiB` base), SIM diff-header/sort fix & 30d/full-diff dup-diff gate
- [ ] Phase 3b — State export redaction clamp (`Cue`/`DiffSig`), `brain.IsValidMemorySlug` dedup, delete dead `parseSIMManifestDraft` & `check-drafts --json` path errors

## Next

- Phase 4 — Secondary docs parity (`SDD.md`, `TDD.md`, `features/*`, `README.md`, `Workflow.md`, `docs/cli-reference.md`), clear `TODO.md` Backlog, and coordinator DoD (`fyr verify`, `reviewer --code --docs`, `security`) (`PLAN-2026-12-14-1248-plan-v11-4-0-backlog-remediation-2026-12-14`)

## Backlog

- [ ] 2026-12-13 — Update stale `3/3 tries` mock text to `2/2` in `TestWorkflowPhaseLoopJudgePanelEscalateHalt` at `workflows_edges_test.go:4492` (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S1)
- [ ] 2026-12-13 — Optionally note `internal/metrics/policy_evidence_panel.go` alongside `policy_evidence.go` in `SDD.md:122` and `TDD.md:108` (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S1 Docs)
- [ ] 2026-12-13 — Split pre-existing `> 600`-LOC files (`internal/gate/judge_panel_test.go`, `workflows/release_gate.py`) when next touched (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S2)
- [ ] 2026-12-14 — Preserve disk-tree pointer priority when a capsule-attached base Kickoff nears/exceeds the 8 KiB cap in `appendDiskTreeKickoffWith` (`internal/auto/learning_input.go:491-519`) and add a >8 KiB base test (`REVIEW-2026-12-14-1204-release-v11-4-0`, Reviewer S1 M1)
- [ ] 2026-12-14 — Make `eval.Result.SkillLoaded` tri-state (`not_checked` vs `checked_not_loaded`) so `ERROR` trials are excluded from skill-load denominators, delete unused `recordTrial` (`cmd/fyr/eval_record.go:423-436`), and retarget `eval_home_test.go:195` to `recordTrialInput` (`REVIEW-2026-12-14-1204-release-v11-4-0`, Reviewer S3 M1 / S4 M1)
- [ ] 2026-12-14 — Call `populateTrialSkillLoadRate` directly from `Show` instead of behind `populateBackgroundRuns`'s early return on non-empty `label` (`internal/metrics/background_runs.go:156-200`) and add a label-scoped test (`REVIEW-2026-12-14-1204-release-v11-4-0`, Reviewer S6 M1 / Security S6)
- [ ] 2026-12-14 — Refine duplicate-diff `diff_sig` scope (mixed `rules/`/`agents/` edits, recency window, `simIsUnifiedDiffHeader` `-- `/`++ ` content lines, pre-sort 4 KiB cap) (`internal/auto/sim_gate.go`, `internal/sim/attribution.go`) (`REVIEW-2026-12-14-1204-release-v11-4-0`, Reviewer S5 M1 / S2 N1–N2)
- [ ] 2026-12-14 — Clamp redacted `Cue` (160 B) / `DiffSig` (4096 B) before state export (`internal/state/sim_bundle.go`), deduplicate `draftMemorySlugRe` against `brain.MemoryDraftWithOptions`, remove unused wrappers (`writeLearningInputWithCutoff`, `parseSIMManifestDraft`), and route `check-drafts` path errors through `--json` (`REVIEW-2026-12-14-1204-release-v11-4-0`, Reviewer S1/S4/S5 / Security S1/S2/S6)
- [ ] 2026-12-14 — Sync secondary docs parity: `features/dream-and-auto.md:39` (`metrics.db` v15 -> v16), document `check-drafts`/`sim status`/`auto-input`/dup-diff gate/`--expect-skill` in `features/*`/`README.md`/`Workflow.md`, and note `SyncSIMFieldOutcomes` in `TDD.md:170` (`REVIEW-2026-12-14-1204-release-v11-4-0`, Reviewer S2 Docs)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
