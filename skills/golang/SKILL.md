---
name: golang
description: "Go conventions: cmd/<app> + internal/ layout, stdlib-first packages, slog structured logs, table-driven -race tests."
---

# Golang

- **Layout & wiring:** `cmd/<app>/` + `internal/` (`pkg/` only for cross-module imports); wire dependencies by hand in `main()` (no DI framework, no global mutable state, no `init()` except driver registration).
- **Errors & guards:** Never `panic()` for recoverable errors; wrap with `fmt.Errorf("...: %w", err)`, match with `errors.Is`/`errors.As`, handle every error, and fail closed when a destructive-action guard errors.
- **Stdlib, logging & concurrency:** Stdlib first (justify any external module); `log/slog` JSON (`InfoContext`, never log secrets/PII); `context.Context` first; `wg.Go`/`errgroup` + `-race` table tests + `synctest.Test` (no real sleeps); no `toolchain` directive in `go.mod`.
- **Symbol & contract lookups:** Run `fyr ast --contracts <target>` and `fyr ast --slice <Symbol>` / `fyr ast --affected <Symbol>` for exported Go symbols and contracts before reading full files or grepping.
- **References:** Load `references/service.md` (HTTP, Cloud Logging, pgx, lint, Go versions) and `references/testing.md` (red-first, fakes, `httptest`, `-race`, fuzzing) on demand.

## Coding standards

### Errors
- Never `panic()` for a recoverable error; return it. A panic is for an unrecoverable bug; recovery middleware turns it into a logged 500 with stack.
- Wrap with context: `fmt.Errorf("loading config: %w", err)`; match with `errors.Is` / `errors.As`, never by error string.
- Handle every error at the call site; `_ = f()` is allowed only with an inline comment explaining why nothing can be done (e.g. response already started, best-effort close).
- Guards before destructive actions preserve data on error: `if err != nil { return err }` before deleting, never `if err == nil && somethingToLose { keep } else { delete }`. Test the guard-error path.

### Structure and style
- Layout `cmd/<app>/` + `internal/`; `pkg/` only for code another module imports. One `main` wires dependencies by hand; no DI framework, no global mutable state, no `init()` except driver registration.
- Keep `gofmt`, `goimports`, `go vet`, and `staticcheck` (golangci-lint v2, `references/service.md` § Lint) clean. Fix failures in source; `//nolint:<linter> // <reason>` or `t.Skip` requires a demonstrated false positive or absent environment.
- Exported symbols carry doc comments; comments explain why, not what.
- Never pass user, home, env, or flag paths into `filepath.Glob` (`[`, `*`, `?` escape directories): read the parent with `os.ReadDir` and match names; `filepath.Glob` takes literal patterns only.
- **Confined filesystem walks and sibling sweeps:** Confine directory walks to an `os.OpenRoot` handle (Go 1.24+; use `fs.ReadDir(root.FS(), dir)` or `root.Open(dir)` + `(*os.File).ReadDir`, since `*os.Root` has no direct `ReadDir` method) instead of raw `os.Lstat`/`os.ReadDir` traversals; validate every intermediate path segment for symlinks and root-prefix containment consistently across all sibling path resolvers; branch missing-path fallbacks strictly on `errors.Is(err, fs.ErrNotExist)` (never arbitrary stat/readdir/load errors, testing with `0000`-mode child directories), accumulate read/permission errors fail-closed (via `errors.Join` or explicit error collection) without silently dropping them or aborting independent sibling directory scans, and preserve non-zero exit codes across pipeline stages.
- **Leading-hyphen path/argument validation:** In filename and relative-path validators guarding CLI arguments, ledger hooks, or routing inputs, reject any filename or path segment starting with a leading hyphen (`strings.HasPrefix(seg, "-")`, not only `seg == "-"`) so hyphen-prefixed paths cannot masquerade as option flags.
- JSON struct tags use lowerCamelCase (`json:"pageSize"`, `json:"createTime"`) per `json-api-style`; prefer `omitzero` (Go 1.24+) over `omitempty` for structs and times.

### Symbol and contract lookups
- Before reading full Go files or running text/regex grep for exported Go identifiers, interfaces, or package contracts, run `fyr ast --contracts <target>` to inspect exported contract surfaces and `fyr ast --slice <Symbol>` or `fyr ast --affected <Symbol>` to trace definitions and blast radius.
- Follow AST lookups with ranged file reads (`StartLine`..`EndLine`) instead of whole-file reads; use `fyr search --refs <Symbol>` only after AST lookup or for non-AST text references.

### Go version
- Raise the `go` line in `go.mod` before using newer stdlib APIs (`go vet`/`go test` fail with `requires go1.N or later` otherwise); the version table and supported-release rule live in `references/service.md` § Go version. `go.mod` carries no `toolchain` directive (pins break offline builds).
- Go 1.27's `encoding/json` is backed by v2: it rejects duplicate object keys and invalid UTF-8 with new error messages; match errors by type, never message text.

