# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

- **Wave 4 (Phases 4A + 4B) — Docs, Skills, Spec Sync, Verification, Reviews & Close (`PLAN-2026-11-28-2359-plan-autonomous-mid-flight-intent-drift-checking`, `ADR-539`):**
  - [x] Phase 4A: Update `SDD.md`, `TDD.md`, `README.md`, `features/hooks-and-ast-graph.md`, `features/workflows-and-build-control.md`, `skills/{fyr-swarm,fyr-feature,fyr-bug}/SKILL.md`, and `skills/fyr-harness-audit/references/areas.md` (`ADR-539`)
  - [ ] Phase 4B: Apply `PRD.md` `R0`/`R3` test pins, sync `SPEC-fyr-pre-hook-coordinator`, run full `fyr verify`, `golangci-lint`, scratch install parity, E2E golden-path + edge-case checks, `reviewer` + `security`, clear `TODO.md` `## Now`, and close plan

## Next

## Backlog

- 2026-11-28 — Follow up `v9.14.0` preflight low nits: `convRunPrune` `--json` error parity, `StampAttempt`/env cleanup in `sessionStartRetention`, retired relay banner wording in `internal/hooks`, and advisory `conversations`/`SPEC-fyr-conversations` mentions in `README.md`, `Workflow.md`, `features/hooks-and-ast-graph.md`, and `areas.md` (source: `REVIEW-2026-11-28-2328-preflight-v9-14-0`).
- 2026-11-28 — Unexport internal-only helpers across Phase 4 extracted subpackages (`internal/symgraph`, `internal/hooks`, `internal/metrics/{report,ingest,show}`, `internal/readledger`, `internal/vet`, `internal/isolate/{acp,creds}`, `internal/sim`) and move parent white-box tests into owning subpackages; remove test-only `defaultPorts` fallback from `internal/auto/ports.go` (source: `reviewer-phase4-2026-11-28.md` M1/M2).
- 2026-11-23 — Re-run 7-day post-v9.11.0 telemetry check (`PreInvocation` timeout %, `n=0` `Search:Grep`, steps `>= 150k`, tokens/turn) 7 days after `v9.11.0` reaches real `$HOME` (source: `RETRO-2026-11-23-1840-post-v9-7-day-telemetry-retro-v9-0-0-2026-11-23`).
