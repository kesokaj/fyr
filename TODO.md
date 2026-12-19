# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-18 · Quoted Azure/storage key assignments (`accountkey`, `sharedaccesskey`, `storage_key`) bypass Python `redact_text`/`redact_value` in `workflows/fyr_wf_redact.py:20-25,57` vs Go `internal/redact/redact.go:174` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Thread `ctx`, return error, and check `rows.Err()` in `internal/metrics/state_io_export.go:568-589 (schemaTableCols)` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Fail closed in unbound `workflows/fyr_wf_{artifacts,headless,routing}.py` stubs before `_bind_deps()`; validate `route["model"]`, wrap `unwrap_agy_json` errors, and note/stdin `-p` argv exposure in `workflows/fyr_wf_headless.py:81,268-272`; warn/stream `> 8 MiB` artifacts in `workflows/fyr_wf_artifacts.py:97-101,153-155` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Add PID+random hex and `(st_dev, st_ino)` unlink check for `intent-*.txt` in `workflows/phase_loop.py:587-626,666-676`, reject `..` in `base_ref` (`:385`), and remove test-only `_write_intent_file` wrapper (`:628-631`) (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Low/advisory hardening & test-hygiene batch: `internal/eval/skill_load.go:251-333` (raw-byte spoofability, quadratic scan budget, `4096`B window, dead `keyEnd < 0`), `internal/state/import.go:20-22,203-220,291-299` (two-DB doc wording, `-wal` `Lstat` errors, JSON `null` `env.Row`), `internal/metrics/state_io_export.go:234,257,359,440,483,540` (clip `RepoID`/`CriterionHash`, `trials.started_at` ms), `internal/brain/state_io.go:165-224` (validate `simExp` before `openStore`), `workflows/fyr_wf_artifacts.py:175,203` (remove `os.umask`), `workflows_test.go:3451-3476`, `internal/metrics/state_io_test.go:510-539`, `internal/harness/audit_parity_test.go:286-291`, `internal/isolate/landlock_linux_test.go:260` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Docs freshness: bump `Last updated` and `T10`/`T26`/`T29` details in `TDD.md:4,110,240,262`, `SDD.md:4`, and `SPEC-fyr-metrics` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Low/advisory follow-ups from `REVIEW-2026-12-18-2047-review-v11-8-1-8a55809e-merged-code-docs-securit`: avoid per-call `_mod_headless` global mutation in `workflows/fyr_workflow_lib.py:114-145`, tighten URL-credential regex backtracking in `workflows/fyr_wf_redact.py:76-77`, and trim dead `keyEnd < 0` branch in `internal/eval/skill_load.go:331-333`

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-19 · [project/proposal] Decompose >350-LOC hotspot files and replace implicit schema/CLI co-edits with AST contracts (PROPOSAL-2026-12-19-0517-auto-project-decompose-350-loc-hotspot-files-and)
- 2026-12-19 · [project/proposal] Bound PreInvocation R3 pivot-seeding latency to stop turn-vet timeouts (PROPOSAL-2026-12-19-0517-auto-project-bound-preinvocation-r3-pivot-seedin)
- 2026-12-19 · [project/proposal] Block fyr continue auto-spawn when next plan phase or Kickoff requires who: user or /fyr-release (PROPOSAL-2026-12-19-0517-auto-project-block-fyr-continue-auto-spawn-when)
- 2026-12-19 · [harness/proposal] Replace git grep with fyr search in fyr-review lens-briefs reference (PROPOSAL-2026-12-19-0517-auto-harness-replace-git-grep-with-fyr-search-in)
- 2026-12-19 · [harness/proposal] Order task closure ahead of git push and forbid test-chained commits in release and close workflows (PROPOSAL-2026-12-19-0517-auto-harness-order-task-closure-ahead-of-git-pus)
- 2026-12-19 · [project/memory] Use scratch-built fyr binary with --home when landing unreleased CLI flags or subverbs (PROPOSAL-2026-12-19-0508-dream-project-use-scratch-built-fyr-binary-with)
- 2026-12-19 · [project/memory] Include state manifest bounds, TableCols guards, and version pins in brain.db and metrics.db schema bumps (PROPOSAL-2026-12-19-0508-dream-project-include-state-manifest-bounds-tabl)
- 2026-12-19 · [project/proposal] Graduate fyr verify -race contention sizing and Go-only verify.stamp rules into GUIDE-testing (PROPOSAL-2026-12-19-0318-auto-project-graduate-fyr-verify-race-contention)
- 2026-12-19 · [project/proposal] Codify go 1.24.4 no-toolchain pin and GO-2026-5024 wontfix rationale in ADR-029 and go.mod test (PROPOSAL-2026-12-19-0318-auto-project-codify-go-1-24-4-no-toolchain-pin-a)
- 2026-12-19 · [harness/proposal] Graduate /fyr-swarm 1-2 package slice budget and 96 KiB judge fallback into fyr-swarm skill (PROPOSAL-2026-12-19-0318-auto-harness-graduate-fyr-swarm-1-2-package-slic)
- 2026-12-19 · [harness/proposal] Add 15-call cold-reader blueprint traceability checklist to fyr-feature references (PROPOSAL-2026-12-19-0318-auto-harness-add-15-call-cold-reader-blueprint-t)
- 2026-12-19 · [project/memory] Smoke-test judge-panel edits live via isolated scratch --home and cross-subfamily fallback (PROPOSAL-2026-12-19-0307-dream-project-smoke-test-judge-panel-edits-live)
- 2026-12-19 · [project/memory] Avoid Stop-hook turn-end loops during background Go verification and add in-flight verify lock (PROPOSAL-2026-12-19-0307-dream-project-avoid-stop-hook-turn-end-loops-dur)
- 2026-12-19 · [project/procedure] Stage HEAD fyr check before self-hosted release gates and forbid mid-gate binary installs (PROPOSAL-2026-12-19-0000-dream-project-stage-head-fyr-check-before-self-h)
- 2026-12-19 · [harness/skill] skills/fyr-release/SKILL.md (4fbb0358…) (PROPOSAL-2026-12-19-0000-dream-harness-skills-fyr-release-skill-md-4fbb03)
- 2026-12-19 · [harness/procedure] Short-circuit empty bug queries and dereference annotated tags in review shard pre-flight (PROPOSAL-2026-12-19-0000-dream-harness-short-circuit-empty-bug-queries-an)
- 2026-12-18 · [project/proposal] Decouple remaining co-edited file pairs persisting after live co_activity GC (PROPOSAL-2026-12-18-0312-auto-project-decouple-remaining-co-edited-file-p)
- 2026-12-17 · [project/proposal] Profile and cap PreInvocation turn-vet tail latency and timeouts (PROPOSAL-2026-12-17-2111-auto-project-profile-and-cap-preinvocation-turn)
- 2026-12-17 · [project/proposal] Decouple real-home agy -p smoke verification from long-running fyr auto locks (PROPOSAL-2026-12-17-2111-auto-project-decouple-real-home-agy-p-smoke-veri)
- 2026-12-17 · [project/memory] fyr verify and fyr land run go test -race exclusively so !race guards are unexecuted (PROPOSAL-2026-12-17-1706-dream-project-fyr-verify-and-fyr-land-run-go-tes)
- … +3 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
