---
trigger: model_decision
description: "Apply when invoking subagents or /fyr-swarm, picking models via fyr models, or running fyr eval."
---

# Agy dispatch

- Resolve models via `fyr models --pick <role>` (`--tier` deprecated no-op; `--explain`, `--refresh`, `--offline`; `models-overrides.json`; `fyr models policy show|set|reset|suggest|check`) — never hardcode IDs/tiers. Check `agy -p "/usage"` before `/fyr-swarm`/`fyr eval`.
- Policy (`models-policy.json`): `disabled_models`/`allowed_models` globs, `rank_feed`, hybrid `role_preferences` (`model`, `fallback_models`, `subfamily`, `effort`); `judge`/`reviewer`/`verifier` cross-family at `>= 20%` wk / `>= 30%` 5h Anthropic quota, else cross-subfamily.
- Host guards: omit `Model`/`inherit` on `invoke_subagent` (concrete/orchestrator & `browser`); pin concrete models in `swarm`/workflows. Blocks policy-denied models & `flash` aliases (`[MODEL_POLICY]`), bare-tier `CreateConversation`, and warns `[MODEL_POLICY_VIOLATION]`.
- Wait & progress: pass `.agents/scratch/agents/` artifact path, tool budget, and early-artifact duty (`"report only"` scopes source, not artifact). End the turn silently to await wakeups — never poll `manage_task` (`agy -p` stays in turn via `manage_subagents`/`ls`/`fyr watch`, no shell loops); 1-line update every ~5m on long waves, reserving `> **fyr**` for final turn.
- Hang watchdog & judging: `schedule(DurationSeconds: 300+, TimerCondition: "<child-id>")` only for long `-race`/workflow runs; diagnose hangs via `fyr watch --check --conv <id> --json`; gate via `fyr gate --judge` / `fyr land --judge` (`--judge-model`).
- Log routing (`Dispatch: REVIEWER · <target> · <model-id> · HIGH [· quota <pct>]`; omit empty). On `gone`/exhausted pool, pick next allowed peer and state why; none left -> `ask_question`.
