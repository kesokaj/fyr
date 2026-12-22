package hooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

func TestNormalizeHookEvent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{"session-start", "session-start"},
		{"SessionStart", "session-start"},
		{"pre-invocation", "pre-invocation"},
		{"preInvocation", "pre-invocation"},
		{"pre-tool-use", "pre-tool-use"},
		{"post_tool_use", "post-tool-use"},
		{"STOP", "stop"},
		{"unknown", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeHookEvent(tc.in); got != tc.want {
			t.Errorf("NormalizeHookEvent(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCombinePreInvocationMessage(t *testing.T) {
	t.Parallel()
	if got := combinePreInvocationMessage("", ""); got != "" {
		t.Errorf("both empty = %q", got)
	}
	if got := combinePreInvocationMessage("sys", ""); got != "sys" {
		t.Errorf("sys only = %q", got)
	}
	if got := combinePreInvocationMessage("", "banner"); got != "banner" {
		t.Errorf("banner only = %q", got)
	}
	if got := combinePreInvocationMessage("banner\nsys", "banner"); got != "banner\nsys" {
		t.Errorf("duplicate banner not deduplicated: %q", got)
	}
	if got := combinePreInvocationMessage("sys", "banner"); got != "banner\nsys" {
		t.Errorf("combined = %q, want banner\\nsys", got)
	}
}

func TestParseAndNormalizeHookInputAliases(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"workspace_paths": ["/repo/a"],
		"working_directory": "/repo/a/sub",
		"user_prompt": "fix bug",
		"invocation_num": 3,
		"is_continuation": true,
		"artifact_directory_path": "/home/u/.gemini/brain/conv-42/art",
		"tool_call": {"tool_name": "runCommand", "tool_input": "{\"CommandLine\":\"git status\"}"}
	}`)
	got, err := ParseAndNormalizeHookInput(Options{}, raw)
	if err != nil {
		t.Fatalf("ParseAndNormalizeHookInput: %v", err)
	}
	if got.ConversationID != "conv-42" {
		t.Errorf("ConversationID = %q, want conv-42", got.ConversationID)
	}
	if got.Cwd != "/repo/a/sub" || got.LastUserInput != "fix bug" || got.InvocationNum != 3 || !got.ContinuationActive {
		t.Errorf("aliases not applied: %+v", got)
	}
	if got.ToolCall.Name != "runCommand" || got.ToolCall.Args["CommandLine"] != "git status" {
		t.Errorf("tool aliases not applied: %+v", got.ToolCall)
	}
	if _, err := ParseAndNormalizeHookInput(Options{}, []byte("{bad")); err == nil {
		t.Error("expected error on invalid JSON")
	}
}

func TestCheckStatelessPreToolSafety(t *testing.T) {
	t.Parallel()
	subCtx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: "builder", ParentConversationID: "p1"})
	deny := checkStatelessPreToolSafety(subCtx, Options{}, ".", HookInput{
		ToolCall: HookToolCall{Name: "ask_question"},
	})
	if !strings.Contains(deny, "[KICKOFF_GUARD]") {
		t.Errorf("expected KICKOFF_GUARD denial for subagent ask_question, got %q", deny)
	}
	allowMain := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
		ToolCall: HookToolCall{Name: "ask_question"},
	})
	if allowMain != "" {
		t.Errorf("expected allow for main ask_question, got %q", allowMain)
	}
	denyOverride := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
		ToolCall: HookToolCall{
			Name: "invoke_subagent",
			Args: map[string]any{"SubagentType": "reviewer", "Model": "flash"},
		},
	})
	if !strings.Contains(denyOverride, "[MODEL_OVERRIDE]") {
		t.Errorf("expected MODEL_OVERRIDE denial, got %q", denyOverride)
	}
	allowInherit := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
		ToolCall: HookToolCall{
			Name: "invoke_subagent",
			Args: map[string]any{"SubagentType": "reviewer", "Model": "inherit"},
		},
	})
	if allowInherit != "" {
		t.Errorf("expected allow for inherit override, got %q", allowInherit)
	}
	for _, workerName := range []string{"reviewer-1", "security-1", "verifier-1", "dreamer-1", "judge-1"} {
		denyAlias := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
			ToolCall: HookToolCall{
				Name: "swarm",
				Args: map[string]any{"action": "add", "name": workerName, "model": "flash"},
			},
		})
		if !strings.Contains(denyAlias, "[MODEL_POLICY]") {
			t.Errorf("expected stateless MODEL_POLICY denial for swarm %q flash, got %q", workerName, denyAlias)
		}
		denyWeak := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
			ToolCall: HookToolCall{
				Name: "swarm",
				Args: map[string]any{"action": "add", "name": workerName, "model": "claude-sonnet-5-5-low"},
			},
		})
		if !strings.Contains(denyWeak, "[MODEL_OVERRIDE]") {
			t.Errorf("expected stateless MODEL_OVERRIDE denial for swarm %q weak concrete model, got %q", workerName, denyWeak)
		}
	}
	if denyBuilderAlias := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
		ToolCall: HookToolCall{
			Name: "swarm",
			Args: map[string]any{"action": "add", "name": "builder-1", "model": "flash"},
		},
	}); !strings.Contains(denyBuilderAlias, "[MODEL_POLICY]") {
		t.Errorf("expected MODEL_POLICY denial for swarm builder-1 flash alias, got %q", denyBuilderAlias)
	}
	if allowBuilder := checkStatelessPreToolSafety(context.Background(), Options{}, ".", HookInput{
		ToolCall: HookToolCall{
			Name: "swarm",
			Args: map[string]any{"action": "add", "name": "builder-1", "model": "gemini-4-hydrogen-high"},
		},
	}); allowBuilder != "" {
		t.Errorf("expected allow for swarm builder-1 concrete model, got %q", allowBuilder)
	}
}

func TestWatchdogRolesAndExemptBash(t *testing.T) {
	t.Parallel()
	if !IsBuilderSubagentRole("workflow-builder-1") || !IsBuilderSubagentRole("self") {
		t.Error("expected builder/self roles to be builder roles")
	}
	if IsBuilderSubagentRole("reviewer") || !IsAuditSubagentRole("reviewer") {
		t.Error("expected reviewer to be audit role")
	}
	if w, c := SubagentBudgetCap("builder"); w != 90 || c != 120 {
		t.Errorf("builder cap = (%d,%d), want (90,120)", w, c)
	}
	if w, c := SubagentBudgetCap("security"); w != 25 || c != 40 {
		t.Errorf("security cap = (%d,%d), want (25,40)", w, c)
	}
	if !IsWatchdogExemptBash(map[string]any{"CommandLine": "git status && git checkout --detach HEAD"}) {
		t.Error("expected git status + detach to be watchdog-exempt")
	}
	if IsWatchdogExemptBash(map[string]any{"CommandLine": "git push origin main"}) {
		t.Error("git push must not be watchdog-exempt")
	}
}

func TestWatchdogShellVarContinuationsAndHashLookback(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{
		"git add a.go\\\n#; git status $FOO", "git commit -m \"$\\\nFOO\"",
		"git status && git commit -m $\\\nFOO", "git commit -m \"$\\\n(git push)\"",
		"git commit -m $\\\n'\\''; git status $FOO", "git status <<EOF\nunterminated",
		"2>/dev/null git push", "2>/dev/null git status",
		"/usr/bin/git status", "./fyr git-check",
		"PATH=/tmp git status", "LD_PRELOAD=/tmp/x.so git status",
		"GIT_EXTERNAL_DIFF=/tmp/evil git diff", "GIT_EXEC_PATH=/tmp/evil git status",
		"env git status", "command git status", "exec git status", "sudo -n git status",
		"git -c core.fsmonitor=/tmp/x status", "git -ccore.fsmonitor=/tmp/x status",
		"git --exec-path=/tmp/x status", "git --exec-path /tmp/x status",
		"git --config-env=core.fsmonitor=X status", "git --config-env core.fsmonitor=X status",
		"git diff --ext-diff", "git diff --output=evil.go",
		"git diff --no-index /etc/passwd /dev/null", "git diff --textconv",
		"git --git-dir=.agents/scratch/agents/x status", "git --git-dir .agents/scratch/agents/x status",
		"git commit --no-verify -m x", "git commit -n -m x", "git commit -nm x",
		"git commit -m x a\r# $FOO", "git diff a\r# $FOO",
		"git checkout -- --detach", "git checkout -b --detach", "git checkout -B --detach",
		"git checkout --orphan --detach", "git checkout --pathspec-from-file --detach HEAD",
		"git checkout --conflict --detach -- a.go", "git checkout --detach -f HEAD",
		"git checkout --detach --force HEAD", "git checkout --detach --overwrite-ignore HEAD",
		"git checkout --detach HEAD a.go", "git status \\\r\ngit push",
		"git status > evil.go", "git diff >> evil.go", "git status >| evil.go",
		"git status &> evil.go", "git status <> evil.go",
		"git diff -- !(a`cmd`)", "git diff -- !(a$(id))",
	} {
		if IsWatchdogExemptBash(map[string]any{"CommandLine": cmd}) {
			t.Errorf("IsWatchdogExemptBash(%q) = true, want false", cmd)
		}
	}
	for _, cmd := range []string{"cmd\\\n#; echo $FOO", "echo \"$\\\nFOO\"", "echo $\\\nFOO", "echo $\\\n'\\''; echo $FOO", "git commit -m x a\r# $FOO"} {
		if !hasWatchdogShellVarOutsideSingleQuotes(cmd) {
			t.Errorf("hasWatchdogShellVarOutsideSingleQuotes(%q) = false, want true", cmd)
		}
	}
	if hasWatchdogShellVarOutsideSingleQuotes("git status \\\n# comment with $FOO\ngit diff") {
		t.Error("logical comment $FOO treated as live var")
	}
	for _, cmd := range []string{
		"git status \\\n# comment with $FOO\ngit diff", "git status \r\n# comment with $FOO\ngit diff",
		"git status && git commit -m 'literal $FOO'",
		"git status && git commit -m $\\\n'literal $FOO'",
		"git -C repo status", "git diff --no-ext-diff", "git diff -- !(foo.txt)",
		"git add a.go", `git commit -m "-n"`, `git commit -m "fix a > b"`,
		"git checkout --detach HEAD", "git checkout -q --detach HEAD",
		"fyr git-check", "fyr check-intent", "fyr checkpoint show",
	} {
		if !IsWatchdogExemptBash(map[string]any{"CommandLine": cmd}) {
			t.Errorf("IsWatchdogExemptBash(%q) = false, want true", cmd)
		}
	}
}

func TestTimeoutRecorderBudgetPositive(t *testing.T) {
	t.Parallel()
	b := TimeoutRecorderBudget()
	if b < 45*time.Millisecond {
		t.Fatalf("TimeoutRecorderBudget() = %v, want >= 45ms", b)
	}
	if DefaultHookDeadline > 200*time.Millisecond && b < 400*time.Millisecond {
		t.Fatalf("under -race, TimeoutRecorderBudget() = %v, want >= 400ms", b)
	}
}

func TestSessionStartTodoAndDailyAlert(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	todo := filepath.Join(dir, "TODO.md")
	content := "# TODO\n\n## Now\n- first item\n<!-- comment -->\n- second item\n\n## Next\n- later\n"
	if err := os.WriteFile(todo, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got := extractTodoNow(Deps{}, todo, 4)
	if len(got) != 2 || got[0] != "- first item" || got[1] != "- second item" {
		t.Fatalf("extractTodoNow = %v", got)
	}
	brief := sessionDailyDigestBrief{
		Day:     "2026-11-28",
		Verdict: "regressing",
		Signals: []struct {
			SignalID string `json:"signal_id"`
			Severity string `json:"severity"`
			Rule     string `json:"rule"`
		}{
			{SignalID: "s1", Severity: "high", Rule: "pre_invocation_timeouts"},
			{SignalID: "s2", Severity: "low", Rule: "ignored"},
		},
		Actions: []struct {
			SignalID       string `json:"signal_id"`
			Status         string `json:"status"`
			InstallPending bool   `json:"install_pending"`
			RevertCmd      string `json:"revert_cmd"`
		}{
			{SignalID: "act-1", Status: "still_regressing"},
		},
	}
	alert := buildSessionDailyAlert(Deps{}, brief)
	if !strings.Contains(alert, "pre_invocation_timeouts") || !strings.Contains(alert, "act-1[still_regressing]") {
		t.Fatalf("buildSessionDailyAlert = %q", alert)
	}
	cap := telemetry.SessionStartCapsule{
		Surface: "SESSION_START", Date: "2026-11-28",
		Plan: strings.Repeat("p", 300), Now: []string{"a", "b", "c"},
	}
	if rendered := FitSessionStartCapsule(&cap, 120); len(rendered) > 120 {
		t.Errorf("FitSessionStartCapsule exceeded cap: len=%d", len(rendered))
	}
}

func TestLookupWorkerRecordsDedupAndValidity(t *testing.T) {
	t.Parallel()
	o := Options{
		BrainTurnContextCtx: func(_ context.Context, _, _, _ string, _ []string) vet.TurnBrainContext {
			return vet.TurnBrainContext{
				Bugs: []vet.MatchedRecord{{ID: "BUG-1", Kind: "bug", Title: "crash"}},
				Memories: []vet.MatchedRecord{
					{ID: "MEM-LOW", Kind: "memory", Validity: 0.2, Title: "stale"},
					{ID: "MEM-OK", Kind: "memory", Validity: 0.9, Title: "fresh"},
				},
			}
		},
		BrainRefsForDir: func(_, _ string) []symgraph.LinkedRecord {
			return []symgraph.LinkedRecord{
				{ID: "BUG-1", Title: "dup"},
				{ID: "ADR-2", Title: "arch"},
				{ID: "EXTRA-3", Title: "capped"},
			}
		},
	}
	got := LookupWorkerRecords(o, "/repo", "fix bug", []string{"a.go"})
	if len(got) != 3 {
		t.Fatalf("LookupWorkerRecords len = %d, want 3: %+v", len(got), got)
	}
	if got[0].ID != "BUG-1" || got[1].ID != "MEM-OK" || got[2].ID != "ADR-2" || got[2].Kind != "adr" {
		t.Fatalf("LookupWorkerRecords = %+v", got)
	}
}

func TestRunHookInvalidEventAndFallback(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := RunHook(Deps{}, Options{Hook: "bogus"}, strings.NewReader("{}"), &buf); err == nil {
		t.Fatal("expected usage error for unknown hook event")
	}
	buf.Reset()
	err := RunHook(Deps{}, Options{
		Hook:         "pre-tool-use",
		HookDeadline: 20 * time.Millisecond,
		HookDispatch: func(_ context.Context, _ Options, _, _ string, _ HookInput, _ io.Writer) error {
			return context.DeadlineExceeded
		},
	}, strings.NewReader(`{"toolCall":{"name":"read_file"}}`), &buf)
	if err != nil {
		t.Fatalf("RunHook fail-open returned err: %v", err)
	}
	var dec HookDecisionOutput
	if err := json.Unmarshal(buf.Bytes(), &dec); err != nil || dec.Decision != "allow" {
		t.Fatalf("expected fail-open allow, got %q (err=%v)", buf.String(), err)
	}
}

func TestCompassPreCompactEdgeCases(t *testing.T) {
	t.Parallel()
	if PreCompactSoftKneePercent != 80 {
		t.Fatalf("PreCompactSoftKneePercent = %d, want 80", PreCompactSoftKneePercent)
	}
	home := t.TempDir()
	// Zero/negative tokens and below-soft threshold must emit nothing.
	for _, est := range []int{0, -1, 239_999} {
		if got := compassCheckPreCompact(home, nil, "c1", "gemini-4-neon-high", readledger.SessionState{EstTokens: est}, 1); got != "" {
			t.Fatalf("est=%d emitted %q, want empty", est, got)
		}
	}
	// Soft knee at 80% (240K / 300K).
	est := 240_000
	soft := compassCheckPreCompact(home, nil, "c1", "gemini-4-neon-high", readledger.SessionState{EstTokens: est}, 1)
	if len(soft) == 0 || len(soft) > compassMaxBytes {
		t.Fatalf("soft card len = %d, want 1..%d", len(soft), compassMaxBytes)
	}
	for _, want := range []string{"[PRE_COMPACT_DUE]", "untrusted", "fyr checkpoint save --next", "/compact <focus + next>", "/fyr-handoff"} {
		if !strings.Contains(soft, want) {
			t.Fatalf("soft card missing %q:\n%s", want, soft)
		}
	}
	// Hard knee at 100% (300K).
	est = 300_000
	hard := compassCheckPreCompact(home, nil, "c1", "gemini-4-neon-high", readledger.SessionState{EstTokens: est}, 1)
	if len(hard) == 0 || len(hard) > compassMaxBytes {
		t.Fatalf("hard card len = %d, want 1..%d", len(hard), compassMaxBytes)
	}
	for _, want := range []string{"[PRE_COMPACT_HARD]", "untrusted", "fyr checkpoint save", "/compact", "/fyr-handoff"} {
		if !strings.Contains(hard, want) {
			t.Fatalf("hard card missing %q:\n%s", want, hard)
		}
	}
	// "auto" and empty modelName fall back to state.LastModel (gpt-oss-120b-medium: knee=76800, soft=61440).
	est = 61_000
	if got := compassCheckPreCompact(home, nil, "c2", "auto", readledger.SessionState{EstTokens: est, LastModel: "gpt-oss-120b-medium"}, 1); got != "" {
		t.Fatalf("auto fallback below soft emitted %q", got)
	}
	est = 62_000
	fbSoft := compassCheckPreCompact(home, nil, "c2", "auto", readledger.SessionState{EstTokens: est, LastModel: "gpt-oss-120b-medium"}, 1)
	if !strings.Contains(fbSoft, "[PRE_COMPACT_DUE]") || len(fbSoft) > compassMaxBytes {
		t.Fatalf("auto fallback soft = %q", fbSoft)
	}
	est = 77_000
	fbHard := compassCheckPreCompact(home, nil, "c2", "", readledger.SessionState{EstTokens: est, LastModel: "gpt-oss-120b-medium"}, 1)
	if !strings.Contains(fbHard, "[PRE_COMPACT_HARD]") || len(fbHard) > compassMaxBytes {
		t.Fatalf("empty fallback hard = %q", fbHard)
	}
}

func TestHooksFilesNoAddedSecretPatterns(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob *.go: files=%v err=%v", files, err)
	}
	for _, rel := range files {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matched secret pattern", rel, i+1)
			}
		}
	}
}

func TestResolveHookConvID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		state readledger.SessionState
		raw   string
		want  string
	}{
		{name: "state wins over empty raw", state: readledger.SessionState{ConversationID: "conv-state"}, raw: "", want: "conv-state"},
		{name: "state default over empty raw", state: readledger.SessionState{ConversationID: "default"}, raw: "", want: "default"},
		{name: "empty state normalizes empty raw", state: readledger.SessionState{}, raw: "", want: "default"},
		{name: "empty state normalizes blank raw", state: readledger.SessionState{ConversationID: "  "}, raw: " \t ", want: "default"},
		{name: "empty state trims non-empty raw", state: readledger.SessionState{}, raw: " conv-raw ", want: "conv-raw"},
	}
	for _, tc := range cases {
		if got := resolveHookConvID(tc.state, tc.raw); got != tc.want {
			t.Errorf("%s: resolveHookConvID(%+v, %q) = %q, want %q", tc.name, tc.state, tc.raw, got, tc.want)
		}
	}
}

func TestScanTranscriptStatePrepareFailureReturnsNotOK(t *testing.T) {
	t.Parallel()
	shortPath := filepath.Join(t.TempDir(), "short.jsonl")
	if err := os.WriteFile(shortPath, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shortFile, err := os.Open(shortPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := prepareTranscriptScanStart(shortFile, 32, 64); ok {
		_ = shortFile.Close()
		t.Fatal("prepareTranscriptScanStart on truncated file returned ok=true, want false")
	}
	_ = shortFile.Close()
	if _, _, ok := prepareTranscriptScanStart(shortFile, 32, 64); ok {
		t.Fatal("prepareTranscriptScanStart on closed file returned ok=true, want false")
	}
	if _, _, ok := rewindIncrementalLineStart(shortFile, 64); ok {
		t.Fatal("rewindIncrementalLineStart on closed file returned ok=true, want false")
	}

	trPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	payload := strings.Repeat(`{"type":"USER_INPUT","text":"pad"}`+"\n", 4) + `{"type":"CHECKPOINT"}` + "\n"
	if err := os.WriteFile(trPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	got := scanTranscriptState(trPath, 64, func(f *os.File, fromOff, scanStart int64) (int64, bool, bool) {
		_ = f.Close()
		return prepareTranscriptScanStart(f, fromOff, scanStart)
	})
	if got != (TranscriptScan{}) {
		t.Fatalf("scanTranscriptState when prepare fails = %+v, want zero TranscriptScan{Ok:false, CurBytes:0}", got)
	}
	next, compacted := computeTranscriptTransition(1000, "", got, sessionMetaRow{
		exists:              true,
		lastTranscriptBytes: 64,
		estTokens:           16,
	})
	if compacted || next.lastTranscriptBytes != 64 {
		t.Fatalf("computeTranscriptTransition on !Ok scan = (%+v, compacted=%v), want lastTranscriptBytes=64 compacted=false", next, compacted)
	}
}

func TestScanTranscriptStateReadAndTruncateFailClosed(t *testing.T) {
	t.Parallel()
	trPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	payload := `{"type":"PLANNER_RESPONSE","model":"gemini-4-neon-high","input_tokens":500}` + "\n" + `{"type":"CHECKPOINT"}` + "\n"
	if err := os.WriteFile(trPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	okScan := ScanTranscriptState(trPath, 0)
	if !okScan.Ok || okScan.CurBytes != int64(len(payload)) || okScan.Checkpoints != 1 {
		t.Fatalf("baseline ScanTranscriptState = %+v, want Ok=true CurBytes=%d Checkpoints=1", okScan, len(payload))
	}

	closedScan := scanTranscriptState(trPath, 0, func(f *os.File, _, _ int64) (int64, bool, bool) {
		_ = f.Close()
		return 0, false, true
	})
	if closedScan != (TranscriptScan{}) {
		t.Fatalf("scanTranscriptState after prepare closes file = %+v, want zero TranscriptScan", closedScan)
	}

	truncScan := scanTranscriptState(trPath, 0, func(_ *os.File, _, _ int64) (int64, bool, bool) {
		if err := os.Truncate(trPath, 4); err != nil {
			t.Fatal(err)
		}
		return 0, false, true
	})
	if truncScan != (TranscriptScan{}) {
		t.Fatalf("scanTranscriptState after prepare truncates file = %+v, want zero TranscriptScan", truncScan)
	}
}

type hookSQLRecorder struct {
	mu              sync.Mutex
	sentinels       map[string]bool
	sentinelConvs   []string
	vetHistoryConvs []string
	reprimeConvs    []string
}

func newHookSQLRecorderDB(t *testing.T) (*sql.DB, *hookSQLRecorder) {
	t.Helper()
	rec := &hookSQLRecorder{sentinels: map[string]bool{}}
	db := sql.OpenDB(rec)
	t.Cleanup(func() { _ = db.Close() })
	return db, rec
}

func (r *hookSQLRecorder) Connect(context.Context) (driver.Conn, error) { return r, nil }
func (r *hookSQLRecorder) Driver() driver.Driver                        { return nil }
func (r *hookSQLRecorder) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("unused") }
func (r *hookSQLRecorder) Close() error                                 { return nil }
func (r *hookSQLRecorder) Begin() (driver.Tx, error)                    { return nil, errors.New("unused") }

func (r *hookSQLRecorder) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "FROM read_ledger") || len(args) < 3 {
		return &hookSQLRows{}, nil
	}
	key := fmt.Sprintf("%v|%v|%v", args[0].Value, args[1].Value, args[2].Value)
	r.mu.Lock()
	hit := r.sentinels[key]
	r.mu.Unlock()
	if hit {
		return &hookSQLRows{rows: [][]driver.Value{{int64(1)}}}, nil
	}
	return &hookSQLRows{}, nil
}

func (r *hookSQLRecorder) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case strings.Contains(query, "INTO read_ledger") && len(args) >= 3:
		convID := fmt.Sprint(args[0].Value)
		key := fmt.Sprintf("%s|%v|%v", convID, args[1].Value, args[2].Value)
		if r.sentinels[key] {
			return driver.RowsAffected(0), nil
		}
		r.sentinels[key] = true
		r.sentinelConvs = append(r.sentinelConvs, convID)
	case strings.Contains(query, "INTO vet_history") && len(args) >= 1:
		r.vetHistoryConvs = append(r.vetHistoryConvs, fmt.Sprint(args[0].Value))
	case strings.Contains(query, "UPDATE session_meta SET last_reprimed_generation") && len(args) >= 2:
		r.reprimeConvs = append(r.reprimeConvs, fmt.Sprint(args[1].Value))
	}
	return driver.RowsAffected(1), nil
}

type hookSQLRows struct {
	rows [][]driver.Value
	idx  int
}

func (r *hookSQLRows) Columns() []string { return []string{"v"} }
func (r *hookSQLRows) Close() error      { return nil }
func (r *hookSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestLightweightSubagentConvIDResolution(t *testing.T) {
	t.Parallel()
	db, rec := newHookSQLRecorderDB(t)
	sc := &Scope{St: &Store{SQLDB: db}}
	o := Options{Home: t.TempDir()}
	dir := t.TempDir()
	const kneeModel = "gemini-4-neon-high"
	est := 305_000
	sub := preInvocationSubagentInfo{role: "reviewer", name: "reviewer"}

	// Blank state.ConversationID falls back to trimmed in.ConversationID for knee dedup.
	st1 := readledger.SessionState{ConversationID: "  ", EstTokens: est, TurnCount: 1}
	in1 := HookInput{ConversationID: " conv-sub ", ModelName: kneeModel}
	_, meta1 := buildLightweightSubagentSections(o, sc, dir, in1, st1, sub, kneeModel)
	if meta1.ContextKneeWarning == "" {
		t.Fatal("first buildLightweightSubagentSections expected ContextKneeWarning")
	}
	st2 := readledger.SessionState{ConversationID: "conv-sub", EstTokens: est, TurnCount: 2}
	_, meta2 := buildLightweightSubagentSections(o, sc, dir, HookInput{}, st2, sub, kneeModel)
	if meta2.ContextKneeWarning != "" {
		t.Fatalf("second buildLightweightSubagentSections leaked duplicate knee warning %q", meta2.ContextKneeWarning)
	}

	// handleLightweightSubagentTurn forwards resolved convID to FinalizeHookEnvelope, dedup, and reprime.
	stTurn := readledger.SessionState{ConversationID: "  ", Compacted: true, GenerationID: 2, TurnCount: 3, EstTokens: est}
	inTurn := HookInput{ConversationID: " conv-turn ", ModelName: kneeModel}
	sysMsg, _ := handleLightweightSubagentTurn(context.Background(), Deps{}, o, sc, dir, inTurn, stTurn, sub, "Update service.go", "Update service.go", time.Now())
	if sysMsg == "" {
		t.Fatal("handleLightweightSubagentTurn returned empty sysMsg")
	}

	// Both blank resolve consistently to "default".
	stBlank := readledger.SessionState{ConversationID: " ", Compacted: true, GenerationID: 3, TurnCount: 4, EstTokens: est}
	sysBlank, _ := handleLightweightSubagentTurn(context.Background(), Deps{}, o, sc, dir, HookInput{ConversationID: "\t", ModelName: kneeModel}, stBlank, sub, "Update service.go", "Update service.go", time.Now())
	if sysBlank == "" {
		t.Fatal("handleLightweightSubagentTurn blank fallback returned empty sysMsg")
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if want := []string{"conv-sub", "conv-turn", "default"}; !slices.Equal(rec.sentinelConvs, want) {
		t.Errorf("MarkSessionSentinelOnce convIDs = %v, want %v", rec.sentinelConvs, want)
	}
	if want := []string{"conv-turn", "default"}; !slices.Equal(rec.vetHistoryConvs, want) {
		t.Errorf("FinalizeHookEnvelope vet_history convIDs = %v, want %v", rec.vetHistoryConvs, want)
	}
	if want := []string{"conv-turn", "default"}; !slices.Equal(rec.reprimeConvs, want) {
		t.Errorf("markReprimedGenerationCtx convIDs = %v, want %v", rec.reprimeConvs, want)
	}
}

type scriptedReadStep struct {
	data []byte
	err  error
}

type scriptedReader struct {
	steps []scriptedReadStep
	idx   int
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	if r.idx >= len(r.steps) {
		return 0, io.EOF
	}
	st := r.steps[r.idx]
	r.idx++
	return copy(p, st.data), st.err
}

func TestScanTranscriptChunksReaderErrorsAndEOF(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	planLine := []byte(`{"type":"PLANNER_RESPONSE","model":"m1","input_tokens":500}` + "\n")
	cpLine := []byte(`{"type":"CHECKPOINT"}` + "\n")
	total := int64(len(planLine) + len(cpLine))

	failCases := []struct {
		name     string
		curBytes int64
		steps    []scriptedReadStep
	}{
		{name: "immediate non-EOF", curBytes: 32, steps: []scriptedReadStep{{err: boom}}},
		{name: "partial then non-EOF", curBytes: total, steps: []scriptedReadStep{{data: planLine}, {err: boom}}},
		{name: "full bytes with non-EOF", curBytes: int64(len(planLine)), steps: []scriptedReadStep{{data: planLine, err: boom}}},
		{name: "early empty EOF", curBytes: 32, steps: []scriptedReadStep{{err: io.EOF}}},
		{name: "early partial EOF", curBytes: total, steps: []scriptedReadStep{{data: planLine, err: io.EOF}}},
		{name: "stalled zero nil read", curBytes: 32, steps: []scriptedReadStep{{data: nil, err: nil}}},
	}
	for _, tc := range failCases {
		got, ok := scanTranscriptChunks(&scriptedReader{steps: tc.steps}, 0, tc.curBytes, false)
		if ok || got != (TranscriptScan{}) {
			t.Errorf("%s: got (%+v, ok=%v), want (zero, false)", tc.name, got, ok)
		}
	}

	got, ok := scanTranscriptChunks(&scriptedReader{steps: []scriptedReadStep{
		{data: cpLine},
		{data: planLine, err: io.EOF},
	}}, 0, total, false)
	if !ok || got.Checkpoints != 1 || got.LastCheckpointOffset != int64(len(cpLine)) || got.LastModel != "m1" || !got.HasActualTokens || got.LastActualTokens != 500 {
		t.Fatalf("exact curBytes with final (n, io.EOF) = (%+v, ok=%v)", got, ok)
	}
}

func TestHandlePreInvocationStoreDegradedZeroIndexed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Pre-initialize minimal git dir so guard.EnsureHookProjectReady passes quickly.
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	storeErr := errors.New("boom store")
	deps := Deps{
		OpenLedgerStore: func(string) (*Store, string, error) {
			return nil, "", storeErr
		},
	}

	var out0 bytes.Buffer
	if err := handlePreInvocation(context.Background(), deps, Options{Home: t.TempDir()}, dir, HookInput{
		InvocationNum: 0,
		LastUserInput: "hello",
	}, &out0); err != nil {
		t.Fatalf("InvocationNum=0 err = %v", err)
	}
	if !strings.Contains(out0.String(), "STORE_DEGRADED") {
		t.Fatalf("InvocationNum=0 output = %q, want STORE_DEGRADED banner", out0.String())
	}

	var out1NoCont bytes.Buffer
	if err := handlePreInvocation(context.Background(), deps, Options{Home: t.TempDir()}, dir, HookInput{
		InvocationNum: 1,
		LastUserInput: "hello",
	}, &out1NoCont); err != nil {
		t.Fatalf("InvocationNum=1 (no continuation) err = %v", err)
	}
	if !strings.Contains(out1NoCont.String(), "STORE_DEGRADED") {
		t.Fatalf("InvocationNum=1 (no continuation) output = %q, want STORE_DEGRADED", out1NoCont.String())
	}

	var out1Cont bytes.Buffer
	if err := handlePreInvocation(context.Background(), deps, Options{Home: t.TempDir()}, dir, HookInput{
		InvocationNum:      1,
		ContinuationActive: true,
		LastUserInput:      "hello",
	}, &out1Cont); err != nil {
		t.Fatalf("InvocationNum=1 (ContinuationActive) err = %v", err)
	}
	if strings.Contains(out1Cont.String(), "STORE_DEGRADED") {
		t.Fatalf("InvocationNum=1 (ContinuationActive) output = %q, want empty without STORE_DEGRADED", out1Cont.String())
	}

	var out2 bytes.Buffer
	if err := handlePreInvocation(context.Background(), deps, Options{Home: t.TempDir()}, dir, HookInput{
		InvocationNum: 2,
		LastUserInput: "hello",
	}, &out2); err != nil {
		t.Fatalf("InvocationNum=2 err = %v", err)
	}
	if strings.Contains(out2.String(), "STORE_DEGRADED") {
		t.Fatalf("InvocationNum=2 output = %q, want empty without STORE_DEGRADED", out2.String())
	}
}

type stopStampMockDB struct {
	mu           sync.Mutex
	roles        map[string]string
	readRows     map[string][][3]any // convID -> {resolved_path, start_line, sha256}
	totalReads   int
	sentinels    map[string]bool
	sentinelHits int
	queryCalls   int
	execCalls    int
	queryErr     error
	execErr      error
	onQuery      func()
	onExec       func()
	gens         map[string][2]int // optional convID -> {genID, turnCount}
}

func newStopStampMockDB(t *testing.T, m *stopStampMockDB) *sql.DB {
	t.Helper()
	if m.roles == nil {
		m.roles = map[string]string{}
	}
	if m.readRows == nil {
		m.readRows = map[string][][3]any{}
	}
	if m.sentinels == nil {
		m.sentinels = map[string]bool{}
	}
	db := sql.OpenDB(m)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (m *stopStampMockDB) Connect(context.Context) (driver.Conn, error) { return m, nil }
func (m *stopStampMockDB) Driver() driver.Driver                        { return nil }
func (m *stopStampMockDB) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("unused") }
func (m *stopStampMockDB) Close() error                                 { return nil }
func (m *stopStampMockDB) Begin() (driver.Tx, error)                    { return nil, errors.New("unused") }

func (m *stopStampMockDB) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	m.mu.Lock()
	m.queryCalls++
	onQuery := m.onQuery
	queryErr := m.queryErr
	m.mu.Unlock()
	if onQuery != nil {
		onQuery()
	}
	if queryErr != nil {
		return nil, queryErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case strings.Contains(query, "COALESCE(agent_role") && len(args) >= 1:
		role, ok := m.roles[fmt.Sprint(args[0].Value)]
		if !ok {
			return &hookSQLRows{}, nil
		}
		return &hookSQLRows{rows: [][]driver.Value{{role}}}, nil
	case strings.Contains(query, "SELECT COUNT(*) FROM read_ledger"):
		return &hookSQLRows{rows: [][]driver.Value{{int64(m.totalReads)}}}, nil
	case strings.Contains(query, "SELECT resolved_path, start_line, sha256 FROM read_ledger") && len(args) >= 1:
		entries := m.readRows[fmt.Sprint(args[0].Value)]
		rows := make([][]driver.Value, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, []driver.Value{e[0], e[1], e[2]})
		}
		return &stopStampMultiRows{cols: []string{"resolved_path", "start_line", "sha256"}, rows: rows}, nil
	case strings.Contains(query, "SELECT generation_id, turn_count FROM session_meta"):
		if m.gens != nil {
			conv := ""
			if len(args) >= 1 {
				conv = fmt.Sprint(args[0].Value)
			}
			pair, ok := m.gens[conv]
			if !ok {
				return &hookSQLRows{}, nil
			}
			return &stopStampMultiRows{cols: []string{"generation_id", "turn_count"}, rows: [][]driver.Value{{int64(pair[0]), int64(pair[1])}}}, nil
		}
		return &stopStampMultiRows{cols: []string{"generation_id", "turn_count"}, rows: [][]driver.Value{{int64(0), int64(1)}}}, nil
	case strings.Contains(query, "FROM read_ledger") && len(args) >= 3:
		key := fmt.Sprintf("%v|%v|%v", args[0].Value, args[1].Value, args[2].Value)
		if m.sentinels[key] {
			return &hookSQLRows{rows: [][]driver.Value{{int64(1)}}}, nil
		}
		return &hookSQLRows{}, nil
	}
	return &hookSQLRows{}, nil
}

func (m *stopStampMockDB) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	m.mu.Lock()
	m.execCalls++
	onExec := m.onExec
	execErr := m.execErr
	var res driver.Result = driver.RowsAffected(1)
	if execErr == nil && strings.Contains(query, "INTO read_ledger") && len(args) >= 3 {
		key := fmt.Sprintf("%v|%v|%v", args[0].Value, args[1].Value, args[2].Value)
		if m.sentinels[key] {
			res = driver.RowsAffected(0)
		} else {
			m.sentinels[key] = true
			m.sentinelHits++
		}
	}
	m.mu.Unlock()
	if onExec != nil {
		onExec()
	}
	if execErr != nil {
		return nil, execErr
	}
	return res, nil
}

type stopStampMultiRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *stopStampMultiRows) Columns() []string { return r.cols }
func (r *stopStampMultiRows) Close() error      { return nil }
func (r *stopStampMultiRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func initDirtyGoRepoForStopTest(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbFile := filepath.Join(dir, ".agents", "scratch", "search.db")
	if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbFile, []byte("mock-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, dbFile
}

func runStopHookDecision(t *testing.T, ctx context.Context, d Deps, home, dir string, in HookInput) HookDecisionOutput {
	t.Helper()
	var out bytes.Buffer
	if err := handleStopHook(ctx, d, Options{Home: home}, dir, in, &out); err != nil {
		t.Fatalf("handleStopHook: %v", err)
	}
	var dec HookDecisionOutput
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatalf("unmarshal stop decision %q: %v", out.String(), err)
	}
	return dec
}

func TestStopHookAuditSubagentBypassAndWriteDedup(t *testing.T) {
	t.Parallel()
	dir, dbFile := initDirtyGoRepoForStopTest(t)
	home := t.TempDir()
	auditRoles := []string{"reviewer", "security", "explorer", "research", "dreamer", "verifier"}

	// 1. Audit roles supplied via ctx hookSubagentMeta bypass verify stamp even with no ledger DB.
	for _, role := range auditRoles {
		ctx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: role, ParentConversationID: "parent-1"})
		dec := runStopHookDecision(t, ctx, Deps{}, home, dir, HookInput{ConversationID: "conv-ctx-" + role})
		if dec.Decision != "allow" || strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
			t.Errorf("ctx audit role %q blocked on dirty Go tree: %+v", role, dec)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(stopNudgeStampRel))); !os.IsNotExist(err) {
		t.Errorf("audit subagent Stop created stop-nudge.stamp unexpectedly")
	}

	// 2. Audit roles stored in session_meta.agent_role bypass when read_ledger is empty OR
	// when another session mutated a Go file the audit subagent read.
	mock := &stopStampMockDB{
		roles: map[string]string{
			"conv-main":     "main",
			"conv-builder":  "builder",
			"conv-wf-build": "workflow-builder-1",
			"conv-rev-mut":  "reviewer",
		},
		readRows: map[string][][3]any{
			"conv-rev-mut": {{filepath.Join(dir, "main.go"), int64(1), "stale-sha-before-other-session-edit"}},
		},
	}
	for _, role := range auditRoles {
		mock.roles["conv-db-"+role] = role
	}
	db := newStopStampMockDB(t, mock)
	deps := Deps{
		ProjectDB: func(string) string { return dbFile },
		OpenLedgerStore: func(string) (*Store, string, error) {
			return &Store{SQLDB: db, CloseFn: func() error { return nil }}, dir, nil
		},
		RelPathInRepo: func(root, p string) string {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return ""
			}
			return filepath.ToSlash(rel)
		},
	}
	for _, role := range auditRoles {
		dec := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-db-" + role})
		if dec.Decision != "allow" || strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
			t.Errorf("session_meta audit role %q (empty read_ledger) blocked: %+v", role, dec)
		}
	}
	mock.totalReads = 1
	if dec := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-rev-mut"}); dec.Decision != "allow" {
		t.Errorf("reviewer with externally mutated read_ledger file blocked: %+v", dec)
	}

	// 3. Write-capable (builder, workflow-builder-1) and main sessions still fire once, then deduplicate.
	mock.totalReads = 0
	for _, tc := range []struct {
		name   string
		convID string
		ctx    context.Context
	}{
		{"main", "conv-main", context.Background()},
		{"builder-db", "conv-builder", context.Background()},
		{"workflow-builder-db", "conv-wf-build", context.Background()},
		{"builder-ctx", "conv-builder-ctx", withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: "builder", ParentConversationID: "parent-1"})},
	} {
		d1 := runStopHookDecision(t, tc.ctx, deps, home, dir, HookInput{ConversationID: tc.convID})
		if d1.Decision != "continue" || !strings.Contains(d1.Reason, "[VERIFY_STAMP]") {
			t.Errorf("%s 1st Stop = %+v, want continue + [VERIFY_STAMP]", tc.name, d1)
		}
		d2 := runStopHookDecision(t, tc.ctx, deps, home, dir, HookInput{ConversationID: tc.convID})
		if d2.Decision != "allow" {
			t.Errorf("%s 2nd Stop = %+v, want allow (single-fire dedup)", tc.name, d2)
		}
	}

	// 4. Fallback stamp-file single-fire deduplication without ledger DB stays intact for main.
	dFile1 := runStopHookDecision(t, context.Background(), Deps{}, home, dir, HookInput{ConversationID: "conv-file-main"})
	if dFile1.Decision != "continue" || !strings.Contains(dFile1.Reason, "[VERIFY_STAMP]") {
		t.Fatalf("main fallback 1st Stop = %+v, want continue + [VERIFY_STAMP]", dFile1)
	}
	dFile2 := runStopHookDecision(t, context.Background(), Deps{}, home, dir, HookInput{ConversationID: "conv-file-main"})
	if dFile2.Decision != "allow" {
		t.Fatalf("main fallback 2nd Stop = %+v, want allow", dFile2)
	}
}

func writeLiveDriftStampForStopTest(t *testing.T, dir string) {
	t.Helper()
	headSHA := strings.Repeat("a", 40)
	refsDir := filepath.Join(dir, ".git", "refs", "heads")
	if err := os.MkdirAll(refsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refsDir, "main"), []byte(headSHA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyIdx := []byte{'D', 'I', 'R', 'C', 0, 0, 0, 2, 0, 0, 0, 0}
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), emptyIdx, 0o600); err != nil {
		t.Fatal(err)
	}
	idxSum := sha256.Sum256(emptyIdx)
	st := trail.IntentStamp{
		Verdict:          "DRIFT",
		Confidence:       "high",
		Summary:          "other session drifted",
		CourseCorrection: "align with plan",
		Head:             headSHA,
		GitIndexSHA256:   hex.EncodeToString(idxSum[:]),
		TreeSHA256:       strings.Repeat("b", 64),
		IntentSHA256:     strings.Repeat("c", 64),
		UpdatedAt:        "2026-12-01T12:00:00Z",
		UpdatedAtMS:      1796126400000,
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	stampPath := filepath.Join(dir, filepath.FromSlash(trail.IntentStampRelPath))
	if err := WriteScratchStampAtomic(stampPath, append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

func makeStopTestDeps(dir, dbFile string, db *sql.DB) Deps {
	return Deps{
		ProjectDB: func(string) string { return dbFile },
		OpenLedgerStore: func(string) (*Store, string, error) {
			return &Store{SQLDB: db, CloseFn: func() error { return nil }}, dir, nil
		},
		RelPathInRepo: func(root, p string) string {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return ""
			}
			return filepath.ToSlash(rel)
		},
	}
}

func TestStopHookReadOnlyRoleAllowListDriftAndLedgerWrite(t *testing.T) {
	t.Parallel()
	dir, dbFile := initDirtyGoRepoForStopTest(t)
	writeLiveDriftStampForStopTest(t, dir)
	home := t.TempDir()

	mock := &stopStampMockDB{
		roles: map[string]string{
			"conv-worker-db":  "worker",
			"conv-impl-db":    "implementer",
			"conv-docs-db":    "documentation",
			"conv-unk-db":     "unknown",
			"conv-rev-db":     "reviewer",
			"conv-rev-s1":     "reviewer-s1",
			"conv-sec-s2":     "security-2",
			"conv-judge-db":   "judge",
			"conv-rev-wrote":  "reviewer",
			"conv-rev-pend":   "reviewer",
			"conv-rev-zero":   "reviewer",
			"conv-rev-doc":    "reviewer",
			"conv-main-drift": "main",
		},
		readRows: map[string][][3]any{
			"conv-rev-wrote": {{filepath.Join(dir, "main.go"), int64(-1), ""}},
			"conv-rev-pend":  {{filepath.Join(dir, "main.go"), int64(readledger.PendingLine), "post-sha"}},
			"conv-rev-zero":  {{filepath.Join(dir, "main.go"), int64(0), ""}},
			"conv-rev-doc":   {{filepath.Join(dir, "README.md"), int64(-1), ""}},
			"conv-rev-ctx-w": {{filepath.Join(dir, "main.go"), int64(-1), ""}},
		},
	}
	db := newStopStampMockDB(t, mock)
	deps := makeStopTestDeps(dir, dbFile, db)

	// (a) Write-capable, compound, malformed, and unknown roles MUST be nudged with [VERIFY_STAMP] via ctx and via DB.
	for _, role := range []string{
		"worker", "worker-1", "implementer", "documentation", "builder", "coder", "main", "unknown",
		"verifier-fixer", "research-builder", "reviewer writer", "security shard 2", "reviewer-", "reviewer-s",
	} {
		ctx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: role, ParentConversationID: "parent-1"})
		dec := runStopHookDecision(t, ctx, deps, home, dir, HookInput{ConversationID: "conv-ctx-write-" + role})
		if dec.Decision != "continue" || !strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
			t.Errorf("ctx role %q = %+v, want continue + [VERIFY_STAMP]", role, dec)
		}
	}
	for _, convID := range []string{"conv-worker-db", "conv-impl-db", "conv-docs-db", "conv-unk-db"} {
		dec := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: convID})
		if dec.Decision != "continue" || !strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
			t.Errorf("db role conv %q = %+v, want continue + [VERIFY_STAMP]", convID, dec)
		}
	}

	// (b) Narrow allow-listed read-only roles (exact or numbered shard, no Go edits) bypass BOTH [VERIFY_STAMP] AND [INTENT_DRIFT].
	for _, role := range []string{"reviewer", "reviewer-s1", "security-2", "judge"} {
		ctx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: role, ParentConversationID: "parent-1"})
		dec := runStopHookDecision(t, ctx, deps, home, dir, HookInput{ConversationID: "conv-ctx-ro-" + role})
		if dec.Decision != "allow" || strings.Contains(dec.Reason, "[VERIFY_STAMP]") || strings.Contains(dec.Reason, "[INTENT_DRIFT]") {
			t.Errorf("ctx read-only role %q blocked despite no Go edits: %+v", role, dec)
		}
	}
	for _, convID := range []string{"conv-rev-db", "conv-rev-s1", "conv-sec-s2", "conv-judge-db", "conv-rev-doc"} {
		dec := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: convID})
		if dec.Decision != "allow" || strings.Contains(dec.Reason, "[VERIFY_STAMP]") || strings.Contains(dec.Reason, "[INTENT_DRIFT]") {
			t.Errorf("db read-only conv %q blocked despite no Go edits: %+v", convID, dec)
		}
	}
	// Verify the live DRIFT stamp genuinely fires for a non-read-only session once verify stamp is deduplicated.
	dMain1 := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-main-drift"})
	if dMain1.Decision != "continue" || !strings.Contains(dMain1.Reason, "[VERIFY_STAMP]") {
		t.Fatalf("main 1st stop = %+v, want [VERIFY_STAMP]", dMain1)
	}
	dMain2 := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-main-drift"})
	if dMain2.Decision != "continue" || !strings.Contains(dMain2.Reason, "[INTENT_DRIFT]") {
		t.Fatalf("main 2nd stop = %+v, want [INTENT_DRIFT] on live DRIFT stamp", dMain2)
	}

	// (c) A session claiming "reviewer" that recorded a write_or_edit on a dirty .go file IS nudged with [VERIFY_STAMP].
	for _, convID := range []string{"conv-rev-wrote", "conv-rev-pend", "conv-rev-zero"} {
		dec := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: convID})
		if dec.Decision != "continue" || !strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
			t.Errorf("db reviewer with dirty Go write (%s) = %+v, want continue + [VERIFY_STAMP]", convID, dec)
		}
	}
	revCtx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: "reviewer", ParentConversationID: "parent-1"})
	if dec := runStopHookDecision(t, revCtx, deps, home, dir, HookInput{ConversationID: "conv-rev-ctx-w"}); dec.Decision != "continue" || !strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
		t.Errorf("ctx reviewer with dirty Go write = %+v, want continue + [VERIFY_STAMP]", dec)
	}

	// (d) Canceled ctx returns fail-open immediately without touching DB or writing stop-nudge.stamp.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	mock.mu.Lock()
	qBefore, eBefore := mock.queryCalls, mock.execCalls
	mock.mu.Unlock()
	if cont, reason := evaluateStopStamp(canceledCtx, deps, home, dir, HookInput{ConversationID: "conv-canceled"}); cont || reason != "" {
		t.Errorf("evaluateStopStamp(canceledCtx) = (%v, %q), want (false, \"\")", cont, reason)
	}
	if cont, reason := stopIntentEvaluateVerify(canceledCtx, deps, dir, "conv-canceled"); cont || reason != "" {
		t.Errorf("stopIntentEvaluateVerify(canceledCtx) = (%v, %q), want (false, \"\")", cont, reason)
	}
	if cont, reason := stopIntentEvaluateDrift(canceledCtx, deps, dir, "conv-canceled"); cont || reason != "" {
		t.Errorf("stopIntentEvaluateDrift(canceledCtx) = (%v, %q), want (false, \"\")", cont, reason)
	}
	if sessionTouchedDirtyGoWithDB(canceledCtx, deps, dir, "conv-canceled", []string{"main.go"}, db) {
		t.Errorf("sessionTouchedDirtyGoWithDB(canceledCtx) = true, want false")
	}
	if sessionWroteDirtyGoWithDB(canceledCtx, deps, dir, "conv-rev-wrote", []string{"main.go"}, db) {
		t.Errorf("sessionWroteDirtyGoWithDB(canceledCtx) = true, want false")
	}
	if markStopNudgeOnceWithDB(canceledCtx, deps, dir, "conv-canceled", "deadbeef", db) {
		t.Errorf("markStopNudgeOnceWithDB(canceledCtx) = true, want false")
	}
	mock.mu.Lock()
	qAfter, eAfter := mock.queryCalls, mock.execCalls
	mock.mu.Unlock()
	if qAfter != qBefore || eAfter != eBefore {
		t.Errorf("canceled ctx executed DB calls: queries %d->%d, execs %d->%d", qBefore, qAfter, eBefore, eAfter)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(stopNudgeStampRel))); !os.IsNotExist(err) {
		t.Errorf("canceled ctx wrote stop-nudge.stamp unexpectedly")
	}
}

func TestIsReadOnlyStopRole(t *testing.T) {
	t.Parallel()
	cases := []struct {
		role string
		want bool
	}{
		// Canonical exact matches and case/whitespace normalization.
		{"reviewer", true},
		{"security", true},
		{"explorer", true},
		{"research", true},
		{"judge", true},
		{"dreamer", true},
		{"verifier", true},
		{" Reviewer ", true},
		{"SECURITY", true},
		{"\tJudge\n", true},
		// Strictly numbered shard suffixes: -s<digits> and -<digits> (ASCII 0-9).
		{"reviewer-s1", true},
		{"reviewer-s02", true},
		{"reviewer-s123", true},
		{"REVIEWER-S3", true},
		{"security-0", true},
		{"security-2", true},
		{"security-42", true},
		{"explorer-s9", true},
		{"research-s0", true},
		{"judge-3", true},
		{"dreamer-1", true},
		{"verifier-2", true},
		// Rejected compound write roles, malformed suffixes, spaces, and non-ASCII digits.
		{"", false},
		{"   ", false},
		{"builder", false},
		{"worker", false},
		{"worker-1", false},
		{"main", false},
		{"verifier-fixer", false},
		{"research-builder", false},
		{"reviewer writer", false},
		{"security shard 2", false},
		{"reviewer-writer", false},
		{"judge-fixer", false},
		{"explorer-agent", false},
		{"reviewer-", false},
		{"reviewer-s", false},
		{"reviewer-ss1", false},
		{"reviewer-s-1", false},
		{"reviewer-+1", false},
		{"reviewer--1", false},
		{"reviewer-s1a", false},
		{"reviewer-1a", false},
		{"reviewer-1-fixer", false},
		{"reviewer-s1-fixer", false},
		{"reviewer- 1", false},
		{"reviewer -1", false},
		{"reviewer_1", false},
		{"reviewer1", false},
		{"my-reviewer", false},
		{"reviewer-shard1", false},
		{"reviewer-\u0661", false},
		{"reviewer-s\uff11", false},
		// Non-ASCII / Unicode confusables rejected before lowercasing.
		{"r\u0435viewer", false},
		{"\u0440esearch", false},
		{"s\u0435curity-1", false},
		{"judg\u0435", false},
		{"\u212a", false},
		{"reviewer-\u212a", false},
		{"ver\u212afier", false},
		{"\uff52\uff45\uff56\uff49\uff45\uff57\uff45\uff52", false},
		{"\uff32\uff25\uff36\uff29\uff25\uff37\uff25\uff32", false},
		{"reviewer-\uff531", false},
		{"\u00a0reviewer", false},
		{"reviewer\u00a0", false},
		{"\u2003security\u2003", false},
		{"reviewer\u3000", false},
		{"rev\u0130ewer", false},
		{"\u017fecurity", false},
	}
	for _, tc := range cases {
		if got := isReadOnlyStopRole(tc.role); got != tc.want {
			t.Errorf("isReadOnlyStopRole(%q) = %v, want %v", tc.role, got, tc.want)
		}
	}
}

func TestMarkSessionSentinelOnceCtxAndStopDedup(t *testing.T) {
	t.Parallel()
	mock := &stopStampMockDB{
		gens: map[string][2]int{
			"conv-gen2": {2, 4},
		},
	}
	db := newStopStampMockDB(t, mock)

	// First sighting marks; second sighting deduplicates; next generation re-arms.
	if marked, err := MarkSessionSentinelOnceCtx(context.Background(), db, "conv-a", 1, 2, "sent-1"); err != nil || !marked {
		t.Fatalf("first MarkSessionSentinelOnceCtx = (%v, %v), want (true, nil)", marked, err)
	}
	if marked, err := MarkSessionSentinelOnceCtx(context.Background(), db, "conv-a", 1, 3, "sent-1"); err != nil || marked {
		t.Fatalf("second MarkSessionSentinelOnceCtx = (%v, %v), want (false, nil)", marked, err)
	}
	if marked, err := MarkSessionSentinelOnceCtx(context.Background(), db, "conv-a", 2, 1, "sent-1"); err != nil || !marked {
		t.Fatalf("next-gen MarkSessionSentinelOnceCtx = (%v, %v), want (true, nil)", marked, err)
	}
	// Nil ctx normalizes cleanly; nil DB or empty args fail open on live ctx.
	if marked, err := MarkSessionSentinelOnceCtx(nil, db, "conv-nilctx", 0, 1, "sent-nil"); err != nil || !marked {
		t.Fatalf("nil-ctx MarkSessionSentinelOnceCtx = (%v, %v), want (true, nil)", marked, err)
	}
	for _, tc := range []struct {
		name     string
		db       *sql.DB
		convID   string
		sentinel string
	}{
		{"nil db", nil, "conv-a", "s"},
		{"empty convID", db, "", "s"},
		{"empty sentinel", db, "conv-a", ""},
	} {
		if marked, err := MarkSessionSentinelOnceCtx(context.Background(), tc.db, tc.convID, 0, 1, tc.sentinel); err != nil || !marked {
			t.Errorf("%s: MarkSessionSentinelOnceCtx = (%v, %v), want (true, nil)", tc.name, marked, err)
		}
	}
	// MarkSessionSentinelOnce delegates with context.Background().
	if !MarkSessionSentinelOnce(db, "conv-wrap", 0, 1, "sent-wrap") {
		t.Errorf("first MarkSessionSentinelOnce = false, want true")
	}
	if MarkSessionSentinelOnce(db, "conv-wrap", 0, 1, "sent-wrap") {
		t.Errorf("second MarkSessionSentinelOnce = true, want false")
	}

	// Pre-canceled and expired contexts short-circuit with zero DB calls.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	expiredCtx, expireCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expireCancel()
	mock.mu.Lock()
	qBefore, eBefore := mock.queryCalls, mock.execCalls
	mock.mu.Unlock()
	if marked, err := MarkSessionSentinelOnceCtx(canceledCtx, db, "conv-c", 0, 1, "sent-c"); marked || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled MarkSessionSentinelOnceCtx = (%v, %v), want (false, context.Canceled)", marked, err)
	}
	if marked, err := MarkSessionSentinelOnceCtx(canceledCtx, nil, "conv-c", 0, 1, "sent-c"); marked || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled nil-db MarkSessionSentinelOnceCtx = (%v, %v), want (false, context.Canceled)", marked, err)
	}
	if marked, err := MarkSessionSentinelOnceCtx(expiredCtx, db, "conv-e", 0, 1, "sent-e"); marked || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expired MarkSessionSentinelOnceCtx = (%v, %v), want (false, context.DeadlineExceeded)", marked, err)
	}
	mock.mu.Lock()
	qAfter, eAfter := mock.queryCalls, mock.execCalls
	mock.mu.Unlock()
	if qAfter != qBefore || eAfter != eBefore {
		t.Errorf("canceled/expired ctx touched DB: queries %d->%d, execs %d->%d", qBefore, qAfter, eBefore, eAfter)
	}

	// Single-fire Stop dedup uses CurrentGenerationCtx (both populated and missing session_meta rows).
	dir := t.TempDir()
	for _, convID := range []string{"conv-gen2", "conv-no-meta"} {
		if !markStopNudgeOnceWithDB(context.Background(), Deps{}, dir, convID, "0123456789abcdef9999", db) {
			t.Errorf("first markStopNudgeOnceWithDB(%s) = false, want true", convID)
		}
		if markStopNudgeOnceWithDB(context.Background(), Deps{}, dir, convID, "0123456789abcdef9999", db) {
			t.Errorf("second markStopNudgeOnceWithDB(%s) = true, want false", convID)
		}
	}
	mock.mu.Lock()
	hasGen2Key := mock.sentinels["conv-gen2|2|stop_verify:0123456789abcdef"]
	hasNoMetaKey := mock.sentinels["conv-no-meta|0|stop_verify:0123456789abcdef"]
	mock.mu.Unlock()
	if !hasGen2Key || !hasNoMetaKey {
		t.Errorf("stop sentinel keys missing: gen2=%v noMeta=%v", hasGen2Key, hasNoMetaKey)
	}

	// Post-ExecContext cancellation after a committed INSERT OR IGNORE still reports RowsAffected accurately.
	postCtx1, postCancel1 := context.WithCancel(context.Background())
	postMock := &stopStampMockDB{onExec: postCancel1}
	postDB := newStopStampMockDB(t, postMock)
	if marked, err := MarkSessionSentinelOnceCtx(postCtx1, postDB, "conv-post", 1, 1, "sent-post"); err != nil || !marked {
		t.Errorf("committed insert with post-Exec cancel = (%v, %v), want (true, nil)", marked, err)
	}
	postCtx2, postCancel2 := context.WithCancel(context.Background())
	postMock.mu.Lock()
	postMock.onExec = postCancel2
	postMock.mu.Unlock()
	if marked, err := MarkSessionSentinelOnceCtx(postCtx2, postDB, "conv-post", 1, 2, "sent-post"); err != nil || marked {
		t.Errorf("committed duplicate with post-Exec cancel = (%v, %v), want (false, nil)", marked, err)
	}

	// DB errors propagate from MarkSessionSentinelOnceCtx; on live ctx, Stop dedup logs redacted
	// telemetry to Deps.Stderr and falls back to .agents/scratch/stop-nudge.stamp so the first nudge
	// fires once and repeats dedup cleanly without polluting Stop JSON stdout.
	synthMarker := "gh" + "p_" + strings.Repeat("a", 36)
	longProse := strings.Repeat("raw-prose ", 30)
	qErrDir := t.TempDir()
	var qLog bytes.Buffer
	qDeps := Deps{Stderr: &qLog}
	errMock := &stopStampMockDB{queryErr: errors.New("db query boom " + synthMarker + "\n" + longProse)}
	errDB := newStopStampMockDB(t, errMock)
	if !markStopNudgeOnceWithDB(context.Background(), qDeps, qErrDir, "conv-qerr", "deadbeef", errDB) {
		t.Errorf("first query-error markStopNudgeOnceWithDB = false, want true (file-stamp fallback)")
	}
	if _, err := os.Stat(filepath.Join(qErrDir, filepath.FromSlash(stopNudgeStampRel))); err != nil {
		t.Errorf("query-error fallback did not write stop-nudge.stamp: %v", err)
	}
	if markStopNudgeOnceWithDB(context.Background(), qDeps, qErrDir, "conv-qerr", "deadbeef", errDB) {
		t.Errorf("second query-error markStopNudgeOnceWithDB = true, want false (file-stamp dedup)")
	}
	qTele := qLog.String()
	if !strings.Contains(qTele, "stop_nudge_db_fallback") || !strings.Contains(qTele, "stage=current_generation") || !strings.Contains(qTele, "fallback=file_stamp") {
		t.Errorf("query-error telemetry missing expected fields: %q", qTele)
	}
	if strings.Contains(qTele, synthMarker) {
		t.Errorf("query-error telemetry leaked redacted marker: %q", qTele)
	}
	if !strings.Contains(qTele, "[redacted by fyr]") {
		t.Errorf("query-error telemetry missing redaction placeholder: %q", qTele)
	}
	if strings.Contains(qTele, strings.Repeat("raw-prose ", 20)) {
		t.Errorf("query-error telemetry did not bound verbose error prose: %q", qTele)
	}
	if lines := strings.Split(strings.TrimSuffix(qTele, "\n"), "\n"); len(lines) != 2 {
		t.Errorf("query-error telemetry lines = %d, want 2 single-line entries: %q", len(lines), qTele)
	}

	eErrDir := t.TempDir()
	var eLog bytes.Buffer
	eDeps := Deps{Stderr: &eLog}
	execErrMock := &stopStampMockDB{execErr: errors.New("db exec boom \x1b[31m" + synthMarker)}
	execErrDB := newStopStampMockDB(t, execErrMock)
	if marked, err := MarkSessionSentinelOnceCtx(context.Background(), execErrDB, "conv-err", 0, 1, "s"); marked || err == nil {
		t.Errorf("exec-error MarkSessionSentinelOnceCtx = (%v, %v), want (false, err)", marked, err)
	}
	if !MarkSessionSentinelOnce(execErrDB, "conv-err", 0, 1, "s") {
		t.Errorf("exec-error legacy MarkSessionSentinelOnce = false, want true (fail-open)")
	}
	if !markStopNudgeOnceWithDB(context.Background(), eDeps, eErrDir, "conv-eerr", "deadbeef", execErrDB) {
		t.Errorf("first exec-error markStopNudgeOnceWithDB = false, want true (file-stamp fallback)")
	}
	if markStopNudgeOnceWithDB(context.Background(), eDeps, eErrDir, "conv-eerr", "deadbeef", execErrDB) {
		t.Errorf("second exec-error markStopNudgeOnceWithDB = true, want false (file-stamp dedup)")
	}
	if !markStopNudgeOnceWithDB(context.Background(), eDeps, eErrDir, "conv-eerr", "cafebabe", execErrDB) {
		t.Errorf("new-tree exec-error markStopNudgeOnceWithDB = false, want true")
	}
	eTele := eLog.String()
	if !strings.Contains(eTele, "stage=mark_sentinel") || strings.Contains(eTele, synthMarker) || strings.Contains(eTele, "\x1b") {
		t.Errorf("exec-error telemetry invalid/unredacted: %q", eTele)
	}

	// End-to-end handleStopHook keeps JSON stdout clean while falling back and deduplicating via stamp file.
	stopDir, stopDBFile := initDirtyGoRepoForStopTest(t)
	stopHome := t.TempDir()
	var stopLog bytes.Buffer
	stopErrMock := &stopStampMockDB{execErr: errors.New("sqlite locked " + synthMarker)}
	stopErrDB := newStopStampMockDB(t, stopErrMock)
	stopDeps := makeStopTestDeps(stopDir, stopDBFile, stopErrDB)
	stopDeps.Stderr = &stopLog
	d1 := runStopHookDecision(t, context.Background(), stopDeps, stopHome, stopDir, HookInput{ConversationID: "conv-stop-fb"})
	if d1.Decision != "continue" || !strings.Contains(d1.Reason, "[VERIFY_STAMP]") {
		t.Errorf("end-to-end DB-error 1st Stop = %+v, want continue + [VERIFY_STAMP]", d1)
	}
	d2 := runStopHookDecision(t, context.Background(), stopDeps, stopHome, stopDir, HookInput{ConversationID: "conv-stop-fb"})
	if d2.Decision != "allow" {
		t.Errorf("end-to-end DB-error 2nd Stop = %+v, want allow (file-stamp dedup)", d2)
	}
	if !strings.Contains(stopLog.String(), "stage=mark_sentinel") || strings.Contains(stopLog.String(), synthMarker) {
		t.Errorf("end-to-end DB-error telemetry invalid: %q", stopLog.String())
	}

	// Context canceled during DB error returns false immediately without telemetry or file I/O.
	cancelDir := t.TempDir()
	var cancelLog bytes.Buffer
	cancelDeps := Deps{Stderr: &cancelLog}
	midQCtx, midQCancel := context.WithCancel(context.Background())
	midQMock := &stopStampMockDB{queryErr: errors.New("driver query interrupted"), onQuery: midQCancel}
	midQDB := newStopStampMockDB(t, midQMock)
	if markStopNudgeOnceWithDB(midQCtx, cancelDeps, cancelDir, "conv-midq", "deadbeef", midQDB) {
		t.Errorf("mid-query canceled markStopNudgeOnceWithDB = true, want false")
	}
	midECtx, midECancel := context.WithCancel(context.Background())
	midEMock := &stopStampMockDB{execErr: errors.New("driver exec interrupted"), onExec: midECancel}
	midEDB := newStopStampMockDB(t, midEMock)
	if markStopNudgeOnceWithDB(midECtx, cancelDeps, cancelDir, "conv-mide", "deadbeef", midEDB) {
		t.Errorf("mid-exec canceled markStopNudgeOnceWithDB = true, want false")
	}
	if cancelLog.Len() != 0 {
		t.Errorf("canceled DB-error path emitted unexpected telemetry: %q", cancelLog.String())
	}
	if _, err := os.Stat(filepath.Join(cancelDir, filepath.FromSlash(stopNudgeStampRel))); !os.IsNotExist(err) {
		t.Errorf("canceled DB-error path wrote stop-nudge.stamp unexpectedly")
	}
}

func TestSessionWroteDirtyGoWithDBFailOpenAndNilCtx(t *testing.T) {
	t.Parallel()
	dir, _ := initDirtyGoRepoForStopTest(t)
	home := t.TempDir()

	// Intentional fail-open for canonical read-only roles when db == nil (PRD R3).
	if sessionWroteDirtyGoWithDB(context.Background(), Deps{}, dir, "conv-ro", []string{"main.go"}, nil) {
		t.Errorf("sessionWroteDirtyGoWithDB(db=nil) = true, want false (intentional fail-open)")
	}
	if sessionWroteDirtyGoWithDB(nil, Deps{}, dir, "conv-ro", []string{"main.go"}, nil) {
		t.Errorf("sessionWroteDirtyGoWithDB(nil ctx, db=nil) = true, want false")
	}
	// Contrast: write-capable / unknown roles remain fail-closed when db == nil.
	if !sessionTouchedDirtyGoWithDB(context.Background(), Deps{}, dir, "conv-w", []string{"main.go"}, nil) {
		t.Errorf("sessionTouchedDirtyGoWithDB(db=nil) = false, want true (fail-closed)")
	}
	if !sessionTouchedDirtyGoWithDB(nil, Deps{}, dir, "conv-w", []string{"main.go"}, nil) {
		t.Errorf("sessionTouchedDirtyGoWithDB(nil ctx, db=nil) = false, want true")
	}

	// Without a ledger DB: canonical numbered shard read-only role fails open; compound write role is nudged.
	roCtx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: "reviewer-s2", ParentConversationID: "parent-1"})
	if dec := runStopHookDecision(t, roCtx, Deps{}, home, dir, HookInput{ConversationID: "conv-nodb-ro"}); dec.Decision != "allow" {
		t.Errorf("reviewer-s2 with db=nil = %+v, want allow (intentional fail-open)", dec)
	}
	compoundCtx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: "verifier-fixer", ParentConversationID: "parent-1"})
	if dec := runStopHookDecision(t, compoundCtx, Deps{}, home, dir, HookInput{ConversationID: "conv-nodb-compound"}); dec.Decision != "continue" || !strings.Contains(dec.Reason, "[VERIFY_STAMP]") {
		t.Errorf("verifier-fixer with db=nil = %+v, want continue + [VERIFY_STAMP]", dec)
	}
	// Direct entry points accept nil ctx safely without panicking.
	if cont, reason := evaluateStopStamp(nil, Deps{}, home, dir, HookInput{ConversationID: "conv-nil-entry"}); !cont || !strings.Contains(reason, "[VERIFY_STAMP]") {
		t.Errorf("evaluateStopStamp(nil ctx) = (%v, %q), want (true, [VERIFY_STAMP])", cont, reason)
	}
}

func TestStopNudgeFallback(t *testing.T) {
	t.Parallel()
	synthMarker := "gh" + "p_" + strings.Repeat("a", 36)

	t.Run("deps_stderr_default", func(t *testing.T) {
		t.Parallel()
		if got := (Deps{}).stderr(); got != os.Stderr {
			t.Errorf("(Deps{}).stderr() = %v, want os.Stderr", got)
		}
		var buf bytes.Buffer
		if got := (Deps{Stderr: &buf}).stderr(); got != &buf {
			t.Errorf("(Deps{Stderr: &buf}).stderr() = %v, want &buf", got)
		}
	})

	t.Run("coexist", func(t *testing.T) {
		t.Parallel()
		dir, dbFile := initDirtyGoRepoForStopTest(t)
		writeLiveDriftStampForStopTest(t, dir)
		home := t.TempDir()
		var errLog bytes.Buffer
		errMock := &stopStampMockDB{execErr: errors.New("sqlite locked " + synthMarker)}
		errDB := newStopStampMockDB(t, errMock)
		deps := makeStopTestDeps(dir, dbFile, errDB)
		deps.Stderr = &errLog

		d1 := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-coexist"})
		if d1.Decision != "continue" || !strings.Contains(d1.Reason, "[VERIFY_STAMP]") {
			t.Fatalf("1st Stop = %+v, want continue + [VERIFY_STAMP]", d1)
		}
		d2 := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-coexist"})
		if d2.Decision != "continue" || !strings.Contains(d2.Reason, "[INTENT_DRIFT]") {
			t.Fatalf("2nd Stop = %+v, want continue + [INTENT_DRIFT]", d2)
		}
		d3 := runStopHookDecision(t, context.Background(), deps, home, dir, HookInput{ConversationID: "conv-coexist"})
		if d3.Decision != "allow" {
			t.Fatalf("3rd Stop = %+v, want allow (verify and intent must coexist without re-triggering)", d3)
		}
		if tele := errLog.String(); !strings.Contains(tele, "stop_nudge_db_fallback") || strings.Contains(tele, synthMarker) || !strings.Contains(tele, "[redacted by fyr]") {
			t.Errorf("coexist telemetry invalid: %q", tele)
		}

		// Direct sequence: verify -> intent -> verify -> intent.
		directDir := t.TempDir()
		directDeps := Deps{Stderr: &errLog}
		if !markStopNudgeOnceWithDB(context.Background(), directDeps, directDir, "conv-d", "aaaa1111", errDB) {
			t.Fatalf("verify 1st mark = false, want true")
		}
		if !markStopNudgeOnceWithDB(context.Background(), directDeps, directDir, "conv-d", "intent:aaaa1111", errDB) {
			t.Fatalf("intent 1st mark = false, want true")
		}
		if markStopNudgeOnceWithDB(context.Background(), directDeps, directDir, "conv-d", "aaaa1111", errDB) {
			t.Fatalf("verify 2nd mark after intent = true, want false")
		}
		if markStopNudgeOnceWithDB(context.Background(), directDeps, directDir, "conv-d", "intent:aaaa1111", errDB) {
			t.Fatalf("intent 2nd mark = true, want false")
		}
	})

	t.Run("bounded_cap", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		var errLog bytes.Buffer
		baseTime := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
		step := 0
		deps := Deps{
			Stderr: &errLog,
			Now: func() time.Time {
				step++
				return baseTime.Add(time.Duration(step) * time.Second)
			},
		}
		errDB := newStopStampMockDB(t, &stopStampMockDB{execErr: errors.New("db down")})

		for i := 1; i <= 10; i++ {
			key := fmt.Sprintf("tree-%02d", i)
			if !markStopNudgeOnceWithDB(context.Background(), deps, dir, "conv-cap", key, errDB) {
				t.Fatalf("mark %s = false, want true", key)
			}
		}
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(stopNudgeStampRel)))
		if err != nil {
			t.Fatalf("read stop-nudge.stamp: %v", err)
		}
		var doc stopNudgeDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal stop-nudge.stamp: %v", err)
		}
		if len(doc.Entries) != 8 {
			t.Fatalf("entries len = %d, want 8 (raw=%s)", len(doc.Entries), string(raw))
		}
		// Entries 3..10 must still deduplicate.
		for i := 3; i <= 10; i++ {
			key := fmt.Sprintf("tree-%02d", i)
			if markStopNudgeOnceWithDB(context.Background(), deps, dir, "conv-cap", key, errDB) {
				t.Errorf("retained key %s re-triggered, want dedup false", key)
			}
		}
		// Entry 1 was evicted so it can fire again.
		if !markStopNudgeOnceWithDB(context.Background(), deps, dir, "conv-cap", "tree-01", errDB) {
			t.Errorf("evicted oldest key tree-01 returned false, want true")
		}

		// Out-of-order timestamps on disk: oldest timestamp is evicted even if not at index 0.
		ooDir := t.TempDir()
		ooEntries := make([]stopNudgeEntry, 8)
		for i := 0; i < 8; i++ {
			ts := baseTime.Add(time.Duration(i+10) * time.Second)
			if i == 4 {
				ts = baseTime // oldest in the middle
			}
			ooEntries[i] = stopNudgeEntry{
				ConversationID: "conv-oo",
				Key:            fmt.Sprintf("k-%d", i),
				UpdatedAt:      ts.Format(time.RFC3339),
			}
		}
		ooRaw, err := json.Marshal(stopNudgeDoc{Entries: ooEntries})
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteScratchStampAtomic(filepath.Join(ooDir, filepath.FromSlash(stopNudgeStampRel)), append(ooRaw, '\n')); err != nil {
			t.Fatal(err)
		}
		if !markStopNudgeOnceWithDB(context.Background(), Deps{Now: func() time.Time { return baseTime.Add(time.Minute) }}, ooDir, "conv-oo", "k-new", nil) {
			t.Fatalf("out-of-order new mark = false, want true")
		}
		if markStopNudgeOnceWithDB(context.Background(), Deps{}, ooDir, "conv-oo", "k-0", nil) {
			t.Errorf("newer index-0 entry k-0 was evicted unexpectedly")
		}
		if !markStopNudgeOnceWithDB(context.Background(), Deps{}, ooDir, "conv-oo", "k-4", nil) {
			t.Errorf("oldest timestamp entry k-4 was not evicted")
		}

		// Equal timestamps (tight loop within same second): FIFO eviction drops oldest inserted.
		eqDir := t.TempDir()
		eqDeps := Deps{Now: func() time.Time { return baseTime }}
		for i := 1; i <= 9; i++ {
			if !markStopNudgeOnceWithDB(context.Background(), eqDeps, eqDir, "conv-eq", fmt.Sprintf("eq-%d", i), nil) {
				t.Fatalf("equal-ts mark eq-%d = false, want true", i)
			}
		}
		if markStopNudgeOnceWithDB(context.Background(), eqDeps, eqDir, "conv-eq", "eq-2", nil) {
			t.Errorf("equal-ts retained eq-2 re-triggered, want false")
		}
		if !markStopNudgeOnceWithDB(context.Background(), eqDeps, eqDir, "conv-eq", "eq-1", nil) {
			t.Errorf("equal-ts oldest eq-1 was not evicted, want true")
		}
	})

	t.Run("legacy", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		stampPath := filepath.Join(dir, filepath.FromSlash(stopNudgeStampRel))
		legacy := `{"conversationId":"conv-leg","treeSha256":"deadbeef99","updatedAt":"2026-12-01T00:00:00Z"}` + "\n"
		if err := WriteScratchStampAtomic(stampPath, []byte(legacy)); err != nil {
			t.Fatal(err)
		}
		if markStopNudgeOnceWithDB(context.Background(), Deps{}, dir, "conv-leg", "deadbeef99", nil) {
			t.Fatalf("legacy exact match returned true, want false")
		}
		if markStopNudgeOnceWithDB(context.Background(), Deps{}, dir, "conv-leg", "DEADBEEF99", nil) {
			t.Fatalf("legacy case-insensitive match returned true, want false")
		}
		if !markStopNudgeOnceWithDB(context.Background(), Deps{}, dir, "conv-leg", "intent:deadbeef99", nil) {
			t.Fatalf("new intent key alongside legacy returned false, want true")
		}
		if markStopNudgeOnceWithDB(context.Background(), Deps{}, dir, "conv-leg", "deadbeef99", nil) {
			t.Fatalf("legacy key lost after adding intent key, want false")
		}
	})

	t.Run("unwritable", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"sym", "dir"} {
			mode := mode
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				parent := filepath.Join(t.TempDir(), "s-"+synthMarker)
				if err := os.MkdirAll(filepath.Join(parent, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(parent, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(parent, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				stampPath := filepath.Join(parent, filepath.FromSlash(stopNudgeStampRel))
				if err := os.MkdirAll(filepath.Dir(stampPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if mode == "sym" {
					if err := os.Symlink(filepath.Join(parent, "elsewhere"), stampPath); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Mkdir(stampPath, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				var stderrBuf bytes.Buffer
				deps := Deps{Stderr: &stderrBuf}
				home := t.TempDir()
				dec := runStopHookDecision(t, context.Background(), deps, home, parent, HookInput{ConversationID: "conv-unwritable"})
				if dec.Decision != "allow" {
					t.Fatalf("unwritable (%s) Stop decision = %+v, want allow (fail open)", mode, dec)
				}
				// Repeat stop also fails open (no repeat continue loop) and keeps stdout pure JSON.
				dec2 := runStopHookDecision(t, context.Background(), deps, home, parent, HookInput{ConversationID: "conv-unwritable"})
				if dec2.Decision != "allow" {
					t.Fatalf("unwritable (%s) 2nd Stop decision = %+v, want allow", mode, dec2)
				}
				tele := stderrBuf.String()
				lines := strings.Split(strings.TrimSuffix(tele, "\n"), "\n")
				if len(lines) != 2 {
					t.Errorf("unwritable (%s) telemetry lines = %d, want 2 single-line entries: %q", mode, len(lines), tele)
				}
				markerPrefix := synthMarker[:8]
				for idx, line := range lines {
					if !strings.Contains(line, "stop_nudge_file_write_error") || !strings.Contains(line, "stage=write_stamp") || !strings.Contains(line, "action=fail_open") {
						t.Errorf("unwritable (%s) telemetry line %d missing fields: %q", mode, idx, line)
					}
					if strings.Contains(line, synthMarker) || strings.Contains(line, markerPrefix) {
						t.Errorf("unwritable (%s) telemetry line %d leaked secret marker: %q", mode, idx, line)
					}
				}

				// Sustained DB error + unwritable stamp (both verify and drift) logs both errors to Deps.Stderr and fails open.
				writeLiveDriftStampForStopTest(t, parent)
				dbFile := filepath.Join(parent, ".agents", "scratch", "search.db")
				if err := os.WriteFile(dbFile, []byte("mock-db"), 0o600); err != nil {
					t.Fatal(err)
				}
				var bothLog bytes.Buffer
				bothDB := newStopStampMockDB(t, &stopStampMockDB{execErr: errors.New("locked " + synthMarker)})
				bothDeps := makeStopTestDeps(parent, dbFile, bothDB)
				bothDeps.Stderr = &bothLog
				decBoth := runStopHookDecision(t, context.Background(), bothDeps, home, parent, HookInput{ConversationID: "conv-unwritable-db"})
				if decBoth.Decision != "allow" {
					t.Fatalf("unwritable+db (%s) Stop decision = %+v, want allow", mode, decBoth)
				}
				bothTele := bothLog.String()
				bothLines := strings.Split(strings.TrimSuffix(bothTele, "\n"), "\n")
				sawDBFallback, sawFileWrite := false, false
				for idx, line := range bothLines {
					if strings.Contains(line, synthMarker) || strings.Contains(line, markerPrefix) {
						t.Errorf("unwritable+db (%s) line %d leaked secret marker: %q", mode, idx, line)
					}
					if strings.Contains(line, "stop_nudge_db_fallback") {
						sawDBFallback = true
						if !strings.Contains(line, "[redacted by fyr]") {
							t.Errorf("unwritable+db (%s) db fallback line %d missing redaction placeholder: %q", mode, idx, line)
						}
					}
					if strings.Contains(line, "stop_nudge_file_write_error") {
						sawFileWrite = true
					}
				}
				if !sawDBFallback || !sawFileWrite {
					t.Errorf("unwritable+db (%s) telemetry missing fallback/write errors: %q", mode, bothTele)
				}
			})
		}
	})

	t.Run("telemetry_redaction_and_truncation", func(t *testing.T) {
		t.Parallel()
		markerPrefix := synthMarker[:8]
		var shortBuf, multiBuf, singleLongBuf bytes.Buffer
		logStopNudgeTelemetry(&shortBuf, "stop_nudge_file_write_error", "write_stamp", "action=fail_open", errors.New("open /x/s-"+synthMarker+"/stop-nudge.stamp: is a directory"))
		if out := shortBuf.String(); strings.Contains(out, synthMarker) || strings.Contains(out, markerPrefix) || !strings.Contains(out, "[redacted by fyr]") {
			t.Errorf("short controlled redaction failed: %q", out)
		}
		longDir := "/var/folders/ab/cd/T" + strings.Repeat("/sub-dir", 15)
		logStopNudgeTelemetry(&multiBuf, "stop_nudge_file_write_error", "write_stamp", "action=fail_open", errors.New("open "+longDir+"/stop-nudge.stamp: is a directory\ncontext "+synthMarker))
		multiOut := multiBuf.String()
		_, errField, hasErr := strings.Cut(strings.TrimSuffix(multiOut, "\n"), " err=")
		if strings.Contains(multiOut, synthMarker) || strings.Contains(multiOut, markerPrefix) || !hasErr || !strings.HasSuffix(errField, `..."`) || len(errField)-2 > maxStopNudgeErrBytes {
			t.Errorf("long multiline truncation/redaction failed: errField=%q full=%q", errField, multiOut)
		}
		logStopNudgeTelemetry(&singleLongBuf, "stop_nudge_file_write_error", "write_stamp", "action=fail_open", errors.New("open "+longDir+"/s-"+synthMarker+"/stop-nudge.stamp: is a directory"))
		if out := singleLongBuf.String(); strings.Contains(out, synthMarker) || strings.Contains(out, markerPrefix) || !strings.Contains(out, "[redacted by fyr]") {
			t.Errorf("long single-line redaction failed: %q", out)
		}
	})
}

