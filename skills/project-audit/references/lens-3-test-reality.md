# Lens 3: Test Reality & Verification Confidence

Role equivalent: QA / Test Engineer.
Output: **candidates only** matching `references/schemas.md` with `file:line`, `evidence_authority`, and `blast_radius`.

## Checks

1. **Critical Path Coverage Map ("Money & Trust Paths")**:
   - Map the top 5 core user/system invariants from `invariants.md` to actual executable tests.
   - Flag any critical path with zero automated tests or only manual verification.
2. **False-Confidence & Tautological Tests**:
   - Flag tests that mock the core unit under test, assert only status 200 without verifying payload/side effects, cache stale results across non-tracked language files (e.g. Go test cache masking JS edits), or prove only a synthetic fixture generator rather than real serialization/SQL/HTTP contracts.
3. **Negative, Boundary & Regression Gaps**:
   - Check for missing tests on: invalid/malformed inputs, empty datasets, upstream failures/timeouts, permission/authz denial (User A vs. User B when multi-user), and concurrent mutations.
4. **Skipped, Flaky & Stale Tests**:
   - Search for `t.Skip`, `pytest.mark.skip`, `xfail`, `.skip(`, `.only(`, sleep-based timing races, and tests asserting deprecated behavior.
5. **Drift-Prevention Tests**:
   - Check whether contract sync, doc links, version consistency, and leak/redaction rules have automated tests or only prose instructions (`Prose Only (0 credit)`). *(Note: UI runtime callback resolution is owned by Lens 5 to prevent duplicates.)*
