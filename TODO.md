# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Active plan:** `PLAN-2026-11-30-2122-plan-dual-track-audit-upgrade-2026-11-30` — Wave 1 (Phases 1 & 2)

- [ ] Phase 1 Task 1: Write failing `internal/harness/project_audit_test.go` — verify: unit, `go test -race ./internal/harness -run TestProjectAudit`, who: AI
- [ ] Phase 1 Task 2: Create `.agents/audit.md`, extract `project-audit-skill.zip` into `skills/project-audit/` with 4 C1 edits, and document in `skills/VENDORED.md` `## Notes` — verify: unit, `go test -race ./internal/harness -run 'TestProjectAudit|TestNoTmpInHarnessProse|TestSkillLinksResolve|TestVendoredRowsCarryAPin|TestSkillListingBudget|TestLint' && go test -race . -run 'TestSkillFrontmatterDescriptionsUnder140Chars|TestV910SkillDietBudget' && PATH="$HOME/.local/bin:$PATH" fyr check`, who: AI
- [ ] Phase 2 Task 1: Write failing tests in `internal/vet/vet_test.go`, `internal/isolate/guard_test.go`, `workflows_test.go`, and `internal/search/hook_workflow_test.go` — verify: unit, `go test -race ./internal/vet -run TestClassifyIntent && go test -race ./internal/isolate -run TestGuard && go test -race . -run TestWorkflowAuditParallel`, who: AI
- [ ] Phase 2 Task 2: Update `internal/vet/intent.go:69`, `internal/isolate/guard.go:158` (`sandboxDirs`), and implement `workflows/audit_parallel.py` — verify: unit, `go test -race ./internal/vet -run TestClassifyIntent && go test -race ./internal/isolate -run TestGuard && go test -race ./internal/search -run 'TestPreToolUseRealWorkflowScriptsAllowedOnProAndFast|TestV910Workflow' && go test -race . -run 'TestWorkflowScripts|TestWorkflowAuditParallel'`, who: AI

## Next

- Phase 3a (Wave 2, after Phases 1 & 2) — Create universal `skills/fyr-audit/`, `references/harness-pack.md`, adapted scripts, and `internal/harness/fyr_audit_test.go`
- Phase 3b (Wave 3, after Phase 3a) — Retire `skills/fyr-harness-audit/` & `TestAreasPackageParity`, update `skills/fyr-review/SKILL.md`, `areas_test.go`, `skills_text_test.go`, and `internal/search/vet_test.go`
- Phase 4 (Wave 4, after Phase 3b) — Update `TDD.md`, `features/workflows-and-build-control.md`, `.agents/eval/GUIDE-eval.md`, `internal/eval/suite_outcomes_test.go`, `TODO.md`, and run E2E smoke + budget verification

## Backlog

- 2026-11-30 — [operator] Update remote Mac host to `v9.17.0` (`fyr update`, `fyr status`, `TEST-2026-09-04-verify-mac-real-home` per `DEPLOY-remote`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — [left: operator] Update headless gate rule in `skills/fyr-feature/SKILL.md:20` to name `TODO.md` `Backlog` alongside handoff `Next Steps` (source: `REVIEW-2026-11-30-1813-preflight-reviewer-v9-17-0-shard-3-v9-16-2-226b2`).
- 2026-11-30 — [left: operator] Add `/LOG` to `skills/fyr-init-project/SKILL.md:3` frontmatter description (source: `REVIEW-2026-11-30-1813-preflight-reviewer-v9-17-0-shard-4-v9-16-2-226b2`).
- 2026-11-30 — [left: operator] Split missing-`LOG.md` condition in `skills/fyr-preflight/references/ship-procedure.md:16` and qualify `handoff Next Steps` in `skills/fyr-preflight/SKILL.md:76` (source: `REVIEW-2026-11-30-1813-preflight-reviewer-v9-17-0-shard-4-v9-16-2-226b2`).
- 2026-11-30 — [left: operator] Parameterize flag name (`OpenInputFile`) in `internal/brain/file_io.go` and `readTitleFile` (`cmd/fyr/record_write.go:326-328`) so `--title-file` refusals print `--title-file` instead of `--body-file` (source: `REVIEW-2026-11-30-2019-preflight-reviewer-v9-17-0-r2-226b2017-15306d40`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-01 · [project/proposal] Standardize non-shell home directory expansion in subprocess callers (PROPOSAL-2026-12-01-0008-auto-project-standardize-non-shell-home-director)
- 2026-12-01 · [harness/proposal] Enforce ranged reads and consult read-ledger hints across agent turns (PROPOSAL-2026-12-01-0008-auto-harness-enforce-ranged-reads-and-consult-re)
- 2026-11-30 · [harness/skill] skills/fyr-harness-audit/SKILL.md (4bf7a1f1…) (PROPOSAL-2026-11-30-2203-dream-harness-skills-fyr-harness-audit-skill-md)
- 2026-11-30 · [harness/rule] Use ranged reads and honor read-ledger hints to reduce redundant reads (PROPOSAL-2026-11-30-1505-dream-harness-use-ranged-reads-and-honor-read-le)
- 2026-11-30 · [harness/skill] skills/conversations/SKILL.md (55a48056…) (PROPOSAL-2026-11-30-1505-dream-harness-skills-conversations-skill-md-55a4)
- 2026-11-30 · [harness/procedure] Document loopback environment requirement for fyr conversations prune (PROPOSAL-2026-11-30-1505-dream-harness-document-loopback-environment-requ)
<!-- fyr:auto-proposals:end -->
