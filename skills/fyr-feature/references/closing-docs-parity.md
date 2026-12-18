# Closing Docs Parity Checklist

Reference for `skills/fyr-feature/SKILL.md` Step 6 (run before dispatching `reviewer --docs`).

## Pre-Review Parity Sweep

Before closing a feature or refactor — and before dispatching `reviewer --docs` — sweep all living references for every modified, renamed, or removed flag, verb, command, or symbol:

1. **Search for every changed identifier:** Run `fyr search <old-or-changed-flag-or-verb>` (and `fyr ast --contracts` / `--symbol` for code interfaces) across the checkout to locate every doc and prompt reference.
2. **Check every living surface:**
   - `README.md` (install, quick-start, examples, and command tables)
   - `features/*.md` (feature guides and behavioral descriptions)
   - CLI `Usage` / help strings and flag descriptions in source
   - Sibling `skills/*/SKILL.md` and `skills/*/references/*.md` (cross-referenced flags, verbs, workflows, and defaults)
3. **Verify citations and run `fyr check`:**
   - Update any stale flag names, default values, verb synopses, or shifted `path:start-end` citations before calling `reviewer --docs`.
   - Run `fyr check` at the repo root and resolve any doc, spec, or requirement drift introduced by the change.
