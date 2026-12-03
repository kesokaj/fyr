---
trigger: model_decision
description: "Apply when invoking subagents or /fyr-swarm, picking models via fyr models, or running fyr eval."
---

# Agy dispatch

- Resolve live models via `fyr models --pick <role> [--tier pro|flash]` (`--explain <id>`, `--refresh`; `orchestrator` is interactive-only) — never hardcode IDs/codenames. Check `agy -p "/usage"` before `/fyr-swarm` or `fyr eval`.
- Role routing: `planner`/`builder` pick active `[pro]`; `verifier`/`mechanical` prefer non-xhigh `high`/`medium` peers via `fyr models --pick` (`mechanical`: `[flash]`); `judge`/`reviewer`/`verifier` route cross-family at `>= 20%` weekly and `>= 30%` 5h Anthropic quota (else Gemini `[pro]`).
- Guard: omit `Model` or pass `inherit` on `invoke_subagent` for `reviewer`, `verifier`, `security`, `dreamer` (`PreToolUse` upgrades `orchestrator`/fast turns to `"pro"`).
- Wait & progress: pass `.agents/scratch/agents/` artifact path, tool budget, and early-artifact duty (`"report only"` scopes source, not artifact). End the turn silently to await reactive wakeups — never poll `manage_task` (`agy -p` stays in turn via `manage_subagents`/`ls`/`fyr watch`, no shell `for`/`while`/`read`/`sleep` loops); post 1-line progress every ~5m on long loops/waves, reserving `> **fyr**` for final turn.
- Hang watchdog & judging: use `schedule(DurationSeconds: 300+, TimerCondition: "<child-id>")` only as a hang watchdog on long `-race`/workflow runs, diagnose hangs via `fyr watch --check --conv <id> --json`, and gate via `fyr gate --judge` / `fyr land --judge` (`--judge-model`).
- Log routing compactly (`Dispatch: REVIEWER · <target> · <model-id> · HIGH [· quota <pct>]`; omit empty; resolved `fyr models` ID + `thinking`). On `gone`/exhausted pool, pick next active peer and state why; both out -> `ask_question`, never downgrade tier.
