package auto

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildSessionDigestRequestFiltering(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		raw         string
		wantRequest string
		wantActions []string
	}{
		{
			name: "skips browser user-agent headers before real prompt",
			raw: strings.Join([]string{
				"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/156.0.0.0 Safari/537.36",
				"User-Agent: Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36",
				"Harden SessionDigest request extraction",
				"Done updating the parser.",
			}, "\n"),
			wantRequest: "Harden SessionDigest request extraction",
		},
		{
			name: "skips raw tool metadata headers and paired system message block",
			raw: strings.Join([]string{
				"Created At: 2026-12-01T10:39:46+01:00",
				"Completed At: 2026-12-01T10:39:47+01:00",
				"Showing lines 1-12 of 12",
				"</ADDITIONAL_METADATA>The following is a <SYSTEM_MESSAGE> not actually sent by the user.",
				"<SYSTEM_MESSAGE>",
				"The following system message was injected by a SessionStart hook:",
				"fyr · SESSION_START · 2026-12-01",
				"PLAN-2026-12-01-queued",
				"</SYSTEM_MESSAGE>",
				"Command exited with code 0",
				"Command output:",
				"Fix the flaky cache eviction test",
			}, "\n"),
			wantRequest: "Fix the flaky cache eviction test",
		},
		{
			name: "unclosed system message header skips only itself",
			raw: strings.Join([]string{
				"<SYSTEM_MESSAGE>",
				"Add regression coverage for session digests",
			}, "\n"),
			wantRequest: "Add regression coverage for session digests",
		},
		{
			name: "truncated unclosed system message before later paired block does not swallow prompt",
			raw: strings.Join([]string{
				"<SYSTEM_MESSAGE>",
				"[... 4096 bytes dropped ...]",
				"Keep this substantive user prompt",
				"<SYSTEM_MESSAGE>",
				"Later hook output",
				"</SYSTEM_MESSAGE>",
			}, "\n"),
			wantRequest: "Keep this substantive user prompt",
		},
		{
			name: "skips bare code fence before prompt",
			raw: strings.Join([]string{
				"```go",
				"Fix compile error in internal/auto/session_digest.go",
				"```",
			}, "\n"),
			wantRequest: "Fix compile error in internal/auto/session_digest.go",
		},
		{
			name: "skips non-zero command exit header as request while prompt follows",
			raw: strings.Join([]string{
				"Created At: 2026-12-01T10:00:00Z",
				"Command exited with code 1",
				"Investigate why go test failed on race detector",
			}, "\n"),
			wantRequest: "Investigate why go test failed on race detector",
		},
		{
			name: "preserves substantive prompts discussing user-agent or metadata terms",
			raw: strings.Join([]string{
				"Fix Mozilla/5.0 User-Agent and <SYSTEM_MESSAGE> leaking into SessionDigest",
				"Verified with table-driven tests.",
			}, "\n"),
			wantRequest: "Fix Mozilla/5.0 User-Agent and <SYSTEM_MESSAGE> leaking into SessionDigest",
		},
		{
			name: "preserves English sentence starting with Showing lines without line numbers",
			raw: strings.Join([]string{
				"Showing lines in the diff viewer wraps incorrectly",
				"Adjusted line wrapping.",
			}, "\n"),
			wantRequest: "Showing lines in the diff viewer wraps incorrectly",
		},
		{
			name: "jsonl skips metadata lines in user step and keeps tool actions",
			raw: strings.Join([]string{
				`{"type":"user","content":"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36\n<SYSTEM_MESSAGE>\nSessionStart hook\n</SYSTEM_MESSAGE>\nRefactor session digest filters"}`,
				`{"type":"assistant","tool_calls":[{"name":"read_file"},{"name":"edit_file"}],"content":"Created At: 2026-12-01T10:00:00Z\nCompleted At: 2026-12-01T10:00:01Z\nCommand exited with code 0"}`,
				`{"type":"assistant","content":"Completed refactor with green tests."}`,
			}, "\n"),
			wantRequest: "Refactor session digest filters",
			wantActions: []string{"read_file", "edit_file"},
		},
		{
			name: "all-noise transcript leaves request empty",
			raw: strings.Join([]string{
				"Mozilla/5.0 (X11; Linux x86_64)",
				"Created At: 2026-12-01T10:00:00Z",
				"Completed At: 2026-12-01T10:00:01Z",
				"Showing lines 1-5 of 5",
				"<SYSTEM_MESSAGE>",
				"injected hook text",
				"</SYSTEM_MESSAGE>",
				"Command exited with code 0",
				"```",
			}, "\n"),
			wantRequest: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildSessionDigest("conv-req", "antigravity conv-req", tc.raw)
			if got.Request != tc.wantRequest {
				t.Errorf("Request = %q, want %q", got.Request, tc.wantRequest)
			}
			if tc.wantActions != nil && !slices.Equal(got.Actions, tc.wantActions) {
				t.Errorf("Actions = %v, want %v", got.Actions, tc.wantActions)
			}
		})
	}
}

func TestBuildSessionDigestDecisionsAndErrorsFiltering(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		raw           string
		wantDecisions []string
		wantErrors    []string
	}{
		{
			name: "ignores tool headers system messages zero exits and zero-failure counts",
			raw: strings.Join([]string{
				"Run metrics ingest and summarize results",
				"Created At: 2026-12-01T10:00:00Z decision: PLAN-123 failed error: ignored",
				"Completed At: 2026-12-01T10:00:01Z ADR-045 panic: ignored",
				"Showing lines 1-20 of 20 decided because error: ignored",
				"The following is a <SYSTEM_MESSAGE> not actually sent by the user. PLAN-999 failed",
				"<SYSTEM_MESSAGE>",
				"ADR-530 error: stale hook notice",
				"We decided to warn because 1 check failed",
				"</SYSTEM_MESSAGE>",
				"Command exited with code 0 (decision: none, 0 failed)",
				`{"type":"tool","status":"ERROR","content":"Created At: 2026-12-01T10:00:02Z\nCompleted At: 2026-12-01T10:00:03Z\nCommand exited with code 0"}`,
				`{"type":"SYSTEM_MESSAGE","status":"ERROR","content":"PLAN-555 failed with error: wrapper"}`,
				"fyr metrics ingest: ingested 12 conversations (0 sources failed)",
				"go test summary: 42 passed, 0 failed, 0 errors",
				"All checks clean (failed: 0, errors: 0).",
			}, "\n"),
			wantDecisions: nil,
			wantErrors:    nil,
		},
		{
			name: "extracts genuine decisions and genuine non-zero errors",
			raw: strings.Join([]string{
				"Harden session digest parser",
				"We decided to keep stdlib-only regex helpers because of PRD R4 (ADR-045).",
				"Chose PLAN-2026-12-01 slice boundaries for isolated testing.",
				"error: cannot open brain.db: busy",
				"ingested 10 conversations (1 source failed)",
				"Command exited with code 1",
				"permission denied opening lockfile",
			}, "\n"),
			wantDecisions: []string{
				"We decided to keep stdlib-only regex helpers because of PRD R4 (ADR-045).",
				"Chose PLAN-2026-12-01 slice boundaries for isolated testing.",
			},
			wantErrors: []string{
				"error: cannot open brain.db: busy",
				"ingested 10 conversations (1 source failed)",
				"Command exited with code 1",
				"permission denied opening lockfile",
			},
		},
		{
			name: "captures exit 1 panic and multi-digit failure counts ending in zero",
			raw: strings.Join([]string{
				"Debug worker crash",
				"10 sources failed during nightly sweep",
				"worker terminated with exit 1",
				"panic: runtime error: slice bounds out of range",
				`{"type":"tool","status":"ERROR","content":"Created At: 2026-12-01T10:00:00Z\nunexpected EOF reading stream"}`,
			}, "\n"),
			wantDecisions: nil,
			wantErrors: []string{
				"10 sources failed during nightly sweep",
				"worker terminated with exit 1",
				"panic: runtime error: slice bounds out of range",
				"unexpected EOF reading stream",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildSessionDigest("conv-de", "antigravity conv-de", tc.raw)
			if !slices.Equal(got.Decisions, tc.wantDecisions) {
				t.Errorf("Decisions = %#v, want %#v", got.Decisions, tc.wantDecisions)
			}
			if !slices.Equal(got.Errors, tc.wantErrors) {
				t.Errorf("Errors = %#v, want %#v", got.Errors, tc.wantErrors)
			}
		})
	}
}

