# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-11 · Tighten `TestRedactLongLineLinearTime` in `internal/redact/redact_test.go` (scaled input, n-vs-2n ratio, or `-race` build-tag budget) instead of a flat 10s wall-clock limit (REVIEW-2026-12-11-1942-release-v11-2-2, left: operator)
- 2026-12-11 · Refine `listenNetwork` doc comment in `internal/webpreview/serve.go` to cite Go `net` wildcard `favoriteAddrFamily` behavior instead of kernel upgrade (REVIEW-2026-12-11-1942-release-v11-2-2, left: operator)
- 2026-12-11 · Document `webpreview` literal IPv4 `tcp4` bind and `TestListenNetwork` in `TDD.md` T24 (REVIEW-2026-12-11-1942-release-v11-2-2, left: operator)
- 2026-12-11 · Add reverse-direction orphan check in `internal/check/todo_sync.go` for `TODO.md` proposal rows absent from `brain.db` (REVIEW-2026-12-11-1942-release-v11-2-2, left: operator)
- 2026-12-11 · Include queued proposal count on `noteAutoProposalLog` `LOG.md` entries in `internal/auto/proposal_dedupe.go` (REVIEW-2026-12-11-1942-release-v11-2-2, left: operator)
- 2026-12-11 · Bump `golang.org/x/sys` past `v0.44.0` to clear unreachable Windows-only `GO-2026-5024` module advisory (REVIEW-2026-12-11-1942-release-v11-2-2, left: operator)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-07 · [harness/proposal] Require ranged first reads on >=100-line Markdown specs and skills (PROPOSAL-2026-12-07-0311-auto-harness-require-ranged-first-reads-on-100-l)
- 2026-12-07 · [harness/proposal] Fix fyr record docs/ trail false positive and conversation prune RPC 400 (PROPOSAL-2026-12-07-0311-auto-harness-fix-fyr-record-docs-trail-false-pos)
- 2026-12-07 · [project/proposal] Resolve SQLite single-connection nested query cursor deadlocks (PROPOSAL-2026-12-07-0205-auto-project-resolve-sqlite-single-connection-ne)
- 2026-12-07 · [project/proposal] Harden docs/deploy.md loop exit and release-notes guard (PROPOSAL-2026-12-07-0205-auto-project-harden-docs-deploy-md-loop-exit-and)
- 2026-12-07 · [project/proposal] Fix clean-room E2E cleanup permissions and symbol index gaps (PROPOSAL-2026-12-07-0205-auto-project-fix-clean-room-e2e-cleanup-permissi)
- 2026-12-07 · [harness/proposal] Graduate release-nit handling and fix non-blocking gate verdict (PROPOSAL-2026-12-07-0205-auto-harness-graduate-release-nit-handling-and-f)
<!-- fyr:auto-proposals:end -->
