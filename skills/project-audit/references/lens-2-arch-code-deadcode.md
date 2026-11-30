# Lens 2: Architecture, State, Code Excellence & Dead Code

Role equivalent: Staff Engineer.
Output: **candidates only** matching `references/schemas.md` with `file:line`, `evidence_authority`, and call-site `blast_radius`.

## Checks

1. **Architecture & Boundary Erosion**:
   - Check layer direction and coupling (circular imports, UI/transport reaching straight into storage/SQL, leaky abstractions, band-aid patches contradicting `invariants.md`).
2. **State, Concurrency & Idempotency**:
   - Inspect stateful writes, retries, background loops, file/DB updates, and cache invalidation.
   - Flag non-atomic writes, race conditions, missing locks/context cancellation, non-idempotent handlers on double-click/retry, and invalid state transitions.
3. **Golden Principles & AI Slop Amplification (Entropy)**:
   - Flag repeated bad patterns that future AI sessions will imitate (hand-rolled copies of shared helpers, duplicated formatting/parsing logic diverging across files, magic numbers).
4. **Bad Practices & Error Handling**:
   - Swallowed errors (`catch {}`, `_ = err`, silent empty returns), hardcoded local paths, and client-only validation where server/DB constraints belong. *(Note: network/DB timeouts, resource bounds, and dependency hygiene are owned by Lens 8 to prevent duplicates.)*
5. **Dead Code, Sprawl & Orphan Assets**:
   - Inspect unreferenced functions/types/routes/flags, unreachable branches, commented-out blocks, unused static assets, orphan scripts, and unused CSS rules.
   - Verify zero live callers (including HTML templates, `data-action` attributes, dynamic dispatch, and scripts) before proposing deletion.
   - Review files > 400 LOC from preflight — flag only those mixing unrelated responsibilities or causing repeated edit/token churn (not cohesive large files).
