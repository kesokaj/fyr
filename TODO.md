# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

**Phase 3 — Deterministic `fyr check` Enforcement and `PRD.md` Test Pins** (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`, `ADR-541`):

- [ ] Write failing unit tests `TestTodoSyncCheck` in `internal/check/todo_sync_test.go` (missing open `PLAN-*` error, missing open `BUG-*` error, missing open repo `PROPOSAL-*` advisory note, `LOG.md` prose-style exemption, empty clean state, non-existent `brain.db` never created)
- [ ] Implement `internal/check/todo_sync.go` + update `internal/check/check.go` (`notInRuleA` + `todo-sync` rule + advisory `todo-proposal-sync:` notes per D6/D9)
- [ ] Pin the new Phase 1–3 test names inside `PRD.md` `enforced by:` comments (`R0`, `R3`, `R7`, `R8`) and run `fyr check`
- [ ] Checkpoint — expect: Deterministic `fyr check` parity enforcement and `PRD.md` trace pins green

## Next

- Phase 4a — Harness Skills, Templates, Living Docs, `LOG.md` Seed & Proposal Triage (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).
- Phase 4b — Full Verification, Reviews, Real-Home Install, Sequential Evals & Smokes (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).

## Backlog

- 2026-11-30 — [operator] Update remote Mac host to `v9.16.2` (`fyr update`, `fyr status`, `TEST-2026-09-04-verify-mac-real-home` per `DEPLOY-remote`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
