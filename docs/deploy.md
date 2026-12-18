# Deploy, Release, and Rollback — `fyr`

Canonical build, install, release, update, and rollback commands live here so any bare `git clone` works without `fyr` or `brain.db` (`ADR-547`). See [`README.md#how-it-works`](../README.md#how-it-works) and `SPEC-fyr-delivery` for the delivery model and outbound boundaries. Machine-specific standing permissions, workstation SDK paths, and known vulnerability tables live in `brain.db` (`DEPLOY-local` and `DEPLOY-remote`).

## Prerequisites

Install these tools on the build or release machine before running commands below.

- **Go `1.24.4+` and Git:** Required for source builds and releases. Never add a `toolchain` line to `go.mod` (`ADR-029`).
- **`~/.local/bin` on `PATH`:** Where `fyr install` writes the binary. Add `~/.local/bin` to shell and `systemd --user` `PATH` settings.
- **Antigravity CLI (`agy`):** Required to use the installed harness. `fyr install` writes only `~/.gemini/config/` and `~/.local/bin/fyr`.
- **GitHub CLI (`gh`):** Required only when creating GitHub Releases and uploading assets (`gh auth status`).

> [!NOTE]
> **Ubuntu 26.04 (Linux namespace isolation):** Ubuntu 26.04 restricts unprivileged user namespaces via AppArmor, blocking `internal/isolate` mounts (`fyr eval` and isolate-dependent tests) with `permission denied`.
> Add an AppArmor profile granting `userns,` to `~/.local/bin/fyr`, or run `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` on dev hosts.
> Persist the sysctl in `/etc/sysctl.d/99-fyr-userns.conf` if you prefer the host-wide toggle over a dedicated profile.

## Local build and install

Clone `git@github.com:kesokaj/fyr.git` (or HTTPS `https://github.com/kesokaj/fyr.git`) and run verification checks before building or installing. For development testing, always pass `--home .agents/scratch/<name>` so real user state stays untouched.

```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race -timeout 30m ./...
CGO_ENABLED=0 go build ./cmd/fyr
go run ./cmd/fyr install --home .agents/scratch/home   # scratch install
```

Install into the real home directory from a clean checkout:

```bash
go run ./cmd/fyr install --repo "$PWD" && hash -r && fyr status && fyr version
```

Confirm `fyr status` prints a warning-free `binary` line, zero `shadowed` lines, and `drift none`.

### Plain directory copy (offline fallback)

An unpacked source tree without `.git` installs with Go and a populated module cache (`go mod download`).

```bash
go run ./cmd/fyr install --repo "$PWD" && fyr status
```

`fyr update` refuses plain copies. Unpack the target version and rerun `install` to upgrade or roll back a plain copy.

## Release build and publish

Releases are annotated `vX.Y.Z` tags on `main` cut only from the operator's turn via `/fyr-release vX.Y.Z` (`PRD.md` R9). Never auto-release or push a tag without operator sign-off.

### 1. Pre-tag checks and annotated tag

Run the chained guards below on a clean `main` working tree before creating and pushing the tag.

```bash
gh auth status \
&& test -z "$(git status --porcelain --untracked-files=all)" \
&& test -z "$(git status --porcelain --ignored --untracked-files=all -- context skills agents commands rules workflows)" \
&& go test -count=1 -run TestEmbedHoldsOnlyTrackedFiles ./... \
&& ! git log --format=%B origin/main..HEAD | grep -qiE '^[[:space:]]*(Claude-Session|Co-Authored-By):' \
&& git tag -a vX.Y.Z -m "fyr vX.Y.Z" \
&& test "$(git cat-file -t vX.Y.Z)" = tag \
&& test "$(git rev-parse vX.Y.Z^{commit})" = "$(git rev-parse HEAD)" \
&& git merge-base --is-ancestor vX.Y.Z^{commit} main \
&& git push origin main \
&& git push origin vX.Y.Z
```

### 2. Cross-compile, archive, and checksum

Re-run the embedded-tree guard right before building release binaries (`go:embed` reads the working tree).

```bash
( set -euo pipefail
  test -z "$(git status --porcelain --ignored --untracked-files=all -- context skills agents commands rules workflows)"
  go test -count=1 -run TestEmbedHoldsOnlyTrackedFiles ./...
  mkdir -p .agents/scratch/release-vX.Y.Z
  for target in linux/amd64 darwin/arm64 linux/arm64; do
    GOOS="${target%/*}" GOARCH="${target#*/}" CGO_ENABLED=0 GOTOOLCHAIN=local \
      go build -trimpath -ldflags "-X main.version=vX.Y.Z" \
      -o ".agents/scratch/release-vX.Y.Z/fyr-${target%/*}-${target#*/}" ./cmd/fyr
  done
  git archive --format=zip --prefix=fyr-vX.Y.Z/ -o .agents/scratch/release-vX.Y.Z/fyr-vX.Y.Z.zip vX.Y.Z
)
```

Generate and verify unsigned `SHA256SUMS` (`ADR-053`) and run the `--from-zip` dry-run check:

```bash
( set -euo pipefail
  cd .agents/scratch/release-vX.Y.Z
  printf '# fyr %s\n' vX.Y.Z > SHA256SUMS
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum fyr-linux-amd64 fyr-darwin-arm64 fyr-linux-arm64 fyr-vX.Y.Z.zip >> SHA256SUMS
    sha256sum -c SHA256SUMS
  else
    shasum -a 256 fyr-linux-amd64 fyr-darwin-arm64 fyr-linux-arm64 fyr-vX.Y.Z.zip >> SHA256SUMS
    grep -v '^#' SHA256SUMS | shasum -a 256 -c -
  fi
  mkdir -p ../zipcheck
  "./fyr-$(go env GOOS)-$(go env GOARCH)" update --from-zip fyr-vX.Y.Z.zip --home ../zipcheck --dry-run > ../zipcheck.out
  grep -q "CHECKED against the SHA256SUMS of release vX.Y.Z" ../zipcheck.out
)
```

When `fyr` is installed, mark the release scratch directories and zipcheck output with a 24-hour TTL:

```bash
fyr gc mark --ttl 24h --producer release \
  .agents/scratch/release-vX.Y.Z \
  .agents/scratch/zipcheck \
  .agents/scratch/zipcheck.out
```

### 3. Publish GitHub Release assets

Write non-empty release notes to `.agents/scratch/release-notes-vX.Y.Z.md` before running this block. On a bare clone without `brain.db`, remove the notes guard and pass `--generate-notes` instead of `--notes-file`. The script fails fast on missing or empty notes, uploads each asset independently, and exits non-zero if any upload fails.

```bash
( set -euo pipefail
  notes=".agents/scratch/release-notes-vX.Y.Z.md"
  if [ ! -f "$notes" ] || [ ! -s "$notes" ]; then
    printf 'error: release notes missing or empty: %s\n' "$notes" >&2
    exit 1
  fi
  cd .agents/scratch/release-vX.Y.Z
  gh release create vX.Y.Z --repo github.com/kesokaj/fyr --verify-tag --title "fyr vX.Y.Z" \
    --notes-file ../release-notes-vX.Y.Z.md
  failed=0
  failed_assets=""
  for a in SHA256SUMS fyr-linux-amd64 fyr-darwin-arm64 fyr-linux-arm64 fyr-vX.Y.Z.zip; do
    if ! gh release upload vX.Y.Z --repo github.com/kesokaj/fyr "$a" --clobber; then
      failed=$((failed + 1))
      failed_assets="${failed_assets:+$failed_assets }$a"
    fi
  done
  if [ "$failed" -gt 0 ]; then
    printf 'error: %d asset upload(s) failed: %s\n' "$failed" "$failed_assets" >&2
    printf 'retry from repo root: for a in %s; do gh release upload vX.Y.Z --repo github.com/kesokaj/fyr ".agents/scratch/release-vX.Y.Z/$a" --clobber; done\n' "$failed_assets" >&2
    exit 1
  fi
  gh release view vX.Y.Z --repo github.com/kesokaj/fyr --json assets --jq '.assets[].name'
)
```

### 4. Clean up release scratch artifacts

After asset uploads and post-tag real-home install checks pass, mark the release notes alongside the release scratch paths so auto-GC sweeps them after their `24h` TTL expires without touching other project scratch artifacts (such as `.agents/scratch/agents/` reports or scratch homes). On a bare clone without `fyr`, remove `.agents/scratch/release-vX.Y.Z`, `.agents/scratch/zipcheck`, `.agents/scratch/zipcheck.out`, and `.agents/scratch/release-notes-vX.Y.Z.md` manually after verification.

```bash
fyr gc mark --ttl 24h --producer release \
  .agents/scratch/release-vX.Y.Z \
  .agents/scratch/zipcheck \
  .agents/scratch/zipcheck.out \
  .agents/scratch/release-notes-vX.Y.Z.md
```

### SemVer policy

Choose the version increment based on user-visible changes since the previous tag.

- **PATCH:** Fixes and optimizations to released behavior without breaking existing installs.
- **MINOR:** Additive skills, agents, rules, context guidance, CLI flags, or installer features.
- **MAJOR:** Breaking path moves, renamed verbs, or incompatible manifest changes.

## Remote update channels

Each machine pulls updates independently over public GitHub HTTPS through one of three channels.

### Checkout place

Update a clean source checkout in place:

```bash
fyr update --check   # exits 2 when behind, 0 when current, 1 on dirty tree
fyr update           # fast-forwards main, rebuilds binary, and reinstalls
```

Optional Linux `systemd --user` service (`~/.config/systemd/user/fyr-update.service`) for automatic clean-tree pulls:

```ini
[Service]
Type=oneshot
ExecStart=%h/.local/bin/fyr update --repo %h/Workspace/fyr
Environment=PATH=%h/.local/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
```

### Release-binary place

Bootstrap a new machine from a release binary without Git or Go. Set `ASSET` to `fyr-linux-amd64`, `fyr-darwin-arm64` (Apple Silicon macOS), or `fyr-linux-arm64`.

> [!NOTE]
> The cleanup step `rm -r "$D"` removes only the fresh temporary directory created by `mktemp -d`.

```bash
V=vX.Y.Z && ASSET=fyr-linux-amd64 \
&& D=$(mktemp -d) && cd "$D" \
&& curl -fsSLO "https://github.com/kesokaj/fyr/releases/download/$V/$ASSET" \
&& curl -fsSLO "https://github.com/kesokaj/fyr/releases/download/$V/SHA256SUMS" \
&& grep -qxF "# fyr $V" SHA256SUMS \
&& awk -v a="$ASSET" '$2 == a {print; found=1} END {exit !found}' SHA256SUMS | sha256sum -c - \
&& chmod +x "$ASSET" \
&& test "$("./$ASSET" version)" = "fyr $V" \
&& mkdir -p ~/.local/bin && mv "$ASSET" ~/.local/bin/fyr && cd ~ && rm -r "$D" \
&& hash -r && fyr install && fyr status
```

On macOS, set `ASSET=fyr-darwin-arm64` and replace `sha256sum -c -` with `shasum -a 256 -c -`. Move forward later with `fyr update`.

### Zip place (offline or restricted)

Place `fyr-vX.Y.Z.zip` and `SHA256SUMS` in one directory and run:

```bash
fyr update --from-zip ~/Downloads/fyr-vX.Y.Z.zip && fyr status
```

## Verify an install

Check these four items after any local or remote deployment.

1. Run `fyr status` and confirm a warning-free `binary` line, zero `shadowed` lines, and `drift none`.
2. Run `fyr version` and confirm it matches the deployed commit or release tag (`hash -r` clears cached paths).
3. Run `fyr render | head -3` to confirm the assembled global context prints cleanly.
4. Confirm `/skills` and `/agents` list harness entries in `agy` with zero parse errors in `~/.gemini/antigravity-cli/log/cli-*.log`.

## Rollback

> [!CAUTION]
> SQLite stores under `~/.config/fyr/` (`brain.db`, `metrics.db`, `search.db`) migrate forward only (`BUG-507`). Never roll back to a commit or release older than the binary that last migrated the local stores. Back up `~/.config/fyr/` before rolling back across releases.

- **Checkout place:** Check out the last known-good commit and reinstall (`fyr update` pauses until `main` can fast-forward):

```bash
git checkout <good-commit> && go run ./cmd/fyr install --repo "$PWD" && hash -r && fyr status
```

- **Release-binary place:** Download and checksum-verify the earlier release binary (`fyr update` never downgrades), replace `~/.local/bin/fyr`, and run `hash -r && fyr install`.
- **Full uninstall:** Run `fyr uninstall` to remove managed files under `~/.gemini/config/`, `~/.local/bin/fyr`, and `fyr auto` timers while preserving `~/.config/fyr/` stores and configs.
