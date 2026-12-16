# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-16-1134-plan-v11-7-0-backlog-cleanup-v11-7-1-patch-relea` — Wave 1 (parallel 1A–1F via `/swarm`, `/goal`, and `/fyr-handoff` auto-continue):

- [ ] Phase 1A (`hooks-guard`): harden `stripShellQuoteEscapes`/`rawSegHasCurlRCParamAssign`/`hook_workflow.go`, gate Turn-0 `allowAutoContinue` + `ctx != nil` guard, add fail-open `_ =` comment
- [ ] Phase 1B (`models-policy`): harden `policyNormalizeModelID` + `LoadCatalog`/`ModelIDRe`, delete dead helpers, add fallback-only `RolePreference` lifecycle check, split `policy_cli.go`/`policy_pick.go`
- [ ] Phase 1C (`gc-isolate`): harden `gcSetAdoptedMtime` TOCTOU, switch `State.{LastAttempt,LastRun}` to `omitzero`, deduplicate `MarkFile`, guard `fp != nil`, fail-closed `gcPinnedInScratchManifest`, fix `creds_sqlite_large_test.go` needles & `_ =` comments
- [ ] Phase 1D (`python-svg-workflow`): tighten `validate_inline_svg_xml` `href`/`xlink:href`/`src` in `validate_drawio.py` & `preview_drawio.py`, tighten `_open_agents_dir_fd` & `_valid_agents_gc_marker_doc` in `fyr_workflow_lib.py`
- [ ] Phase 1E (`dream-gate`): fail closed on non-missing `LoadCatalog` errors + `ModelIDRe` in `dream.go` & `spawn_model.go`, validate custom `ModelPicker` in `spawnPickCustomModel`
- [ ] Phase 1F (`cmd-fyr-cli`): inline `cliContProjectDirErr`, add `policy check` to `fyr models` usage synopsis, add fail-open `_ =` comments in `verb_gc.go`/`verb_install.go`

## Next

- Wave 2 (Phase 2A `docs-sync`): sync `SDD.md`, `TDD.md`, `README.md`, `Workflow.md`, `docs/cli-reference.md`, `features/eval-and-isolation.md`, `prompt-audit.md`, and `SPEC-fyr-pre-hook-coordinator`
- Phase 3A–3B (`closing` + `operator-policy`): run `fyr verify` + DoD review, clear all `left: operator` rows, apply real-home `models-policy.json` + `continuation.json` (`who: user`), close plan so `TODO.md` is 100% empty
- Phase 3C (`release-v11-7-1`): operator runs `/fyr-release v11.7.1`

## Backlog

- 2026-12-16 — [operator] After `/fyr-release v11.7.0` installs the new binary, apply strict Gemini 4 + Orchestrator policy to real `~/.config/fyr/models-policy.json` (`disabled_families: ["anthropic","other"]`, `disabled_models: ["gemini-1*","gemini-2*","gemini-3*"]`, `allowed_models: ["gemini-4-*","gemini-pro-orchestrator*"]`, concrete `role_preferences`) and switch `~/.config/fyr/continuation.json` `model_policy` to `"pick"` (`who: user`, `PLAN-2026-12-15-2109-plan-model-level-policy-blocking-concrete-model`)
- 2026-12-16 — Elide POSIX line continuations (`\\\r\n`, `\\\n`) before stripping backslashes in `stripShellQuoteEscapes` (`internal/hooks/guard/hook_bash_relay.go:185-203`) and consider defense-in-depth `$(...)`/backtick flagging in `rawSegHasCurlRCParamAssign` (`internal/hooks/guard/hook_bash_guard.go:266-269`) (`left: operator`, `REVIEW-2026-12-16-1126-release-v11-7-0`)
- 2026-12-16 — Sync `SDD.md:130,157,246,276`, `TDD.md:194,304,348`, `SPEC-fyr-pre-hook-coordinator`, `docs/cli-reference.md:888-897` + `cmd/fyr/verb_models.go` usage synopsis (`policy check`), `Workflow.md:122`, and `skills/review-standards/references/prompt-audit/prompt-audit.md:16` with `ADR-006` (`left: operator`, `REVIEW-2026-12-16-1126-release-v11-7-0`)
- 2026-12-16 — Clean up low-severity `ADR-006` follow-ups (`policyNormalizeModelID` whitespace after `"models/"`, `resolveExplicitDreamModel` non-missing `LoadCatalog` error + `ModelIDRe`, `spawnPickCustomModel` custom picker validation, `IsFlashAliasBlockedByPolicy` doc comment + dual `Script`/`ScriptPath` check, dead helpers `ResolveScopeRoleAndTier`/`ParseModelsPolicySubcommand`, `policy_cli.go`/`policy_pick.go` modularity, fallback-only `RolePreference` lifecycle check) (`left: operator`, `REVIEW-2026-12-16-1126-release-v11-7-0`)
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