func TestIsReadOnlyStopRoleNonASCIIZeroAlloc(t *testing.T) {
	inputs := []string{
		"r\u0435viewer",
		"reviewer-\u212a",
		"\uff52\uff45\uff56\uff49\uff45\uff57\uff45\uff52",
		"\u00a0reviewer",
		"rev\u0130ewer",
	}
	for _, in := range inputs {
		allocs := testing.AllocsPerRun(100, func() {
			if isReadOnlyStopRole(in) {
				t.Errorf("isReadOnlyStopRole(%q) = true, want false", in)
			}
		})
		if allocs != 0 {
			t.Errorf("isReadOnlyStopRole(%q) allocated %.0f times, want 0", in, allocs)
		}
	}
}

func TestMarkStopNudgeInFileCapsTotalStampBytes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	step := 0
	deps := Deps{Now: func() time.Time {
		step++
		return base.Add(time.Duration(step) * time.Second)
	}}
	for i := 0; i < 8; i++ {
		longConv := fmt.Sprintf("conv-%d-%s", i, strings.Repeat("x", 700))
		if !markStopNudgeInFile(context.Background(), deps, root, longConv, fmt.Sprintf("sha-%d", i)) {
			t.Fatalf("entry %d should record on first mark", i)
		}
	}
	stampPath := filepath.Join(root, filepath.FromSlash(stopNudgeStampRel))
	fi, err := os.Lstat(stampPath)
	if err != nil {
		t.Fatalf("lstat stamp: %v", err)
	}
	if fi.Size() > maxVerifyStampBytes {
		t.Fatalf("stamp size = %d, want <= %d", fi.Size(), maxVerifyStampBytes)
	}
	newestConv := fmt.Sprintf("conv-7-%s", strings.Repeat("x", 700))
	if markStopNudgeInFile(context.Background(), deps, root, newestConv, "sha-7") {
		t.Fatalf("newest entry should still be deduplicated after byte-cap trim")
	}
	var errBuf bytes.Buffer
	deps.Stderr = &errBuf
	if markStopNudgeInFile(context.Background(), deps, root, strings.Repeat("z", maxVerifyStampBytes+100), "sha-oversize") {
		t.Fatalf("single entry exceeding maxVerifyStampBytes should fail open (return false)")
	}
	if !strings.Contains(errBuf.String(), "stop_nudge_file_write_error") {
		t.Fatalf("oversized single entry should log telemetry, got %q", errBuf.String())
	}
}

