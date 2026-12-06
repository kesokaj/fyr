# Deploy, Release, and Rollback — <project>

<!-- Track 1: human-first documentation (docs-ste100-80). No YAML frontmatter.
     Write short active prose with a 1-3 sentence BLUF per ## section, place
     > [!CAUTION] callouts before destructive or traffic-shifting commands, cap
     Mermaid diagrams at <= 12 nodes, and fold > 12-row tables in <details>.
     Delete unused target sections when copying this template into a repository. -->

Canonical build, release, deploy, verify, and rollback commands live here so a fresh clone works without `fyr` or `brain.db`. Agents read `brain.db` (`DEPLOY-local`, `DEPLOY-remote`, `DEPLOY-gcp`) only for host-specific standing permissions, workstation quirks, rollout defaults, and agent notes.

## Local build and run

Build, start, and test the project locally with native toolchain commands before touching remote targets. Start local database services and run migrations before starting the app.

```bash
<build command>      # example: go build ./cmd/<app>
<run command>        # example: go run ./cmd/<app>
<test command>       # example: go test -race ./...
```

When the project uses local Compose dependencies:

```bash
docker compose up -d db
docker compose ps
<migration command>  # example: go run ./cmd/<app> migrate
```

> [!CAUTION]
> Running `docker compose down -v` deletes local database volumes and all test data permanently. Run it only when resetting local state.

```bash
docker compose down -v
```

## Release and publish

Cut releases only on an explicit operator turn via `/fyr-release vX.Y.Z`. Confirm a clean tree and passing tests before creating an annotated tag.

```bash
test -z "$(git status --porcelain --untracked-files=all)" \
&& <test command> \
&& git tag -a vX.Y.Z -m "<project> vX.Y.Z" \
&& git push origin main \
&& git push origin vX.Y.Z
```

Build and verify release artifacts from the tagged clean tree, then publish them to your release target. Delete this step if the project does not ship packaged artifacts.

## Remote deploy

Deploy to a Linux host or VM over SSH only when the operator requests it. Read the host alias, install path, and service unit from `DEPLOY-remote`.

> [!CAUTION]
> Replacing the live binary and running `sudo systemctl restart` interrupts active connections until health checks pass. Back up the previous binary first.

```bash
GOOS=linux GOARCH=amd64 go build -o dist/server ./cmd/server \
&& scp dist/server <host>:<install path>/server.new \
&& ssh <host> '([ ! -e <install path>/server ] || cp <install path>/server <install path>/server.prev) && mv <install path>/server.new <install path>/server && sudo systemctl restart <unit>'
```

For container hosts, run `docker compose pull && docker compose up -d` over SSH. For static SPAs, run `npm run build` and sync `dist/` assets to the host.

## GCP Cloud Run deploy

Build a `linux/amd64` container image, push an immutable short-SHA tag to Artifact Registry, and deploy to Cloud Run. Read project defaults, service account, and rollout flags from `DEPLOY-gcp`.

```bash
IMAGE="${REGION}-docker.pkg.dev/${PROJECT}/${REPO}/${SERVICE}" \
&& TAG="$(git rev-parse --short HEAD)" \
&& docker buildx build --platform linux/amd64 -t "${IMAGE}:${TAG}" --load . \
&& docker push "${IMAGE}:${TAG}" \
&& gcloud run jobs execute "${MIGRATE_JOB}" --region "${REGION}" --wait \
&& gcloud run deploy "${SERVICE}" --image "${IMAGE}:${TAG}" --region "${REGION}" --service-account "${SA}"
```

For a canary rollout instead of immediate promotion, deploy a tagged zero-traffic revision first.

> [!CAUTION]
> Running `gcloud run services update-traffic` shifts live production traffic immediately. Test the tagged canary URL and inspect error logs before promoting traffic.

```bash
gcloud run deploy "${SERVICE}" --image "${IMAGE}:${TAG}" --region "${REGION}" --service-account "${SA}" --no-traffic --tag canary
gcloud run services update-traffic "${SERVICE}" --region "${REGION}" --to-tags canary=10
gcloud run services update-traffic "${SERVICE}" --region "${REGION}" --to-latest
```

## Verify

Check these four items after any local, remote, or Cloud Run deployment.

1. Confirm the health endpoint or CLI smoke command succeeds.
2. Confirm the running version or serving revision matches the deployed commit.
3. Check service logs for startup warnings or `5xx` errors.
4. Update `Last good revision` in `DEPLOY-gcp` after a successful Cloud Run deploy.

## Rollback

Restore the previous known-good artifact or revision first, then inspect logs. Read recent `change` records before rolling back across a security fix or schema migration.

- **Local checkout:** Check out the previous known-good commit, rebuild, and restart locally.

> [!CAUTION]
> Restoring the previous binary and running `sudo systemctl restart` reverts live host traffic immediately. Confirm database schema compatibility first.

- **Remote host:**

```bash
ssh <host> 'mv <install path>/server.prev <install path>/server && sudo systemctl restart <unit>'
```

> [!CAUTION]
> Shifting 100% traffic with `gcloud run services update-traffic` reverts live Cloud Run requests immediately. Keep rotated secret versions disabled and verify security fixes before rolling back.

- **GCP Cloud Run:**

```bash
gcloud run services update-traffic "${SERVICE}" --region "${REGION}" --to-revisions <good-revision>=100
```
