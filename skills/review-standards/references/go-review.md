# Go review checklist

Concrete checks for Go diffs. Idiom authority: the `golang` skill. Cite file:line in findings.

## Errors

- [ ] Every `err` handled at the call site. `_ = doThing()` and empty `if err != nil {}` are findings.
- [ ] Wrapped with context on the way up: `fmt.Errorf("loading config %q: %w", path, err)` — `%w`, not `%v`, when callers may `errors.Is`/`errors.As`.
- [ ] Sentinel comparisons use `errors.Is(err, os.ErrNotExist)` (or `fs.ErrNotExist`), never `err == ...` or string matching on `err.Error()`; missing-file fallbacks branch strictly on `fs.ErrNotExist` (never swallowing permission/I/O errors — test `0000`-mode child dirs and preserve sibling traversal and non-zero pipeline exit codes).
- [ ] No `panic()` for recoverable conditions; `log.Fatal` only in `main`/`init` paths, never in libraries.
- [ ] Errors logged **or** returned, not both — double-logging the same failure at every layer is a finding.
- [ ] Fail-closed nil checks on security guard / DI callback structs: a nil callback must deny or error, never silently bypass.
- [ ] Check `os.Stat` / `os.Lstat` errors before calling methods on the returned `fs.FileInfo` (never dereference `info` before `err == nil`).

## Concurrency & context

- [ ] `context.Context` is the first parameter of anything that blocks, does I/O, or fans out; never stored in a struct.
- [ ] Every goroutine has a defined exit: context cancellation, channel close, or `errgroup.Group` — `go func()` with no stop condition is a finding.
- [ ] `select` loops include `<-ctx.Done()`; tickers and timers are stopped.
- [ ] Shared maps/slices guarded (mutex or confined to one goroutine); flag data races the tests wouldn't catch — ask whether `go test -race` ran.
- [ ] `sync.WaitGroup.Add` called before the goroutine starts, not inside it.

## Resources

- [ ] `defer f.Close()` immediately after a successful open; `Close()` errors checked on writers (a swallowed close loses the final flush).
- [ ] No `defer` inside a loop that accumulates resources — extract the body into a function.
- [ ] HTTP: `resp.Body` closed on every path, including non-200; clients carry timeouts (`http.Client{Timeout: ...}` or per-request context) — the zero-value client's infinite wait is a finding in server code.
- [ ] Under SQLite `SetMaxOpenConns(1)`, buffer `*sql.Rows` into a slice and `rows.Close()` before issuing nested queries (otherwise nested queries deadlock on the single connection).
- [ ] Bounded regular-file reads use `O_NOFOLLOW` + `f.Stat()` + `io.LimitReader(f, max+1)` — never `os.Lstat` followed by `os.ReadFile` (TOCTOU and unbounded read).
- [ ] Sentinel files and security markers (lock/guard/stamp files) are inspected with `os.Lstat` (or `os.Root.Lstat`, or `EvalSymlinks` plus a containment check) to reject symlink bypasses; `ModeSymlink` is only visible through `Lstat` (`os.Stat` follows links and reports `IsDir()==true`), and on `Lstat` results `IsDir()` and `IsRegular()` both return `false` for symlinks and FIFOs, so root/traversal guards must explicitly reject `ModeSymlink` and non-regular destinations.
- [ ] Mutable or untrusted local directory roots are pinned via `os.OpenRoot(top)` with relative `Stat`/`Lstat`/`OpenFile` calls and `fs.ReadDir(root.FS(), rel)` (or `root.Open(rel)` + `f.ReadDir`), closing directory-swap TOCTOU windows. Workspace lockfiles create an `O_EXCL` temp file inside the pinned `*os.Root`, acquire a non-blocking kernel `flock(LOCK_EX|LOCK_NB)` before atomic rename, and verify `os.SameFile` before unlink (in Linux `ext4`/`tmpfs` `(st_dev, st_ino)` swap tests, hold the old fd open or pre-create a sibling file so the freed inode is not immediately recycled); never rely on `kill(pid, 0)` alone, and reject `syscall.EPERM` and `pid <= 1` as non-owned.

## API & structure

- [ ] Accept interfaces, return concrete types; interfaces defined in the consuming package and kept small (1–3 methods).
- [ ] Zero values useful where feasible; constructors (`NewX`) validate what the zero value cannot.
- [ ] Exported symbols have doc comments; anything exported without an external caller belongs in `internal/`.
- [ ] No package-level mutable state; dependencies passed explicitly (struct fields or parameters).
- [ ] `cmd/` stays thin — flag business logic in `main.go`.
- [ ] Sort comparators (`sort.Slice`, `sort.SliceStable`, `slices.SortFunc`) satisfy strict weak ordering (irreflexive, asymmetric, transitive equivalence — no asymmetric conditional guards on tie-breakers).
- [ ] RFC3339 / RFC3339Nano timestamps are parsed into `time.Time` and compared with `.Before()`/`.After()` or UnixNano (never lexicographically, where `.` sorts before `Z`), and normalized with `.UTC()` before formatting date keys. All Go `time.Parse` / `Format` layouts use the canonical reference `2006-01-02 15:04:05` (never substitute current calendar month/day numbers).
- [ ] SQLite `LEFT JOIN` aggregations deduplicated with `seen[id]` carry a deterministic `ORDER BY` (e.g. `id`, `updated DESC`) so results never vary across runs.

## Security & parsing

