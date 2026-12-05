# JSON Schemas & Enum Contract

Exact contract validated by `scripts/validate_audit.py`. Hunters, the Disprover, and the coordinator MUST use these exact enum literals.

## Allowed Enums

- `evidence_authority`: `"static-read"` | `"static-tool"` | `"fixture-test"` | `"live-runtime"` | `"live-data"`
- `verdict`: `"confirmed"` | `"needs_validation"` | `"rejected"` | `"resolved"`
- `priority` (`confirmed` only): `"P0"` | `"P1"` | `"P2"` | `"Skip"`
- `effort` (required for `P0`/`P1`/`P2`, optional for `Skip`): `"S"` | `"M"` | `"L"`
- `verified_by`: `"hunter"` | `"disprover"`
- `previous_findings[].now` (optional `--reaudit` array): `"fixed"` | `"partly"` | `"open"` | `"struck"`
- `surface.status`: `"planned"` | `"covered"` | `"blocked"` | `"deferred"` | `"disabled"`
- `surface.quality_grade`: `"A"` | `"B"` | `"C"` | `"D"` | `"F"` | `"N/A"` (`"covered"` cannot be `"N/A"`)
- `findings.json` `"mode"` (optional; defaults to `"full"`): `"full"` | `"diff"` | `"workflow"` (set `"diff"` or `"workflow"` when `audited_sha` is current `HEAD` and `coverage-ledger.json` keeps an older `last_audited_sha`)

## Workflow `lens_groups` Item Shape (`audit_parallel.py`, `phase: "hunters"`)

```json
{
  "id": "core-code-tests",
  "agent": "reviewer",
  "lens_files": [
    "references/lens-2-arch-code-deadcode.md",
    "references/lens-3-test-reality.md"
  ],
  "scope_note": "Focus on changed packages and test reality"
}
```

*(Required keys per item: non-empty `id` and `agent` in `{"explorer", "reviewer", "security"}`; optional `lens_files` list of strings and `scope_note` string.)*

## Workflow Output Notes (`workflows/audit_parallel.py`)

`workflows/audit_parallel.py` emits a redacted JSON summary for both `"hunters"` and `"disprover"` phases.

- `hunter_model` *(string, `"hunters"` phase only)*: Resolved headless hunter model ID when enabled (`""` on native fallback). Forward `hunter_model` (or `hunter_routing: phase2["model_routing"]`) into Phase 3 (`phase: "disprover"`) so `audit_parallel.py` passes `--caller-model` and separates Hunter vs Disprover families/subfamilies.
- `home_error` *(optional string)*: Present only when `args.fyr_home` or `args.home` fails `normalize_fyr_home` validation. When set, external artifact writes (`agents_dir`) are disabled and the validation message is included at the top level of the workflow output JSON.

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
  "anchors": [{"file": "pkg/sample.go", "line": 42, "snippet": "func Handle("}],
  "evidence_summary": "Exact trace or probe output",
  "blast_radius": "Who/what breaks",
  "concrete_fix": "Specific change"
}
```

*(Any authority other than `"static-read"` MUST persist raw probe output via `scripts/save_evidence.py --root <repo_root> --state-dir <state_dir>` and cite a safe `evidence_id`.)*

## `findings.json` Record Examples (Including Optional `--reaudit` `previous_findings`)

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
      "anchors": [{"file": "pkg/billing.go", "line": 42, "snippet": "func ComputeTotal("}],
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
      "rationale": "Negative ROI refactor; current file is cohesive."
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
      "disproved_reason": "Intentional per ADR and locked by UI tests."
    },
    {
      "id": "RES-01",
      "surface": "surface-1-goal-product-docs",
      "title": "Previous doc drift item",
      "verdict": "resolved",
      "resolved_sha": "<40-char-sha>"
    }
  ],
  "previous_findings": [
    {
      "id": "IN-01",
      "was": "high: missing real-home guard",
      "now": "fixed",
      "evidence": "cmd/fyr/realhome_guard.go:18 + TestRealHomeGuard"
    },
    {
      "id": "WS-02",
      "was": "med: stale reference pointer",
      "now": "partly",
      "evidence": "Main skill updated; secondary reference still pending"
    }
  ]
}
```

*(Top-level `"previous_findings"` is optional and used by `--reaudit`. When present, every item MUST be an object with non-empty strings `id`, `was`, `evidence` and `now` in `{"fixed", "partly", "open", "struck"}`.)*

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

## `preflight-summary.json` Required Fields (Fail-Closed)

`scripts/validate_audit.py` enforces read-only workspace verification against `<state_dir>/preflight-summary.json` unless `--skip-fingerprint` is passed:

- `repo_root` *(strictly required non-empty string)*: MUST normalize to the same resolved path as `--root` (fail-closed; missing, empty, non-string, `~otheruser`, control-char/NUL, unresolvable, or mismatched values fail validation).
- `workspace_fingerprint` *(required object)*: MUST carry boolean `is_git` and no non-empty `error`. When `is_git` is `true`, non-empty `tracked_untracked_sha256` and `untracked_contents_sha256` are required, plus `worktree_diff_sha256` whenever `head_sha` is set.

## `validate_audit.py` JSON Envelope

All validation failures and CLI errors (`--root`, `--home`, `--redact-file`, `--state-dir`, and `--digest` blocking errors) emit a consistent JSON envelope on stdout without Python tracebacks:

```json
{
  "ok": false,
  "error": "<first error message>",
  "error_count": 1,
  "errors": ["<error messages>"],
  "warnings": [],
  "counts": {}
}
```

- Passing runs (`ok: true`, exit `0`) emit `ok`, `error_count` (`0`), `errors` (`[]`), `warnings`, and `counts` (omitting `error`).
- Exit codes: `0` pass; `1` validation, `--digest`, or `--root` failure; `2` CLI configuration or ADR-505 confinement error (`--home`, `--redact-file`, `--state-dir`).
- Path normalization for `--root`, `--home`, `--state-dir`, `--redact-file`, and JSON `repo_root` shares one `_expand_tilde` and path-normalization helper that rejects empty explicit flag values (e.g. `--home ""` or `--state-dir ""` fail closed with exit `2` instead of falling back to `$HOME` or default state dir), `~otheruser` expansion, ASCII control characters/NUL bytes, and unset or invalid `HOME`.
- Every emitted JSON payload (CLI errors, validation results, and `--digest` output) is passed through `audit_guard.redact_obj` (built-in secret patterns before `--redact-file` loads; merged built-in and `--redact-file` fixed literals afterward).
