# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Active plan:** `PLAN-2026-12-18-1907-plan-v11-8-2-project-audit-p2-hardening-ratchets` — Wave 1 (`/fyr-swarm`: Phases 1A, 1B, 1C)
- [ ] Phase 1A — Python Workflows Hardening, Redaction Parity & Modularization (`F-02`, `F-04` split, `F-14`, `F-15`, `F-16`; `who: AI`)
- [ ] Phase 1B — Data Provenance, SQLite Consistency & GC Safety (`F-08`, `F-09`, `F-10`, `F-11`, `F-12`; `who: AI`)
- [ ] Phase 1C — Test Reality, Docs Parity & Executable Ratchets (`F-01`, `F-03`, `F-04` ratchet, `F-05`, `F-06`, `F-07`, `F-13`; `who: AI`)

## Next

- Phase 2 — Wave 1 Landing, Ceiling Tightening, Review, Security & Full Verify (`who: AI`)
- Phase 3 — Cut patch release `/fyr-release v11.8.2` (`who: user`)

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
- 2026-12-18 · [project/proposal] Decouple remaining co-edited file pairs persisting after live co_activity GC (PROPOSAL-2026-12-18-0312-auto-project-decouple-remaining-co-edited-file-p)
- 2026-12-17 · [project/proposal] Profile and cap PreInvocation turn-vet tail latency and timeouts (PROPOSAL-2026-12-17-2111-auto-project-profile-and-cap-preinvocation-turn)
- 2026-12-17 · [project/proposal] Decouple real-home agy -p smoke verification from long-running fyr auto locks (PROPOSAL-2026-12-17-2111-auto-project-decouple-real-home-agy-p-smoke-veri)
- 2026-12-17 · [project/memory] fyr verify and fyr land run go test -race exclusively so !race guards are unexecuted (PROPOSAL-2026-12-17-1706-dream-project-fyr-verify-and-fyr-land-run-go-tes)
- 2026-12-17 · [project/proposal] Split high-churn production files exceeding the 350-line modularity limit (PROPOSAL-2026-12-17-1621-auto-project-split-high-churn-production-files-e)
- 2026-12-17 · [project/proposal] Diagnose 53.6% judge fail rate and cover intent denied_actions precedence (PROPOSAL-2026-12-17-1621-auto-project-diagnose-53-6-judge-fail-rate-and-c)
- 2026-12-17 · [harness/proposal] Trigger planned compaction before 300k token knee and tighten subagent budgets (PROPOSAL-2026-12-17-1621-auto-harness-trigger-planned-compaction-before-3)
<!-- fyr:auto-proposals:end -->