- [ ] Strip ANSI/C0/C1/bidi control characters (e.g. `search.Printable`) before printing untrusted file, DB, or checkpoint content to stdout.
- [ ] **Untrusted text control and BiDi runes:** Do not guard untrusted single-line strings, identifiers, or terminal/Markdown-rendered metadata with ASCII-only checks (`\r\n\x00` or `r < 0x20 || r == 0x7f`). Reject all Unicode `Cc` controls via `unicode.IsControl(r)` (covering C0, DEL, and C1 `U+0080..U+009F` such as `U+0085` NEL and CSI/OSC escapes) plus non-`Cc` line/paragraph separators (`U+2028..U+2029`) and BiDi spoofing runes (`U+061C`, `U+200E..U+200F`, `U+202A..U+202E`, `U+2066..U+2069`) before whitespace trimming, allowing `\t` or `\n` only in multi-line body fields that explicitly normalize `\r\n`.
- [ ] **Decoder and validator error redaction parity:** When `encoding/json` (especially `DisallowUnknownFields`) or custom payload validators fail on untrusted input, `err.Error()` quotes raw input tokens and unknown key names that can carry secrets. Wrap `err.Error()` in the secret redactor across every sibling validation, stats, and archive path before line-flattening, logging, or persisting findings.
- [ ] Run secret redaction **before** lowercasing or case-normalizing inputs (vendor secret prefixes are case-sensitive), redact untrusted or record IDs before emission, and exclude existing `[REDACTED]` placeholder tags in auxiliary redaction patterns so repeated passes stay idempotent.
- [ ] Multi-target writers complete all preflight validations (path safety, lease, permissions, dry-run parity) before the first mutation, and enforce symmetric boundary/control-char checks across sibling fields and paired parsers.
- [ ] Reject leading-dot slugs (`.` / `..` / hidden names) and leading-hyphen path segments (`strings.HasPrefix(seg, "-")`, not only `seg == "-"`) in path-joining and CLI/hook argument validators, hash untracked symlink targets safely (never silently alias unreadable/symlinked files to zero-byte digests), and resolve `git status --porcelain` paths against the repository top-level rather than `cwd`.
- [ ] Incremental JSONL tailing/chunk scanning tracks the last confirmed `\n` (rewinding backward to the prior newline on chunk boundaries or discarding a leading partial line on non-zero seeks) and never falls back to substring matching (`bytes.Contains`) on unparseable or partial lines.
- [ ] Shell/CLI argument parsers check empty-arg bounds, `--`/`-` termination, global value-taking flags before subcommands, `env -S` splitting, and filter `--` bypasses.

### Bounded Redaction and UTF-8 Clamping

1. Run secret/PII redaction on the full untruncated input before UTF-8 slicing or length clamping so length- or delimiter-gated tokens (such as 40-byte token patterns) straddling the cut boundary cannot escape matching.
2. Apply a UTF-8 rune-safe byte clamp (`maxBytes`) after redaction as well, because replacement markers (such as `[REDACTED]`) can expand short matches past fixed schema or envelope caps.
3. Add a boundary regression test placing a runtime-assembled synthetic token (`strings.Join`) across the exact truncation offset, asserting zero secret-prefix leakage and `len(out) <= maxBytes`.

## Cloud & ops (GCP)

- [ ] Structured logging via `log/slog` with JSON output; no secrets, tokens, or PII in log fields.
- [ ] Config from environment at startup, validated once — not `os.Getenv` scattered through handlers.
- [ ] Cloud Run/GKE fit: honors `PORT`, graceful shutdown on SIGTERM (`signal.NotifyContext` + `srv.Shutdown`), health endpoint cheap and dependency-free.
- [ ] GCP clients (`cloud.google.com/go/...`) created once and reused; `defer client.Close()` at owner scope; ADC assumed — flag hardcoded credentials or key-file paths.

## Tests

- [ ] Changed behavior has a covering test in the same package (`_test.go` beside the source); table-driven with `t.Run` subtests for multi-case logic.
- [ ] Tests assert observable behavior through the public interface, not internal call sequences; `t.Helper()` in helpers.
- [ ] Parallel-safe tests marked `t.Parallel()`; no sleeps as synchronization — use channels or `testing/synctest`-style fakes. Each `t.Parallel()` subtest owns its own injected clock/options and sized/drained error channel; CWD-dependent symlink tests stay sequential with active-CWD decoy assertions or inject explicit workspace roots (never deleting `Chdir` to resolve against the static package dir); targeted `go test -run` filters are anchored and fail closed on `[no tests to run]`, and prompt/string checks assert exact phrases rather than single-word substrings shadowed by adjacent words.
- [ ] `t.Skip` only behind a named prerequisite (`testing.Short()`, a missing binary) with a message; `//nolint:<linter> // <reason>` and `//lint:ignore <check> <reason>`, never bare.
- [ ] When testing streaming zip `io.LimitReader` decompression caps, patch the zip header's `UncompressedSize64` below the cap so the test exercises the runtime streaming cutoff rather than the header pre-check.
- [ ] Unit tests needing synthetic credential shapes must use strictly non-functional placeholder values (`EXAMPLE` suffixes, `strings.Repeat` bodies, invalid checksums) assembled via runtime non-constant construction (such as `strings.Join` over a non-constant slice, `[]byte`, or runtime XOR decode) to avoid fixture false positives; never rely on compile-time Go string-literal concatenation (`"a" + "b"`), which the Go compiler constant-folds into a single contiguous string in the compiled test binary, and never split or obfuscate real or captured credentials (stop on real secrets per hard rules).
- [ ] **External HTTP/RPC client mocks (no tautological struct decoding):** When reviewing tests for HTTP/RPC clients talking to an external wire contract, verify mock servers inspect raw JSON keys (e.g., `map[string]any` or exact serialized field checks against the API spec) rather than decoding with the production client's own request structs or repeating unverified `json` tags. Reusing the client struct masks field-name mismatches (e.g., `id` vs `conversationId`) that only fail against the live service, especially when `--dry-run` paths skip mutating RPCs or swallow read errors.
