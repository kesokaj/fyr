# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

**Wave 1 (`PLAN-2026-12-14-1525-plan-auto-handoff-continuation-2026-12-14` — Phase 1: Loopback `CreateConversation` client, continuation store & RO session metadata):**
- [ ] Add `CreateRequest`, `CreatePromptItem`, `CreateResponse`, `Creator`, `ErrSandboxBlocked`, and `HTTPClient.Create` in `internal/conversations/client.go` with `httptest` tests
- [ ] Add strict zero-SQLite `~/.config/fyr/continuation.json` config and `no-auto-handoff` sentinel checks in `internal/conversations/continuation_config.go`
- [ ] Add `flock`-locked `~/.config/fyr/continuation/{chains.json,continuation.lock,continuation.log}` lineage store in `internal/conversations/continuation_chains.go`
- [ ] Add read-only `SessionLastModel` and `SessionAgentRole` in `internal/search/compact_state.go`
- [ ] Checkpoint — `go test -race ./internal/conversations ./internal/search && go test -count=1 .`

## Next

- Wave 2 (`Phase 2a` || `Phase 2b`): `internal/gate/spawn*.go` guardrails/redaction/model resolution & `internal/hooks/` pre-compact/knee cues
- Wave 3 (`Phase 3`): `cmd/fyr/verb_continue.go`, `status.go`, `help_text.go`, `docs/cli-reference.md`
- Wave 4–5 (`Phase 4a` || `Phase 4b` -> `Phase 5` -> `Coordinator Close`): skills/rules/context, `GUIDE-eval.md` rows, docs/PRD trace, live `fyr eval`, reviews, closing handoff

## Backlog

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
