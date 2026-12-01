# Lens 6: Data Sources, Calculations & Hallucination Risk (Conditional)

Role equivalent: Data / Analytics Engineer.
Dispatch on a dedicated read-only data/provenance subagent if available; otherwise use a generic read-only subagent.
Enable whenever the repo queries databases/upstreams, computes metrics/ratios/deltas, runs pipelines/spreadsheets, or displays analytical claims.
Output: **candidates only** matching `references/schemas.md`. Every probe with authority other than `static-read` MUST save output via `scripts/save_evidence.py --root <repo_root> --state-dir <state_dir>` and cite its `evidence_id`.

## Checks

1. **Evidence-Graded Claim Ledger**:
   - Grade every material upstream source, SQL query, formula, classification/bucketing rule, and displayed KPI as `verified` (with saved `evidence_id` and explicit `evidence_authority`), `contradicted`, `unverified`, or `blocked:<rule>`.
   - Never pass a calculation from code reading or synthetic fixtures alone; note authority explicitly (`fixture-test` != `live-data`).
2. **SQL, Pipeline & Formula Integrity**:
   - Check partition/classification assertions (not just global sum conservation, which hides misclassification), residual/other-bucket cardinality, money/decimal column types, unit heuristics (ms/s/days, scaling, and description-embedded sub-unit prefixes like milli/kilo/100x multipliers), flat subscription/base-fee leakage into metered usage buckets, null/divide-by-zero guards, and per-period row-count cliffs.
   - Verify user-facing SQL recipes or exported formulas match the pipeline's actual filters and measures, and compare runtime reconciliation tolerances against written tolerance rules.
3. **Real-Number Fidelity & Anti-Hallucination** *(sole owner of display caps/clamps)*:
   - Flag display caps, clamps, rounded-to-zero values, silent empty fallbacks masking upstream failures, dropped qualifying conditions in summaries, and missing as-of dates on YTD/rolling metrics.
   - When bounded live read-only recomputation is permitted by local rules and auth credentials are valid, dry-run first and enforce strict byte/row caps; redact real customer IDs in all outputs.
