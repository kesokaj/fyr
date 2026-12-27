# Health Probes, Direct IAP Preflight, and HTTP/2 (`h2c`)

Cloud Run edge (Google Frontend, GFE) and Direct IAP caveats that cause avoidable
deploy-debug cycles when left unchecked.

## 1. Use `/health` or `/ready` instead of `/healthz`

Google Frontend (GFE) reserves `/healthz` — and other `/*z` admin paths such as `/statusz`
and `/varz` — on external `*.run.app` HTTPS ingress and responds with a GFE `404` before
the request reaches the container.

- **Why this bites:** Internal Cloud Run startup/liveness probes hit the container
  directly, so `--startup-probe httpGet.path=/healthz` passes locally and at container
  boot, while external HTTPS smoke checks against `${URL}/healthz` fail with a GFE `404`.
- **What to do:** Expose `GET /health` (or `/ready`) in the service, set
  `--startup-probe httpGet.path=/health`, and run external smoke checks against
  `${URL}/health` so container probes and external HTTPS verification hit the exact same
  endpoint.
- **Liveness rule:** If `/health` is also wired to `--liveness-probe`, keep it free of
  downstream database/RPC checks (`skills/docker/references/health-checks.md`), since a
  failing liveness probe SIGKILLs the container.

## 2. Direct Cloud Run IAP (`--iap`) Organization preflight

Before deploying a service with `--iap`, verify that the GCP project sits under a GCP
Organization:

```bash
gcloud projects describe "${PROJECT}" --format='value(parent.type)'
```

- **Organization-backed project (`parent.type` is `organization`, or `folder` under an
  organization):** Direct Cloud Run IAP automatically provisions a Google-managed OAuth
  client; `--no-allow-unauthenticated --iap` works out of the box once
  `roles/iap.httpsResourceAccessor` and the IAP service agent's `roles/run.invoker`
  binding are granted.
- **Standalone / personal project (`parent.type` is empty):** Deploying `--iap` without a
  pre-configured OAuth client fails every request with
  `HTTP 502: Empty Google Account OAuth client ID(s)/secret(s)`. Choose one of two paths:
  1. **Custom OAuth client:** Create an External Web OAuth Client and attach it via
     `gcloud iap settings set` before enabling `--iap`.
  2. **In-app OIDC / Firebase Auth:** Deploy without Direct IAP
     (`--no-iap`; pass `--allow-unauthenticated` only when not Terraform-managed, otherwise
     let Terraform manage `allUsers` IAM visibility per `SKILL.md` § Push & Deploy) and verify
     Google OIDC ID tokens or Firebase Auth tokens in-app (`api-auth-gcp`). For internal
     tools, you MUST also enforce an explicit in-app authorization allowlist (allowed
     verified `email`, `sub`, or custom claims with `email_verified == true`, alongside
     non-empty `aud` and explicit `iss` checks) to replace IAP's
     `roles/iap.httpsResourceAccessor` gate — token verification alone only proves
     authentication, not authorization.

## 3. Cleartext HTTP/2 (`h2c`) requirement for `--use-http2`

Cloud Run terminates TLS at GFE and forwards end-to-end HTTP/2 requests to the container
as **cleartext HTTP/2 (`h2c`)** over `$PORT`.

- **Verify server support first:** Passing `--use-http2` to an HTTP/1.1-only server breaks
  requests at the edge (`502` / protocol errors).
- **Go configuration:** Enable both HTTP/1.1 and unencrypted HTTP/2 before deploying with
  `--use-http2` (on Go 1.24+, configure `http.Protocols` with `SetHTTP1(true)` and
  `SetUnencryptedHTTP2(true)` on `http.Server`; on older Go, wrap the handler with
  `golang.org/x/net/http2/h2c`).
- **When to use it:** Lift Cloud Run's 32 MiB HTTP/1.1 request body cap or serve gRPC /
  streaming HTTP/2 workloads.
