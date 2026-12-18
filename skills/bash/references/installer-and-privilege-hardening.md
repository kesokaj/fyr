# Hardened Installer & Privileged Script Checklist

Apply these rules whenever writing Bash installers, release/archive downloaders, or `sudo`/root host-setup scripts.

## 1. Preserve `set -euo pipefail` Failure Propagation

- **Assign before `read`:** Never write `read -r os arch <<< "$(detect_arch)"`. `read` returns `0` on the here-string's trailing newline and silently masks a failing `detect_arch`. Assign the command substitution first:

```bash
out="$(detect_arch)"
read -r os arch <<< "$out"
```

- **Do not negate subshell functions relying on `errexit`:** Writing `if ! (run_stage); then` disables `set -e` inside `run_stage` for its entire call tree. Check exit status explicitly or handle errors inside the function.
- **Avoid early-exit pipes under `pipefail`:** Piping `find` into `head -n 1` kills `find` with `SIGPIPE` (exit `141`) once `head` closes the pipe. Tell the producer to stop itself instead:

```bash
first_match="$(find "$dir" -maxdepth 2 -type f -name '*.conf' -print -quit)"
```

## 2. Harden Downloads, Checksums, and Archive Extraction

- **Verify HTTPS downloads with SHA-256 before executing:** Never pipe a remote download directly into a shell. Fetch both the artifact and its checksum manifest over HTTPS into a private staging directory, strip `\r` line endings, permit a bare single-field hash fallback only when `NR == 1 && NF == 1`, and verify with `sha256sum` (or `shasum -a 256` on macOS) before extracting or executing:

```bash
stage_dir="$(mktemp -d)"
chmod 0700 "$stage_dir"
trap 'rm -rf -- "$stage_dir"' EXIT

curl --proto '=https' --tlsv1.2 -fsSL \
    "https://example.invalid/releases/${version}/${asset}" \
    -o "${stage_dir}/${asset}"
curl --proto '=https' --tlsv1.2 -fsSL \
    "https://example.invalid/releases/${version}/SHA256SUMS" \
    -o "${stage_dir}/SHA256SUMS"

tr -d '\r' < "${stage_dir}/SHA256SUMS" > "${stage_dir}/SHA256SUMS.clean"
expected_line="$(
    awk -v asset="$asset" '
        NR == 1 && NF == 1 { bare = $1 }
        $2 == asset { print $1 "  " asset; found = 1; exit }
        END {
            if (!found && NR == 1 && bare != "") {
                print bare "  " asset
                found = 1
            }
            exit !found
        }
    ' "${stage_dir}/SHA256SUMS.clean"
)"

(
    cd -- "$stage_dir"
    if command -v sha256sum >/dev/null 2>&1; then
        printf '%s\n' "$expected_line" | sha256sum -c -
    else
        printf '%s\n' "$expected_line" | shasum -a 256 -c -
    fi
)
```

- **Validate tarballs before extraction:** Inspect every entry with `tar -tvzf "$archive"` before extracting. Reject absolute paths (starting with `/`), parent-directory traversal (`..` segments), and non-regular file types (anything not starting with `-` blocks symlinks `l`, hardlinks `h`, FIFOs, and device nodes; allow `d` only when subdirectories are expected). Extract with ownership and mode preservation disabled:

```bash
validate_tarball() {
    local archive="$1"
    local listing paths line

    listing="$(tar -tvzf "$archive")"
    while IFS= read -r line; do
        [[ -n "$line" ]] || continue
        case "${line%% *}" in
            -*) ;;
            *)
                printf 'error: non-regular archive entry: %s\n' "$line" >&2
                return 1
                ;;
        esac
    done <<< "$listing"

    paths="$(tar -tzf "$archive")"
    while IFS= read -r line; do
        case "$line" in
            ""|/*|..|../*|*/..|*/../*)
                printf 'error: unsafe archive path: %s\n' "$line" >&2
                return 1
                ;;
        esac
    done <<< "$paths"
}

validate_tarball "$archive"
tar -xzf "$archive" --no-same-owner --no-same-permissions -C "$extract_dir"
```

- **Clear Go checksum bypasses on Go tool installs:** Force checksum database verification explicitly:

```bash
env -u GONOSUMDB -u GOPRIVATE GOSUMDB=sum.golang.org go install -- "$pkg"
```

## 3. Privilege Hygiene, Atomic Writes, and Safe Templating

- **Pin `PATH` and drop `sudo` credentials:** At root entrypoints, pin `PATH="/usr/sbin:/usr/bin:/sbin:/bin"`. When a script transitions from privileged steps to unprivileged user-space steps, invalidate cached `sudo` credentials with `sudo -k` (and call `sudo -k` in the `EXIT` trap).
- **Private staging dirs and atomic commits:** Create private directories with `install -d -m 0700 -- "$dir"` rather than `mkdir -p -m 0700` (which leaves intermediate parent directories permissive under ShellCheck SC2174). Write temporary files on the destination filesystem and commit atomically with `mv -fT -- "$tmp" "$dest"` on Linux (or `mv -f -- "$tmp" "$dest"` on macOS).
- **Chain `EXIT` cleanup hooks in sourced libraries:** Append to an array of cleanup callbacks instead of calling `trap my_cleanup EXIT` directly, which overwrites caller traps.
- **Disable `patsub_replacement` on Bash 5.2+ before template substitution:** Bash 5.2 enabled `patsub_replacement` by default, causing `&` inside replacement strings of `${text//placeholder/$val}` to expand into the matched pattern. Turn it off before rendering templates, validate interpolated values against control characters and unit-file metacharacters, and verify no unrendered placeholders remain:

```bash
render_template() {
    local template="$1"
    local placeholder="$2"
    local val="$3"

    # Prevent Bash 5.2+ from expanding '&' in $val as the matched placeholder.
    shopt -u patsub_replacement 2>/dev/null || true

    if [[ "$val" =~ [[:cntrl:]\;\$\\\`] ]]; then
        printf 'error: unsafe character in template value\n' >&2
        return 1
    fi

    local rendered="${template//"$placeholder"/$val}"
    if [[ "$rendered" == *"$placeholder"* ]]; then
        printf 'error: unrendered placeholder %s remains\n' "$placeholder" >&2
        return 1
    fi
    printf '%s' "$rendered"
}
```

- **Keep installed artifacts declarative:** Store installed configs, systemd units, and helper scripts as standalone files paired with a declarative manifest rather than multi-file self-extracting Bash heredocs, and always pass `--` before variable path operands.