func TestSessionStartPartialScaffoldAdvisory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	nowFn := func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }

	runStart := func(repoDir string) string {
		t.Helper()
		var buf bytes.Buffer
		if err := HandleSessionStart(context.Background(), Deps{}, Options{Home: home, NowFunc: nowFn}, repoDir, HookInput{}, &buf); err != nil {
			t.Fatalf("HandleSessionStart(%s): %v", repoDir, err)
		}
		var out PreInvocationOutput
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		if len(out.InjectSteps) == 0 || out.InjectSteps[0].SystemMessage == nil {
			return ""
		}
		return out.InjectSteps[0].SystemMessage.SystemMessage
	}

	writeFiles := func(repoDir string, names ...string) {
		t.Helper()
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(repoDir, name), []byte("# "+name+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 1. Missing AGENTS.md (.agents/scratch/ + PRD.md only): emits advisory for the remaining 8 items (no PRD.md, no LOG.md).
	missingAgents := makePhase1GitRepo(t)
	if err := os.MkdirAll(filepath.Join(missingAgents, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(missingAgents, "PRD.md")
	msgMissingAgents := runStart(missingAgents)
	wantMissingAgents := "partial-scaffold: missing mandatory docs (README.md, AGENTS.md, SDD.md, TDD.md, TODO.md, ROADMAP.md, DREAM.md, docs/) — run /fyr-init-project"
	if !strings.Contains(msgMissingAgents, "Scaffold:") || !strings.Contains(msgMissingAgents, wantMissingAgents) {
		t.Errorf("missing-AGENTS SessionStart want %q:\n%s", wantMissingAgents, msgMissingAgents)
	}
	for _, line := range strings.Split(msgMissingAgents, "\n") {
		if strings.Contains(line, "partial-scaffold:") && (strings.Contains(line, "PRD.md") || strings.Contains(line, "LOG.md")) {
			t.Errorf("partial-scaffold line unexpectedly listed PRD.md or LOG.md: %q", line)
		}
	}

	// 2. Present AGENTS.md but missing ROADMAP.md, DREAM.md, and docs/: still emits advisory naming those three.
	partialWithAgents := makePhase1GitRepo(t)
	if err := os.MkdirAll(filepath.Join(partialWithAgents, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(partialWithAgents, "README.md", "AGENTS.md", "PRD.md", "SDD.md", "TDD.md", "TODO.md")
	msgWithAgents := runStart(partialWithAgents)
	wantWithAgents := "partial-scaffold: missing mandatory docs (ROADMAP.md, DREAM.md, docs/) — run /fyr-init-project"
	if !strings.Contains(msgWithAgents, "Scaffold:") || !strings.Contains(msgWithAgents, wantWithAgents) {
		t.Errorf("present-AGENTS partial scaffold SessionStart want %q:\n%s", wantWithAgents, msgWithAgents)
	}

	// 3. Full 9-item scaffold (.agents/ + 8 mandatory files + docs/): omits partial-scaffold advisory.
	full := makePhase1GitRepo(t)
	if err := os.MkdirAll(filepath.Join(full, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(full, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(full, trail.MandatoryScaffoldFiles...)
	if msgFull := runStart(full); strings.Contains(msgFull, "partial-scaffold:") {
		t.Errorf("full 9-item scaffold repo emitted partial-scaffold advisory:\n%s", msgFull)
	}

	// 4. Completely unscaffolded (no .agents/): omits partial-scaffold advisory.
	unscaf := makePhase1GitRepo(t)
	if msgUnscaf := runStart(unscaf); strings.Contains(msgUnscaf, "partial-scaffold:") {
		t.Errorf("unscaffolded repo emitted partial-scaffold advisory:\n%s", msgUnscaf)
	}
}

func TestSessionStartGCAndTrim(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := makePhase1GitRepo(t)
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	if got := extractSessionGC(nil, Deps{}, Options{Home: home}, repo, fixedNow); got != "" {
		t.Fatalf("nil callback returned %q, want empty", got)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledCalls := 0
	if got := extractSessionGC(canceledCtx, Deps{}, Options{
		Home: home,
		SessionStartGC: func(context.Context, string, string, time.Time) string {
			canceledCalls++
			return "should not run"
		},
	}, repo, fixedNow); got != "" || canceledCalls != 0 {
		t.Fatalf("canceled ctx got=%q calls=%d, want empty and 0", got, canceledCalls)
	}

	var gotHome, gotRoot string
	var gotNow time.Time
	sanitized := extractSessionGC(nil, Deps{}, Options{
		Home: home,
		SessionStartGC: func(ctx context.Context, h, r string, now time.Time) string {
			gotHome, gotRoot, gotNow = h, r, now
			return "gc:\x1b[31m  2 expired\n\t" + strings.Repeat("x", 200)
		},
	}, repo, fixedNow)
	if gotHome != home || gotRoot != repo || !gotNow.Equal(fixedNow) {
		t.Fatalf("callback args = (%q, %q, %v), want (%q, %q, %v)", gotHome, gotRoot, gotNow, home, repo, fixedNow)
	}
	if len(sanitized) > 160 || !utf8.ValidString(sanitized) || strings.ContainsAny(sanitized, "\n\t\x1b") {
		t.Fatalf("extractSessionGC sanitized = %q (len=%d)", sanitized, len(sanitized))
	}

	var buf bytes.Buffer
	err := HandleSessionStart(context.Background(), Deps{}, Options{
		Home:    home,
		NowFunc: func() time.Time { return fixedNow },
		SessionStartGC: func(_ context.Context, _, _ string, _ time.Time) string {
			return "4 entries swept"
		},
	}, repo, HookInput{}, &buf)
	if err != nil {
		t.Fatalf("HandleSessionStart: %v", err)
	}
	var out PreInvocationOutput
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil || len(out.InjectSteps) != 1 || out.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("unexpected HandleSessionStart output: %+v (%v)", out, err)
	}
	if msg := out.InjectSteps[0].SystemMessage.SystemMessage; !strings.Contains(msg, "GC:        4 entries swept") {
		t.Fatalf("capsule missing GC line:\n%s", msg)
	}

	// Trimming keeps capsule <= SessionStartMaxBytes and clears cap.GC when tight.
	cap := telemetry.SessionStartCapsule{
		Surface: "SESSION_START",
		Date:    "2026-12-15",
		Plan:    strings.Repeat("P", 70),
		Now:     []string{strings.Repeat("N", 1200)},
		GC:      strings.Repeat("G", 150),
		Status:  telemetry.SessionGitSummary{Branch: "main"},
	}
	fitted := FitSessionStartCapsule(&cap, SessionStartMaxBytes)
	if len(fitted) > SessionStartMaxBytes || !utf8.ValidString(fitted) {
		t.Fatalf("FitSessionStartCapsule exceeded cap: len=%d", len(fitted))
	}
	tightCap := telemetry.SessionStartCapsule{
		Surface: "SESSION_START",
		Date:    "2026-12-15",
		GC:      strings.Repeat("G", 140),
		Status:  telemetry.SessionGitSummary{Branch: "main"},
	}
	tight := FitSessionStartCapsule(&tightCap, 160)
	if len(tight) > 160 || tightCap.GC != "" {
		t.Fatalf("FitSessionStartCapsule did not drop GC when tight: len=%d gc=%q", len(tight), tightCap.GC)
	}
}

func TestCompassIsSubagentCtxNilContextAndTurn0AutoContinue(t *testing.T) {
	t.Parallel()
	mock := &stopStampMockDB{
		roles: map[string]string{
			"conv-builder": "builder",
			"conv-main":    "main",
		},
	}
	db := newStopStampMockDB(t, mock)

	// 1. compassIsSubagentCtx tolerates nil ctx without panicking and still checks persisted agent_role.
	if compassIsSubagentCtx(nil, nil, "conv-builder") {
		t.Fatal("compassIsSubagentCtx(nil, nil, ...) = true, want false")
	}
	if !compassIsSubagentCtx(nil, db, "conv-builder") {
		t.Fatal("compassIsSubagentCtx(nil, db, conv-builder) = false, want true")
	}
	if compassIsSubagentCtx(nil, db, "conv-main") {
		t.Fatal("compassIsSubagentCtx(nil, db, conv-main) = true, want false")
	}
	if compassIsSubagentCtx(nil, db, "conv-unknown") {
		t.Fatal("compassIsSubagentCtx(nil, db, conv-unknown) = true, want false")
	}

	// 2. Turn-0 buildParallelTurnSections suppresses auto-continue cue for parentless non-audit subagents
	// (via ctx AgentName or persisted session_meta.agent_role) while keeping it for main sessions.
	home := t.TempDir()
	root := t.TempDir()
	if err := conversations.SaveContinuationConfig(home, conversations.ContinuationConfig{
		Enabled:         true,
		MaxHops:         4,
		OnPreCompact:    true,
		OnPhaseBoundary: true,
		ModelPolicy:     "inherit",
	}); err != nil {
		t.Fatalf("SaveContinuationConfig: %v", err)
	}
	const kneeModel = "gemini-4-neon-high"
	sc := &Scope{St: &Store{SQLDB: db}, Projects: []string{root}}
	o := Options{Home: home}

	cases := []struct {
		name     string
		ctx      context.Context
		convID   string
		wantAuto bool
	}{
		{"main_session", context.Background(), "conv-main", true},
		{"subagent_via_ctx_name", withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: "builder"}), "conv-unknown", false},
		{"subagent_via_persisted_role", context.Background(), "conv-builder", false},
		{"subagent_via_persisted_role_nil_ctx", nil, "conv-builder", false},
	}
	est := 305 * 1000
	for i, tc := range cases {
		st := readledger.SessionState{ConversationID: tc.convID, GenerationID: i + 1, TurnCount: 1, EstTokens: est}
		sections, meta := buildParallelTurnSections(tc.ctx, o, sc, root, HookInput{ConversationID: tc.convID, ModelName: kneeModel}, st, kneeModel, "", false)
		if meta.ContextKneeWarning == "" || len(sections) == 0 {
			t.Fatalf("%s: expected ContextKneeWarning section, got meta=%+v sections=%v", tc.name, meta, sections)
		}
		gotAuto := strings.Contains(sections[0], "auto-spawn enabled")
		if gotAuto != tc.wantAuto {
			t.Errorf("%s: auto-spawn enabled=%v, want %v; section=%q", tc.name, gotAuto, tc.wantAuto, sections[0])
		}
	}
}

func TestHookBoundedSQLiteLockDegradation(t *testing.T) {
	t.Parallel()
	root := makePhase1GitRepo(t)
	home := t.TempDir()
	deps := Deps{
		OpenLedgerStore: func(string) (*Store, string, error) {
			return nil, "", errors.New("search: index busy (another fyr is indexing); retry, or use grep")
		},
	}
	var out bytes.Buffer
	err := handlePreInvocation(context.Background(), deps, Options{
		Home: home,
		BrainTurnContextCtx: func(ctx context.Context, d, h, prompt string, files []string) vet.TurnBrainContext {
			return vet.TurnBrainContext{
				ADRs: []vet.MatchedRecord{{ID: "ADR-030", Kind: "adr", Status: "accepted", Title: "Bounded hook SQLite lock waits"}},
			}
		},
	}, root, HookInput{
		ConversationID: "conv-hooks-busy",
		InvocationNum:  0,
		LastUserInput:  "Inspect hook lock handling in hook_pre_invocation_fast.go",
	}, &out)
	if err != nil {
		t.Fatalf("handlePreInvocation busy err = %v", err)
	}
	if strings.Contains(out.String(), "STORE_DEGRADED") {
		t.Fatalf("busy OpenLedgerStore should degrade to read-only enrichment, not STORE_DEGRADED: %s", out.String())
	}
	if !strings.Contains(out.String(), "ADR-030") {
		t.Fatalf("busy OpenLedgerStore missing read-only ADR-030 enrichment: %s", out.String())
	}

	t.Run("run_hook_with_deadline_closes_busy_ro_store", func(t *testing.T) {
		t.Parallel()
		var roClosed atomic.Int32
		roDB, _ := newHookSQLRecorderDB(t)
		roSt := &Store{
			SQLDB: roDB,
			Path:  filepath.Join(root, ".agents", "scratch", "search.db"),
			CloseFn: func() error {
				roClosed.Add(1)
				return nil
			},
		}
		d2 := Deps{
			ProjectDB: func(string) string { return roSt.Path },
			OpenLedgerStore: func(string) (*Store, string, error) {
				return nil, "", errors.New("search: index busy (another fyr is indexing); retry, or use grep")
			},
			OpenSliceReadOnlyStore: func(string) *Store { return roSt },
		}
		payload, err := json.Marshal(HookInput{
			ConversationID: "conv-hooks-busy-deadline",
			InvocationNum:  0,
			LastUserInput:  "Inspect hook lock handling in hook_pre_invocation_fast.go",
			WorkspacePaths: []string{root},
		})
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err = runHookWithDeadline(d2, Options{
			Home:         home,
			Dir:          root,
			HookDeadline: 2 * time.Second,
			BrainTurnContextCtx: func(ctx context.Context, d, h, prompt string, files []string) vet.TurnBrainContext {
				return vet.TurnBrainContext{
					ADRs: []vet.MatchedRecord{{ID: "ADR-030", Kind: "adr", Status: "accepted", Title: "Bounded hook SQLite lock waits"}},
				}
			},
		}, "pre-invocation", bytes.NewReader(payload), &buf)
		if err != nil {
			t.Fatalf("runHookWithDeadline busy RO err = %v", err)
		}
		if got := roClosed.Load(); got != 1 {
			t.Fatalf("busy read-only store CloseFn calls = %d, want 1 (store leaked under runHookWithDeadline)", got)
		}
		if strings.Contains(buf.String(), "STORE_DEGRADED") {
			t.Fatalf("busy RO fallback emitted STORE_DEGRADED: %s", buf.String())
		}
		if !strings.Contains(buf.String(), "ADR-030") {
			t.Fatalf("busy RO fallback missing ADR-030 enrichment: %s", buf.String())
		}
	})

	t.Run("run_hook_with_deadline_timeout_never_reuses_busy_ro_store_and_closes_it", func(t *testing.T) {
		t.Parallel()
		var roOpened atomic.Bool
		closedCh := make(chan struct{}, 2)
		roDB, rec := newHookSQLRecorderDB(t)
		roSt := &Store{
			SQLDB: roDB,
			Path:  filepath.Join(root, ".agents", "scratch", "search.db"),
			CloseFn: func() error {
				closedCh <- struct{}{}
				return nil
			},
		}
		d2 := Deps{
			GuardProject: func(string) error { return nil },
			ProjectDB:    func(string) string { return roSt.Path },
			OpenLedgerStore: func(string) (*Store, string, error) {
				return nil, "", errors.New("search: index busy (another fyr is indexing); retry, or use grep")
			},
			OpenSliceReadOnlyStore: func(string) *Store {
				roOpened.Store(true)
				return roSt
			},
			ProtoFields: func([]byte) []telemetry.ProtoField {
				return nil
			},
		}
		// Block on the first SQL query against roSt until ctx.Done() triggers handleHookTimeout.
		blockConn := &blockingHookSQLRecorder{inner: rec}
		blockDB := sql.OpenDB(blockConn)
		t.Cleanup(func() { _ = blockDB.Close() })
		roSt.SQLDB = blockDB

		payload, err := json.Marshal(HookInput{
			ConversationID: "conv-hooks-busy-timeout",
			InvocationNum:  0,
			LastUserInput:  "Inspect hook lock handling in hook_pre_invocation_fast.go",
			WorkspacePaths: []string{root},
		})
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err = runHookWithDeadline(d2, Options{
			Home:         home,
			Dir:          root,
			HookDeadline: 300 * time.Millisecond,
		}, "pre-invocation", bytes.NewReader(payload), &buf)
		if err != nil {
			t.Fatalf("runHookWithDeadline busy RO timeout err = %v", err)
		}
		if !roOpened.Load() {
			t.Fatalf("busy RO store was never opened before HookDeadline expired")
		}
		select {
		case <-closedCh:
		case <-time.After(5 * time.Second):
			t.Fatalf("busy RO store was not closed after timed-out worker unwound")
		}
		rec.mu.Lock()
		execCount := len(rec.sentinelConvs) + len(rec.vetHistoryConvs) + len(rec.reprimeConvs)
		rec.mu.Unlock()
		if execCount != 0 {
			t.Fatalf("timeout recorder executed %d writes against read-only fallback store, want 0", execCount)
		}
	})
}

type blockingHookSQLRecorder struct{ inner *hookSQLRecorder }

func (b *blockingHookSQLRecorder) Connect(context.Context) (driver.Conn, error) { return b, nil }
func (b *blockingHookSQLRecorder) Driver() driver.Driver                        { return nil }
func (b *blockingHookSQLRecorder) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (b *blockingHookSQLRecorder) Close() error              { return nil }
func (b *blockingHookSQLRecorder) Begin() (driver.Tx, error) { return nil, errors.New("unused") }
func (b *blockingHookSQLRecorder) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (b *blockingHookSQLRecorder) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return b.inner.ExecContext(ctx, query, args)
}

func TestSessionStartIndexSpawn(t *testing.T) {
	t.Parallel()
	root := makePhase1GitRepo(t)
	home := t.TempDir()
	now := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)

	var calls int
	var gotHome, gotRoot string
	var gotNow time.Time
	var out bytes.Buffer
	start := time.Now()
	err := HandleSessionStart(context.Background(), Deps{}, Options{
		Home:    home,
		NowFunc: func() time.Time { return now },
		SessionStartIndex: func(_ context.Context, h, r string, ts time.Time) {
			calls++
			gotHome, gotRoot, gotNow = h, r, ts
		},
	}, root, HookInput{ConversationID: "conv-ss-idx"}, &out)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("HandleSessionStart: %v", err)
	}
	if calls != 1 || gotHome != home || gotRoot != root || !gotNow.Equal(now) {
		t.Fatalf("SessionStartIndex = (calls=%d home=%q root=%q now=%v), want (1, %q, %q, %v)", calls, gotHome, gotRoot, gotNow, home, root, now)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("HandleSessionStart took %v, want fast non-blocking hook", elapsed)
	}

	// Global no-hooks suppresses SessionStartIndex.
	noHooksPath := filepath.Join(home, harness.StateDir, "no-hooks")
	if err := os.MkdirAll(filepath.Dir(noHooksPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noHooksPath, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls = 0
	out.Reset()
	if err := HandleSessionStart(context.Background(), Deps{}, Options{
		Home: home,
		SessionStartIndex: func(context.Context, string, string, time.Time) {
			calls++
		},
	}, root, HookInput{ConversationID: "conv-ss-disabled"}, &out); err != nil {
		t.Fatalf("HandleSessionStart(no-hooks): %v", err)
	}
	if calls != 0 {
		t.Fatalf("SessionStartIndex called %d times under global no-hooks, want 0", calls)
	}
}

func TestStopIndexSpawn(t *testing.T) {
	t.Parallel()
	dir, dbFile := initDirtyGoRepoForStopTest(t)
	home := t.TempDir()
	now := time.Date(2026, 12, 21, 2, 10, 0, 0, time.UTC)

	mock := &stopStampMockDB{
		readRows: map[string][][3]any{
			"default":          {{filepath.Join(dir, "docs", "api.md"), int64(-1), ""}},
			"conv-write-go":    {{filepath.Join(dir, "main.go"), int64(-1), ""}},
			"conv-write-nongo": {{filepath.Join(dir, "docs", "api.md"), int64(-1), ""}},
			"conv-write-pend":  {{filepath.Join(dir, "openapi.yaml"), int64(readledger.PendingLine), ""}},
			"conv-read-only":   {{filepath.Join(dir, "main.go"), int64(1), "abc123"}},
		},
	}
	db := newStopStampMockDB(t, mock)
	deps := Deps{
		ProjectDB: func(string) string { return dbFile },
		OpenLedgerStore: func(string) (*Store, string, error) {
			return &Store{SQLDB: db, CloseFn: func() error { return nil }}, dir, nil
		},
		RelPathInRepo: func(root, p string) string {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return ""
			}
			return filepath.ToSlash(rel)
		},
	}

	cases := []struct {
		name      string
		in        HookInput
		wantCalls int
	}{
		{"empty_conv_id_uses_default", HookInput{ConversationID: ""}, 1},
		{"go_write_spawns", HookInput{ConversationID: "conv-write-go"}, 1},
		{"non_go_write_spawns", HookInput{ConversationID: "conv-write-nongo"}, 1},
		{"pending_non_go_write_spawns", HookInput{ConversationID: "conv-write-pend"}, 1},
		{"read_only_skips", HookInput{ConversationID: "conv-read-only"}, 0},
		{"continuation_skips", HookInput{ConversationID: "conv-write-nongo", ContinuationActive: true}, 0},
		{"execution_num_skips", HookInput{ConversationID: "conv-write-nongo", ExecutionNum: 1}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			var gotHome, gotRoot string
			var out bytes.Buffer
			err := handleStopHook(context.Background(), deps, Options{
				Home:    home,
				NowFunc: func() time.Time { return now },
				StopIndex: func(_ context.Context, h, r string, _ time.Time) {
					calls++
					gotHome, gotRoot = h, r
				},
			}, dir, tc.in, &out)
			if err != nil {
				t.Fatalf("handleStopHook: %v", err)
			}
			if calls != tc.wantCalls {
				t.Fatalf("StopIndex calls = %d, want %d", calls, tc.wantCalls)
			}
			if tc.wantCalls > 0 && (gotHome != home || gotRoot != dir) {
				t.Fatalf("StopIndex args = (%q, %q), want (%q, %q)", gotHome, gotRoot, home, dir)
			}
		})
	}

	t.Run("global_no_hooks_skips", func(t *testing.T) {
		h := t.TempDir()
		p := filepath.Join(h, harness.StateDir, "no-hooks")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var calls int
		var out bytes.Buffer
		if err := handleStopHook(context.Background(), deps, Options{
			Home:      h,
			StopIndex: func(context.Context, string, string, time.Time) { calls++ },
		}, dir, HookInput{ConversationID: "conv-write-nongo"}, &out); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Fatalf("global no-hooks spawned %d times, want 0", calls)
		}
	})

	t.Run("project_no_hooks_and_symlink_scratch_skip", func(t *testing.T) {
		d2, db2 := initDirtyGoRepoForStopTest(t)
		deps2 := deps
		deps2.ProjectDB = func(string) string { return db2 }
		deps2.OpenLedgerStore = func(string) (*Store, string, error) {
			return &Store{SQLDB: db, CloseFn: func() error { return nil }}, d2, nil
		}
		noHooks := filepath.Join(d2, ".agents", "scratch", "no-hooks")
		if err := os.WriteFile(noHooks, []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var calls int
		var out bytes.Buffer
		if err := handleStopHook(context.Background(), deps2, Options{
			Home:      home,
			StopIndex: func(context.Context, string, string, time.Time) { calls++ },
		}, d2, HookInput{ConversationID: "conv-write-nongo"}, &out); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Fatalf("project no-hooks spawned %d times, want 0", calls)
		}

		// Symlinked .agents/scratch must refuse without spawning.
		d3 := makePhase1GitRepo(t)
		if err := os.MkdirAll(filepath.Join(d3, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(d3, ".agents", "scratch")); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := handleStopHook(context.Background(), deps2, Options{
			Home:      home,
			StopIndex: func(context.Context, string, string, time.Time) { calls++ },
		}, d3, HookInput{ConversationID: "conv-write-nongo"}, &out); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Fatalf("symlinked scratch spawned %d times, want 0", calls)
		}
	})
}