### Logging
- Use `log/slog` JSON in the Cloud Logging shape (`severity`, `message`, `timestamp`, `logging.googleapis.com/trace`) from `references/service.md` § Logging, locally and in production.
- Attach contextual fields (request trace, resource names) and use `log.InfoContext(ctx, ...)` in handlers.
- Never log tokens, passwords, API keys, or PII; log URL paths without query strings unless explicitly requested.

### Concurrency
- `context.Context` is the first parameter of anything that waits and the sole cancellation channel.
- Every goroutine has an owner that stops it and collects its error: `wg.Go` (Go 1.25+) with `sync.WaitGroup`, or `errgroup.Group` when first-error cancellation is needed (justify the import like any dependency).
- Channels for hand-off/ownership, mutex for small shared state; run `-race` on every test (`references/testing.md`); test timing inside `synctest.Test`, never real sleeps.

### Dependencies
- Standard library first; justify every external module in the handoff/change notes, naming the rejected stdlib alternative. Accepted service defaults: `github.com/jackc/pgx/v5`, `github.com/golang-migrate/migrate/v4`, `cloud.google.com/go/cloudsqlconn` (IAM DB auth only), OpenTelemetry (when spans are needed), `cloud.google.com/go/profiler` (when profiling is needed).
- No assertion, mock, or DI libraries: use `testing`, hand-written fakes, and explicit constructors from `main()`.

### Runtime data and code shape
- Service runtime data (DB files, uploads) is neither scratch nor source: default outside the repo via flag/env, or gitignore unavoidable repo-local defaults in the same change. Plain `go run` must never dirty the tree.
- Before claiming done, apply `review-standards` § 8: fail-closed guards, dry-run/read-only path parity, two-way embedded artifact pins, and bare verification commands never chained to commit.

### Testing HTTP shutdown and OS-specific symbols
- **Test entrypoint naming:** Go test entrypoints must start with capital `Test[A-Z]` (lowercase `func test*(t *testing.T)` functions are silently skipped by `go test` unless explicitly invoked as helpers with `t.Helper()`).
- **Targeted `go test -run` filters:** `go test -run <pattern>` exits `0` even when matching zero tests; anchor patterns and check output for `[no tests to run]` warnings so vacuous filters never pass silently.
- **HTTP server shutdown tests:** Against local `http.Server` instances closed via `Server.Shutdown(ctx)`, use a custom `http.Client` with `Transport: &http.Transport{DisableKeepAlives: true}` and drain response bodies (`io.Copy(io.Discard, resp.Body); resp.Body.Close()`); open keep-alive sockets or unread bodies block `Shutdown` until context deadline.
- **OS-specific test symbols:** Isolate tests referencing OS-specific declarations (such as `*_linux.go`) in build-tagged files (`*_linux_test.go` or `//go:build linux`), never behind `if runtime.GOOS == "linux"` in unconstrained `*_test.go`, so cross-OS checks (`GOOS=darwin go vet ./...`) compile cleanly.
- **Synthetic credentials in test fixtures:** When unit tests require non-functional synthetic fixtures (explicit `EXAMPLE` suffixes, `strings.Repeat` bodies, or invalid checksums), assemble them via runtime non-constant construction (such as `strings.Join([]string{"gh", "p_", strings.Repeat("x", 36)}, "")`, `[]byte`, or runtime XOR decode) to avoid static scanner fixture false positives; never rely on compile-time Go string-literal concatenation (`"a" + "b"`), which the Go compiler constant-folds into a single contiguous string in the compiled test binary, and never apply this to real or captured credentials (stop on real secrets per hard rules).

## Progressive references

| Load when | File | Contents |
|---|---|---|
| Writing HTTP handlers, Cloud Logging, DB pools, lint config, or checking Go versions | `references/service.md` | HTTP mux/error handlers/JSON/timeouts/shutdown, Cloud Logging & trace correlation, `pgxpool`/`cloudsqlconn`/embedded migrations, golangci-lint v2, deprecated stdlib, Go version table |
| Writing tests, fakes, `httptest`, timing tests, benchmarks, or fuzzers | `references/testing.md` | Red-first & must-fail mutations, table tests, hand-written fakes, `httptest`/`t.Context`, `-race`, `synctest.Test`, `b.Loop`, fuzzing, layout |

Container builds and deploys live in `docker` (`golang:<major.minor>` base tag) and `cloud-run-deploy`.

## Further reading

- Go release notes: <https://go.dev/doc/devel/release>
- Google Go Style Guide: <https://google.github.io/styleguide/go/>
