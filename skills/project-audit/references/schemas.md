# JSON Schemas & Enum Contract

Exact contract validated by `scripts/validate_audit.py`. Hunters and the
coordinator MUST use these exact enum literals.

## Allowed Enums
- `evidence_authority`: `"static-read"` | `"static-tool"` | `"fixture-test"` | `"live-runtime"` | `"live-data"`
- `verdict`: `"confirmed"` | `"needs_validation"` | `"rejected"` | `"resolved"`
- `priority` (`confirmed` only): `"P0"` | `"P1"` | `"P2"` | `"Skip"`
- `effort` (required for `P0`/`P1`/`P2`, optional for `Skip`): `"S"` | `"M"` | `"L"`
- `verified_by`: `"hunter"` | `"disprover"`
- `surface.status`: `"planned"` | `"covered"` | `"blocked"` | `"deferred"` | `"disabled"`
- `surface.quality_grade`: `"A"` | `"B"` | `"C"` | `"D"` | `"F"` | `"N/A"` (`"covered"` cannot be `"N/A"`)
- `findings.json` `"mode"` (optional; defaults to `"full"`): `"full"` | `"diff"` | `"workflow"` (set `"diff"` or `"workflow"` when `audited_sha` is current `HEAD` and `coverage-ledger.json` keeps an older `last_audited_sha`)

## Phase 2 Hunter Candidate Shape
```json
{
  "surface": "surface-2-arch-code-deadcode",
  "title": "Short specific defect",
  "proposed_priority": "P1",
  "confidence": 92,
  "effort": "S",
  "evidence_authority": "static-read",
  "evidence_id": null,
  "anchors": [{"file": "src/foo.py", "line": 42, "snippet": "def foo("}],
  "evidence_summary": "Exact trace or probe output",
  "blast_radius": "Who/what breaks",
  "concrete_fix": "Specific change"
}
```
*(Any authority other than `"static-read"` MUST save its raw probe output via `scripts/save_evidence.py --root <repo_root> --state-dir <state_dir>` and cite a safe `evidence_id`.)*

## `findings.json` Record Examples (One Per Verdict)
```json
{
  "repo_root": "/abs/path/to/repo",
  "audited_sha": "<40-char-sha>",
  "findings": [
    {
      "id": "F-01",
      "surface": "surface-6-data-provenance",
      "title": "...",
      "verdict": "confirmed",
      "verified_by": "disprover",
      "priority": "P0",
      "confidence": 98,
      "effort": "M",
      "evidence_authority": "fixture-test",
      "evidence_id": "probe-billing-calc",
      "anchors": [{"file": "src/billing.py", "line": 42, "snippet": "def compute_total("}],
      "evidence_summary": "...",
      "blast_radius": "...",
      "concrete_fix": "..."
    },
    {
      "id": "F-99",
      "surface": "surface-4-workflow-tokens",
      "title": "Do not split stable single-file module",
      "verdict": "confirmed",
      "verified_by": "hunter",
      "priority": "Skip",
      "confidence": 95,
      "evidence_authority": "static-read",
      "rationale": "Negative ROI refactor; current file is cohesive and deployment has no bundler."
    },
    {
      "id": "NV-01",
      "surface": "surface-5-api-ui-ux",
      "title": "Live browser layout at 760px",
      "verdict": "needs_validation",
      "unresolved_question": "Does the table row clip on narrow mobile viewports in live Chromium?"
    },
    {
      "id": "R-01",
      "surface": "surface-5-api-ui-ux",
      "title": "Single-click cache clear",
      "verdict": "rejected",
      "disproved_reason": "Intentional per ADR-0012 and locked by UI tests."
    },
    {
      "id": "RES-01",
      "surface": "surface-1-goal-product-docs",
      "title": "Previous doc drift item",
      "verdict": "resolved",
      "resolved_sha": "<40-char-sha>"
    }
  ]
}
```

## `coverage-ledger.json` Top-Level Shape
```json
{
  "repo_root": "/abs/path/to/repo",
  "last_audited_sha": "<40-char-sha>",
  "worktree_dirty_count": 0,
  "audited_at": "2026-11-30T00:00:00Z",
  "surfaces": [
    {
      "id": "surface-1-goal-product-docs",
      "name": "Goal, Product, Decisions & Docs",
      "status": "covered",
      "audited_sha": "<40-char-sha>",
      "quality_grade": "B",
      "enforcement_grade": "Partial Automated",
      "notes": "..."
    }
  ],
  "residual_unknowns": ["Explicit list of unexamined runtime paths or caps"]
}
```
