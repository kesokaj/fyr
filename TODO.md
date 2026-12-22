# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

- `PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and` — Wave 2 (`Phase 2A || Phase 2B || Phase 2C || Phase 2D`): `brain`, `dream`/`auto`, `check` `scaffold-docs`, and `SessionStart` hook migration
  - [ ] Phase 2A — Migrate `internal/brain/export_sync.go` (`ValidateTodoAndDreamFiles`, `AppendActivityLog`, no `LOG.md`) and `internal/brain/resume.go` (`trail.MissingScaffoldDocs`) with tests
  - [ ] Phase 2B — Migrate `internal/dream/todo_log_sync*.go` (`chore(fyr): sync DREAM and TODO`, lock/active-session ordering, Git-before-DB commit safety, `LogChanged` preservation) and `internal/auto` tests
  - [ ] Phase 2C — Add `internal/check/scaffold.go` (`scaffoldDocsRule`, `scaffold-docs`, `scaffold-docs-note`, `scaffold-log-note`), keep `LOG.md` in `notInRuleA`, and clean stale `todo-proposal-sync` test strings
  - [ ] Phase 2D — Replace `sessionPartialScaffoldAdvisory` (`internal/hooks/hook_session_start.go`) with `trail.MissingScaffoldDocs` and update `internal/hooks/hooks_test.go`

## Next

- Wave 3 (`Phase 3A || Phase 3B`): CLI `fyr record log`, `close`, help text, dead `LOG.md` writer cleanup, and `workflows/release_gate.py` (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)
- Wave 4 (`Phase 4A || 4B || 4C || 4D || 4E`): `fyr-init-project` templates/skill, global context/rules/skills/agents, repo root docs, eval fixture, feature docs, and CLI reference (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)
- Phase 5A & 5B: `git rm LOG.md`, `PRD.md` test bindings, `SPEC-*` sync, live E2E, full verify, bundled review/security, and closeout (`PLAN-2026-12-22-1146-plan-root-docs-v2-roadmap-md-mandatory-docs-and`)

## Backlog

- 2026-12-22 · Sync v11.13.0 advisory living-doc/skill nits: add the `readGateJudgeDiff` `96 KiB` preflight refusal and tests to `SPEC-fyr-delivery`, add `M2`/`M20` to `SDD.md:278` `ADR-548` trace and `DREAM.md` sync / `96 KiB` preflight to `SDD.md:132`, add `DREAM` to `skills/fyr-init-project/SKILL.md:3` frontmatter, and mention `DREAM.md`/`LOG.md` in `skills/fyr-feature/SKILL.md:89` (`REVIEW-2026-12-22-0040-release-v11-13-0`)
- 2026-12-22 · Clean up v11.13.0 low code/test nits: update stale `todo-proposal-sync` strings in `internal/check/todo_sync_test.go:195,436`, return error via channel instead of calling `t.Fatalf` off-goroutine in `internal/search/hook_clamp_binary_test.go:160-173`, allow 1-char qualified bare names in `internal/symgraph/sym_graph_bounded_seed.go:105-115,377-393`, simplify always-nil error return in `internal/hooks/hook_clamp_binary.go:84-110` / `hook_pretool.go:169`, and preserve symlinked companion error in `internal/metrics/policy_evidence.go:130-143` (`REVIEW-2026-12-22-0040-release-v11-13-0`)
- 2026-12-22 · Phase 1B low nits (`activity_log`): redact/sanitize invalid `Date`/`Time`/`Since` error strings in `internal/brain/activity_log.go:246-264` (`validateActivityDate`, `validateActivityTime`) and add a rune-240 boundary redaction regression test in `internal/brain/activity_log_test.go` (`HANDOFF-2026-12-22-1313-wave1-root-docs-v2-complete`)
