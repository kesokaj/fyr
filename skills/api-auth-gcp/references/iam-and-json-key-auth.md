# IAM Policies, `testIamPermissions`, `_json_key`, and ADC Drain

Advanced GCP IAM and caller-credential patterns for Go services on Cloud Run. Keep the
core rules from [SKILL.md](../SKILL.md): never hand-roll JWT validation, never trust plain
identity headers, and never ship service-account key files for Cloud Run workloads.

## 1. IAM Policy v3 condition preservation (read-modify-write)

When a backend reads and updates a GCP resource's IAM policy (`getIamPolicy` -> mutate ->
`setIamPolicy`), default API calls return policy version `1` and silently flatten or drop
CEL conditions. Preserve conditional bindings on every read-modify-write cycle:

- **Request version 3 explicitly:** Pass `optionsRequestedPolicyVersion=3` on every
  `getIamPolicy` call.
- **Send version 3 and current `etag` on write:** Populate `version: 3` and the exact
  `etag` returned by `getIamPolicy` on every `setIamPolicy` payload. Map HTTP `409` and
  `412` responses to retryable optimistic-concurrency conflicts instead of overwriting
  concurrent edits.
- **Preserve raw `condition` objects:** Retain the full `condition` structure (`title`,
  `description`, `expression`) on policy binding structs so round-tripping never strips
  conditional expressions.
- **Guard automated member toggles with `condition == nil`:** Restrict programmatic
  binding mutations (such as adding or removing `allUsers` or a service account) to
  unconditional bindings where `binding.Condition == nil`. Never silently strip a
  time-bounded or resource-scoped condition into a permanent grant.

## 2. `testIamPermissions` fail-closed status mapping

When a service authorizes a caller against GCP by calling `testIamPermissions` with the
caller's OAuth2 access credential, map upstream results fail-closed into distinct HTTP
statuses so clients and operators can separate authn, authz, and upstream outages:

| Upstream `testIamPermissions` outcome | HTTP status | Meaning & handling |
|---|---|---|
| `401` / invalid, expired, or revoked credential | `401 Unauthorized` | Caller is unauthenticated; prompt re-authentication. |
| `403`, or `200` missing any required permission | `403 Forbidden` | Caller is authenticated but lacks one or more required permissions; deny access. |
| Network error, timeout, `429`, or `5xx` | `503 Service Unavailable` | Transient IAM API failure; fail closed (never allow, and do not misclassify as `401`/`403`). |

Verify that every required permission appears in the response `permissions` slice; an empty
or partial match is always `403 Forbidden`.

## 3. `_json_key` Service Account Basic Auth guards

Cloud Run services must never use local service-account key files (`SKILL.md` § Never).
If a service implements a legacy protocol proxy (such as an OCI/Docker registry or Git
over HTTPS endpoint) that accepts caller-supplied GCP service-account JSON payloads under
the `_json_key` Basic Auth username, enforce all four guards before minting tokens:

1. **Strict single-object JSON decoding:** Enforce a tight body/header size cap before
   decoding and verify `io.EOF` after decoding one JSON object so trailing JSON tokens are
   rejected.
2. **Strict `type` and `token_uri` allowlist:** Require the decoded `type` field to equal
   `"service_account"` and require the decoded `token_uri` field to exactly equal
   `"https://oauth2.googleapis.com/token"`. Never allow arbitrary hostnames or schemes in
   `token_uri` (blocks SSRF to internal networks or the GCE metadata server).
3. **RSA key modulus bounds (`2048..4096` bits):** Parse the PEM-encoded RSA key and verify
   `pub.N.BitLen() >= 2048 && pub.N.BitLen() <= 4096` before signing JWT assertions. This
   rejects weak keys (`< 2048` bits) and blocks CPU-exhaustion DoS from oversized moduli
   (`> 4096` bits).
4. **Short SHA-256-keyed `TokenSource` cache:** Cache validated `oauth2.TokenSource`
   instances briefly with a short bounded TTL and bounded cache size, keyed by the SHA-256
   digest of the canonical credential bytes (never key by or log raw key material). This
   avoids a fresh OAuth2 exchange per request while bounding exposure after key revocation.

## 4. Detached ADC shutdown and drain context

`google.DefaultClient(ctx, ...)` and `google.DefaultTokenSource(ctx, ...)` bind the
initialization `ctx` into background OAuth2 token refreshes for the lifetime of the client.

- **Do not pass the signal-canceled root context directly** to ADC constructors: as soon
  as `SIGTERM` arrives on Cloud Run, canceling that context aborts token refreshes for
  active requests still draining inside `http.Server.Shutdown`.
- **Pass a detached context canceled after drain:** Create
  `authCtx, cancelAuth := context.WithCancel(context.Background())`, pass `authCtx` to
  `google.DefaultClient` / `google.DefaultTokenSource`, and invoke `cancelAuth()` only
  after `srv.Shutdown(drainCtx)` returns.
