# Lens 8: Security, Observability, Perf/Cost & Ops (Tiered)

Role equivalent: Security Engineer + SRE + Solo Ops.
Output: **candidates only** matching `references/schemas.md` with `file:line`, `evidence_authority`, and `blast_radius`.

## Tier 1 — Core Security (Always On — Core Surface)

1. **Secrets & Leak Surface**: Hardcoded keys/tokens/credentials, git-tracked secrets, real customer IDs or PII in tracked files/docs/tests, and whether leak-gate tests cover tracked docs/artifacts.
2. **Trust Boundaries**: Trace untrusted inputs into SQL, shell commands, HTML/templates (XSS), file paths (path traversal), and outbound HTTP (SSRF), plus HTTP security headers where applicable.
3. **Auth & Authorization Boundaries**: Where multi-user or role-based, verify negative authorization tests (User A cannot read/mutate User B's resources) — not just login checks.
4. **Dependency & Supply-Chain Hygiene** *(sole owner)*: Lockfile presence, unpinned or abandoned dependencies, vendored forks, known vulnerable packages.

## Tier 2 — Live Service, Observability, Perf/Cost & Shipped Parity (Conditional: deployed/packaged)

1. **Running Process & Shipped-Artifact Parity**: Compare running service/binary revision (if any) and built dist/archive artifacts against `HEAD` on disk. Flag stale binaries, debug flags left enabled, or unintended files bundled into releases.
2. **Observability & Debuggability**: Structured error logging vs. silent failures, health/readiness endpoints, graceful shutdown, and auth/credential pre-checks (e.g., cloud CLI auth or token expiry checks) before network calls.
3. **Performance, Timeouts & Resource Bounds** *(sole owner)*: N+1 queries, unbounded memory/cache/buffer growth, missing HTTP/DB timeouts, runaway polling/retries.
4. **Fresh-Clone Reproducibility & Env Parity**: Undeclared env vars, missing `.env.example`, hardcoded local paths, rollback hygiene.

## Tier 3 — Public SaaS / Solo-Company Evidence Pack (Conditional: ONLY if `public_saas: true`)

Verify presence and freshness of a versioned ops/compliance checklist covering: live DB restore drills, cloud IAM/MFA/no-public-buckets, AI data-flow map & privacy/ToS alignment, working account export/delete, billing/cancel/tax sanity, and transactional email (`SPF`/`DKIM`/`DMARC`).
