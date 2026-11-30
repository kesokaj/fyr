# Lens 4: AI Dev Workflow, Harness & Token Waste

Role equivalent: DevEx / AI Harness Engineer.
Output: **candidates only** matching `references/schemas.md` with exact byte/line/token measurements and `file:line`.

## Checks

1. **`AGENTS.md` / `CLAUDE.md` as Map, Not Encyclopedia**:
   - Review preflight `context_tax` totals. Flag root instruction files > 150 lines or > 2,000 est. tokens, and total always-on context > 6,000 est. tokens.
   - Flag rules the agent could infer by reading code (folder listings, obvious style norms), multi-step runbooks/tutorials that belong in on-demand `skills/` (0 tokens at rest), duplicated guidelines across files, stale logs, and excessive all-caps shouting (`ALWAYS`/`NEVER`/`MUST`) without rationale.
2. **Prose-to-Gate Conversion (Zero Credit for Prose)**:
   - Enumerate concrete rules in `AGENTS.md` / rules / prompts that lack a deterministic linter, pre-commit hook, schema validator, or unit test.
   - Converting each mechanical prose rule to a failing check saves always-on tokens permanently and raises compliance to 100%.
3. **Repo-Induced Token Churn**:
   - Flag > 400 LOC monoliths repeatedly read in full for small edits, unignored generated/data blobs (> 100 KB) polluting search, noisy test/build runners dumping verbose stdout on success, and repeated manual command chains missing a single helper script.
4. **Harness & Tool Overhead (Meta-Drift)**:
   - Flag bloated MCP/tool definitions, redundant multi-step verification theater, orphaned execution plans, or conflicting local/global rules.
5. **Workflow Separation & Model Routing**:
   - Check whether the repo workflow separates task building from independent verification/judging, breaks work into small vertical slices, and offloads mechanical checks to scripts or fast models.
   - When `fyr` metrics telemetry is available (`fyr report --md`), cite real token/churn data read-only; otherwise record telemetry follow-up under `needs_validation` rather than guessing session history.
