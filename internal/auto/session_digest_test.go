package auto

import (
	"slices"
	"strings"
	"testing"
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
