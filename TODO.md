# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

**Phase 4a — Harness Skills, Templates, Living Docs, `LOG.md` Seed & Proposal Triage** (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`, `ADR-541`):

- [ ] Update `skills/fyr-init-project/{SKILL.md,assets/TODO.md}`, add `skills/fyr-init-project/assets/LOG.md`, update `init_project_test.go`, and update `context/AGENTS.md`, `skills/fyr-handoff/SKILL.md`, `skills/fyr-preflight/references/ship-procedure.md`, and `skills/fyr-feature/SKILL.md` so all continuations, `left: operator`, undone `who: user`, and `[operator]` release updates live in `TODO.md` (keeping `size_test.go` caps intact)
- [ ] Update `README.md`, `SDD.md`, `TDD.md`, `docs/cli-reference.md`, `GUIDE-testing`, and `SPEC-fyr-delivery`; seed root `LOG.md` with recent `v9.16.x` history; triage and close the `10:05`/`11:02` duplicate global `PROPOSAL-*` records (per D12); sync root `TODO.md`
- [ ] Checkpoint — expect: Skills, context, docs, `LOG.md`, and `TODO.md` complete and passing ratchets

## Next

- Phase 4b — Full Verification, Reviews, Real-Home Install, Sequential Evals & Smokes (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).

## Backlog

- 2026-11-30 — [operator] Update remote Mac host to `v9.16.2` (`fyr update`, `fyr status`, `TEST-2026-09-04-verify-mac-real-home` per `DEPLOY-remote`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
