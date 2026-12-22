# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

- `PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and` — Phase 0: Coordinator pre-build setup (`ADR-549`, approved `PRD.md` edits, root `ROADMAP.md` + `docs/README.md`)
  - [ ] Store `ADR-549`, apply approved `PRD.md` edits (`R0`/`R2`/`R3`/`R4`/`R7`/`R8`), seed root `ROADMAP.md` and `docs/README.md`, and point `TODO.md` `## Now` at Wave 1
  - [ ] Checkpoint — `fyr check` clean and committed on `main` before Wave 1 dispatch

## Next

- Wave 1 (`Phase 1A || Phase 1B`): shared `internal/trail/scaffold.go` + `brain.db` `v7` `activity_log` & `MaxBrainSchema = 7` (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)
- Wave 2 (`Phase 2A || 2B || 2C || 2D`): `brain`, `dream`/`auto`, `check` `scaffold-docs`, and `SessionStart` hook migration (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)
- Wave 3–5 (`3A||3B`, `4A–4E`, `5A`, `5B`): `fyr record log` CLI, dead `LOG.md` cleanup, templates/skills/docs sweep, `git rm LOG.md`, live E2E, verify & review (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)

## Backlog

- 2026-12-22 · Sync v11.13.0 advisory living-doc/skill nits: add the `readGateJudgeDiff` `96 KiB` preflight refusal and tests to `SPEC-fyr-delivery`, add `M2`/`M20` to `SDD.md:278` `ADR-548` trace and `DREAM.md` sync / `96 KiB` preflight to `SDD.md:132`, add `DREAM` to `skills/fyr-init-project/SKILL.md:3` frontmatter, and mention `DREAM.md`/`LOG.md` in `skills/fyr-feature/SKILL.md:89` (`REVIEW-2026-12-22-0040-release-v11-13-0`)
- 2026-12-22 · Clean up v11.13.0 low code/test nits: update stale `todo-proposal-sync` strings in `internal/check/todo_sync_test.go:195,436`, return error via channel instead of calling `t.Fatalf` off-goroutine in `internal/search/hook_clamp_binary_test.go:160-173`, allow 1-char qualified bare names in `internal/symgraph/sym_graph_bounded_seed.go:105-115,377-393`, simplify always-nil error return in `internal/hooks/hook_clamp_binary.go:84-110` / `hook_pretool.go:169`, and preserve symlinked companion error in `internal/metrics/policy_evidence.go:130-143` (`REVIEW-2026-12-22-0040-release-v11-13-0`)
