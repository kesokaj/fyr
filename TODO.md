# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-19 · Harden `internal/check/design.go`: resolve `File` header column instead of `cells[2]` and scope `###` subsections (`:90-101,137-146`), unwrap non-placeholder `<...>` and repeated `././` prefixes (`:17,249-264`), and sanitize control characters in `design-ref` findings/notes (`:183-191,205-207,221-223`) (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Traverse `docs/design/references` via `os.OpenRoot(top)` (closing `os.Lstat`-to-`os.ReadDir` TOCTOU window, optional entry cap and fenced-block skip) in `internal/brain/resume.go:170-219` (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Docs freshness (`v11.9.0`): add optional `DESIGN.md` to `docs/glossary.md:41` Track 1, update `--out ui-mockups/` → `.agents/scratch/ui-mockups/round-<n>` in `skills/frontend-ui-modern/references/workflow.md:96,110,116,136,156`, and note optional `DESIGN.md` / `fyr resume` summary in `README.md:104,127,262` and `SPEC-fyr-record` (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-18 · Thread `ctx`, return error, and check `rows.Err()` in `internal/metrics/state_io_export.go:568-589 (schemaTableCols)` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Low/advisory hardening & test-hygiene batch: `internal/eval/skill_load.go:251-333` (raw-byte spoofability, quadratic scan budget, `4096`B window, dead `keyEnd < 0`), `internal/state/import.go:20-22,203-220,291-299` (two-DB doc wording, `-wal` `Lstat` errors, JSON `null` `env.Row`), `internal/metrics/state_io_export.go:234,257,359,440,483,540` (clip `RepoID`/`CriterionHash`, `trials.started_at` ms), `internal/brain/state_io.go:165-224` (validate `simExp` before `openStore`), `internal/metrics/state_io_test.go:510-539`, `internal/harness/audit_parity_test.go:286-291`, `internal/isolate/landlock_linux_test.go:260` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Docs freshness: bump `Last updated` and `T10`/`T26`/`T29` details in `TDD.md:4,110,240,262`, `SDD.md:4`, and `SPEC-fyr-metrics` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-19 · [harness/proposal] Scope retro-lite transcript selection to target workspace root and reconcile auto.proposals_written (PROPOSAL-2026-12-19-0811-auto-harness-scope-retro-lite-transcript-selecti)
- 2026-12-19 · [harness/proposal] Require fyr ast --contracts and --slice before Go symbol search in golang and feature skills (PROPOSAL-2026-12-19-0811-auto-harness-require-fyr-ast-contracts-and-slice)
- 2026-12-19 · [harness/proposal] Replace ad-hoc sqlite3 brain.db queries with fyr report and fyr record CLI commands in skills (PROPOSAL-2026-12-19-0811-auto-harness-replace-ad-hoc-sqlite3-brain-db-que)
- 2026-12-19 · [harness/proposal] Harden fyr-release CLI log smoke check against grep exit codes 1 and 2 and avoid echo-piped records (PROPOSAL-2026-12-19-0811-auto-harness-harden-fyr-release-cli-log-smoke-ch)
- 2026-12-19 · [harness/proposal] Exclude fyr resume memory listings from SessionDigest Decisions and Errors extraction (PROPOSAL-2026-12-19-0811-auto-harness-exclude-fyr-resume-memory-listings)
- 2026-12-19 · [harness/proposal] Eliminate judge denied_actions tool attempts via no-tool mode and pre-bundled AST contracts (PROPOSAL-2026-12-19-0811-auto-harness-eliminate-judge-denied-actions-tool)
- 2026-12-19 · [harness/procedure] Redact untruncated inputs before UTF-8 clamping and re-clamp after redaction (PROPOSAL-2026-12-19-0708-dream-harness-redact-untruncated-inputs-before-u)
- 2026-12-19 · [harness/procedure] Close deleted-symbol Files leases with fyr ast --affected and cap /fyr-swarm slices at <=6 files (PROPOSAL-2026-12-19-0708-dream-harness-close-deleted-symbol-files-leases)
- 2026-12-19 · [project/proposal] Decompose >350-LOC hotspot files and replace implicit schema/CLI co-edits with AST contracts (PROPOSAL-2026-12-19-0517-auto-project-decompose-350-loc-hotspot-files-and)
- 2026-12-19 · [harness/proposal] Order task closure ahead of git push and forbid test-chained commits in release and close workflows (PROPOSAL-2026-12-19-0517-auto-harness-order-task-closure-ahead-of-git-pus)
- 2026-12-19 · [project/proposal] Graduate fyr verify -race contention sizing and Go-only verify.stamp rules into GUIDE-testing (PROPOSAL-2026-12-19-0318-auto-project-graduate-fyr-verify-race-contention)
- 2026-12-19 · [project/proposal] Codify go 1.24.4 no-toolchain pin and GO-2026-5024 wontfix rationale in ADR-029 and go.mod test (PROPOSAL-2026-12-19-0318-auto-project-codify-go-1-24-4-no-toolchain-pin-a)
- 2026-12-19 · [harness/proposal] Graduate /fyr-swarm 1-2 package slice budget and 96 KiB judge fallback into fyr-swarm skill (PROPOSAL-2026-12-19-0318-auto-harness-graduate-fyr-swarm-1-2-package-slic)
- 2026-12-19 · [harness/proposal] Add 15-call cold-reader blueprint traceability checklist to fyr-feature references (PROPOSAL-2026-12-19-0318-auto-harness-add-15-call-cold-reader-blueprint-t)
- 2026-12-19 · [project/procedure] Stage HEAD fyr check before self-hosted release gates and forbid mid-gate binary installs (PROPOSAL-2026-12-19-0000-dream-project-stage-head-fyr-check-before-self-h)
- 2026-12-19 · [harness/procedure] Short-circuit empty bug queries and dereference annotated tags in review shard pre-flight (PROPOSAL-2026-12-19-0000-dream-harness-short-circuit-empty-bug-queries-an)
<!-- fyr:auto-proposals:end -->
