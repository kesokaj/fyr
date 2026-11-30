# Lens 7: AI / LLM Runtime Surface & AI-in-CI (Conditional)

Role equivalent: AI Systems Engineer.
Enable when the application itself invokes LLM APIs, runs agents/RAG/embeddings, or uses AI workflows inside CI/CD.
Output: **candidates only** matching `references/schemas.md` with `file:line`, `evidence_authority`, and `blast_radius`.

## Checks

1. **Prompt & Model Hygiene**:
   - Check whether prompts are scattered inline vs. versioned templates, whether model IDs are pinned/valid (not deprecated aliases), and whether fallback models or logging flags match policy.
2. **Structured Output & Hallucination Guardrails**:
   - Verify LLM responses are parsed/validated against explicit schemas with deterministic error handling (no silent unvalidated JSON, uncapped retry loops, or LLM-to-LLM self-grounding overwriting computed facts).
3. **Evals vs. Vibes**:
   - Check whether prompt or model changes have golden/regression eval suites, or rely purely on ad-hoc manual runs (`Prose Only / Missing`).
4. **Prompt Injection, Tool Safety & Data Leakage**:
   - Trace every place untrusted user text, retrieved documents, or PR/issue bodies enter prompts or tool arguments.
   - Flag PII/secrets/credentials sent to model providers or logged in debug traces.
   - Audit CI/CD workflows (GitHub Actions, webhooks) invoking AI agents for untrusted input injection and secret env-var exposure.
5. **Cost, Quota & Latency Ceilings**:
   - Check for per-call token/context bounds, overall waterfall deadlines, singleflight deduplication, rate limits, circuit breakers, and timeouts.
