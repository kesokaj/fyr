# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

Phase 2A-2 — Mid-Turn `[PRE_COMPACT_DUE]` Compass Sensor & Updated Knee Cues (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`):
- [ ] Add `PreCompactSoftKneePercent = 80` check in `internal/hooks/hook_compass.go` (`compassEvaluateMidTurnCtx`, before `lastVet` intent skip, sharing `__knee_warn__:<knee>:<bucket>` at 100% knee) + `TestMidTurnPreCompactDue`
- [ ] Update `ContextKneeHandoffCue` (`telemetry_json.go`) and `DedupContextKneeWarning` (`process_artifact.go`) to present `fyr checkpoint save` + `/compact <focus>` alongside `/fyr-handoff` + tests
- [ ] Checkpoint — All hooks, telemetry, compass, and latency tests PASS

## Next

- Wave 3: Phase 3A — Harness context, rules, skills, and human docs (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`).
- Phase 3B — Coordinator PRD pins, trail specs, live `/compact` smoke, changed-skill `fyr eval`, reviews & close (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`).
- Release `v9.16.0` via `/fyr-preflight v9.16.0` after Phase 3B closes.

## Backlog

- 2026-11-29 — Follow up Way 2: optional zero-touch CLI outer-loop driver (`agy --input-format stream-json` / `--conversation -p`) automating bare `/compact` across single-conversation feature phases once Way 1 proves live (source: `PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`, D11).
- 2026-11-29 — Follow up `v9.15.0` preflight low nits: handle `"SYMLINK:"` digests in `internal/trail/intent_stamp.go` (`intentStampMatchTouchedEntry`) for parity with `intentDigestFile`, and exempt `fyr check-intent` from first-retry `[CHURN_BREAKER]` denial in `internal/hooks/hook_churn.go` (`churnEvaluateBreach`) (source: `REVIEW-2026-11-29-1536-preflight-v9-15-0`).
- 2026-11-28 — Follow up `v9.14.0` preflight low nits: `convRunPrune` `--json` error parity, `StampAttempt`/env cleanup in `sessionStartRetention`, retired relay banner wording in `internal/hooks`, and advisory `conversations`/`SPEC-fyr-conversations` mentions in `README.md`, `Workflow.md`, `features/hooks-and-ast-graph.md`, and `areas.md` (source: `REVIEW-2026-11-28-2328-preflight-v9-14-0`).
- 2026-11-28 — Unexport internal-only helpers across Phase 4 extracted subpackages (`internal/symgraph`, `internal/hooks`, `internal/metrics/{report,ingest,show}`, `internal/readledger`, `internal/vet`, `internal/isolate/{acp,creds}`, `internal/sim`) and move parent white-box tests into owning subpackages; remove test-only `defaultPorts` fallback from `internal/auto/ports.go` (source: `reviewer-phase4-2026-11-28.md` M1/M2).
- 2026-11-23 — Re-run 7-day post-v9.11.0 telemetry check (`PreInvocation` timeout %, `n=0` `Search:Grep`, steps `>= 150k`, tokens/turn) 7 days after `v9.11.0` reaches real `$HOME` (source: `RETRO-2026-11-23-1840-post-v9-7-day-telemetry-retro-v9-0-0-2026-11-23`).
