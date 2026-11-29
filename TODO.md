# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

Phase 3B — Coordinator Pins, Trail Specs, Live `agy` Smoke, Changed-Skill Eval, Reviews & Close (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`):
- [ ] Update `PRD.md` `enforced by:` pins for newly landed tests, and update `SPEC-fyr-pre-hook-coordinator`, `SPEC-fyr-metrics`, and `GUIDE-testing` via `fyr record get/edit`
- [ ] Run scratch-home install + live `/compact <msg>` ordering smoke: `go run ./cmd/fyr install --home .agents/scratch/compact-smoke` then execute bare `agy` smoke in `.agents/scratch/compact-smoke` verifying `CHECKPOINT` / `PreInvocation` / `read_ledger` ordering
- [ ] Run changed-skill `fyr eval` rows (`fyr-handoff`, `fyr-feature`, `fyr-swarm` per `.agents/rules/eval-and-release.md`), run `fyr verify`, dispatch independent `reviewer` (`--code --docs`) and `security`, update `TODO.md`, and close

## Next

- Release `v9.16.0` via `/fyr-preflight v9.16.0` after Phase 3B closes.

## Backlog

- 2026-11-29 — Follow up Way 2: optional zero-touch CLI outer-loop driver (`agy --input-format stream-json` / `--conversation -p`) automating bare `/compact` across single-conversation feature phases once Way 1 proves live (source: `PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`, D11).
- 2026-11-29 — Follow up `v9.15.0` preflight low nits: handle `"SYMLINK:"` digests in `internal/trail/intent_stamp.go` (`intentStampMatchTouchedEntry`) for parity with `intentDigestFile`, and exempt `fyr check-intent` from first-retry `[CHURN_BREAKER]` denial in `internal/hooks/hook_churn.go` (`churnEvaluateBreach`) (source: `REVIEW-2026-11-29-1536-preflight-v9-15-0`).
- 2026-11-28 — Follow up `v9.14.0` preflight low nits: `convRunPrune` `--json` error parity, `StampAttempt`/env cleanup in `sessionStartRetention`, retired relay banner wording in `internal/hooks`, and advisory `conversations`/`SPEC-fyr-conversations` mentions in `README.md`, `Workflow.md`, `features/hooks-and-ast-graph.md`, and `areas.md` (source: `REVIEW-2026-11-28-2328-preflight-v9-14-0`).
- 2026-11-28 — Unexport internal-only helpers across Phase 4 extracted subpackages (`internal/symgraph`, `internal/hooks`, `internal/metrics/{report,ingest,show}`, `internal/readledger`, `internal/vet`, `internal/isolate/{acp,creds}`, `internal/sim`) and move parent white-box tests into owning subpackages; remove test-only `defaultPorts` fallback from `internal/auto/ports.go` (source: `reviewer-phase4-2026-11-28.md` M1/M2).
- 2026-11-23 — Re-run 7-day post-v9.11.0 telemetry check (`PreInvocation` timeout %, `n=0` `Search:Grep`, steps `>= 150k`, tokens/turn) 7 days after `v9.11.0` reaches real `$HOME` (source: `RETRO-2026-11-23-1840-post-v9-7-day-telemetry-retro-v9-0-0-2026-11-23`).
