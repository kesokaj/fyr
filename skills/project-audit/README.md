# `project-audit` — Universal Read-Only AI Project Audit Skill

A portable, zero-dependency (Python 3.10+ stdlib only) Agent Skill that audits any software or AI repository without editing code, then delivers a mechanically validated scorecard, a ranked **Fix vs. Do-Not-Fix** plan (`P0` / `P1` / `P2` / `Skip`), and copy-ready task cards for separate builder sessions.

## What It Covers (8 Orthogonal Surfaces)

- **Core (Always On):**
  1. Goal, Product, Decisions & Docs (`README.md`, guides, ADRs)
  2. Architecture, State, Code Quality & Dead Code
  3. Test Reality & Coverage Confidence
  4. AI Dev Workflow, Harness & Token Waste (`AGENTS.md`/`CLAUDE.md` budget, prose-to-gate list)
  5. Core Security (secrets, trust boundaries, authz, dependency hygiene — Lens 8 Tier 1)
- **Conditional (Enabled Only When Applicable):**
  6. API, Schema, UI/CLI & UX Surface
  7. Data Sources, Calculations & Hallucination Risk
  8. AI / LLM Runtime Surface & AI-in-CI
  9. Live Service SRE / Shipped Parity & Optional Public SaaS Pack (Lens 8 Tiers 2–3)

## Install Anywhere

Unzip `project-audit-skill.zip` and copy the `project-audit/` directory into your agent's skills root:

| Agent Harness | Global Install Path | Per-Repo Install Path |
| :--- | :--- | :--- |
| **Jetski / Gemini** | `~/.gemini/config/skills/project-audit/` | `<repo>/.agents/skills/project-audit/` |
| **Claude Code** | `~/.claude/skills/project-audit/` | `<repo>/.claude/skills/project-audit/` |
| **OpenAI Codex CLI** | `~/.codex/skills/project-audit/` | `<repo>/.agents/skills/project-audit/` |

## Usage

Invoke the skill in any repository:

- `/project-audit` or `"Run project-audit in full mode"` — full read-only audit with additive ledgers, P0/P1 adversarial Disprover, and ranked fix plan.
- `/project-audit diff` — fast post-task review over uncommitted/recent commits (`git blame` removed-control check + call-site blast radius + coupled docs/contracts).
- `/project-audit workflow` — fast AI harness & token-waste check only.

## Per-Project Customization (Optional)

Drop an optional `.agents/audit.md` in any repo (see `references/project-override-template.md`) to set project goals, enable/disable conditional lenses, declare Do-No-Harm boundaries, and list accepted trade-offs without modifying the global skill.

## External State Storage

All ledgers (`coverage-ledger.json`, `findings.json`, `invariants.md`) and redacted `evidence/*.txt` handles are stored strictly **outside** the audited repo (default: `$PROJECT_AUDIT_STATE_DIR`, `$XDG_CACHE_HOME/project-audit/`, `~/.gemini/cache/project-audit/`, or `~/.cache/project-audit/`).
