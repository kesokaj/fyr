# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

**Phase 2 — Proposal Dedup Hardening and `auto`/`dream`/`close` Wiring** (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`, `ADR-541`):

- [ ] Write failing regression tests for duplicate closed/memory proposals (`TestProposalDedupeClosedAndMemory` reproducing `10:05` `PROPOSAL-2026-11-30-1005-*` vs `MEMORY-preflight-gate-directory-sharding`) and clean-vs-dirty git sync (`TestTodoLogSyncCleanVsDirtyGitBehavior`: clean `main`, dirty tree, non-`main` branch, symlink, no-checkout)
- [ ] Harden `internal/auto/proposal_dedupe.go` and `internal/dream/proposals_dedupe.go` (normalize `Dream,`/`Auto,` prefixes, overlap coefficient `>= 0.65` against open/cooled-down `rejected`/`applied:*` proposals preserving SIM unlocks, and active `MEMORY-*` cards)
- [ ] Implement `internal/dream/todo_log_sync.go` and wire clean-`main` `TODO.md` + `LOG.md` sync into `fyr dream` (`proposals_write.go`), `fyr auto` (`apply.go`, `run_sweep.go`), `fyr close` (`cmd/fyr/verb_gate.go`), and `fyr record edit` (`cmd/fyr/record_write.go`) on proposal status closure
- [ ] Checkpoint — expect: Deduplication blocks duplicate churn and `close`/`dream`/`auto` sync cleanly per `D1`/`D2`/`D5`

## Next

- Phase 3 — Deterministic `fyr check` Enforcement and `PRD.md` Test Pins (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).
- Phase 4a — Harness Skills, Templates, Living Docs, `LOG.md` Seed & Proposal Triage (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).
- Phase 4b — Full Verification, Reviews, Real-Home Install, Sequential Evals & Smokes (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`).

## Backlog

- 2026-11-30 — [operator] Update remote Mac host to `v9.16.2` (`fyr update`, `fyr status`, `TEST-2026-09-04-verify-mac-real-home` per `DEPLOY-remote`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
