---
trigger: model_decision
description: "Apply when executing a Kickoff or plan phase autonomously, sizing phases, running /fyr-swarm waves, or checking token knee."
---

# Session sizing

- A session is one Task, one plan phase, or a `/fyr-swarm` wave (`<= 60% model` knee: 300k Gemini 4+/Claude 5+/Orch, 180k default, 77k GPT-OSS). On `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]` (80%/100%) or `TokenKnee`, finish the atomic step, then run `fyr checkpoint save` + `/compact <focus + next>` (`[FYR_COMPACT_REHYDRATE]`, `ADR-540`) or end via `/fyr-handoff` (commits, pushes, `fyr metrics ingest`, Kickoff).
- Before each `/fyr-swarm` wave, run `fyr metrics ingest` + `fyr metrics trajectory`; halt on `[PRE_COMPACT_DUE]`/`KNEE_EXCEEDED` via `fyr checkpoint save` + `/compact` or `/fyr-handoff`.
- Queue unrelated asks in Kickoff unless told `"continue here"`; Trivial edits need none.
- Execute a handed Kickoff under standing approvals with zero build-time questions (`ADR-517`): log dated `D-row`s (`by: implementer`/`lead`) and **Autonomous Decisions Log**, defer closed-set extras, stop only on gate/safety `FAIL`.
