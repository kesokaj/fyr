# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

- **Wave 1 (Phases 1A, 1B, 1C) — Foundation & Workflow Seam (`PLAN-2026-11-28-2359-plan-autonomous-mid-flight-intent-drift-checking`, `ADR-539`):**
  - [ ] Phase 1A: Add `internal/trail/intent_stamp.go` + `internal/trail/lease.go` (thin wrapper in `internal/gate/lease.go`) and custom `JSONSchema` / `ParseIntentVerdict` in `internal/isolate/worker/judge*.go`
  - [ ] Phase 1B: Migrate `search.db` in place to `schemaVersion = "13"` (`watchdog_ring` `target_path`, `turn_num`, `completed`, `ts_ms`)
  - [ ] Phase 1C: Integrate opt-in `check_intent` / `intent_criterion` round gating in `workflows/phase_loop.py`

## Next

- Wave 2 (Phases 2A-1 | 2A-2 | 2B): Tier 1 Watchdog/Churn/Lease + Compass/Stop hooks and Tier 2 `internal/gate/intent_check` engine
- Wave 3 (Phase 3): `fyr check-intent` CLI verb (`cmd/fyr/verb_check_intent.go`), `docs/cli-reference.md`, and live workflow CLI test
- Wave 4 (Phases 4A + 4B): `PRD.md` test pins, `SDD`/`TDD`/`README`/`features`/skills/`SPEC` updates, full `fyr verify`, `reviewer`/`security`, and plan close

## Backlog

- 2026-11-28 — Follow up `v9.14.0` preflight low nits: `convRunPrune` `--json` error parity, `StampAttempt`/env cleanup in `sessionStartRetention`, retired relay banner wording in `internal/hooks`, and advisory `conversations`/`SPEC-fyr-conversations` mentions in `README.md`, `Workflow.md`, `features/hooks-and-ast-graph.md`, and `areas.md` (source: `REVIEW-2026-11-28-2328-preflight-v9-14-0`).
- 2026-11-28 — Unexport internal-only helpers across Phase 4 extracted subpackages (`internal/symgraph`, `internal/hooks`, `internal/metrics/{report,ingest,show}`, `internal/readledger`, `internal/vet`, `internal/isolate/{acp,creds}`, `internal/sim`) and move parent white-box tests into owning subpackages; remove test-only `defaultPorts` fallback from `internal/auto/ports.go` (source: `reviewer-phase4-2026-11-28.md` M1/M2).
- 2026-11-23 — Re-run 7-day post-v9.11.0 telemetry check (`PreInvocation` timeout %, `n=0` `Search:Grep`, steps `>= 150k`, tokens/turn) 7 days after `v9.11.0` reaches real `$HOME` (source: `RETRO-2026-11-23-1840-post-v9-7-day-telemetry-retro-v9-0-0-2026-11-23`).
