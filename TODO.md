# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 3B — `PLAN-2026-12-26-2106-plan-backlog-dream-queue-zero-out-2026-12-26` — Multi-Lens Review (`--code --docs --security`), Remediation & Plan Close:

- [ ] Run pre-review docs parity sweep and `workflows/review_parallel.py` (`--code --docs --security`) over `v11.15.1..HEAD`; fix any blocking or medium findings (re-running `fyr verify` bare if any source file changed)
- [ ] Checkpoint — close this plan (`[x]`/`[-]`), clear `TODO.md` `## Now` and `## Backlog`, confirm `fyr record sync-todo` (`0` remaining `2026-12-26` proposals; note `11` newly arrived `2026-12-27` overnight proposals left open per `D23`), commit & push clean `main`, and run closing `/fyr-handoff`

## Next

## Backlog

