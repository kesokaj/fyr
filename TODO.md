# TODO

<!-- Single pending-work index (ADR-541). Empty TODO.md means zero remaining work.
     Now mirrors the active plan phase's boxes, updated in the commit that ticks them; on a conflict the
     plan record wins. Next holds at most three phases, one line each. Backlog holds unscheduled ideas,
     open bugs, left: operator findings, undone who: user items, and [operator] per-machine actions, one
     line each, dated, with their source. Auto / Proposals is synced deterministically by fyr. -->

## Now

`PLAN-2026-12-16-1134-plan-v11-7-0-backlog-cleanup-v11-7-1-patch-relea` — Phase 3B (`operator-policy`, `who: user`):

- [ ] Apply strict Gemini 4 + Orchestrator policy to real `~/.config/fyr/models-policy.json` and switch `~/.config/fyr/continuation.json` `model_policy` to `"pick"`, then delete the `[operator]` row below and close `PLAN-2026-12-16-1134-plan-v11-7-0-backlog-cleanup-v11-7-1-patch-relea` so `TODO.md` is 100% empty

## Next

- Phase 3C (`release-v11-7-1`, `who: user`): operator runs `/fyr-release v11.7.1`

## Backlog

- 2026-12-16 — [operator] After `/fyr-release v11.7.0` installs the new binary, apply strict Gemini 4 + Orchestrator policy to real `~/.config/fyr/models-policy.json` (`disabled_families: ["anthropic","other"]`, `disabled_models: ["gemini-1*","gemini-2*","gemini-3*"]`, `allowed_models: ["gemini-4-*","gemini-pro-orchestrator*"]`, concrete `role_preferences`) and switch `~/.config/fyr/continuation.json` `model_policy` to `"pick"` (`who: user`, `PLAN-2026-12-15-2109-plan-model-level-policy-blocking-concrete-model`)

## Auto / Proposals

<!-- fyr:auto-proposals:start -->
<!-- fyr:auto-proposals:end -->
