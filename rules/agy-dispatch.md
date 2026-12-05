---
trigger: model_decision
description: "Apply when invoking subagents or /fyr-swarm, picking models via fyr models, or running fyr eval."
---

# Agy dispatch

- Resolve live models via `fyr models --pick <role> [--tier pro|flash]` (`--explain <id>`, `--refresh`; tune adaptive `~/.config/fyr/models-policy.json` via `fyr models policy show|set|reset|suggest`; `orchestrator` is interactive-only) — never hardcode IDs/codenames. Check `agy -p "/usage"` before `/fyr-swarm` or `fyr eval`.
- Role routing (`models-policy.json`): `planner`/`builder` pick active `[pro]`; `verifier`/`mechanical` pick non-xhigh peers (`mechanical`: `[flash]`); `judge`/`reviewer`/`verifier` route cross-family at `>= 20%` weekly & `>= 30%` 5h Anthropic quota, else cross-subfamily `[pro]` fallback (distinct subfamily from session/builder).
- Guard: omit `Model` or pass `inherit` on `invoke_subagent` for `reviewer`, `verifier`, `security`, `dreamer` (`PreToolUse` upgrades `orchestrator`/fast turns to `"pro"`).
- Wait & progress: pass `.agents/scratch/agents/` artifact path, tool budget, and early-artifact duty (`"report only"` scopes source, not artifact). End the turn silently to await wakeups — never poll `manage_task` (`agy -p` stays in turn via `manage_subagents`/`ls`/`fyr watch`, no shell loops); 1-line update every ~5m on long waves, reserving `> **fyr**` for final turn.
- Hang watchdog & judging: `schedule(DurationSeconds: 300+, TimerCondition: "<child-id>")` only for long `-race`/workflow runs; diagnose hangs via `fyr watch --check --conv <id> --json`; gate via `fyr gate --judge` / `fyr land --judge` (`--judge-model`).
- Log routing compactly (`Dispatch: REVIEWER · <target> · <model-id> · HIGH [· quota <pct>]`; omit empty). On `gone`/exhausted pool, pick next active peer and state why; both out -> `ask_question`, never downgrade tier.
