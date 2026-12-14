---
trigger: model_decision
description: "Apply on Kickoffs, phase sizing, /fyr-swarm waves, or token knee checks."
---

# Session sizing

- One session = one Task, plan phase, or `/fyr-swarm` wave (`<= 60% model` knee: 300k pro/orch, 180k default). On `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]` (80%/100%) or `TokenKnee`, finish the atomic step, then `/fyr-handoff` (`fyr continue` auto-spawn on enabled approved `who: AI` work, else manual `Next prompt:`) or `fyr checkpoint save` + `/compact <focus + next>` (`[FYR_COMPACT_REHYDRATE]`, `ADR-540`).
- Before each `/fyr-swarm` wave: `fyr metrics ingest` + `fyr metrics trajectory`; on `[PRE_COMPACT_DUE]`/`[PRE_COMPACT_HARD]`/`KNEE_EXCEEDED`, `/fyr-handoff` or compact.
- Never auto-spawn on `who: user`, `Open:`, `/fyr-release`, `fyr close`, dirty/unverified trees, or workers (`work/`, worktrees, `FYR_CHILD`); print manual `Next prompt:` and stop.
- Queue unrelated asks in Kickoff unless `"continue here"`; Trivial skips it. Run Kickoffs under standing approvals with zero build-time questions (`ADR-517`): log dated `D-row`s (`by: implementer`/`lead`) + **Autonomous Decisions Log**, defer closed-set extras, stop only on gate/safety `FAIL`.
