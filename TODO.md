# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

**Phase 3B — Multi-lens review (`--code --docs --security`), remediation & plan close** (`PLAN-2026-12-27-1311-plan-post-v11-16-0-backlog-dream-queue-preinvoca`, coordinator-only)
- [ ] Run `workflows/review_parallel.py` (`--code --docs --security`) across `v11.16.0..HEAD`, resolve all blocking and medium findings, and re-run `GOMAXPROCS=8 fyr verify`
- [ ] Close plan (tick boxes, clear `TODO.md` `## Now`, verify `DREAM.md` `## Auto / Proposals` and `TODO.md` `## Backlog` empty), commit, push `main`, and run `/fyr-handoff` (stopping before `/fyr-release`, which is operator-only)

## Next

## Backlog


