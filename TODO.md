# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Wave 1 (Phases 1–3 parallel)** — `PLAN-2026-12-14-0802-plan-harness2-learnings-2026-12-14` (`ADR-003` accepted):
- [ ] Phase 1 — SIM `v6` schema (`cue`, `attribution`, `diff_sig`), line-Jaccard helpers & `fyr auto sim status [--json]`
- [ ] Phase 2 — `fyr eval --expect-skill` skill-load check, `metrics.db` `v16` & `fyr report` telemetry
- [ ] Phase 3 — `fyr check` `eval-overfit` shared scanner & zero-bloat prompt/agent upgrades

## Next

- Phase 4a (`PLAN-2026-12-14-0802-plan-harness2-learnings-2026-12-14`): `fyr auto` disk-tree evidence staging, `sim_manifest.cue`, & store-free `fyr auto check-drafts`
- Phase 4b (`PLAN-2026-12-14-0802-plan-harness2-learnings-2026-12-14`): `fyr auto` skill-load gate, pre-eval dup-diff short-circuit (`0.85`), `eval-overfit` apply guard & telemetry
- Phase 5 & Phase 6 (`PLAN-2026-12-14-0802-plan-harness2-learnings-2026-12-14`): Behavioral `GUIDE-eval.md` rows, benchmarks, isolated scratch smoke, live `fyr eval --runs 3`, & living docs/PRD parity

## Backlog

- [ ] 2026-12-13 — Update stale `3/3 tries` mock text to `2/2` in `TestWorkflowPhaseLoopJudgePanelEscalateHalt` at `workflows_edges_test.go:4492` (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S1)
- [ ] 2026-12-13 — Update `metrics.db (v14)` to `metrics.db (v15)` in `GUIDE-testing` § 3f (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S1 Docs)
- [ ] 2026-12-13 — Optionally note `internal/metrics/policy_evidence_panel.go` alongside `policy_evidence.go` in `SDD.md:122` and `TDD.md:108` (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S1 Docs)
- [ ] 2026-12-13 — Split pre-existing `> 600`-LOC files (`internal/gate/judge_panel_test.go`, `workflows/release_gate.py`) when next touched (`REVIEW-2026-12-13-2323-release-v11-3-1`, Reviewer S2)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
