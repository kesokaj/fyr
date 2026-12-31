# TODO

<!-- Track 3: shared human + agent contract (single active-work index; zero remaining active work when empty; ADR-541/ADR-548, ADR-549, ADR-552).
     One short row per entry; full details live in brain.db (fyr record get <ID>; activity log via fyr record log).
     Planned future epics belong in ROADMAP.md; queued global proposals project into DREAM.md. -->

## Now

Closeout Phase 5A (`coordinator-only: yes`) of `PLAN-2026-12-30-2319-plan-unify-fyr-triage-queue-front-door-short-row` (`ADR-552`):

- [ ] Scratch install (`--home .agents/scratch/home`, `fyr list`) & bare `fyr verify` (`who: AI`)
- [ ] Closing docs parity sweep + independent `reviewer` (`--code --docs`) and `security` over `v12.1.0..HEAD`, fix confirmed findings, store `REVIEW-*` (`who: AI`)
- [ ] Commit & push clean `main`, checkpoint real-home `fyr install` per `DEPLOY-local` § Operator steps, run `fyr record sync-todo` to refresh live `DREAM.md`, verify `fyr status` (`drift none`) & `fyr check` (`who: AI`)

## Next

- Phase 5B Closeout Part 2 (isolated `fyr eval --home ~/.config/fyr/dev/fyr-eval --runner isolate triage triage-dream dream retro`, close plan, clear `TODO.md` `## Now`, `/fyr-handoff`; `who: AI`)

## Backlog
