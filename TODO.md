# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

**Phase 1 — Pure-Go `TODO.md` & `LOG.md` Engine and CLI Sync** (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`, `ADR-541`):

- [x] Cold-reader check — one report (`REVIEW-2026-11-30-1211-cold-reader-review-plan-unified-todo-md-log-md-2`), every item answered by `D6`–`D14`
- [ ] Write failing unit tests in `internal/trail/todo_log_test.go` (fenced `Auto / Proposals` insert/update/clear, byte-exact preservation of `Now`/`Next`/`Backlog`, missing-marker append, `LOG.md` reverse-chronological prepend/dedup/240-rune cap, `O_NOFOLLOW` symlink refusal, `HasHarnessTree`, `ProposalSimilarity`)
- [ ] Implement `internal/trail/todo_log.go` (`ReplaceTodoProposalsBlock`, `PrependLogEntry`, `HasHarnessTree`, `ProposalSimilarity`) keeping functions `<= 50` LOC and leaf stdlib-only imports (`arch_fitness_test.go`)
- [ ] Extend `internal/brain/export_sync.go` (`SyncRepoTodoAndLog`, `OpenRepoProposals`, `redact.Redact`) and wire `fyr record sync-todo [--json]` in `cmd/fyr/record.go`, `record_write.go`, `help_text.go`, regenerating `docs/cli-reference.md` (`--home` guard intact, no new top-level files in `cmd/fyr` or `internal/brain`)
- [ ] Checkpoint — expect: Pure-Go `TODO.md`/`LOG.md` projection + `fyr record sync-todo` green under `-race` and ratchets

## Next

- Phase 2 — Proposal Dedup Hardening and `auto`/`dream`/`close` Wiring (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).
- Phase 3 — Deterministic `fyr check` Enforcement and `PRD.md` Test Pins (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).
- Phase 4a — Harness Skills, Templates, Living Docs, `LOG.md` Seed & Proposal Triage (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).

## Backlog

- 2026-11-30 — [operator] Update remote Mac host to `v9.16.2` (`fyr update`, `fyr status`, `TEST-2026-09-04-verify-mac-real-home` per `DEPLOY-remote`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
