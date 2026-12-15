# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-15-2109-plan-model-level-policy-blocking-concrete-model` — Phase 4A — Workflows & Agents Policy Alignment:

- [ ] Update `workflows/fyr_workflow_lib.py` (validate explicit `judge_model`/`model_override` via `fyr models policy check --json`; remove `"uses native pro tier"` fallback) and `workflows/{phase_loop,review_parallel,audit_parallel,release_gate}.py` (replace `model_tier` and native `"flash"`/`"pro"` literals with concrete headless routes or `"inherit"`) + update workflow tests (keeping `TestWorkflowPhaseLoopV11TierJudgeVerifyAndMechanicalRefusal` name intact)
- [ ] Remove `model: flash` from `agents/explorer/agent.md` and `agents/documentation/agent.md`
- [ ] Checkpoint — `go test -count=1 . -run 'TestWorkflow' && go test -race ./internal/harness`

## Next

- Phase 4B — Harness Docs, CLI/Feature Docs, & `PRD.md` `enforced by:` Citations (`PLAN-2026-12-15-2109-plan-model-level-policy-blocking-concrete-model`)
- Coordinator Closing — `SPEC-*` updates, scratch-home E2E matrix, `reviewer` + `security`, & `fyr verify` (`PLAN-2026-12-15-2109-plan-model-level-policy-blocking-concrete-model`)
- Post-build — Operator real-home policy application (`who: user`, `PLAN-2026-12-15-2109-plan-model-level-policy-blocking-concrete-model`)

## Backlog

- 2026-12-14 — Gate Turn-0 `buildParallelTurnSections` `allowAutoContinue` with `!compassIsSubagentCtx(ctx, db, convID)` (`internal/hooks/hook_pre_invocation_fast.go:281-298`, `hook_pre_invocation_subagent.go:27-70`) and guard `ctx != nil` in `compassIsSubagentCtx` (`internal/hooks/hook_compass.go:93-111`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Inline redundant single-line forwarding wrapper `cliContProjectDirErr` into `cliContAPIError` call sites (`cmd/fyr/verb_continue.go:195-197`) (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-14 — Tighten `validate_inline_svg_xml` (`skills/architecture-diagrams/scripts/{validate_drawio.py,preview_drawio.py}`) so `href`, `xlink:href`, and `src` inside untrusted inline SVG payloads require empty or fragment-only (`#...`) values (`left: operator`, `REVIEW-2026-12-14-2316-release-v11-5-1`)
- 2026-12-15 — Harden `gcSetAdoptedMtime` (`internal/gc/adopt.go:353-378`) against symlink TOCTOU before `os.Chtimes` (`left: operator`, `REVIEW-2026-12-15-2103-release-v11-6-0`)
- 2026-12-15 — Switch `State.{LastAttempt,LastRun}` (`internal/gc/files.go:30-31`) to `omitzero`, add fail-open inline comments on bare `_ =` discards (`internal/isolate/prepare.go`, `internal/hooks/hook_compaction_rehydrate.go`, `internal/gc/files.go`, `cmd/fyr/verb_gc.go`, `cmd/fyr/verb_install.go`), and assemble `creds_sqlite_large_test.go` test needles via `strings.Join` (`left: operator`, `REVIEW-2026-12-15-2103-release-v11-6-0`)
- 2026-12-15 — Tighten `_open_agents_dir_fd` FD cleanup and `_valid_agents_gc_marker_doc` integer check (`workflows/fyr_workflow_lib.py:243-267`), deduplicate `MarkFile`/`MarkFilePreserveKeep`, fail-closed `gcPinnedInScratchManifest` on `filepath.Abs` error, and guard `fp != nil` in `internal/gc/status.go` (`left: operator`, `REVIEW-2026-12-15-2103-release-v11-6-0`)
- 2026-12-15 — Add `gc` to `README.md:140-149` `Key Verbs` and document `--keep-sandboxes` / post-record trial sandbox cleanup in `features/eval-and-isolation.md` (`left: operator`, `REVIEW-2026-12-15-2103-release-v11-6-0`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
