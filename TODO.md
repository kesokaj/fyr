# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-11 · [ready-for-agent] Fix `hasFileEraTrail` in `internal/brain/resume.go` to delegate to `unmigratedDocsDir` so non-trail `docs/` directories stop triggering false file-era warnings (PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Harden `docs/deploy.md` release asset upload loop exit status and release-notes presence guard (PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Allow non-blocking `security` `FINDINGS` (`blocking: false`, `status: COMPLETE`) in `workflows/release_gate.py` `_stage_blocked` (PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Tighten `TestRedactLongLineLinearTime` in `internal/redact/redact_test.go` (scaled input, n-vs-2n ratio, or `-race` build-tag budget) instead of a flat 10s wall-clock limit (REVIEW-2026-12-11-1942-release-v11-2-2, PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Refine `listenNetwork` doc comment in `internal/webpreview/serve.go` to cite Go `net` wildcard `favoriteAddrFamily` behavior instead of kernel upgrade (REVIEW-2026-12-11-1942-release-v11-2-2, PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Document `webpreview` literal IPv4 `tcp4` bind and `TestListenNetwork` in `TDD.md` T24 (REVIEW-2026-12-11-1942-release-v11-2-2, PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Add reverse-direction orphan check in `internal/check/todo_sync.go` for `TODO.md` proposal rows absent from `brain.db` as an advisory `Report.Notes` entry only (REVIEW-2026-12-11-1942-release-v11-2-2, PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Include queued proposal count on `noteAutoProposalLog` `LOG.md` entries in `internal/auto/proposal_dedupe.go` (REVIEW-2026-12-11-1942-release-v11-2-2, PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)
- 2026-12-11 · [ready-for-agent] Bump `golang.org/x/sys` past `v0.44.0` to clear unreachable Windows-only `GO-2026-5024` module advisory (REVIEW-2026-12-11-1942-release-v11-2-2, PLAN-2026-12-11-2153-triage-todo-backlog-2026-12-11)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
