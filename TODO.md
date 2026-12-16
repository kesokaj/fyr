# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Plan:** `PLAN-2026-12-16-1444-plan-v11-7-1-release-gate-backlog-remediation-20` — Wave 1 (`1A`–`1E`, landing) -> Phase 2 (Integration, Review/Security & Closeout)

- [ ] Phase 1A (`1a-hooks-guard-catalog`) — land `work/Wave-1-v11.7.1-Backlog-Remediation-1a-hooks-guard-catalog`
- [ ] Phase 1B (`1b-models-catalog-flags`) — land `work/Wave-1-v11.7.1-Backlog-Remediation-1b-models-catalog-flags`
- [ ] Phase 1C (`1c-dream-test-hygiene`) — land `work/Wave-1-v11.7.1-Backlog-Remediation-1c-dream-test-hygiene`
- [ ] Phase 1D (`1d-drawio-svg-hardening`) — land `work/Wave-1-v11.7.1-Backlog-Remediation-1d-drawio-svg-hardening`
- [ ] Phase 1E (`1e-workflow-lib-docs`) — land `work/Wave-1-v11.7.1-Backlog-Remediation-1e-workflow-lib-docs`
- [ ] Phase 2 (Coordinator) — combined `fyr verify`, `reviewer`/`security` review, clear Backlog rows, close plan

## Next

## Backlog

- 2026-12-16 — Reject backslash-containing string literals as non-literal in `unquotePythonLiteral` (`internal/hooks/guard/hook_workflow_scan.go:128-150`, `hook_workflow.go:360-375`) so escaped `type_name` values fail closed on guarded subagents (`left: operator`, `REVIEW-2026-12-16-1428-release-v11-7-1`)
- 2026-12-16 — Preserve raw `o.Model` before `resolveExplicitDreamModel` (`internal/dream/dream.go:380-382,409-412`) so leading/trailing control whitespace triggers `models.HasUnsafePolicyRune` instead of pre-trimming (`left: operator`, `REVIEW-2026-12-16-1428-release-v11-7-1`)
- 2026-12-16 — Harden `skills/architecture-diagrams/scripts/{preview_drawio.py,validate_drawio.py}` inline SVG CSS/XML validation (quoted `/*...*/`, unclosed EOF `url(`, outer quote pair, `marker`/`mask-image`/`color-profile` + `image-set(`/ `src(`, descendant XML namespaces) and refuse raw `drawio --export` on quarantined inputs in `export_png` (`left: operator`, `REVIEW-2026-12-16-1428-release-v11-7-1`)
- 2026-12-16 — Enforce fail-closed non-missing `models.LoadCatalog` error parity across `internal/hooks/hook_pre_invocation_fast.go:337-339`, `internal/models/panel.go:349-353`, `internal/models/usage.go:202-207`, `internal/hooks/hook_subagent_models.go:72`, and `internal/hooks/hook_subagent.go:99` (`left: operator`, `REVIEW-2026-12-16-1428-release-v11-7-1`)
- 2026-12-16 — Tighten `workflows/fyr_workflow_lib.py` (`ensure_artifact_file:994-1028` `dir_fd=agents_fd` atomic writes, `is_tier_alias:412-416` `m[7:].strip()`), sync `features/hooks-and-ast-graph.md:142` (`v16`) and `prompt-audit.md:36` (`model: inherit`), fix test error checks in `adopt_test.go:457-470` / `dream_test.go:115-119`, and unexport internal predicates in `policy_cli_flags.go:59-80` (`left: operator`, `REVIEW-2026-12-16-1428-release-v11-7-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
