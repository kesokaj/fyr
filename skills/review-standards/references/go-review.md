# Go review checklist

Concrete checks for Go diffs. Idiom authority: the `golang` skill. Cite file:line in findings.

## Errors

- [ ] Every `err` handled at the call site. `_ = doThing()` and empty `if err != nil {}` are findings.
- [ ] Wrapped with context on the way up: `fmt.Errorf("loading config %q: %w", path, err)` — `%w`, not `%v`, when callers may `errors.Is`/`errors.As`.
- [ ] Sentinel comparisons use `errors.Is(err, os.ErrNotExist)`, never `err == ...` or string matching on `err.Error()`.
- [ ] No `panic()` for recoverable conditions; `log.Fatal` only in `main`/`init` paths, never in libraries.
- [ ] Errors logged **or** returned, not both — double-logging the same failure at every layer is a finding.
- [ ] Fail-closed nil checks on security guard / DI callback structs: a nil callback must deny or error, never silently bypass.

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
- [ ] Sentinel files and security markers (lock/guard/stamp files) are inspected with `os.Lstat` (or `os.Root.Lstat`) to reject symlink bypasses.

## API & structure

- [ ] Accept interfaces, return concrete types; interfaces defined in the consuming package and kept small (1–3 methods).
- [ ] Zero values useful where feasible; constructors (`NewX`) validate what the zero value cannot.
- [ ] Exported symbols have doc comments; anything exported without an external caller belongs in `internal/`.
- [ ] No package-level mutable state; dependencies passed explicitly (struct fields or parameters).
- [ ] `cmd/` stays thin — flag business logic in `main.go`.
- [ ] Sort comparators (`sort.Slice`, `sort.SliceStable`, `slices.SortFunc`) satisfy strict weak ordering (irreflexive, asymmetric, transitive equivalence — no asymmetric conditional guards on tie-breakers).
- [ ] RFC3339 / RFC3339Nano timestamps are parsed into `time.Time` and compared with `.Before()`/`.After()` or UnixNano (never lexicographically, where `.` sorts before `Z`), and normalized with `.UTC()` before formatting date keys.
- [ ] SQLite `LEFT JOIN` aggregations deduplicated with `seen[id]` carry a deterministic `ORDER BY` (e.g. `id`, `updated DESC`) so results never vary across runs.

## Security & parsing

- [ ] Strip ANSI/C0/C1/bidi control characters (e.g. `search.Printable`) before printing untrusted file, DB, or checkpoint content to stdout.
- [ ] Incremental JSONL tailing/chunk scanning tracks the last confirmed `\n` (rewinding backward to the prior newline on chunk boundaries or discarding a leading partial line on non-zero seeks) and never falls back to substring matching (`bytes.Contains`) on unparseable or partial lines.
- [ ] Shell/CLI argument parsers check empty-arg bounds, `--`/`-` termination, global value-taking flags before subcommands, `env -S` splitting, and filter `--` bypasses.

## Cloud & ops (GCP)

- [ ] Structured logging via `log/slog` with JSON output; no secrets, tokens, or PII in log fields.
- [ ] Config from environment at startup, validated once — not `os.Getenv` scattered through handlers.
- [ ] Cloud Run/GKE fit: honors `PORT`, graceful shutdown on SIGTERM (`signal.NotifyContext` + `srv.Shutdown`), health endpoint cheap and dependency-free.
- [ ] GCP clients (`cloud.google.com/go/...`) created once and reused; `defer client.Close()` at owner scope; ADC assumed — flag hardcoded credentials or key-file paths.

## Tests

- [ ] Changed behavior has a covering test in the same package (`_test.go` beside the source); table-driven with `t.Run` subtests for multi-case logic.
- [ ] Tests assert observable behavior through the public interface, not internal call sequences; `t.Helper()` in helpers.
- [ ] Parallel-safe tests marked `t.Parallel()`; no sleeps as synchronization — use channels or `testing/synctest`-style fakes.
- [ ] `t.Skip` only behind a named prerequisite (`testing.Short()`, a missing binary) with a message; `//nolint:<linter> // <reason>` and `//lint:ignore <check> <reason>`, never bare.
- [ ] When testing streaming zip `io.LimitReader` decompression caps, patch the zip header's `UncompressedSize64` below the cap so the test exercises the runtime streaming cutoff rather than the header pre-check.
- [ ] **External HTTP/RPC client mocks (no tautological struct decoding):** When reviewing tests for HTTP/RPC clients talking to an external wire contract, verify mock servers inspect raw JSON keys (e.g., `map[string]any` or exact serialized field checks against the API spec) rather than decoding with the production client's own request structs or repeating unverified `json` tags. Reusing the client struct masks field-name mismatches (e.g., `id` vs `conversationId`) that only fail against the live service, especially when `--dry-run` paths skip mutating RPCs or swallow read errors.
