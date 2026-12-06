# Deploy — GCP

<!-- Agent-only brain.db record (Telegraphic/Structured Markdown; no YAML frontmatter; keep Caution before destructive commands). -->

Canonical `docker buildx`, Artifact Registry push, `gcloud run deploy`, canary rollout, and traffic rollback commands live in Git at `docs/deploy.md` or `README.md` (`## Deploy`) (`ADR-547`), alongside `cloud-run-deploy`, `terraform`, and `operate-gcp`. Keep this `brain.db` record strictly for GCP target defaults, rollout/network/Terraform/DB parameters, standing operator steps, and the `## Operate` table — never duplicate canonical deploy or rollback shell blocks here.

**Not applicable yet:** this project has no GCP target. Delete this line and fill the defaults when the operator asks for one.

## Recorded defaults

Ask the operator once per the global context, and never invent or copy defaults from another project. `AGENTS.md` points here so future sessions read this table instead of asking again.

| Setting | Value |
|---|---|
| Project ID | |
| Region | |
| Artifact Registry repository | |
| Service name | |
| Public (unauthenticated) | yes / no |
| Service account | |

## Rollout and network

Record each rollout, network, Terraform, and database choice once with its reason. `cloud-run-deploy` reads the first five rows (its § What `DEPLOY-gcp` records) and `terraform` reads the Terraform state row; leave undecided rows empty.

| Row | Value |
|---|---|
| Rollout | canary tag (`canary`), traffic slice (`10`), watch window, promote step (`--to-latest`) |
| Ingress / IAP / VPC | `--ingress` value; `--iap` yes/no and who holds `roles/iap.httpsResourceAccessor`; `--network`/`--subnet`/`--vpc-egress` or none |
| Cloud SQL | the `PROJECT:REGION:INSTANCE` for `--add-cloudsql-instances`, or none |
| Probes and scale | startup probe path; `--min-instances`/`--max-instances`/`--concurrency` when set |
| Secrets | `--set-secrets` names and pinned versions (names, never values; never `--set-env-vars`) |
| Terraform state | the GCS bucket (`PROJECT-tfstate` or its suffixed name) and prefix, or none when nothing is in HCL (`terraform` skill owns shape; `cloud-run-deploy` owns revisions/traffic) |
| Database roles | the path (`data-gcp` skill): socket and password with `app`, or IAM authentication with `<app>-run` and `<app>-migrate` and one-time `GRANT CREATE` date |

## Verify & infrastructure notes

- **Verify target:** record the health URL, `gcloud run services describe` target, and startup/error log query once deployed.
- **Terraform path:** record `infra/` root path when managing multi-service resources via `terraform`; canonical `plan`/`apply` steps live in `terraform` skill and `docs/deploy.md`.

## Operator steps

Record standing manual procedures here: one-time `gcloud-setup` login and ADC, one-time database grants (`data-gcp` skill — `postgres` password and owner grant), and the monthly dependency and base-image check from `## Operate`. Never store pending tasks here; put those as dated rows in `TODO.md` `## Backlog`.

## Operate

> **Caution:** Shifting 100% of Cloud Run traffic reverts live production requests immediately. Read all `change` records between the target revision and the serving revision before rolling back via `docs/deploy.md` (`## Rollback`) or `cloud-run-deploy`; a security fix, service-account change, or secret rotation requires operator sign-off, and rotated secret versions stay disabled (`operate-gcp` skill).

Maintain this runbook once the service is live (`operate-gcp` skill); read every value from GCP rather than guessing.

| Row | Value |
|---|---|
| Last good revision | updated by the `/fyr-release` deploy row after every release |
| Rollback | Follow `docs/deploy.md` (`## Rollback`) / `cloud-run-deploy` (§ Rollback) to shift 100% traffic to `Last good revision` above and `--remove-tags canary` if set |
| Logs | `gcloud run services logs read SERVICE --region REGION --limit 50 --log-filter 'severity>=ERROR' --freshness 1h` |
| Uptime check | name, path (`/healthz`), or "none: IAM-gated service, alert on metrics" |
| Notification channel | `projects/P/notificationChannels/ID` (created once with `gcloud beta monitoring channels create`) |
| Alerting policies | display names (the 5xx-rate policy at least) |
| Dependency cadence | `govulncheck ./...`, `npm audit --omit=dev`, base-image check: before every release and monthly; last run date |
| Incidents | each one a `bugs/BUG-NNN` record; the prevention rule's mechanism (probe, policy, test) |
