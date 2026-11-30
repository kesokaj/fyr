# Lens 5: API, Schema, UI/CLI & UX Surface (Conditional)

Role equivalent: API + Frontend + UX Engineer.
Enable when the repo exposes HTTP/RPC APIs, schemas, Web UI, or a CLI.
Output: **candidates only** matching `references/schemas.md` with `file:line`, `evidence_authority`, and `blast_radius`.

## Checks

1. **Producer <-> Spec <-> Consumer Contract Sync**:
   - Compare backend routes, request/response structs, status codes, and CLI flags against specs (OpenAPI/proto/GraphQL/shared types) and frontend/client callers.
   - Flag mismatched field names, missing fields, optionality/type drift, unmapped enum values, and undocumented routes or flags.
   - Grade enforcement: `Automated (CI + Test)` vs. `Prose Only (0 credit)`.
2. **Unhappy Paths & Resilience**:
   - Verify core UI/CLI flows handle loading states, empty datasets, validation errors, timeouts, upstream failures, and `403`/`404` cleanly rather than crashing silently or showing raw stack traces.
3. **Web UI Runtime Binding Reality** *(sole owner)*:
   - Check that inline handlers, `data-action` targets, modal callbacks, and cross-file JS global identifiers actually resolve at runtime (syntax parsing alone misses undefined globals).
4. **Vocabulary & Copy Consistency**:
   - Flag the same domain concept using conflicting names across UI labels, API fields, CLI flags, and docs, or duplicate side-by-side values / missing units or compared-period labels. *(Note: numeric display caps/clamps and calculation fidelity are owned by Lens 6.)*
5. **Accessibility & Destructive-Action Guardrails**:
   - Check keyboard navigation, focus traps/rings, contrast basics on core screens, and confirmation/disclosure guardrails on destructive actions.
