# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 2A — SPEC Parity, Full Verify & Live `BUG-008` Judge/Intent Proof (`PLAN-2026-12-26-1350-plan-bug-008-judge-fix-v11-15-0-backlog-remediat`)

- [ ] Update `SPEC-fyr-conversations`, `SPEC-fyr-pre-hook-coordinator`, and `SPEC-fyr-sim` in `brain.db` for `v11.15.0` parity (`fyr check`: 0 findings)
- [ ] Run full `fyr verify` on landed `main` so `.agents/scratch/verify.stamp` is current on `HEAD`
- [ ] Run live scratch-home E2E proof of `BUG-008` fix (`fyr-bug008 gate --max-lines 4000 --judge` & `check-intent --json`, clean up binary, `fyr gc mark`)
- [ ] Graduate `BUG-008` (`status: graduated`) citing root cause, fix `path:start-end (Symbol)`, unit tests, and live scratch E2E proof
- [ ] Checkpoint (`fyr check && git status --short`)

## Next

- Phase 2B — Multi-Lens Review, Fixes, Backlog Cleanup & Plan Close (`PLAN-2026-12-26-1350-plan-bug-008-judge-fix-v11-15-0-backlog-remediat`)
- Phase 3 — Cut & Publish `v11.15.1` Patch Release (`who: user`; explicit operator turn only)

## Backlog

- [ ] 2026-12-25 `BUG-008`: Fix `agy --agent fyr-judge` concatenated double-JSON `response` causing `ParseJudgeVerdict` `unexpected trailing tokens in judge JSON` (`internal/isolate/worker/judge_parse.go`, `internal/isolate/worker/judge.go`) — source: `BUG-008` (Wave 2)
- [ ] 2026-12-26 Harden `skills/fyr-field-report/references/queries.md` Section 5 gate: check `${PIPESTATUS[0]}` (`rc >= 2` fails closed) with `LC_ALL=C`, use `grep -rniE` in Check #2, and gate Check #5 report-file checks on `[ -f "$HOME/.config/fyr/metrics.db" ]` (`metrics_db_missing` branch) — source: `REVIEW-2026-12-26-1125-release-v11-15-0`
- [ ] 2026-12-26 Clean up v11.15.0 low code/test nits: return `(bool, error)` from `gcSandboxHasLabeledDescendant` and record non-`ErrNotExist` `Lstat` errors in `gcRecordUnlabeledDevEvalSubdir` (`internal/gc/sweep_sandbox.go:101-121,266,338-340`), prune unused `fallback` param in `classify_phase_halt_code` (`workflows/fyr_wf_routing.py:570-588`), reject `orchestrator(...)` in `normalizePairingModel` (`internal/metrics/judge_verdicts.go:326-346`), raise `skills_diet_test.go:249` floor `36` -> `37`, and split `internal/metrics/{agy,diagnostics}_test.go` (> 600 LOC) — source: `REVIEW-2026-12-26-1125-release-v11-15-0`
- [ ] 2026-12-26 Sync v11.15.0 advisory SPEC/skill prose parity: document `2 MiB` `SessionStart` Path B cap & `<= 800`-line spilled/scratch clamp relief in `SPEC-fyr-conversations` / `SPEC-fyr-pre-hook-coordinator`, document dream refused paths + `"blocked"` `background_runs` outcome in `SPEC-fyr-sim`, and align `workflows/review_parallel.py:258` + `skills/review-standards/SKILL.md` § 9 with call-32/40 headroom and `<= 400–600` / `<= 800` read windows — source: `REVIEW-2026-12-26-1125-release-v11-15-0`

