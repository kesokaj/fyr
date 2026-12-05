---
trigger: model_decision
description: "Apply on Kickoffs, phase sizing, /fyr-swarm waves, or token knee checks."
---

# Session sizing

- One session = one Task, plan phase, or `/fyr-swarm` wave (`<= 60% model` knee: 300k pro/orch, 180k default). On `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]` (80%/100%) or `TokenKnee`, finish the atomic step, then `fyr checkpoint save` + `/compact <focus + next>` (`[FYR_COMPACT_REHYDRATE]`, `ADR-540`) or `/fyr-handoff`.
- Before each `/fyr-swarm` wave, run `fyr metrics ingest` + `fyr metrics trajectory`; on `[PRE_COMPACT_DUE]`/`KNEE_EXCEEDED`, compact or `/fyr-handoff`.
- Queue unrelated asks in Kickoff unless told `"continue here"`; Trivial edits skip it.
- Run a Kickoff under standing approvals with zero build-time questions (`ADR-517`): log dated `D-row`s (`by: implementer`/`lead`) + **Autonomous Decisions Log**, defer closed-set extras, stop only on gate/safety `FAIL`.
