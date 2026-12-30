# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 13B (Closeout Part 2; `coordinator-only: yes`, `who: AI` -> final `who: user` cutover) of `PLAN-2026-12-30-1235-plan-workflow-speed-release-triage-testing-strat` (`ADR-551`):

- [ ] Phase 13B — Independent `reviewer` (`--code --docs`) + `security` over `v12.0.1..HEAD`, resolve high/medium findings with sibling-site sweeps, disposition low nits per 3-bucket triage (`who: AI`)
- [ ] Phase 13B — Targeted isolated `fyr eval --home ~/.config/fyr/dev/fyr-eval --runner isolate review reviewer release feature` (`4 of 4 PASS`, `who: AI`)
- [ ] Phase 13B — Close all `who: AI` plan boxes, sync `TODO.md`/`DREAM.md`, commit & push `main`, and run `/fyr-handoff` stopping cleanly at the `who: user` cutover box (`who: AI`)
- [ ] Phase 13B — Real-home `fyr install` from clean pushed `main` (`drift none`, warning-free `binary`) and operator-tagged release cutover (`/fyr-release v12.1.0`, `who: user`)

## Next

## Backlog
