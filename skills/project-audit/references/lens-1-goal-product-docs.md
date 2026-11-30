# Lens 1: Goal, Product, Decisions & Docs

Role equivalent: Product Manager + Tech Lead + Tech Writer.
Output: **candidates only** matching `references/schemas.md` with `file:line`, `evidence_authority`, and `blast_radius`.

## Checks

1. **Goal Drift & Feature Bloat**:
   - Compare the stated goal (`.agents/audit.md`, `README.md`, roadmap) against actual entrypoints and the last 15 commits.
   - Flag half-built features, stubbed handlers/commands, unshipped roadmap promises, and unrequested complexity or unused config flags (anti-feature drift).
2. **Cold-Start Onboarding Friction**:
   - Trace the documented first-run path (`README.md` / install guide) line by line against actual files, scripts, ports, and env vars.
   - Flag missing setup steps, undocumented prerequisites, or contradictory instructions.
3. **Executable README & Guide Verification**:
   - Cross-check every CLI command, flag, env var, file path, port, and version string in `README.md` and `docs/**/*.md` against actual code/manifests.
   - Cite exact `doc:line` vs. `code:line` contradictions and broken links from `preflight_scan.py`.
4. **Decision & Reversal History**:
   - Check whether ADRs / `DECISIONS.md` / `CHANGELOG.md` / `TIMELINE.md` exist and stay consistent with current code (especially reversals, so future AI sessions do not undo deliberate workarounds).
   - Flag version strings drifting across manifests, docs, and UI/CLI output.
5. **Doc Coupling**:
   - Identify core source folders changed in recent commits whose corresponding docs or diagrams were not updated, and note whether doc freshness is enforced by a test/CI check or `Prose Only (0 credit)`.
