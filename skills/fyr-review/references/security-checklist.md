# Security Review Checklist — Untrusted Git & Structured Redaction

Reference for `skills/fyr-review/SKILL.md` (`--security` lens) when diffs inspect untrusted repositories, invoke `git`, or emit redacted JSON/markdown artifacts.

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
