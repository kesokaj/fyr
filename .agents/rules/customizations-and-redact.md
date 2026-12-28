---
trigger: model_decision
description: "Apply when editing internal/harness/, internal/redact/, skills/, agents/, commands/, or rules/ (allow lists, knownTools, vendored skills, catalog refreshes, redaction needles)."
---

# Customizations and redaction

- **Tools & frontmatter lint:** Adding a tool to an agent's `tools:` list requires adding it to `knownTools` (`internal/harness/inventory.go`); an unknown tool hangs Antigravity subagents and fails install. `fyr install` lints every skill, agent, command and rule (`TDD.md` § T6, `TestLint*`, `TestAgentDescriptionRules`). A new frontmatter key joins an allow list manually under a D-row (never a permission key or `disallowedTools`, `ADR-056`, `ADR-056a`).
- **File drop & listing budget:** Adding a skill, agent, command or rule is a file drop only, unless it needs a new allowlisted frontmatter key. If `TestSkillListingBudget` fails (`TDD.md` § T2), shorten a description.
- **Size pins (`internal/harness/size_test.go`):** Changes to `context/*.md` or `rules/*.md` must pass `TestRenderedContextUnderTarget`, `TestAlwaysOnContextBudget`, and `TestRenderedContextFitsAntigravityBlock` (`TDD.md` § T1); never raise any size or listing limit.
- **Vendored skills:** Third-party skills listed in `skills/VENDORED.md` are vendored verbatim (except named forks); fork under a new name rather than editing in place. Write pins only from `git archive` + `diff -r` (`BUG-111`).
- **Redaction needles (`internal/redact/redact.go`):** Needles grow by kind (regexp for a vendor's length/alphabet, or distinctive prefix only; `BUG-110`). Every needle requires a benign near-miss in `TestRedactShapes` (`TDD.md` § T12). When adding synthetic secret test fixtures, assemble prefixes/tokens at runtime from slices (e.g., `strings.Join`, never compile-time string concatenation) so `TestWorkflowScriptsNoSecretPatterns` and `skills_diet_test.go` stay clean; stage newly added files under embedded trees (`skills/`, `agents/`, `rules/`, `context/`) before `fyr verify` (`TestEmbedHoldsOnlyTrackedFiles`) and redirect `py_compile` out of `skills/` (`-X pycache_prefix=.agents/scratch/...`).
