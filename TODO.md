# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

- `PLAN-2026-12-13-2133-plan-v11-3-0-backlog-cleanup-hardening-tests-202` — v11.3.0 backlog cleanup & hardening tests (`workers: yes`, Wave 1 ready after cold-reader/interview)
  - [ ] Cold-reader check & operator `go` on Wave 1 (Phases 1–4)

## Next

- Wave 1 (parallel, disjoint leases): Phase 1 (`internal/gate` prompt/dissent fencing + tests), Phase 2 (`workflows/release_gate.py` prefix/log dedup + `workflows_edges_test.go`), Phase 3 (living docs v15 + judge-panel parity), Phase 4 (split `>600`-LOC `verb_models*` & `policy_evidence.go`)
- Wave 2: Phase 5 — sequential `fyr land`, `reviewer` (`--code --docs`) + `security`, `fyr verify`, clear `TODO.md`, and closing handoff

## Backlog

- [ ] 2026-12-13 — Replace `strings.Contains`/`Index` diff-fence heuristics in `internal/gate/{judge.go,judge_panel_exec.go}` with an explicit raw-diff field and single fence pass (`REVIEW-2026-12-13-2126-release-v11-3-0`, Security S3 #1)
- [ ] 2026-12-13 — Pass `s.Model` to `search.New(reason, s.Model)` and collapse `\r`/`\n` in single-line dissent header fields in `internal/gate/judge_panel_artifact.go` (`REVIEW-2026-12-13-2126-release-v11-3-0`, Security S3 #2)
- [ ] 2026-12-13 — Clean up unreachable `seenPrior[3]` / stale `Tries: 3` fixture in `internal/gate/judge_panel_test.go` (`REVIEW-2026-12-13-2126-release-v11-3-0`, Reviewer S3)
- [ ] 2026-12-13 — Pass explicit `--src-prefix=a/ --dst-prefix=b/` in `workflows/release_gate.py` `_diff_byte_weights`, deduplicate non-429 backup fallback log in `_run_stage`, and compare integer concurrency in `workflows_edges_test.go` (`REVIEW-2026-12-13-2126-release-v11-3-0`, Reviewer S1/S4)
- [ ] 2026-12-13 — Sync remaining `metrics.db` v14 references in `features/{delivery-and-customization,dream-and-auto}.md` and judge-panel parity notes in `Workflow.md` / `features/workflows-and-build-control.md` (`REVIEW-2026-12-13-2126-release-v11-3-0`, Reviewer S1 Docs)
- [ ] 2026-12-13 — Split `> 600`-LOC files (`cmd/fyr/verb_models.go`, `internal/metrics/policy_evidence.go`, `cmd/fyr/verb_models_test.go`) when next touched (`REVIEW-2026-12-13-2126-release-v11-3-0`, Reviewer S2)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