func TestIsErrorLine(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		line string
		want bool
	}{
		// Must-fail (zero-failure summaries and metadata -> false).
		{name: "zero sources failed bare", line: "0 sources failed", want: false},
		{name: "zero sources failed in metrics ingest", line: "ingested 12 conversations (0 sources failed)", want: false},
		{name: "zero failed bare", line: "0 failed", want: false},
		{name: "zero failed in test summary", line: "42 passed, 0 failed", want: false},
		{name: "zero errors bare", line: "0 errors", want: false},
		{name: "zero errors and warnings", line: "0 errors, 0 warnings", want: false},
		{name: "zero tests failed", line: "0 tests failed, 0 skipped", want: false},
		{name: "zero error(s) parenthesized", line: "completed with 0 error(s) and 0 failure(s)", want: false},
		{name: "failed colon zero", line: "summary failed: 0", want: false},
		{name: "failed equals zero", line: "passed=10 failed=0 errors=0", want: false},
		{name: "passed zero comma failed zero", line: "passed: 0, failed: 0", want: false},
		{name: "zero errors colon prose", line: "0 errors: all clean", want: false},
		{name: "command exited with code 0", line: "Command exited with code 0", want: false},
		{name: "exit 0", line: "exit 0", want: false},
		{name: "exit status 0", line: "process exit status 0", want: false},
		{name: "created at metadata containing error", line: "Created At: 2026-12-01T10:00:00Z error: ignored", want: false},
		{name: "system message containing failed", line: "<SYSTEM_MESSAGE> hook failed", want: false},
		{name: "user-agent header", line: "Mozilla/5.0 (X11; Linux x86_64)", want: false},
		// Passing > **Checks:** summaries, Markdown table rows, file-link bullets, and negated status phrases -> false.
		{name: "passing checks summary with verify", line: "> **Checks:** fyr verify (PASS, 5m34s)", want: false},
		{name: "passing checks summary with denied test name", line: "> **Checks:** go test -run TestPermissionDenied ./internal/auto (PASS, 0.8s)", want: false},
		{name: "passing checks summary with failed test name", line: "> **Checks:** go test -run TestFailedLogin ./internal/auth (PASS, 1.1s)", want: false},
		{name: "passing checks summary with zero failures", line: "> **Checks:** fyr verify (PASS, 5m34s; 0 failed, 0 errors)", want: false},
		{name: "passing checks summary with negated failures", line: "> **Checks:** fyr verify (PASS, 5m34s; no failed checks)", want: false},
		{name: "passing checks without colon ok", line: "> **Checks** go test -run TestDenied ./... (ok, 0.4s)", want: false},
		{name: "markdown table row mentioning denied", line: "| 1 | BUG-012 | closed | Judge denied_actions PASS veto |", want: false},
		{name: "markdown table row mentioning failed", line: "| 2 | PROPOSAL-123 | queued | Fix failed retry counter |", want: false},
		{name: "markdown table row mentioning error colon", line: "| error: | matched | yes |", want: false},
		{name: "file link bullet file uri failed denied", line: "- [session_digest.go](file:///home/user/fyr/internal/auto/session_digest.go#L456-L468) — exclude failed/denied table rows", want: false},
		{name: "file link star bullet file uri denied", line: "* [judge.go](file:///abs/path/judge.go#L10-L20): classify permission denied", want: false},
		{name: "file link bold bullet file uri error colon", line: "- **[diagnostics.go](file:///abs/path/diagnostics.go#L88-L96)** — rejected bug/plan error: fix", want: false},
		{name: "file link relative path bullet failed", line: "- [session_digest.go](internal/auto/session_digest.go#L456) — hardened failed line matcher", want: false},
		{name: "zero failed units", line: "0 failed units", want: false},
		{name: "negated zero failed units", line: "zero failed units", want: false},
		{name: "negated no failed units", line: "no failed units", want: false},
		{name: "negated no tests failed", line: "no tests failed", want: false},
		{name: "negated no permission denied", line: "no permission denied", want: false},
		{name: "negated without permission denied", line: "completed without permission denied", want: false},
		{name: "negated without firmware locking errors", line: "completed without encountering firmware locking errors", want: false},
		{name: "negated without error colon", line: "completed without error: all clean", want: false},
		{name: "negated status not failed", line: "status: not failed", want: false},
		{name: "negated access not denied", line: "access was not denied", want: false},
		{name: "negated never failed", line: "has never failed", want: false},
		{name: "negated expected exit 1 comment", line: "# expect exit 1 (BLOCK)", want: false},
		{name: "negated expected exit status 2", line: "expected exit status 2 on invalid flag", want: false},

		// Must-pass (genuine non-zero failures -> true).
		{name: "error colon", line: "error: database is locked", want: true},
		{name: "error colon with zero bytes", line: "error: 0 bytes written", want: true},
		{name: "one source failed", line: "1 source failed", want: true},
		{name: "two sources failed", line: "ingested 8 conversations (2 sources failed)", want: true},
		{name: "ten sources failed ends in zero", line: "10 sources failed", want: true},
		{name: "twenty failed ends in zero", line: "20 failed out of 50", want: true},
		{name: "hyphenated test-0 failed", line: "test-0 failed on timeout", want: true},
		{name: "exit 0 assertion failed", line: "checking exit 0 failed", want: true},
		{name: "exit 1", line: "exit 1", want: true},
		{name: "exit 2", line: "exit 2", want: true},
		{name: "exit 127", line: "exit 127", want: true},
		{name: "command exited with code 1", line: "Command exited with code 1", want: true},
		{name: "command exited with code 127", line: "Command exited with code 127", want: true},
		{name: "panic colon", line: "panic: nil pointer dereference", want: true},
		{name: "denied", line: "permission denied", want: true},
		{name: "error mixed with zero sources failed", line: "error: sync aborted (0 sources failed)", want: true},
		{name: "zero and non-zero failures on same line", line: "0 sources failed, 1 test failed", want: true},
		{name: "failed colon one", line: "summary failed: 1", want: true},
		{name: "passed zero failed one equals", line: "passed=0 failed=1", want: true},
		{name: "passed zero failed one colon", line: "passed: 0 failed: 1", want: true},
		{name: "failed colon fractional", line: "failed: 0.5", want: true},
		{name: "error colon directly before zero failed", line: "error:0 sources failed", want: true},
		// Must-pass regressions alongside Checks, tables, bullets, and negated prose.
		{name: "failing checks summary", line: "> **Checks:** fyr verify (FAIL, 1m10s) — 2 tests failed", want: true},
		{name: "mixed pass and fail checks summary", line: "> **Checks:** unit (PASS), e2e (FAIL, exit 1)", want: true},
		{name: "checks summary with error colon", line: "> **Checks:** error: go vet failed", want: true},
		{name: "checks summary with permission denied", line: "> **Checks:** permission denied running go test", want: true},
		{name: "non table shell pipe error", line: `cat build.log | grep "error: failed"`, want: true},
		{name: "plain error bullet", line: "- error: cannot open brain.db: permission denied", want: true},
		{name: "severity tag bullet error", line: "- [high] internal/foo.go:42: permission denied", want: true},
		{name: "web link bullet with real error", line: "- [docs](https://example.com/ref) error: failed to fetch", want: true},
		{name: "negated phrase paired with real error", line: "no failed checks, error: brain.db locked", want: true},
		{name: "zero failed units paired with real failure", line: "0 failed units, 1 service failed", want: true},
		{name: "not authorized with permission denied", line: "user not authorized, permission denied", want: true},
		{name: "error colon with no space", line: "error: no space left on device", want: true},
		{name: "no such file colon open failed", line: "no such file: open failed", want: true},
		{name: "denied colon no valid token", line: "denied: no valid token", want: true},
		{name: "expect exit paired with real panic", line: "expect exit 1, actual error: panic", want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isErrorLine(strings.ToLower(tc.line)); got != tc.want {
				t.Errorf("isErrorLine(%q) = %v, want %v", tc.line, got, tc.want)
			}
			// Verify case-insensitivity when called directly with mixed case.
			if got := isErrorLine(tc.line); got != tc.want {
				t.Errorf("isErrorLine(mixed %q) = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

func TestBuildSessionDigestOutcomeFiltering(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		raw         string
		wantOutcome string
	}{
		{
			name: "ignores trailing bare triple backtick fence",
			raw: strings.Join([]string{
				"Fix session digest outcome",
				"Updated parser and verified with go test -race ./internal/auto/...",
				"```",
			}, "\n"),
			wantOutcome: "Updated parser and verified with go test -race ./internal/auto/...",
		},
		{
			name: "ignores trailing language-tagged and extended fences",
			raw: strings.Join([]string{
				"Show the fix",
				"All 40 tests pass.",
				"```go",
				"```bash",
				"````",
				"~~~json",
			}, "\n"),
			wantOutcome: "All 40 tests pass.",
		},
		{
			name: "ignores trailing tool metadata and system messages after outcome",
			raw: strings.Join([]string{
				"Run checks",
				"All checks passed cleanly.",
				"Created At: 2026-12-01T10:45:00+01:00",
				"Completed At: 2026-12-01T10:45:01+01:00",
				"Showing lines 1-30 of 30",
				"Command exited with code 0",
				"Command output:",
				"<SYSTEM_MESSAGE>",
				"Stop hook telemetry",
				"</SYSTEM_MESSAGE>",
				"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36",
			}, "\n"),
			wantOutcome: "All checks passed cleanly.",
		},
		{
			name: "jsonl multi-line assistant message ending with bare fence keeps substantive line",
			raw: strings.Join([]string{
				`{"type":"user","content":"Check tests"}`,
				`{"type":"assistant","content":"Tests pass with -race.\n` + "```" + `"}`,
			}, "\n"),
			wantOutcome: "Tests pass with -race.",
		},
		{
			name: "retains inline code span that is not a bare fence",
			raw: strings.Join([]string{
				"How do I run tests?",
				"```go fmt.Println(\"ok\") ```",
			}, "\n"),
			wantOutcome: "```go fmt.Println(\"ok\") ```",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildSessionDigest("conv-out", "antigravity conv-out", tc.raw)
			if got.Outcome != tc.wantOutcome {
				t.Errorf("Outcome = %q, want %q", got.Outcome, tc.wantOutcome)
			}
		})
	}
}

func TestBuildSessionDigestEndToEndRealisticTranscript(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/156.0.0.0 Safari/537.36",
		"The following is a <SYSTEM_MESSAGE> not actually sent by the user.",
		"<SYSTEM_MESSAGE>",
		"The following system message was injected by a SessionStart hook:",
		"PLAN-2026-12-01 failed with error: stale daily digest",
		"</SYSTEM_MESSAGE>",
		"Created At: 2026-12-01T08:00:00+01:00",
		"Completed At: 2026-12-01T08:00:01+01:00",
		"Showing lines 1-80 of 182",
		"Harden SessionDigest extraction against tool logs and UA headers",
		"Command exited with code 0",
		"fyr metrics ingest: 14 sources ingested (0 sources failed)",
		"We decided to strip zero-failure summaries before error matching because of PRD R4.",
		"error: initial regex matched 10 sources failed",
		"Fixed word boundary and all tests pass.",
		"```",
	}, "\n")

	got := buildSessionDigest("cc1ad412", "antigravity cc1ad412", raw)
	if got.Request != "Harden SessionDigest extraction against tool logs and UA headers" {
		t.Errorf("Request = %q", got.Request)
	}
	wantDecisions := []string{"We decided to strip zero-failure summaries before error matching because of PRD R4."}
	if !slices.Equal(got.Decisions, wantDecisions) {
		t.Errorf("Decisions = %#v, want %#v", got.Decisions, wantDecisions)
	}
	wantErrors := []string{"error: initial regex matched 10 sources failed"}
	if !slices.Equal(got.Errors, wantErrors) {
		t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
	}
	if got.Outcome != "Fixed word boundary and all tests pass." {
		t.Errorf("Outcome = %q", got.Outcome)
	}

	formatted := got.Format()
	for _, want := range []string{
		"## Conversation antigravity cc1ad412\n### SessionDigest (cc1ad412)\n",
		"- Request: Harden SessionDigest extraction against tool logs and UA headers\n",
		"- Decisions: We decided to strip zero-failure summaries before error matching because of PRD R4.\n",
		"- Errors: error: initial regex matched 10 sources failed\n",
		"- Outcome: Fixed word boundary and all tests pass.\n",
	} {
		if !strings.Contains(formatted, want) {
			t.Errorf("Format() missing %q:\n%s", want, formatted)
		}
	}
}

