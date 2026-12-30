# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Phase 13 (Closeout — Benchmark, Review, Security, Eval, Docs & Handoff; `coordinator-only: yes`) of `PLAN-2026-12-29-1742-plan-post-v12-0-0-backlog-remediation-and-test-s`:

- [x] Idle `GOMAXPROCS=8 fyr verify` benchmark vs `467 s` baseline + `go test -count=1 .` (`who: AI`)
- [x] Bundled `reviewer` (`--code --docs`) and `security` over `v12.0.0..HEAD` (`who: AI`)
- [x] Targeted isolated `fyr eval review reviewer fyr-audit` + `python3 -B skills/project-audit/scripts/preflight_scan.py --help` (`who: AI`)
- [x] Prune resolved Backlog Items 3, 5, 6, 7, run `fyr record sync-todo`, commit & push `main`, and run `/fyr-handoff` (`who: AI`)
- [ ] Real-home install (`fyr install`) and operator-tagged release cutover (`who: user`)

## Next

## Backlog
