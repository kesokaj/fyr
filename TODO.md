# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

- `PLAN-2026-12-13-1754-plan-3-sandbox-judge-panel-2026-12-13` — Wave 1 (Phase 1 `internal/models/` + Phase 2 `internal/metrics/`):
  - [ ] Phase 1 — Multi-seat diverse model selection (`internal/models/`)
  - [ ] Phase 2 — Metrics `v15` panel schema & attribution (`internal/metrics/`)

## Next

- Wave 2: Phase 3A (`internal/gate/` panel engine) + Phase 3B (`cmd/fyr/verb_models.go --panel 3`)
- Wave 3: Phase 4A (`cmd/fyr/verb_gate.go` panel CLI + E2E) + Phase 4B (`workflows/phase_loop.py` forwarding & `ESCALATE`)
- Phase 5: Coordinator docs, specs, `PRD.md` citations, review, security, `fyr verify`

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
