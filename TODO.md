# TODO

<!-- Now is the active phase and mirrors its plan record's boxes, updated in the commit that ticks them; on a
     conflict the plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled
     ideas, one line each, dated, with their source. An action only the operator can take goes in the newest
     handoff's Next Steps. -->

## Now

Phase 1A — Leaf Compact Ledger, SessionState, and `search.db` v14 Migration (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`):
- [ ] Add leaf compact-ledger atomic 0600 no-symlink IO + unit/must-fail tests under `internal/trail/`
- [ ] Extend `readledger.SessionState` (`LastReprimedGeneration`, `LastActualTokens`, `LastModel`, `PlannedCompactGen`, `PlannedCompactAt`, `PlannedCompactions`, `EmergencyCompactions`) in `internal/readledger/ledger.go`
- [ ] Bump `search.db` schema `"13"` -> `"14"` + in-place `migrateV13ToV14` (7 columns including `last_model`) + compact-state helpers under `internal/search/`
- [ ] Checkpoint — Phase 1A green (`internal/search/` 34/35, `internal/trail/` 14/35)

## Next

- Wave 2 (parallel): Phase 2A-1 (hooks exact tokens, PreToolUse sync, rehydration), Phase 2B (`checkpoint` CLI & gate engine), Phase 2C (metrics planned vs emergency split) (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`).
- Wave 2b: Phase 2A-2 (mid-turn pre-compact compass sensor & updated knee cues) (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`).
- Wave 3: Phase 3A (context/rules/skills/docs) + Phase 3B (coordinator PRD pins, specs, scratch `agy` smoke, eval, reviews & close) (`PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`).

## Backlog

- 2026-11-29 — Follow up Way 2: optional zero-touch CLI outer-loop driver (`agy --input-format stream-json` / `--conversation -p`) automating bare `/compact` across single-conversation feature phases once Way 1 proves live (source: `PLAN-2026-11-29-1613-plan-controlled-pre-compaction-for-single-conver`, D11).
- 2026-11-29 — Follow up `v9.15.0` preflight low nits: handle `"SYMLINK:"` digests in `internal/trail/intent_stamp.go` (`intentStampMatchTouchedEntry`) for parity with `intentDigestFile`, and exempt `fyr check-intent` from first-retry `[CHURN_BREAKER]` denial in `internal/hooks/hook_churn.go` (`churnEvaluateBreach`) (source: `REVIEW-2026-11-29-1536-preflight-v9-15-0`).
- 2026-11-28 — Follow up `v9.14.0` preflight low nits: `convRunPrune` `--json` error parity, `StampAttempt`/env cleanup in `sessionStartRetention`, retired relay banner wording in `internal/hooks`, and advisory `conversations`/`SPEC-fyr-conversations` mentions in `README.md`, `Workflow.md`, `features/hooks-and-ast-graph.md`, and `areas.md` (source: `REVIEW-2026-11-28-2328-preflight-v9-14-0`).
- 2026-11-28 — Unexport internal-only helpers across Phase 4 extracted subpackages (`internal/symgraph`, `internal/hooks`, `internal/metrics/{report,ingest,show}`, `internal/readledger`, `internal/vet`, `internal/isolate/{acp,creds}`, `internal/sim`) and move parent white-box tests into owning subpackages; remove test-only `defaultPorts` fallback from `internal/auto/ports.go` (source: `reviewer-phase4-2026-11-28.md` M1/M2).
- 2026-11-23 — Re-run 7-day post-v9.11.0 telemetry check (`PreInvocation` timeout %, `n=0` `Search:Grep`, steps `>= 150k`, tokens/turn) 7 days after `v9.11.0` reaches real `$HOME` (source: `RETRO-2026-11-23-1840-post-v9-7-day-telemetry-retro-v9-0-0-2026-11-23`).
