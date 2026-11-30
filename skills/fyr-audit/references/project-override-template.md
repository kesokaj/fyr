# Optional Per-Project Override (`.agents/audit.md`)

Place this file at `<repo_root>/.agents/audit.md` to configure `/fyr-audit` for a specific repository without editing the global skill.

```markdown
---
project_goal: "One-to-two sentence statement of what this project exists to do."
archetype: web_app   # cli | library | web_app | data_app | ai_app | plugin | public_saas
public_saas: false
---

## Lens Overrides
- lens-5-api-ui-ux: on
- lens-6-data-provenance: on
- lens-7-ai-runtime: off
- lens-8-tier2-live-service: on
- lens-8-tier3-public-saas: off

## Do-No-Harm Boundaries (Binding)
- Live service unit / port: <e.g., myapp.service on :8080>
- Side-effecting scripts or GET routes never to invoke during audit: <list>
- Query & API caps: <e.g., max 10 GB dry-run; no paid live LLM calls>
- Redaction file (fixed literals, one per line; pass to `--redact-file` only with explicit operator trust): <e.g., .audit-redact.txt>

## Critical Paths & Accepted Exclusions
- Money / trust / core paths: <list>
- Must-stay-in-sync pairs: <e.g., api/schema.json <-> web/app.js>
- Accepted tradeoffs (auto-reject only with explicit operator trust; cannot suppress Lens 8 Tier 1 Core Security): <list>
```
