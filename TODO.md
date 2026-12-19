# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

## Next

## Backlog

- 2026-12-19 · Operator request: delete `skills/frontend-ui-economist` (sweep all refs/tests/README skill count), `/fyr-bug` fix the two `v11.9.0` sandbox bugs (skip `PreToolUse` `[CLAMPED]` read hook for image/binary files `.png`/`.jpg`/`.jpeg`/`.webp`/`.gif`/`.heic`/`.heif`; remove backticks from optional `docs/design/inspiration/` in `skills/fyr-init-project/assets/DESIGN.md:41`), reinstall `fyr` from clean pushed `main` (`DEPLOY-local`), and rebuild `.agents/scratch/design-sandbox` without `frontend-ui-economist` verifying direct in-repo `read_file` on PNGs (report: `v11-9-0-sandbox-report.md`, `HANDOFF-2026-12-19-1358-remove-economist-and-fix-v11-9-0-bugs`)
- 2026-12-19 · Delegate baseline promotion in `skills/frontend-slate-ui/SKILL.md:122` (plus sibling parity in `skills/frontend-ui-economist/SKILL.md:21`, `skills/frontend-ui-modern/SKILL.md:23,72`) to `/fyr-design baseline promote <dir>` after explicit operator approval with `test -L`/regular-file, containment, `.svg`, and `Status: current` checks; align `DESIGN.md` `and` vs `or` (`SKILL.md:33`), `.agents/scratch/ui-mockups/round-<n>/` + `@1x`/WebP `<= 500 KiB` capture (`SKILL.md:117,122`), and `<project>/` prefix-strip note (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Harden `internal/check/design.go`: resolve `File` header column instead of `cells[2]` and scope `###` subsections (`:90-101,137-146`), unwrap non-placeholder `<...>` and repeated `././` prefixes (`:17,249-264`), sanitize control characters in `design-ref` findings/notes (`:183-191,205-207,221-223`), and drop stale Phase 1 comment in `init_project_test.go:419-420` (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Traverse `docs/design/references` via `os.OpenRoot(top)` (closing `os.Lstat`-to-`os.ReadDir` TOCTOU window, optional entry cap and fenced-block skip) in `internal/brain/resume.go:170-219` (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Harden `DESIGN.md` `Capture command:` and promotion guidance in `skills/fyr-design/SKILL.md:51,62,64,65` (confirm beyond `HEAD`-relative diff on first-run/unreviewed repos, narrow `<dir>` default + `test -f`, add `docs/design/inspiration/` to destination `test -L` list, reconcile `.svg` copyable list vs active-XML caution) and `agents/verifier/agent.md:13,25` (`<...>` placeholder fallback, `test -L` before `view_file`, output containment inside `.agents/scratch/ui-mockups/`, indirect helper-script quote-gate) (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Docs freshness (`v11.9.0`): update `README.md:153` (`36-skill` → `37-skill` catalog), add optional `DESIGN.md` to `docs/glossary.md:41` Track 1, update `--out ui-mockups/` → `.agents/scratch/ui-mockups/round-<n>` in `skills/frontend-ui-modern/references/workflow.md:96,110,116,136,156`, and note optional `DESIGN.md` / `fyr resume` summary in `README.md:104,127,262` and `SPEC-fyr-record` (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Pre-existing `skills/frontend-slate-ui/SKILL.md:10,39-51`: plan Angular 20 LTS EOL (`2026-11-28`) upgrade and pin exact patch versions for floating major npm tags (`left: operator`, `REVIEW-2026-12-19-1301-release-v11-9-0`)
- 2026-12-19 · Pre-existing parallel `-race` load flakes: `internal/dream/call_test.go:59,85` (`ETXTBSY` on freshly written temp `holder` script) and `internal/search/hook_safety_test.go:85` (`259–268ms` wall-clock vs `250ms` deadline under full `-race ./...` CPU contention) (observed during `PLAN-2026-12-19-1016` Phase 1/2 `fyr land`)

- 2026-12-18 · Quoted Azure/storage key assignments (`accountkey`, `sharedaccesskey`, `storage_key`) bypass Python `redact_text`/`redact_value` in `workflows/fyr_wf_redact.py:20-25,57` vs Go `internal/redact/redact.go:174` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Thread `ctx`, return error, and check `rows.Err()` in `internal/metrics/state_io_export.go:568-589 (schemaTableCols)` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Fail closed in unbound `workflows/fyr_wf_{artifacts,headless,routing}.py` stubs before `_bind_deps()`; validate `route["model"]`, wrap `unwrap_agy_json` errors, and note/stdin `-p` argv exposure in `workflows/fyr_wf_headless.py:81,268-272`; warn/stream `> 8 MiB` artifacts in `workflows/fyr_wf_artifacts.py:97-101,153-155` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Add PID+random hex and `(st_dev, st_ino)` unlink check for `intent-*.txt` in `workflows/phase_loop.py:587-626,666-676`, reject `..` in `base_ref` (`:385`), and remove test-only `_write_intent_file` wrapper (`:628-631`) (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Low/advisory hardening & test-hygiene batch: `internal/eval/skill_load.go:251-333` (raw-byte spoofability, quadratic scan budget, `4096`B window, dead `keyEnd < 0`), `internal/state/import.go:20-22,203-220,291-299` (two-DB doc wording, `-wal` `Lstat` errors, JSON `null` `env.Row`), `internal/metrics/state_io_export.go:234,257,359,440,483,540` (clip `RepoID`/`CriterionHash`, `trials.started_at` ms), `internal/brain/state_io.go:165-224` (validate `simExp` before `openStore`), `workflows/fyr_wf_artifacts.py:175,203` (remove `os.umask`), `workflows_test.go:3451-3476`, `internal/metrics/state_io_test.go:510-539`, `internal/harness/audit_parity_test.go:286-291`, `internal/isolate/landlock_linux_test.go:260` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Docs freshness: bump `Last updated` and `T10`/`T26`/`T29` details in `TDD.md:4,110,240,262`, `SDD.md:4`, and `SPEC-fyr-metrics` (`left: operator`, `REVIEW-2026-12-18-2104-release-v11-8-2`)
- 2026-12-18 · Low/advisory follow-ups from `REVIEW-2026-12-18-2047-review-v11-8-1-8a55809e-merged-code-docs-securit`: avoid per-call `_mod_headless` global mutation in `workflows/fyr_workflow_lib.py:114-145`, tighten URL-credential regex backtracking in `workflows/fyr_wf_redact.py:76-77`, and trim dead `keyEnd < 0` branch in `internal/eval/skill_load.go:331-333`

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-19 · [harness/proposal] Scope retro-lite transcript selection to target workspace root and reconcile auto.proposals_written (PROPOSAL-2026-12-19-0811-auto-harness-scope-retro-lite-transcript-selecti)
- 2026-12-19 · [harness/proposal] Require fyr ast --contracts and --slice before Go symbol search in golang and feature skills (PROPOSAL-2026-12-19-0811-auto-harness-require-fyr-ast-contracts-and-slice)
- 2026-12-19 · [harness/proposal] Replace ad-hoc sqlite3 brain.db queries with fyr report and fyr record CLI commands in skills (PROPOSAL-2026-12-19-0811-auto-harness-replace-ad-hoc-sqlite3-brain-db-que)
- 2026-12-19 · [harness/proposal] Harden fyr-release CLI log smoke check against grep exit codes 1 and 2 and avoid echo-piped records (PROPOSAL-2026-12-19-0811-auto-harness-harden-fyr-release-cli-log-smoke-ch)
- 2026-12-19 · [harness/proposal] Exclude fyr resume memory listings from SessionDigest Decisions and Errors extraction (PROPOSAL-2026-12-19-0811-auto-harness-exclude-fyr-resume-memory-listings)
- 2026-12-19 · [harness/proposal] Eliminate judge denied_actions tool attempts via no-tool mode and pre-bundled AST contracts (PROPOSAL-2026-12-19-0811-auto-harness-eliminate-judge-denied-actions-tool)
- 2026-12-19 · [project/memory] Order CLI verb registration ahead of PRD/doc verb prose and lease all verb ratchets (PROPOSAL-2026-12-19-0801-dream-project-order-cli-verb-registration-ahead)
- 2026-12-19 · [harness/rule] Scrub and redact secrets before string truncation or control-char normalization (PROPOSAL-2026-12-19-0801-dream-harness-scrub-and-redact-secrets-before-st)
- 2026-12-19 · [harness/skill] skills/fyr-swarm/SKILL.md (ce4bf8ec…) (PROPOSAL-2026-12-19-0708-dream-harness-skills-fyr-swarm-skill-md-ce4bf8ec)
- 2026-12-19 · [harness/procedure] Redact untruncated inputs before UTF-8 clamping and re-clamp after redaction (PROPOSAL-2026-12-19-0708-dream-harness-redact-untruncated-inputs-before-u)
- 2026-12-19 · [harness/procedure] Close deleted-symbol Files leases with fyr ast --affected and cap /fyr-swarm slices at <=6 files (PROPOSAL-2026-12-19-0708-dream-harness-close-deleted-symbol-files-leases)
- 2026-12-19 · [project/proposal] Decompose >350-LOC hotspot files and replace implicit schema/CLI co-edits with AST contracts (PROPOSAL-2026-12-19-0517-auto-project-decompose-350-loc-hotspot-files-and)
- 2026-12-19 · [project/proposal] Bound PreInvocation R3 pivot-seeding latency to stop turn-vet timeouts (PROPOSAL-2026-12-19-0517-auto-project-bound-preinvocation-r3-pivot-seedin)
- 2026-12-19 · [project/proposal] Block fyr continue auto-spawn when next plan phase or Kickoff requires who: user or /fyr-release (PROPOSAL-2026-12-19-0517-auto-project-block-fyr-continue-auto-spawn-when)
- 2026-12-19 · [harness/proposal] Replace git grep with fyr search in fyr-review lens-briefs reference (PROPOSAL-2026-12-19-0517-auto-harness-replace-git-grep-with-fyr-search-in)
- 2026-12-19 · [harness/proposal] Order task closure ahead of git push and forbid test-chained commits in release and close workflows (PROPOSAL-2026-12-19-0517-auto-harness-order-task-closure-ahead-of-git-pus)
- 2026-12-19 · [project/memory] Use scratch-built fyr binary with --home when landing unreleased CLI flags or subverbs (PROPOSAL-2026-12-19-0508-dream-project-use-scratch-built-fyr-binary-with)
- 2026-12-19 · [project/memory] Include state manifest bounds, TableCols guards, and version pins in brain.db and metrics.db schema bumps (PROPOSAL-2026-12-19-0508-dream-project-include-state-manifest-bounds-tabl)
- 2026-12-19 · [project/proposal] Graduate fyr verify -race contention sizing and Go-only verify.stamp rules into GUIDE-testing (PROPOSAL-2026-12-19-0318-auto-project-graduate-fyr-verify-race-contention)
- 2026-12-19 · [project/proposal] Codify go 1.24.4 no-toolchain pin and GO-2026-5024 wontfix rationale in ADR-029 and go.mod test (PROPOSAL-2026-12-19-0318-auto-project-codify-go-1-24-4-no-toolchain-pin-a)
- … +14 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)
<!-- fyr:auto-proposals:end -->
