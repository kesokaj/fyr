# TODO

<!-- Single active-work index (ADR-541/ADR-548). Empty TODO.md means zero remaining active work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Queued global proposals are projected separately into DREAM.md (ADR-548). -->

## Now

Wave 4 — Phase 4: Docs parity, full verify, multi-lens review & plan close (`PLAN-2026-12-25-1703-plan-field-telemetry-remediation-client-field-re`):
- [ ] Sync `docs/cli-reference.md`, `features/dream-and-auto.md`, `SDD.md`, `TDD.md`, and `SPEC-fyr-gc` / `SPEC-fyr-metrics` (if any interface/surface changed) and confirm `fyr check` exits `0`
- [ ] Run full `fyr verify` (`gofmt`, `go vet ./...`, `go test -race -timeout 30m ./...`, `fyr check`) and bundled `workflows/review_parallel.py` (`--code --docs --security`) over `v11.14.2..HEAD`; fix any high/medium findings and re-verify
- [ ] Close plan record, clear `TODO.md` `## Now`, run `fyr record sync-todo`, commit, push, and store closing handoff
- [ ] Checkpoint — verify: `fyr verify` (`verify: PASS` on pushed `main`)

## Next

## Backlog

- [ ] 2026-12-25 `BUG-008`: Fix `agy --agent fyr-judge` concatenated double-JSON `response` causing `ParseJudgeVerdict` `unexpected trailing tokens in judge JSON` (`internal/isolate/worker/judge_parse.go`, `internal/isolate/worker/judge.go`) — source: `BUG-008` (Wave 2)