func TestIsDecisionLine(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		line string
		want bool
	}{
		{name: "real decision with ADR", line: "We decided to stay stdlib-only per ADR-045.", want: true},
		{name: "real decision with because", line: "Chose RE2 because linear time avoids backtracking.", want: true},
		{name: "real plan reference", line: "Tracking work under PLAN-2026-12-01-1024.", want: true},
		{name: "created at metadata ignored", line: "Created At: 2026-12-01T10:00:00Z PLAN-123", want: false},
		{name: "completed at metadata ignored", line: "Completed At: 2026-12-01T10:00:01Z decision", want: false},
		{name: "showing lines metadata ignored", line: "Showing lines 1-20 of 20 because", want: false},
		{name: "system message ignored", line: "<SYSTEM_MESSAGE> ADR-530 decided", want: false},
		{name: "zero exit ignored", line: "Command exited with code 0 (decision: ok)", want: false},
		{name: "user-agent ignored", line: "Mozilla/5.0 (decision-test)", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isDecisionLine(tc.line); got != tc.want {
				t.Errorf("isDecisionLine(%q) = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

func TestBuildSessionDigestUserRequestAndReadFileFiltering(t *testing.T) {
	t.Parallel()

	t.Run("user_request_wrappers_and_mid_sentence_prose", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			raw         string
			wantRequest string
			wantOutcome string
		}{
			{
				name: "multiline wrapper drops bare tags",
				raw: strings.Join([]string{
					"<USER_REQUEST>",
					"Fix wrapper leak in SessionDigest",
					"</USER_REQUEST>",
				}, "\n"),
				wantRequest: "Fix wrapper leak in SessionDigest",
				wantOutcome: "Fix wrapper leak in SessionDigest",
			},
			{
				name:        "inline wrapper strips tags case-insensitively",
				raw:         "<user_request>Fix bug</USER_REQUEST>",
				wantRequest: "Fix bug",
				wantOutcome: "Fix bug",
			},
			{
				name:        "mid-sentence USER_REQUEST prose preserved",
				raw:         "Strip <USER_REQUEST> and </USER_REQUEST> wrappers in SessionDigest",
				wantRequest: "Strip <USER_REQUEST> and </USER_REQUEST> wrappers in SessionDigest",
				wantOutcome: "Strip <USER_REQUEST> and </USER_REQUEST> wrappers in SessionDigest",
			},
			{
				name: "bare wrapper lines alone yield empty digest",
				raw: strings.Join([]string{
					"<USER_REQUEST>",
					"</USER_REQUEST>",
					"<USER_REQUEST></USER_REQUEST>",
				}, "\n"),
				wantRequest: "",
				wantOutcome: "",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got := buildSessionDigest("conv-ur", "antigravity conv-ur", tc.raw)
				if got.Request != tc.wantRequest || got.Outcome != tc.wantOutcome {
					t.Errorf("got Request=%q Outcome=%q, want Request=%q Outcome=%q", got.Request, got.Outcome, tc.wantRequest, tc.wantOutcome)
				}
			})
		}
	})

	t.Run("meta_blocks_paired_single_line_unclosed_and_orphan", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name          string
			raw           string
			wantRequest   string
			wantDecisions []string
			wantErrors    []string
		}{
			{
				name: "paired ADDITIONAL_METADATA and USER_SETTINGS_CHANGE blocks skipped",
				raw: strings.Join([]string{
					"<ADDITIONAL_METADATA>",
					"decision: fake ADR-999 inside metadata",
					"error: fake error inside metadata",
					"</ADDITIONAL_METADATA>",
					"<USER_SETTINGS_CHANGE>",
					"chose model because of settings error: fake",
					"</USER_SETTINGS_CHANGE>",
					"Fix prompt metadata filtering",
				}, "\n"),
				wantRequest: "Fix prompt metadata filtering",
			},
			{
				name: "single-line paired blocks and orphan closing tags skipped",
				raw: strings.Join([]string{
					"</ADDITIONAL_METADATA>",
					"</USER_SETTINGS_CHANGE>",
					"<ADDITIONAL_METADATA>decision: fake error: fake</ADDITIONAL_METADATA>",
					"<USER_SETTINGS_CHANGE>{\"model\":\"fast\",\"error:\":\"fake\"}</USER_SETTINGS_CHANGE>",
					"Harden metadata tag skipping",
				}, "\n"),
				wantRequest: "Harden metadata tag skipping",
			},
			{
				name: "unclosed truncated blocks fail open",
				raw: strings.Join([]string{
					"<ADDITIONAL_METADATA>",
					"[... 4096 bytes dropped ...]",
					"Keep prompt after dropped metadata",
					"<USER_SETTINGS_CHANGE>",
					"[... truncated ...]",
					"We decided to fail open because of truncation.",
				}, "\n"),
				wantRequest:   "Keep prompt after dropped metadata",
				wantDecisions: []string{"We decided to fail open because of truncation."},
			},
			{
				name: "nested opening tag fails open on outer line before paired inner block",
				raw: strings.Join([]string{
					"<ADDITIONAL_METADATA>",
					"error: outer line between tags must survive",
					"<ADDITIONAL_METADATA>",
					"nested error: ignored",
					"</ADDITIONAL_METADATA>",
				}, "\n"),
				wantRequest: "error: outer line between tags must survive",
				wantErrors:  []string{"error: outer line between tags must survive"},
			},
			{
				name: "unclosed block at EOF skips only opening tag",
				raw: strings.Join([]string{
					"<USER_SETTINGS_CHANGE>",
					"Real prompt before EOF",
				}, "\n"),
				wantRequest: "Real prompt before EOF",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got := buildSessionDigest("conv-meta", "antigravity conv-meta", tc.raw)
				if got.Request != tc.wantRequest {
					t.Errorf("Request = %q, want %q", got.Request, tc.wantRequest)
				}
				if !slices.Equal(got.Decisions, tc.wantDecisions) {
					t.Errorf("Decisions = %#v, want %#v", got.Decisions, tc.wantDecisions)
				}
				if !slices.Equal(got.Errors, tc.wantErrors) {
					t.Errorf("Errors = %#v, want %#v", got.Errors, tc.wantErrors)
				}
			})
		}
		for _, tag := range []string{
			"<user_request>", "</user_request>",
			"<additional_metadata>", "</additional_metadata>",
			"<user_settings_change>", "</user_settings_change>",
			"<additional_metadata>inline error: fake</additional_metadata>",
			"<user_settings_change>inline decision: fake</user_settings_change>",
		} {
			if !isNoiseMetadataLine(tag) || isErrorLine(tag) || isDecisionLine(tag) {
				t.Errorf("tag %q was not classified as noise metadata", tag)
			}
		}
	})

	t.Run("jsonl_read_file_and_fifo_pending_tools", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			// 1. Planner calls read_file + run_command; first GENERIC skips read_file body, second keeps run_command error.
			`{"type":"USER_INPUT","content":"<USER_REQUEST>Inspect rules and run tests</USER_REQUEST>"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"},{"name":"run_command"}],"content":"Checking rules and running tests."}`,
			`{"type":"GENERIC","status":"DONE","content":"Showing lines 1-4 of 4\n1: # Rule\n2: We decided ADR-999 because fake\n3: error: fake read_file body\n4: panic: fake"}`,
			`{"type":"GENERIC","status":"DONE","content":"error: run_command failed on step 1"}`,
			// 2. Unconsumed read_file reset on USER_INPUT; subsequent GENERIC error is preserved.
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"}],"content":"Reading another file."}`,
			`{"type":"USER_INPUT","content":"Actually check the build log"}`,
			`{"type":"GENERIC","status":"DONE","content":"error: build log failed after user reset"}`,
			// 3. Unconsumed read_file reset on truncation line.
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"}],"content":"Reading third file."}`,
			`[... truncated ...]`,
			`{"type":"GENERIC","status":"DONE","content":"error: post-truncation generic failure"}`,
			// 4. Unconsumed read_file replaced by new PLANNER_RESPONSE with callTools; explicit top-level tool preferred.
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"}],"content":"Reading fourth file."}`,
			`{"type":"GENERIC","status":"DONE","tool":"run_command","content":"error: explicit top-level tool failure"}`,
			`{"type":"GENERIC","status":"DONE","content":"# SKILL\nWe decided ADR-888 because still pending read_file\nerror: skipped read_file without showing header"}`,
			// 5. Real read_file errors (status ERROR or Encountered error prefix) ARE preserved.
			`{"type":"GENERIC","status":"ERROR","tool":"read_file","content":"permission denied reading secret.go"}`,
			`{"type":"GENERIC","status":"DONE","tool":"read_file","content":"Encountered error in tool execution: open missing.go: no such file or directory"}`,
		}, "\n")

		got := buildSessionDigest("conv-rf", "antigravity conv-rf", raw)
		if got.Request != "Inspect rules and run tests" {
			t.Errorf("Request = %q, want %q", got.Request, "Inspect rules and run tests")
		}
		if len(got.Decisions) != 0 {
			t.Errorf("Decisions leaked from read_file: %#v", got.Decisions)
		}
		wantErrors := []string{
			"error: run_command failed on step 1",
			"error: build log failed after user reset",
			"error: post-truncation generic failure",
			"error: explicit top-level tool failure",
		}
		// Ensure all 4 non-read_file errors or capped 4 errors include real read_file errors when tested separately.
		if !slices.Equal(got.Errors, wantErrors) {
			t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
		}

		// Verify unconsumed read_file is replaced (not appended) by a newer PLANNER_RESPONSE callTools.
		replaceRaw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Edit a file after reading"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"}],"content":"Unconsumed turn 1."}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"edit_file"}],"content":"Replaced pendingTools."}`,
			`{"type":"GENERIC","status":"DONE","content":"error: edit_file conflict"}`,
		}, "\n")
		gotReplace := buildSessionDigest("conv-replace", "antigravity conv-replace", replaceRaw)
		if !slices.Equal(gotReplace.Errors, []string{"error: edit_file conflict"}) {
			t.Errorf("replaced pendingTools Errors = %#v, want [error: edit_file conflict]", gotReplace.Errors)
		}

		// Verify real read_file errors individually (without hitting the 4-item d.Errors cap).
		errRaw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Read missing files"}`,
			`{"type":"GENERIC","status":"ERROR","tool":"read_file","content":"permission denied reading secret.go"}`,
			`{"type":"GENERIC","status":"DONE","tool":"read_file","content":"Encountered error in tool execution: open missing.go: no such file or directory"}`,
		}, "\n")
		gotErr := buildSessionDigest("conv-rferr", "antigravity conv-rferr", errRaw)
		wantRFErrors := []string{
			"permission denied reading secret.go",
			"Encountered error in tool execution: open missing.go: no such file or directory",
		}
		if !slices.Equal(gotErr.Errors, wantRFErrors) {
			t.Errorf("read_file Errors = %#v, want %#v", gotErr.Errors, wantRFErrors)
		}
	})

	t.Run("multiline_pem_secret_redacted_before_line_splitting", func(t *testing.T) {
		t.Parallel()
		pemOpen := strings.Join([]string{"-----", "BEGIN ", "RSA PRIVATE ", "KEY-----"}, "")
		pemClose := strings.Join([]string{"-----", "END ", "RSA PRIVATE ", "KEY-----"}, "")
		innerPayload := "error: synthetic-base64-inner-secret-" + strings.Repeat("Z", 24)
		// 1. JSONL step carrying complete and truncated multi-line PEM blocks.
		jsonlRaw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Rotate demo certificate"}`,
			`{"type":"GENERIC","status":"DONE","content":"` + pemOpen + `\n` + innerPayload + `\n` + pemClose + `\nok"}`,
			`{"type":"GENERIC","status":"DONE","content":"` + pemOpen + `\n` + innerPayload + `-trunc"}`,
			`{"type":"PLANNER_RESPONSE","content":"We decided to keep rotation manual."}`,
		}, "\n")
		gotJSONL := buildSessionDigest("conv-pem-jsonl", "antigravity conv-pem-jsonl", jsonlRaw)
		joined := strings.Join(append(append([]string{gotJSONL.Request, gotJSONL.Outcome}, gotJSONL.Errors...), gotJSONL.Decisions...), "\n")
		if strings.Contains(joined, innerPayload) {
			t.Fatalf("JSONL multi-line PEM inner line leaked into SessionDigest: %+v", gotJSONL)
		}
		if len(gotJSONL.Decisions) != 1 || !strings.Contains(gotJSONL.Decisions[0], "keep rotation manual") {
			t.Fatalf("JSONL subsequent step lost after truncated PEM: %+v", gotJSONL)
		}
		// 2. Plain-text transcript carrying a multi-line PEM block alongside '{' code and JSON lines.
		plainRaw := strings.Join([]string{
			"Check plain cert",
			"{",
			`{"status":"ok","nested":true}`,
			pemOpen,
			innerPayload,
			pemClose,
		}, "\n")
		gotPlain := buildSessionDigest("conv-pem-plain", "antigravity conv-pem-plain", plainRaw)
		plainJoined := strings.Join(append(append([]string{gotPlain.Request, gotPlain.Outcome}, gotPlain.Errors...), gotPlain.Decisions...), "\n")
		if strings.Contains(plainJoined, innerPayload) {
			t.Fatalf("plain-text mixed '{' multi-line PEM inner line leaked into SessionDigest: %+v", gotPlain)
		}
		// 3. Raw JSON fallback line with JSON-escaped credential and SYSTEM_MESSAGE / secret tool name redaction.
		tok := strings.Join([]string{"gh", "p_", strings.Repeat("q", 36)}, "")
		rawJSONFallback := strings.Join([]string{
			`{"type":"SYSTEM_MESSAGE","tool":"sys_secret_tool","content":"ignore"}`,
			`{"type":"GENERIC","status":"DONE","meta":"error: ` + strings.Join([]string{"pass", "word\\u003d", "EXAMPLE_SECRET_VAL"}, "") + `"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"tool-` + tok + `"}],"content":"Done."}`,
		}, "\n")
		gotFB := buildSessionDigest("conv-json-fb", "antigravity conv-json-fb", rawJSONFallback)
		fbAll := strings.Join(append(append(append([]string{gotFB.Request, gotFB.Outcome}, gotFB.Errors...), gotFB.Decisions...), gotFB.Actions...), "\n")
		if strings.Contains(fbAll, "EXAMPLE_SECRET_VAL") || strings.Contains(fbAll, tok) || strings.Contains(fbAll, "sys_secret_tool") {
			t.Fatalf("JSON fallback or tool action leaked secret/SYSTEM_MESSAGE: %+v", gotFB)
		}
		// 4. Multi-line metadata block wrapping a single-line JSON object stays skipped.
		metaJSONRaw := strings.Join([]string{
			"<USER_SETTINGS_CHANGE>",
			`{"model":"fast","error:":"fake"}`,
			"</USER_SETTINGS_CHANGE>",
			"Real prompt after multiline settings JSON",
		}, "\n")
		if gotMeta := buildSessionDigest("conv-meta-json", "antigravity conv-meta-json", metaJSONRaw); gotMeta.Request != "Real prompt after multiline settings JSON" || len(gotMeta.Errors) != 0 {
			t.Fatalf("multiline metadata wrapping JSON leaked: %+v", gotMeta)
		}
	})

	t.Run("plain_text_showing_lines_skips_contiguous_numbered_lines_only", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			"Showing lines 1-4 of 4",
			"1: package auto",
			"2: ",
			"3: // We decided ADR-777 because inside read_file",
			"4: // error: fake numbered file error",
			"Fix the actual parser bug",
			"Showing lines 1-2 of 2",
			"Unnumbered prose right after Showing lines stays intact",
		}, "\n")
		got := buildSessionDigest("conv-sl", "antigravity conv-sl", raw)
		if got.Request != "Fix the actual parser bug" {
			t.Errorf("Request = %q, want %q", got.Request, "Fix the actual parser bug")
		}
		if len(got.Decisions) != 0 || len(got.Errors) != 0 {
			t.Errorf("numbered lines leaked: decisions=%#v errors=%#v", got.Decisions, got.Errors)
		}
		if got.Outcome != "Unnumbered prose right after Showing lines stays intact" {
			t.Errorf("Outcome = %q, want %q", got.Outcome, "Unnumbered prose right after Showing lines stays intact")
		}
	})

	t.Run("explicit_tool_pops_fifo_and_showing_lines_never_suppresses_run_command", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Run tests then inspect skill"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command"},{"name":"read_file"}],"content":"Running tests then reading skill."}`,
			`{"type":"GENERIC","status":"DONE","tool":"run_command","content":"Showing lines 1-1 of 1\n1: header\nerror: build step 1 failed\npanic: nil pointer"}`,
			`{"type":"GENERIC","status":"DONE","content":"# SKILL\nWe decided ADR-777 because inside read_file\nerror: fake read_file body"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command"}],"content":"Re-running command."}`,
			`{"type":"GENERIC","status":"DONE","content":"Showing lines 1-1 of 1\n1: preview\nerror: queued cmd failed"}`,
			`{"type":"GENERIC","status":"DONE","content":"Showing lines 1-2 of 2\n1: preview\nerror: anonymous showing lines skipped"}`,
			`[... dropped 3 earlier steps ...]`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 1\nCommand output:\nShowing lines 1-2 of 2\n1: line\nerror: post-truncation cmd failed"}`,
		}, "\n")

		got := buildSessionDigest("conv-fifo-sl", "antigravity conv-fifo-sl", raw)
		if len(got.Decisions) != 0 {
			t.Errorf("Decisions leaked from FIFO read_file: %#v", got.Decisions)
		}
		wantErrors := []string{
			"error: build step 1 failed",
			"panic: nil pointer",
			"error: queued cmd failed",
			"Command exited with code 1",
		}
		if !slices.Equal(got.Errors, wantErrors) {
			t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
		}
	})
}

