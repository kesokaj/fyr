# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-17 · Add a `CGO_ENABLED=0` buildinfo regression test in `internal/harness/install_test.go` (e.g., `t.Setenv("CGO_ENABLED", "1")` + `debug/buildinfo.ReadFile`) and document `CGO_ENABLED=0` in `internal/harness/repo.go:153-163` (`left: operator`, `REVIEW-2026-12-17-1426-release-v11-7-5` / `REVIEW-2026-12-17-1404-review-v11-7-4-59001c57-code-docs-shard-2`)
- 2026-12-17 · Update `TDD.md:4` `Last updated` header date to match the `TDD.md:70` `CGO_ENABLED=0` edit (`left: operator`, advisory docs nit, `REVIEW-2026-12-17-1426-release-v11-7-5` / `REVIEW-2026-12-17-1404-review-v11-7-4-59001c57-code-docs-shard-1`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
