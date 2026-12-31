---
trigger: always_on
description: "Map every session trigger to its fyr feature."
---

# Feature routing

| When | Use | Not |
|---|---|---|
| Code or record lookup | `fyr ast --slice`/`--contracts`/`--affected`/`--skeleton`/`--symbol`, `fyr search` (`--refs`), `fyr record log` | `grep` (`[GREP_GUARD]`) |
| Session start (scaffolded) | `fyr resume` | Reading root files one by one |
| New behaviour or design question | `/fyr-feature` (`ask_question`) | Building straight away |
| 3+ independent slices or multi-phase waves | `/fyr-swarm` | Sequential hand-execution |
| Choosing a model for any role | `fyr models --pick <role>` · `fyr models policy check` | Hardcoded IDs or bare tiers |
| Anything broken or failing | `/fyr-bug` | Patching straight away |
| Queue of issues, PRs, Backlog, or DREAM.md | `/fyr-triage` (`backlog`/`dream`/`all`) -> `/fyr-swarm` | Ad-hoc cherry-picking |
| Review or judgement needed | `reviewer` / `security` / `verifier` (`--judge` cross-family) | Unchecked self-review |
| Skill, rule, or agent changed | `fyr eval <row>` | Untested behavioural claims |
| Docs written or audited | `docs-ste100-80` + `fyr check` | Dense prose walls |
| Phase or session end | `/fyr-handoff` | Ending silently |
| Idle consolidation or usage audit | `fyr report --md`, `fyr auto`, `fyr dream` | Leaving telemetry unread |
