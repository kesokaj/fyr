# Security Review Checklist — Untrusted Git, Redaction, Python Boundaries & Shell Guards

Reference for `skills/fyr-review/SKILL.md` (`--security` lens) when diffs inspect untrusted repositories, invoke `git`, emit redacted JSON/markdown artifacts, validate host paths or Python regexes, or enforce static shell/command guards.

## Untrusted-repository `git` isolation

- [ ] Strip all inherited `GIT_*` environment variables and set `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_TERMINAL_PROMPT=0`, and `GIT_NO_LAZY_FETCH=1`.
- [ ] Resolve the `git` binary strictly outside the target repository root (reject repo-local `git` shims or relative `PATH` entries).
- [ ] Pass `--no-optional-locks`, `--no-pager` (or `GIT_PAGER=cat`, since `-c core.pager=cat` does not override repo-local `pager.<cmd>`), `-c core.fsmonitor=false`, `-c status.submoduleSummary=false`, `-c diff.ignoreSubmodules=all`, and `-c log.showSignature=false` (plus `-c gpg.program=` / `-c gpg.ssh.program=` on `log`/`show`), along with `--no-ext-diff` and `--no-textconv` on diff commands so hostile repo config cannot execute fsmonitor hooks, pagers, GPG programs, external diff drivers, or submodule commands.
- [ ] Validate user-supplied refs before passing them to `git` (reject leading `-`, whitespace, NUL, and unexpected `..`, or pass `--end-of-options` before refs and `--` before paths).
- [ ] Discover repo-defined clean/smudge/process filters via `git --no-optional-locks --no-pager config --includes --name-only -z --get-regexp '^filter\..*\.(clean|smudge|process)$'` and neutralize every matching key with `-c <key>=` and `-c <prefix>.required=false` (refusing keys containing `=`, `\n`, or `\r`) before running non-config `git` commands.
- [ ] Resolve `git status --porcelain` paths relative to the repository top-level (`git rev-parse --show-toplevel`), never `cwd`.

## Recursive JSON and PEM key-block redaction

- [ ] Redact structured JSON recursively across dicts, lists, tuples, and both keys and values (never rely on top-level field filters alone); scrub values under sensitive key names (passwords, tokens, API keys, secrets, auth headers, private keys) as well as inline credential patterns.
- [ ] Redact PEM and PGP private-key blocks using a linear line-by-line state machine (never quadratic multiline regexes) that strips opening block headers, enclosed key bodies, and orphan closing footers even when truncated or split across lines.
- [ ] Run secret redaction **before** lowercasing or case-normalizing text, and exclude existing `[REDACTED]` placeholder tags from auxiliary patterns so repeated redaction passes stay idempotent.
- [ ] Reject NUL/CR/LF control characters in emitted header fields, and check NUL-stripped variants when scanning untrusted content for secret markers.

## Python & host-tool boundary checks

- [ ] **Python regex end-of-string anchoring (`\Z` vs `$`):** In Python `re`, `$` matches before a trailing `\n` even without `re.MULTILINE`. Anchor security-sensitive identifier, filename, header, revision, and SHA validation regexes with `\Z` so trailing-newline inputs cannot bypass checks.
- [ ] **Host-tool resolution (`shutil.which`) & `HOME` confinement across untrusted `cwd`:** Never call `.expanduser()` or `pathlib.Path.home()` in confinement/state-dir or `shutil.which` lookup helpers (`PATH` treats `~` literally, and both fall back to the OS password database when `HOME` is unset or on `~otheruser` lookups, bypassing validated `HOME` environment checks). Normalize resolved binaries to a canonical/absolute path (`os.path.realpath` or `Path.resolve()`), verify the path sits outside forbidden repository or workspace bases, and pass that validated absolute path to subprocesses.

## Static-lexer & best-effort guard threat-model boundary

- [ ] **Block (`HIGH` / `CRITICAL`):** Deterministic parser or state bugs, quadratic or DoS scans, fail-open error paths, and direct syntax bypasses within the static model.
- [ ] **Do not block (`INFO` / documented boundary):** Turing-complete runtime string synthesis (process-substitution stdout, multi-variable runtime concat via `read`/`IFS`, or format-round exhaustion) unless full interpreter emulation or OS sandboxing is in scope.
- [ ] **Escalation cap:** Cap remediation loops on defense-in-depth static parsers at 2–3 rounds before escalating residual static-vs-runtime trade-offs to the operator.

## Shell parser & command-guard review verification

- [ ] **Batched non-mutating empirical probing:** Gather candidate quoting, continuation, arithmetic, or globbing bypasses first and verify them in one batched, non-mutating probe against both `bash` and `/bin/sh` (`dash`) using `-n` or harmless `printf`/`echo` instead of multi-turn mental traces.
- [ ] **Syntax-valid findings only:** Confirm each candidate executes without syntax errors under at least one target shell before reporting it; discard syntax-invalid hypotheses.
- [ ] **Cross-shell divergences:** Probe `bash` vs `dash` differences explicitly, including `case` bracket expressions (`[...]`), POSIX double-quote `\<CR><LF>` line continuations, `bash` arithmetic inside array subscripts, `declare -i`, `[[ ... ]]`, and `${var:offset:len}`.
