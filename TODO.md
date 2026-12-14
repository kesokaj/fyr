# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

Active plan: `PLAN-2026-12-14-2003-plan-v11-5-0-backlog-remediation-2026-12-14` — Wave 1 (`Phase 1`, `Phase 2`, `Phase 3` in parallel via `/fyr-swarm` `workflows/phase_loop.py`, `workers: yes`)

- [ ] Phase 1 — `architecture-diagrams` license (`references/LICENSE` + `skills/VENDORED.md` note), drop unused `gcp2.devices`, harden `validate_drawio.py`/`preview_drawio.py`/`drawio_icons.py` (`sys.dont_write_bytecode=True`, fail-closed `image=`, `ET.fromstring` inline SVG, `aws4_direct`, `28px` clearance), and align skill doc nits
- [ ] Phase 2 — `fyr continue` CLI `--json` error envelopes on early `projectDir()` failures and line-preserving `cliContPrintableLines` / `search.Printable` human output
- [ ] Phase 3 — Continuation guard & hook hardening (`contHasSentinel` fail-closed, `spawnReadlink` seam, `gitIsUnbornHead`, non-`<nil>` empty picker error, `unwrapKickoffFence` outer-fence only, subagent `allowAutoContinue=false`)

## Next

- Phase 4a — Secondary living docs parity (`features/hooks-and-ast-graph.md`, `features/workflows-and-build-control.md:52`, `Workflow.md:170`)
- Phase 4b — Coordinator `SPEC-fyr-delivery` + `SPEC-fyr-pre-hook-coordinator` sync, clear `TODO.md`, full DoD (`fyr verify`, `reviewer` `--code --docs`, `security`), and closing `/fyr-handoff`

## Backlog

- [ ] (2026-12-14) Add Apache-2.0 `LICENSE` text/attribution at `skills/architecture-diagrams/references/LICENSE` and note extraction in `skills/VENDORED.md` `## Notes`, and delete unused duplicate `gcp2.devices` in `skills/architecture-diagrams/references/icon-catalog.json` (`left: operator`, `REVIEW-2026-12-14-1946-release-v11-5-0`).
- [ ] (2026-12-14) Route early `c.projectDir()` errors through structured `--json` error envelopes in `cmd/fyr/verb_continue.go:250-331` and wrap `ConversationLink`/`Model`/`ModelSource`/`msg` in `search.Printable(...)` for human output (`left: operator`, `REVIEW-2026-12-14-1946-release-v11-5-0`).
- [ ] (2026-12-14) Harden `skills/architecture-diagrams/scripts/{validate,preview,drawio_icons}.py`: add fail-closed `else:` rejection for unallowlisted `image=` URI schemes, parse decoded `data:image/svg+xml,` payloads via `xml.etree.ElementTree.fromstring` (rejecting active elements/`on*`/external URLs), set `sys.dont_write_bytecode = True` to prevent `__pycache__` writes in embedded `skills/`, split `aws4_direct` from `aws4_all`, and align `24px`/`28px` clearance warning (`left: operator`, `REVIEW-2026-12-14-1946-release-v11-5-0`).
- [ ] (2026-12-14) Polish continuation guards & hooks: fail closed on non-`ErrNotExist` `Lstat` errors in `contHasSentinel` (`internal/conversations/continuation_config.go:321-331`), handle `os.Readlink`/`gitBytes` errors in `internal/gate/spawn_guards.go`, avoid `<nil>` error text on empty custom `ModelPicker` output (`internal/gate/spawn*.go`), tighten `unwrapKickoffFence` to strip only outer fences (`internal/gate/close_guard.go:74-99`), and consider suppressing `autoContinue` hint on subagent context-knee cues (`left: operator`, `REVIEW-2026-12-14-1946-release-v11-5-0`).
- [ ] (2026-12-14) Sync secondary docs & skill-doc polish: align `skills/architecture-diagrams/{SKILL.md,references/anti-patterns-and-checklist.md,references/svg-mode.md}` card/arrow/padding/`--strict`/SVG-class notes; add `continuation.json` & `continuation/` to `SPEC-fyr-delivery` § Compatibility uninstall list; sync `SPEC-fyr-pre-hook-coordinator`, `features/hooks-and-ast-graph.md`, `features/workflows-and-build-control.md:52`, and `Workflow.md:170` with `fyr continue` cues/exit codes (`left: operator`, `REVIEW-2026-12-14-1946-release-v11-5-0`).

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