func TestBuildSessionDigestExcludesResumeAndListingOutputs(t *testing.T) {
	t.Parallel()

	t.Run("structured_tool_call_skips_resume_memory_show_and_record_list", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Fix cache eviction race"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"fyr resume"}},{"name":"run_command","args":{"CommandLine":"go test ./internal/cache"}}],"content":"Resuming and running tests."}`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 0\nCommand output:\n## Open records\nBUG-2026-12-18-0100-old  bug  open  2026-12-18  Bug — permission denied failed because ADR-045\n\n## Memory\n- ubuntu-26-04-apparmor-userns-isolate (semantic, 0.95) [global] — apparmor blocks isolate with permission denied failing tests\n- cache-policy (semantic, 0.90) — We decided PLAN-123 because of R4"}`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 1\nCommand output:\nerror: TestCacheEviction failed on race"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"fyr memory show --global"}},{"name":"run_command","args":{"CommandLine":"fyr record list --kind proposal"}}],"content":"Checking memories and proposals."}`,
			`{"type":"GENERIC","status":"DONE","content":"- old-mem (semantic, 0.85) [global] — error: stale memory failed because ADR-010"}`,
			`{"type":"GENERIC","status":"DONE","content":"PROPOSAL-2026-12-18-0100-x  proposal  queued  2026-12-18  We decided ADR-999 panic: stale"}`,
			`{"type":"PLANNER_RESPONSE","content":"We decided to guard eviction with a mutex because concurrent readers raced."}`,
		}, "\n")

		got := buildSessionDigest("conv-resume-struct", "antigravity conv-resume-struct", raw)
		wantDecisions := []string{"We decided to guard eviction with a mutex because concurrent readers raced."}
		wantErrors := []string{"Command exited with code 1", "error: TestCacheEviction failed on race"}
		if !slices.Equal(got.Decisions, wantDecisions) {
			t.Errorf("Decisions = %#v, want %#v", got.Decisions, wantDecisions)
		}
		if !slices.Equal(got.Errors, wantErrors) {
			t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
		}
	})

	t.Run("failing_listing_command_stderr_is_preserved", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Start session"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"fyr resume"}},{"name":"run_command","args":{"CommandLine":"fyr record list"}}],"content":"Running resume and list."}`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 1\nCommand output:\nerror: brain.db is locked"}`,
			`{"type":"GENERIC","status":"ERROR","content":"permission denied opening brain.db"}`,
		}, "\n")

		got := buildSessionDigest("conv-resume-fail", "antigravity conv-resume-fail", raw)
		wantErrors := []string{
			"Command exited with code 1",
			"error: brain.db is locked",
			"permission denied opening brain.db",
		}
		if !slices.Equal(got.Errors, wantErrors) {
			t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
		}
	})

	t.Run("plain_text_resume_sections_and_listing_lines_excluded_while_real_lines_kept", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			"Fix cache eviction race",
			"## Open records",
			"PLAN-2026-12-18-0100-old  plan  open  2026-12-18  Plan — old failed migration",
			"BUG-2026-12-18-0200-old  bug  open  2026-12-18  Bug — permission denied in mount",
			"",
			"## Newest handoff",
			"HANDOFF-2026-12-18-1000-prev  handoff  -  2026-12-18  Handoff — previous session",
			"We decided ADR-111 because of old error: timeout",
			"",
			"### Next step",
			"Investigate old panic: stale crash",
			"",
			"## Recent changes",
			"CHANGE-2026-12-18-0900-fix  change  closed  2026-12-18  Fixed error: old bug",
			"",
			"## Memory",
			"- ubuntu-26-04-apparmor-userns-isolate (semantic, 0.95) [global] — permission denied failing tests",
			"- stale-decision (procedural, 0.80) — We decided ADR-222 because of legacy hook",
			"",
			"## Daily Health & Auto Actions",
			"Direction: regressing (2026-12-19)",
			"I did: sig:global:retry_loops [auto_skill/pending_data]",
			"We need to do: fix error: tool_error_rate_high because ADR-333",
			"",
			"- standalone-mem (semantic, 0.90) [global] — standalone memory error: failed because ADR-444",
			"BUG-2026-12-18-0300-standalone  bug  closed  2026-12-18  standalone listing panic: old",
			"We decided to cap the cache at 256 entries because of RSS limits.",
			"error: go test failed on TestCacheCap",
		}, "\n")

		got := buildSessionDigest("conv-resume-plain", "antigravity conv-resume-plain", raw)
		wantDecisions := []string{"We decided to cap the cache at 256 entries because of RSS limits."}
		wantErrors := []string{"error: go test failed on TestCacheCap"}
		if !slices.Equal(got.Decisions, wantDecisions) {
			t.Errorf("Decisions = %#v, want %#v", got.Decisions, wantDecisions)
		}
		if !slices.Equal(got.Errors, wantErrors) {
			t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
		}
	})

	t.Run("compound_non_listing_commands_and_unrelated_sections_preserved", func(t *testing.T) {
		t.Parallel()
		for _, nonListing := range []string{
			`fyr resume && env CGO_ENABLED=0 go test ./...`,
			`fyr record list; grep ERROR build.log`,
			`fyr resume && cat /etc/hosts`,
			`fyr resume | tee out.log`,
			`fyr resume && echo "a\"; go test ./..."`,
		} {
			if isFyrListingCommand(nonListing) {
				t.Errorf("isFyrListingCommand(%q) = true, want false", nonListing)
			}
		}
		for _, listing := range []string{
			`fyr resume | head -n 40`,
			`cd repo && fyr record list | grep -v closed`,
			`fyr memory show --json | jq .`,
			`"$HOME/.local/bin/fyr" resume`,
			`'/abs/path/fyr' record list`,
			`go run './cmd/fyr' memory show`,
		} {
			if !isFyrListingCommand(listing) {
				t.Errorf("isFyrListingCommand(%q) = false, want true", listing)
			}
		}
		if workspaceMatchesRoot("/home/user/repo", "/") {
			t.Errorf("workspaceMatchesRoot(/home/user/repo, /) = true, want false")
		}
		raw := strings.Join([]string{
			"Investigate lock timeout",
			"## Open plans",
			"PLAN-2026-12-18-0100-old  plan  open  2026-12-18  old plan",
			"",
			"## Real Decision",
			"We decided ADR-909 because of deadlock risk.",
			"error: lock acquisition failed",
			"",
			"## Memory",
			"- stale (semantic, 0.90) — ignored error: stale",
		}, "\n")
		got := buildSessionDigest("conv-kind2-bound", "antigravity conv-kind2-bound", raw)
		if !slices.Contains(got.Decisions, "We decided ADR-909 because of deadlock risk.") {
			t.Errorf("unrelated ## Real Decision was swallowed: Decisions=%#v", got.Decisions)
		}
		if !slices.Contains(got.Errors, "error: lock acquisition failed") {
			t.Errorf("unrelated ## Real Decision error was swallowed: Errors=%#v", got.Errors)
		}
	})

	t.Run("quoted_fyr_binary_and_package_invocations_excluded", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Check quoted fyr resume"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"$HOME/.local/bin/fyr\" resume"}},{"name":"run_command","args":{"CommandLine":"go run './cmd/fyr' record list"}}],"content":"Checking resume and records."}`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 0\nCommand output:\nWe decided ADR-777 because stale error: ignored"}`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 0\nCommand output:\nBUG-2026-12-18-0100-stale  bug  open  2026-12-18  error: stale listing"}`,
			`{"type":"PLANNER_RESPONSE","content":"We decided to strip matched outer quotes because shell wrappers quote $HOME."}`,
		}, "\n")

		got := buildSessionDigest("conv-resume-quoted", "antigravity conv-resume-quoted", raw)
		wantDecisions := []string{"We decided to strip matched outer quotes because shell wrappers quote $HOME."}
		if !slices.Equal(got.Decisions, wantDecisions) {
			t.Errorf("Decisions = %#v, want %#v", got.Decisions, wantDecisions)
		}
		if len(got.Errors) != 0 {
			t.Errorf("Errors = %#v, want empty", got.Errors)
		}
	})
}

func TestStripFyrInvocationQuotedBinaryPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		fields   []string
		wantOK   bool
		wantRest []string
	}{
		{name: "double_quoted_home_bin", fields: []string{`"$HOME/.local/bin/fyr"`, "resume"}, wantOK: true, wantRest: []string{"resume"}},
		{name: "double_quoted_abs_path", fields: []string{`"/abs/path/fyr"`, "record", "list"}, wantOK: true, wantRest: []string{"record", "list"}},
		{name: "single_quoted_abs_path", fields: []string{`'/abs/path/fyr'`, "memory", "show"}, wantOK: true, wantRest: []string{"memory", "show"}},
		{name: "single_quoted_bare_fyr", fields: []string{`'fyr'`, "resume"}, wantOK: true, wantRest: []string{"resume"}},
		{name: "double_quoted_bare_fyr", fields: []string{`"fyr"`, "resume"}, wantOK: true, wantRest: []string{"resume"}},
		{name: "go_run_single_quoted_pkg", fields: []string{"go", "run", `'./cmd/fyr'`, "resume"}, wantOK: true, wantRest: []string{"resume"}},
		{name: "go_run_double_quoted_pkg", fields: []string{"go", "run", `"./cmd/fyr"`, "record", "list"}, wantOK: true, wantRest: []string{"record", "list"}},
		{name: "go_run_double_quoted_abs_pkg", fields: []string{"go", "run", `"/repo/cmd/fyr"`, "resume"}, wantOK: true, wantRest: []string{"resume"}},
		{name: "mismatched_double_then_single", fields: []string{`"/abs/path/fyr'`, "resume"}, wantOK: false},
		{name: "mismatched_single_then_double", fields: []string{`'$HOME/.local/bin/fyr"`, "resume"}, wantOK: false},
		{name: "unclosed_leading_double_quote", fields: []string{`"/abs/path/fyr`, "resume"}, wantOK: false},
		{name: "unclosed_leading_single_quote", fields: []string{`'/abs/path/fyr`, "resume"}, wantOK: false},
		{name: "double_layered_quotes", fields: []string{`""/abs/path/fyr""`, "resume"}, wantOK: false},
		{name: "nested_mismatched_inner_quote", fields: []string{`"'/abs/path/fyr"`, "resume"}, wantOK: false},
		{name: "go_run_mismatched_pkg_quotes", fields: []string{"go", "run", `"./cmd/fyr'`, "resume"}, wantOK: false},
		{name: "go_run_unclosed_pkg_quote", fields: []string{"go", "run", `'./cmd/fyr`, "resume"}, wantOK: false},
		{name: "non_fyr_quoted_binary", fields: []string{`"/abs/path/notfyr"`, "resume"}, wantOK: false},
		{name: "non_fyr_go_run_pkg", fields: []string{"go", "run", `'./cmd/other'`, "resume"}, wantOK: false},
		{name: "non_fyr_go_test", fields: []string{"go", "test", `'./cmd/fyr'`}, wantOK: false},
		{name: "empty_quoted_token", fields: []string{`""`, "resume"}, wantOK: false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rest, ok := stripFyrInvocation(tc.fields)
			if ok != tc.wantOK {
				t.Fatalf("stripFyrInvocation(%q) ok = %v, want %v", tc.fields, ok, tc.wantOK)
			}
			if tc.wantOK && !slices.Equal(rest, tc.wantRest) {
				t.Errorf("stripFyrInvocation(%q) rest = %#v, want %#v", tc.fields, rest, tc.wantRest)
			}
		})
	}
}

