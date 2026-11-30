# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Phase 4b — Full Verification, Reviews, Real-Home Install, Sequential Evals & Smokes** (`PLAN-2026-11-30-1122-plan-unified-todo-md-single-work-index-log-md-ac`, `ADR-541`):

- [x] Full static verification & reviews: run `fyr verify`, `GOOS=darwin GOARCH=arm64 go vet ./...`, `golangci-lint run`, `govulncheck ./...`, and independent `reviewer` (`--code --docs`) + `security` subagents over the branch diff, fixing any findings
- [ ] Clean-`main` `dave` install (`DEPLOY-local § Operator steps` standing permission), sequential isolated Landlock `fyr eval --home ~/.config/fyr/dev/fyr-eval --runner isolate init-project handoff preflight feature dream documentation`, sequential `TEST-2026-09-03-verify-real-home` smokes + E2E sync checks, and close plan + `/fyr-handoff`
- [ ] Checkpoint — expect: Feature complete, `TODO.md` + `LOG.md` live and verified end-to-end

## Next

## Backlog

- 2026-11-30 — [operator] Update remote Mac host to `v9.16.2` (`fyr update`, `fyr status`, `TEST-2026-09-04-verify-mac-real-home` per `DEPLOY-remote`).
- 2026-11-30 — Harden `not_examined` fail-closed validation in `workflows/preflight_gate.py:271-298` (`_validate_stage_result`, `_stage_blocked`) (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — Optionally align `skills/terraform/assets/example/main.tf:41-45` with `deletion_policy = "ABANDON"` and `create_before_destroy = true` from `resources-gcp.md` (source: `REVIEW-2026-11-30-1033-preflight-v9-16-2`).
- 2026-11-30 — [operator] Run `/fyr-preflight` (release cut) once Phase 4b and remaining `TODO.md` items finish (source: operator reminder 2026-11-30).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-11-30 · [harness/rule] Use ranged reads and honor read-ledger hints to reduce redundant reads (PROPOSAL-2026-11-30-1505-dream-harness-use-ranged-reads-and-honor-read-le)
- 2026-11-30 · [harness/skill] skills/conversations/SKILL.md (55a48056-fcfd-474d-bcef-e288e4fe3b5a) (PROPOSAL-2026-11-30-1505-dream-harness-skills-conversations-skill-md-55a4)
- 2026-11-30 · [harness/procedure] Document loopback environment requirement for fyr conversations prune (PROPOSAL-2026-11-30-1505-dream-harness-document-loopback-environment-requ)
<!-- fyr:auto-proposals:end -->
