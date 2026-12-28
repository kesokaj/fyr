---
name: bash
description: "Bash/Zsh scripting, safe pipelines, jq/rg/fd/yq, and interactive setup wizards. Not for Go backend or TS/React app code."
---

# Bash & Shell Scripting

Expert guidance for writing robust, maintainable, and secure shell scripts following modern best practices.

## When to Use

- Writing or reviewing Bash/Zsh scripts
- Generating interactive human-in-the-loop setup, credential, or migration wizards (`./references/wizard.md`)
- Automating tasks with shell commands
- Argument parsing, error handling, or signal traps
- Using CLI tools: `jq`, `rg`, `fd`, `fzf`, `yq`, `bat`
- POSIX portability questions

## When NOT to Use

- Application logic that belongs in Go or TypeScript
- Terraform/IaC configuration (use the `terraform` skill)
- CI/CD pipeline design beyond shell steps (use platform-specific docs)

## When to Stop Using Shell

Shell is the right tool for glue scripts and automation. Switch to Go when:

- The script exceeds **~100 lines** of non-trivial control flow (conditionals, loops, data transformation)
- **Performance matters** — shell is slow for anything compute-heavy
- You need **data structures** beyond arrays and strings (maps, sets, structs)
- **Error handling** requires more granularity than exit codes
- **Multiple developers** will maintain the script — shell is harder to read at scale

If the script is mostly calling other utilities with little data manipulation, shell is fine regardless of length.

## Core Rules

1. Always use `#!/usr/bin/env bash` and `set -euo pipefail`
2. Quote all variables: `"$variable"`, never `$variable`
3. Use `[[ ]]` for conditionals, `(( ))` for arithmetic
4. Use `local` for function variables, `readonly` for constants
5. Clean up with `trap cleanup EXIT`
6. Validate all inputs before use
7. Use `$()` for command substitution, never backticks
8. Never use `eval` — build commands with arrays instead
9. Under `set -euo pipefail`, guard expected zero-match `grep` calls (`rc=0; grep ... || rc=$?; (( rc <= 1 ))`) so exit `1` (no match) does not abort checks while exit `>= 2` still fails closed

## Escapes survive tools

A file tool can turn an escape into its character (`\u0041` written as `A`). After writing text meant to keep an escape, `grep -n` for the escape itself, and write it through a script when the tool keeps converting it; a check for an escape builds its needle from character codes and never quotes the escape itself. After a heredoc or generated write, `git diff --numstat <path>`: a `-` in both columns means the file is BINARY and invisible to every reviewer.

## Installed commands

An installed COMMAND is verified by the shell that will run it — the bare name, after `hash -r` (bash) or `rehash` (zsh), then `type <name>` when it disagrees — never by the file that was moved into place: an earlier `PATH` entry or the shell's command hash shadows it with every file-level check green. Before claiming a script is done, apply `review-standards` § 8 (the code-shape rules).

## Concurrency & Lock Files (`BUG-005`)

Never use bare `mkdir`/`rmdir` mutex spinlocks in shell helpers or fake-CLI test scripts: under Linux `rust-coreutils` (`uutils`), concurrent `mkdir` contention races fail to serialize callers (`BUG-005`). Use POSIX `set -C` (`noclobber`) exclusive file creation (`( set -C; : > "$lockfile" ) 2>/dev/null`, backed by kernel `O_CREAT|O_EXCL`) with `trap 'rm -f "$lockfile"' EXIT`, or `flock` on an open file descriptor when `util-linux` is available. Verify concurrent shell-test scripts with `go test -race -count=10`.

## CLI, Database & Non-AST Lookup Hygiene

- **Structured CLI output first:** Prefer `fyr` subcommands with `--json` (for example `fyr report --json`, `fyr record list --json`, `fyr search --json`) over ad-hoc database queries. Inspect CLI flags and capabilities via `--help` rather than dumping strings from compiled binaries.
- **Verify SQLite schemas before querying:** When a raw `sqlite3` fallback is genuinely required, run `PRAGMA table_info(<table>);` first instead of guessing column names.
- **Parse JSON safely:** Use `jq` (checking the producer's exit status first so empty stdout never trips a parser) or a single-quoted heredoc (`python3 - <<'PY' ... PY`) rather than double-quoted `python3 -c` one-liners that break on shell quoting or line continuations.
- **Search-first for non-AST files:** For Bash scripts, systemd units, Makefiles, and config files outside the Go/TS AST graph, run `fyr search <words>` first to locate paths and line numbers, then issue bounded `StartLine`/`EndLine` `read_file` calls instead of full-file reads, shell `cat`/`head`/`tail` skips, or raw `grep`.

## Reference Library

For detailed patterns, examples, and templates, consult the reference files:

* **Script Foundations, Variables, Error Handling, Functions, Conditionals, Loops, Arrays, Portable Timeout Watchdogs**
  Read → `./references/bash-fundamentals.md`

* **Hardened Installers, Archive Verification & Privilege Hygiene (errexit, tar traversal, `sudo -k`, Bash 5.2+ `patsub_replacement`)**
  Read → `./references/installer-and-privilege-hardening.md`

* **Testing, ShellCheck, Linting, CI Validation**
  Read → `./references/testing-linting.md`

* **Makefile Patterns, Targets, Conventions**
  Read → `./references/makefile-patterns.md`

* **Interactive Human-in-the-Loop Setup, Secret & Migration Wizards (`set_gcp_secret`, `gh secret`, `.env`)**
  Read → `./references/wizard.md` · Template → `./assets/wizard-template.sh`

> [!TIP]
> When the user asks you to write a shell script, immediately read the reference file to apply correct patterns for error handling, argument parsing, and cleanup.

## Further Reading

- [Google Shell Style Guide](https://google.github.io/styleguide/shellguide.html) — Google's internal shell conventions (used as a reference for function documentation and style)