func TestCanarySmokeTranscriptExcluded(t *testing.T) {
	t.Parallel()

	pemOpen := strings.Join([]string{"-----", "BEGIN ", "RSA PRIVATE ", "KEY-----"}, "")
	pemClose := strings.Join([]string{"-----", "END ", "RSA PRIVATE ", "KEY-----"}, "")
	pemInner := "synthetic-secret-body-" + strings.Repeat("Q", 20)

	cases := []struct {
		name         string
		raw          string
		wantExcluded bool
		wantRequest  string
	}{
		// Must-exclude: 1-turn zero-tool canary/smoke probes.
		{
			name: "jsonl_canary_word_and_gannet",
			raw: strings.Join([]string{
				`{"type":"USER_INPUT","content":"What is the canary word at the end of your global AGENTS.md context?"}`,
				`{"type":"PLANNER_RESPONSE","content":"GANNET"}`,
			}, "\n"),
			wantExcluded: true,
		},
		{
			name: "jsonl_canary_do_not_call_tools_with_system_hook",
			raw: strings.Join([]string{
				`{"type":"SYSTEM_MESSAGE","content":"SessionStart hook output"}`,
				`{"type":"USER_INPUT","content":"<USER_REQUEST>\nWhat is the canary word at the end of your global AGENTS.md context? Reply with that single word only and do not call any tools.\n</USER_REQUEST>\n<SYSTEM_MESSAGE>\nPreInvocation hook\n</SYSTEM_MESSAGE>"}`,
				`{"type":"PLANNER_RESPONSE","content":"GANNET"}`,
			}, "\n"),
			wantExcluded: true,
		},
		{
			name: "jsonl_zero_tool_calls_smoke_with_empty_tool_calls",
			raw: strings.Join([]string{
				`{"type":"user","content":"Smoke check: confirm installed skills loaded cleanly and make zero tool calls."}`,
				`{"type":"assistant","tool_calls":[],"content":"Confirmed, zero tool calls made."}`,
			}, "\n"),
			wantExcluded: true,
		},
		{
			name: "jsonl_call_no_tools_smoke",
			raw: strings.Join([]string{
				`{"type":"user","content":"Reply OK and call no tools."}`,
				`{"type":"assistant","content":"OK"}`,
			}, "\n"),
			wantExcluded: true,
		},
		{
			name:         "plain_canary_prompt_only_do_not_call_tools",
			raw:          "What is the canary word at the end of your global AGENTS.md context? Reply with that single word only and do not call any tools.\n",
			wantExcluded: true,
		},
		{
			name: "plain_canary_word_and_gannet",
			raw: strings.Join([]string{
				"What is the canary word at the end of your global AGENTS.md context?",
				"The canary word at the end of global AGENTS.md is GANNET.",
			}, "\n"),
			wantExcluded: true,
		},
		{
			name: "plain_zero_tool_calls_with_system_message_block",
			raw: strings.Join([]string{
				"<SYSTEM_MESSAGE>",
				"The following system message was injected by a SessionStart hook:",
				"fyr · SESSION_START · 2026-12-27",
				"</SYSTEM_MESSAGE>",
				"Smoke check: confirm AGENTS.md loaded with zero tool calls.",
				"Confirmed, loaded with zero tool calls.",
			}, "\n"),
			wantExcluded: true,
		},

		// Must-include: normal 1-turn, tool-using, multi-turn GANNET code review, system-only markers, truncated.
		{
			name: "normal_one_turn_jsonl_retained",
			raw: strings.Join([]string{
				`{"type":"USER_INPUT","content":"Explain why brain.db uses WAL mode."}`,
				`{"type":"PLANNER_RESPONSE","content":"WAL mode lets readers run concurrently without blocking writers."}`,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Explain why brain.db uses WAL mode.",
		},
		{
			name: "normal_one_turn_plain_retained",
			raw: strings.Join([]string{
				"Explain why brain.db uses WAL mode.",
				"WAL mode lets readers run concurrently without blocking writers.",
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Explain why brain.db uses WAL mode.",
		},
		{
			name: "tool_using_jsonl_mentioning_canary_and_gannet_retained",
			raw: strings.Join([]string{
				`{"type":"USER_INPUT","content":"Check render.go for canary word GANNET and ensure smoke tests say do not call any tools"}`,
				`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"}],"content":"Reading render.go."}`,
				`{"type":"GENERIC","status":"DONE","tool":"read_file","content":"const Canary = \"Canary: this context ends with the word GANNET.\""}`,
				`{"type":"PLANNER_RESPONSE","content":"Confirmed Canary ends with GANNET."}`,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Check render.go for canary word GANNET and ensure smoke tests say do not call any tools",
		},
		{
			name: "tool_step_only_jsonl_mentioning_zero_tool_calls_retained",
			raw: strings.Join([]string{
				`{"type":"USER_INPUT","content":"Verify zero tool calls filter"}`,
				`{"type":"GENERIC","status":"DONE","tool":"run_command","content":"Command exited with code 0"}`,
				`{"type":"PLANNER_RESPONSE","content":"Verified filter."}`,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Verify zero tool calls filter",
		},
		{
			name: "tool_using_plain_mentioning_canary_and_gannet_retained",
			raw: strings.Join([]string{
				"Check canary word GANNET in render.go",
				"Command exited with code 0",
				"Verified GANNET.",
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Check canary word GANNET in render.go",
		},
		{
			name: "multi_turn_jsonl_gannet_code_review_retained",
			raw: strings.Join([]string{
				`{"type":"USER_INPUT","content":"Review how the canary word GANNET is embedded in AGENTS.md"}`,
				`{"type":"PLANNER_RESPONSE","content":"render.go appends const Canary ending with GANNET."}`,
				`{"type":"USER_INPUT","content":"Does docs/glossary.md also document GANNET?"}`,
				`{"type":"PLANNER_RESPONSE","content":"Yes, docs/glossary.md documents GANNET accurately."}`,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Review how the canary word GANNET is embedded in AGENTS.md",
		},
		{
			name: "multi_turn_plain_gannet_code_review_retained",
			raw: strings.Join([]string{
				"Review how the canary word GANNET is embedded in AGENTS.md.",
				"render.go appends const Canary ending with GANNET.",
				"Does docs/glossary.md also document GANNET?",
				"Yes, docs/glossary.md documents GANNET accurately.",
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Review how the canary word GANNET is embedded in AGENTS.md.",
		},
		{
			name: "system_message_only_markers_do_not_exclude_normal_session",
			raw: strings.Join([]string{
				`{"type":"SYSTEM_MESSAGE","content":"Canary word GANNET. Do not call any tools."}`,
				`{"type":"USER_INPUT","content":"Summarize open bug records."}`,
				`{"type":"PLANNER_RESPONSE","content":"There are zero open bug records."}`,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Summarize open bug records.",
		},
		{
			name: "plain_system_block_markers_do_not_exclude_normal_session",
			raw: strings.Join([]string{
				"<SYSTEM_MESSAGE>",
				"Canary word GANNET. Do not call any tools.",
				"</SYSTEM_MESSAGE>",
				"Summarize open bug records.",
				"There are zero open bug records.",
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Summarize open bug records.",
		},
		{
			name: "truncated_transcript_fails_closed_and_stays_included",
			raw: strings.Join([]string{
				`{"type":"USER_INPUT","content":"What is the canary word? GANNET"}`,
				`[... truncated 512 bytes ...]`,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "What is the canary word? GANNET",
		},
		{
			name: "normal_gannet_session_preserves_inline_pem_redaction",
			raw: strings.Join([]string{
				"Audit GANNET constant and sample cert",
				pemOpen,
				pemInner,
				pemClose,
			}, "\n"),
			wantExcluded: false,
			wantRequest:  "Audit GANNET constant and sample cert",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildSessionDigest("conv-canary", "antigravity conv-canary", tc.raw)
			if tc.wantExcluded {
				if got.ID != "" || got.Label != "" || got.Request != "" || got.Outcome != "" || len(got.Actions) != 0 || got.Format() != "" {
					t.Fatalf("expected excluded empty SessionDigest, got %+v (Format=%q)", got, got.Format())
				}
				return
			}
			if got.ID != "conv-canary" || got.Request != tc.wantRequest {
				t.Fatalf("got %+v, want ID=%q Request=%q", got, "conv-canary", tc.wantRequest)
			}
			if formatted := got.Format(); !strings.Contains(formatted, "### SessionDigest (conv-canary)") {
				t.Errorf("Format() missing SessionDigest header: %q", formatted)
			} else if strings.Contains(formatted, pemInner) {
				t.Errorf("inline PEM secret leaked into Format(): %q", formatted)
			}
		})
	}

	t.Run("sessionDigestFor_and_learning_input_skip_canary_cohort", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		convs := []AgyConversation{
			{
				ID:   "canary-e1527970",
				Text: "What is the canary word at the end of your global AGENTS.md context? Reply with that single word only and do not call any tools.\n",
			},
			{
				ID:   "smoke-zero",
				Text: "Smoke check: confirm skills loaded with zero tool calls.\nConfirmed with zero tool calls.\n",
			},
			{
				ID:   "normal-one-turn",
				Text: "Explain why brain.db uses WAL mode.\nWAL mode allows concurrent readers.\n",
			},
			{
				ID: "tool-gannet",
				Text: strings.Join([]string{
					`{"type":"USER_INPUT","content":"Inspect render.go for canary word GANNET"}`,
					`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file"}],"content":"Reading render.go"}`,
					`{"type":"PLANNER_RESPONSE","content":"Verified GANNET in render.go."}`,
				}, "\n"),
			},
			{
				ID: "review-multi-gannet",
				Text: strings.Join([]string{
					"Review canary word GANNET in internal/harness/render.go.",
					"Canary ends with GANNET in render.go.",
					"Does docs/glossary.md match GANNET?",
					"Confirmed docs/glossary.md matches GANNET.",
				}, "\n"),
			},
		}
		r := &run{
			o: Options{
				Home:     home,
				RealHome: home,
				Now:      func() time.Time { return runAt },
				Ports: Ports{
					ReadAgyConversations: func(string, string, time.Time, time.Time) ([]AgyConversation, error) {
						return convs, nil
					},
				},
			},
			cfg: Config{},
		}
		endPass := r.beginProjectPass(root)
		defer endPass()

		// Direct sessionDigestFor skips canary probe without polluting sweepCache or digestBuilds.
		if d := r.sessionDigestFor(convSource{label: "antigravity canary-e1527970", text: convs[0].Text}); d.Format() != "" {
			t.Fatalf("sessionDigestFor(canary) Format() = %q, want empty", d.Format())
		}
		if r.sweepCache.digestBuilds != 0 {
			t.Fatalf("digestBuilds = %d after canary probe, want 0", r.sweepCache.digestBuilds)
		}
		if _, cached := r.sweepCache.digests["canary-e1527970"]; cached {
			t.Fatalf("canary probe should not be cached in sweepCache.digests")
		}

		for _, class := range []string{ClassRetroLite, ClassMemoryCandidates, ClassMemoryConsolidation} {
			got := r.buildLearningInput(root, &Project{}, Task{Class: class, Outcome: OutcomeDrafts, DraftsOnly: true}, runAt)
			for _, forbidden := range []string{"canary-e1527970", "smoke-zero", "do not call any tools", "zero tool calls"} {
				if strings.Contains(got, forbidden) {
					t.Errorf("class %s learning input leaked %q:\n%s", class, forbidden, got)
				}
			}
			for _, want := range []string{
				"### SessionDigest (normal-one-turn)",
				"### SessionDigest (tool-gannet)",
				"### SessionDigest (review-multi-gannet)",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("class %s learning input missing %q:\n%s", class, want, got)
				}
			}
		}
		if r.sweepCache.digestBuilds != 3 {
			t.Errorf("digestBuilds = %d, want 3 (only non-canary sessions)", r.sweepCache.digestBuilds)
		}

		// Non-digest inline and disk-tree learning classes also exclude canary/smoke transcripts.
		for _, class := range []string{ClassHarnessEdit, ClassDistill, ClassMissingSkill} {
			got := r.buildLearningInput(root, &Project{}, Task{Class: class, Outcome: OutcomeDrafts}, runAt)
			for _, forbidden := range []string{"canary-e1527970", "smoke-zero", "do not call any tools", "zero tool calls"} {
				if strings.Contains(got, forbidden) {
					t.Errorf("non-digest class %s learning input leaked %q:\n%s", class, forbidden, got)
				}
			}
			convFiles, dropped := r.buildDiskTreeConvFiles(root, &Project{}, Task{Class: class}, runAt, home)
			if len(dropped) != 0 {
				t.Errorf("class %s disk-tree unexpected dropped=%v", class, dropped)
			}
			for _, cf := range convFiles {
				for _, forbidden := range []string{"canary-e1527970", "smoke-zero", "do not call any tools", "zero tool calls"} {
					if strings.Contains(cf.relPath, forbidden) || strings.Contains(cf.data, forbidden) {
						t.Errorf("class %s disk-tree file %s leaked %q", class, cf.relPath, forbidden)
					}
				}
			}
			if len(convFiles) != 3 {
				t.Errorf("class %s disk-tree convFiles=%d, want 3 non-canary sessions", class, len(convFiles))
			}
		}

		// Empty SessionDigest near budget boundary must skip cleanly without stray separators or premature cap.
		var emptyBuf strings.Builder
		emptyBuf.WriteString("prefix")
		rEmpty := &run{
			o: Options{
				Home:     home,
				RealHome: home,
				Now:      func() time.Time { return runAt },
				Ports: Ports{
					ReadAgyConversations: func(string, string, time.Time, time.Time) ([]AgyConversation, error) {
						return []AgyConversation{{ID: "empty-digest", Text: "Explain why brain.db uses WAL mode.\n"}}, nil
					},
				},
			},
			cfg: Config{},
		}
		endEmpty := rEmpty.beginProjectPass(root)
		defer endEmpty()
		rEmpty.sweepCache.digests["empty-digest"] = SessionDigest{}
		dropped := rEmpty.appendConversationSections(&emptyBuf, root, &Project{}, Task{Class: ClassRetroLite}, runAt, len("prefix")+1)
		if len(dropped) != 0 || emptyBuf.String() != "prefix" {
			t.Errorf("empty digest mutated buffer or dropped: buf=%q dropped=%v", emptyBuf.String(), dropped)
		}
	})
}

func TestBuildSessionDigestThinkingFilterAndSendMessageFindings(t *testing.T) {
	t.Parallel()
	join := func(parts ...string) string { return strings.Join(parts, "") }
	secretStripe := join("sk_", "live_", strings.Repeat("Z9y8", 5))
	secretPassVal := join("My", "SuperSecretPass99")
	escapedPassLine := join("pass", "word\\u003d", secretPassVal)

	t.Run("planner_thinking_with_empty_content_never_leaks_into_digest", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","thinking":"Target repository contains a unified patch; we decided ADR-999 because error: clean internal thought","tool_calls":[{"name":"read_file","args":{"Path":"foo.go"}}]}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","thinking":"Secret thought ` + secretStripe + ` decision: error: secret internal thought","tool_calls":[{"name":"edit_file"}]}`,
			`{"type":"THINKING","status":"DONE","content":"Standalone thinking step decision: error: should never appear"}`,
			`{"type":"THOUGHT","status":"DONE","content":"Standalone thought step because error: should never appear"}`,
			`{"type":"USER_INPUT","content":"<USER_REQUEST>Review the diff in internal/foo.go</USER_REQUEST>"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"Completed review."}`,
		}, "\n")
		got := buildSessionDigest("conv-think", "antigravity conv-think", raw)
		if got.Request != "Review the diff in internal/foo.go" {
			t.Errorf("Request = %q, want delegation prompt", got.Request)
		}
		if len(got.Decisions) != 0 {
			t.Errorf("Decisions leaked thinking text: %#v", got.Decisions)
		}
		if len(got.Errors) != 0 {
			t.Errorf("Errors leaked thinking text: %#v", got.Errors)
		}
		formatted := got.Format()
		for _, leaked := range []string{"Target repository", "clean internal thought", "Secret thought", "Standalone thinking", "Standalone thought", secretStripe} {
			if strings.Contains(formatted, leaked) {
				t.Errorf("Format() leaked %q:\n%s", leaked, formatted)
			}
		}
		if !slices.Equal(got.Actions, []string{"read_file", "edit_file"}) {
			t.Errorf("Actions = %v, want [read_file edit_file]", got.Actions)
		}

		// Even with no USER_INPUT at all, thinking-only PLANNER_RESPONSE never becomes Request/Outcome.
		noUserRaw := `{"type":"PLANNER_RESPONSE","status":"DONE","content":"","thinking":"Target repository only thinking because ADR-444","tool_calls":[{"name":"read_file"}]}`
		gotNoUser := buildSessionDigest("conv-think-only", "antigravity conv-think-only", noUserRaw)
		if gotNoUser.Request != "" || gotNoUser.Outcome != "" || len(gotNoUser.Decisions) != 0 {
			t.Errorf("thinking-only step leaked into digest: %+v", gotNoUser)
		}
	})

	t.Run("subagent_send_message_findings_surfaced_and_redacted_across_closing_turn", func(t *testing.T) {
		t.Parallel()
		msgBody := "Verdict: REQUEST CHANGES\nReport: .agents/scratch/agents/reviewer-2026-12-21-1841.md\n- [high] internal/foo.go:42: nil deref on empty config\n- leak check: " + secretStripe + "\n- [medium] internal/bar.go:18: missing error wrap"
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Review unified patch in internal/foo.go"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","thinking":"Inspecting diff carefully because ADR-111","tool_calls":[{"name":"read_file","args":{"Path":"internal/foo.go"}}]}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","thinking":"Sending findings to parent","tool_calls":[{"name":"send_message","args":{"Recipient":"parent-conv","Message":` + jsonQuoteTest(msgBody) + `}}]}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"Verdict (**REQUEST CHANGES**), report path (.../reviewer-2026-12-21-1841.md), and top findings sent to parent via send_message."}`,
		}, "\n")
		got := buildSessionDigest("conv-subagent", "antigravity conv-subagent", raw)
		if got.Request != "Review unified patch in internal/foo.go" {
			t.Errorf("Request = %q, want delegation prompt", got.Request)
		}
		if len(got.Messages) != 1 {
			t.Fatalf("Messages = %#v, want 1 redacted message summary", got.Messages)
		}
		formatted := got.Format()
		for _, want := range []string{
			"- Messages:",
			"Verdict: REQUEST CHANGES",
			"nil deref on empty config",
			"[redacted by fyr]",
			"missing error wrap",
		} {
			if !strings.Contains(formatted, want) {
				t.Errorf("Format() missing %q:\n%s", want, formatted)
			}
		}
		for _, leaked := range []string{secretStripe, "Inspecting diff carefully", "Sending findings to parent"} {
			if strings.Contains(formatted, leaked) {
				t.Errorf("Format() leaked %q:\n%s", leaked, formatted)
			}
		}
		if len(got.Messages[0]) > 400 {
			t.Errorf("Messages[0] len = %d, want <= 400", len(got.Messages[0]))
		}
	})

	t.Run("send_message_escaped_secret_top_level_tool_and_namespaced_tool", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Run security check"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","tool":"send_message","args":{"message":"Verdict: REQUEST CHANGES\n` + escapedPassLine + `\nFinding: unescaped SQL"},"content":""}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","tool_calls":[{"name":"default_api:send_message","arguments":"{\"Message\":\"Verdict: PASS\\nAll clean\"}"}]}`,
		}, "\n")
		got := buildSessionDigest("conv-top-sm", "antigravity conv-top-sm", raw)
		formatted := got.Format()
		if len(got.Messages) != 2 {
			t.Fatalf("Messages = %#v, want 2 entries", got.Messages)
		}
		if strings.Contains(formatted, secretPassVal) {
			t.Errorf("escaped credential leaked into Format():\n%s", formatted)
		}
		for _, want := range []string{"REQUEST CHANGES", "[redacted by fyr]", "unescaped SQL", "Verdict: PASS"} {
			if !strings.Contains(formatted, want) {
				t.Errorf("Format() missing %q:\n%s", want, formatted)
			}
		}
	})

	t.Run("send_message_cap_bounds_oversized_payload_and_count", func(t *testing.T) {
		t.Parallel()
		huge := strings.Repeat("finding-detail-", 80)
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Audit module"}`,
			`{"type":"PLANNER_RESPONSE","content":"","tool_calls":[{"name":"send_message","args":{"Message":` + jsonQuoteTest("Verdict 1: REQUEST CHANGES\n"+huge) + `}}]}`,
			`{"type":"PLANNER_RESPONSE","content":"","tool_calls":[{"name":"send_message","args":{"Message":` + jsonQuoteTest("Verdict 2: REQUEST CHANGES\n"+huge) + `}}]}`,
			`{"type":"PLANNER_RESPONSE","content":"","tool_calls":[{"name":"send_message","args":{"Message":` + jsonQuoteTest("Verdict 3: REQUEST CHANGES\n"+huge) + `}}]}`,
			`{"type":"PLANNER_RESPONSE","content":"","tool_calls":[{"name":"send_message","args":{"Message":` + jsonQuoteTest("Verdict 4: REQUEST CHANGES\n"+huge) + `}}]}`,
		}, "\n")
		got := buildSessionDigest("conv-cap", "antigravity conv-cap", raw)
		if len(got.Messages) != 3 {
			t.Fatalf("len(Messages) = %d, want capped at 3", len(got.Messages))
		}
		for i, m := range got.Messages {
			if len(m) > 400 {
				t.Errorf("Messages[%d] len = %d, want <= 400", i, len(m))
			}
		}
	})
	t.Run("non_planner_top_level_send_message_and_error_outside_content", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":"Run tool call and check errors"}`,
			`{"type":"TOOL_CALL","status":"DONE","tool":"send_message","args":{"Message":"Verdict: PASS\nAll checks green"}}`,
			`{"type":"GENERIC","status":"ERROR","content":"","error":"permission denied reading brain.db"}`,
			`{"type":"GENERIC","status":"ERROR","content":"","stderr":"exit status 1: build failed"}`,
		}, "\n")
		got := buildSessionDigest("conv-edge", "antigravity conv-edge", raw)
		if len(got.Messages) != 1 || !strings.Contains(got.Messages[0], "Verdict: PASS") {
			t.Fatalf("Messages = %#v, want [Verdict: PASS ...]", got.Messages)
		}
		if strings.Contains(got.Outcome, `"type":"TOOL_CALL"`) {
			t.Errorf("non-planner send_message leaked raw JSON into Outcome: %q", got.Outcome)
		}
		wantErrors := []string{
			"permission denied reading brain.db",
			"exit status 1: build failed",
		}
		if !slices.Equal(got.Errors, wantErrors) {
			t.Errorf("Errors = %#v, want %#v", got.Errors, wantErrors)
		}
	})
}

func jsonQuoteTest(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestBuildSessionDigestRequestAndOutcomeHardening(t *testing.T) {
	t.Parallel()

	t.Run("jsonl_request_never_falls_back_to_planner_model_tool_or_untyped_steps", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"Target storage volumes and mount points remain unverified."}`,
			`{"source":"MODEL","content":"Model summary without user step."}`,
			`{"type":"GENERIC","status":"DONE","content":"Tool output line"}`,
			`{"content":"Untyped JSON object line"}`,
		}, "\n")
		got := buildSessionDigest("conv-nouser", "antigravity conv-nouser", raw)
		if got.Request != "" {
			t.Errorf("Request = %q, want empty when no user/caller step exists", got.Request)
		}
		if got.Outcome != "Model summary without user step." {
			t.Errorf("Outcome = %q, want latest visible assistant output", got.Outcome)
		}
	})

	t.Run("jsonl_request_uses_source_USER_and_skips_prior_model_and_thought_steps", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"source":"MODEL","content":"Step 0 model preamble"}`,
			`{"role":"model","thought":true,"text":"We decided ADR-999 because error: hidden thought"}`,
			`{"type":"MODEL_THOUGHT","content":"Another hidden thought because panic: secret"}`,
			`{"type":"GENERIC","source":"USER","content":"Audit mount points and fix lock race"}`,
			`{"type":"PLANNER_RESPONSE","content":"Fixed mount lock race and verified tests pass."}`,
			`{"type":"GENERIC","status":"DONE","tool":"run_command","content":"ok  github.com/kesokaj/fyr/internal/auto  0.22s"}`,
		}, "\n")
		got := buildSessionDigest("conv-src-user", "antigravity conv-src-user", raw)
		if got.Request != "Audit mount points and fix lock race" {
			t.Errorf("Request = %q, want user step content", got.Request)
		}
		if got.Outcome != "Fixed mount lock race and verified tests pass." {
			t.Errorf("Outcome = %q, want visible assistant output preserved over later tool output", got.Outcome)
		}
		if len(got.Decisions) != 0 || len(got.Errors) != 0 {
			t.Errorf("thought steps leaked: Decisions=%#v Errors=%#v", got.Decisions, got.Errors)
		}
	})

	t.Run("jsonl_bare_source_USER_and_MODEL_roles", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			`{"source":"USER","content":"Check failing hooks"}`,
			`{"source":"MODEL","content":"Checked hooks and fixed race."}`,
		}, "\n")
		got := buildSessionDigest("conv-bare-src", "antigravity conv-bare-src", raw)
		if got.Request != "Check failing hooks" {
			t.Errorf("Request = %q, want %q", got.Request, "Check failing hooks")
		}
		if got.Outcome != "Checked hooks and fixed race." {
			t.Errorf("Outcome = %q, want %q", got.Outcome, "Checked hooks and fixed race.")
		}
	})

	t.Run("word_boundary_truncation_avoids_mid_word_cuts", func(t *testing.T) {
		t.Parallel()
		longReq := "Investigate " + strings.Repeat("telemetry ", 40) + "tailword"
		longDec := "We decided " + strings.Repeat("checkpoint ", 25) + "tailword"
		longErr := "error: " + strings.Repeat("connection ", 25) + "tailword"
		longOut := "Completed " + strings.Repeat("verification ", 35) + "tailword"
		raw := strings.Join([]string{
			`{"type":"USER_INPUT","content":` + jsonQuoteTest(longReq) + `}`,
			`{"type":"PLANNER_RESPONSE","content":` + jsonQuoteTest(longDec) + `}`,
			`{"type":"GENERIC","status":"DONE","content":` + jsonQuoteTest(longErr) + `}`,
			`{"type":"PLANNER_RESPONSE","content":` + jsonQuoteTest(longOut) + `}`,
		}, "\n")
		got := buildSessionDigest("conv-wb", "antigravity conv-wb", raw)
		assertWordBoundaryTrunc := func(field, val, orig string, limit int) {
			t.Helper()
			if len(val) == 0 || len(val) > limit {
				t.Fatalf("%s len = %d, want in (0, %d]: %q", field, len(val), limit, val)
			}
			if !strings.HasPrefix(orig, val) {
				t.Fatalf("%s is not a prefix of original: %q", field, val)
			}
			if len(val) < len(orig) && orig[len(val)] != ' ' {
				t.Errorf("%s truncated mid-word at byte %d (next byte %q): %q", field, len(val), orig[len(val)], val)
			}
		}
		assertWordBoundaryTrunc("Request", got.Request, longReq, 320)
		assertWordBoundaryTrunc("Outcome", got.Outcome, longOut, 320)
		if len(got.Decisions) != 1 {
			t.Fatalf("Decisions = %#v, want 1", got.Decisions)
		}
		assertWordBoundaryTrunc("Decisions[0]", got.Decisions[0], longDec, 200)
		if len(got.Errors) != 1 {
			t.Fatalf("Errors = %#v, want 1", got.Errors)
		}
		assertWordBoundaryTrunc("Errors[0]", got.Errors[0], longErr, 200)
	})
}
