package auto

import (
	"strings"
	"testing"
)

func TestSessionDigestResolveStepRoleSkipsGenericThoughtAndSystem(t *testing.T) {
	t.Parallel()
	lines := []string{
		`{"type":"GENERIC","role":"thought","content":"decision: internal thought leak"}`,
		`{"type":"GENERIC","role":"thinking","content":"error: internal thinking leak"}`,
		`{"type":"GENERIC","role":"system","content":"decision: system prompt leak error: sys-role"}`,
		`{"type":"GENERIC","source":"SYSTEM","content":"decision: system source leak error: sys-source"}`,
		`{"role":"system","content":"error: bare system role leak"}`,
		`{"source":"SYSTEM","content":"decision: bare system source leak"}`,
		`{"type":"GENERIC","role":"user","content":"Implement feature X"}`,
		`{"type":"GENERIC","role":"assistant","content":"Implemented feature X cleanly"}`,
		`{"type":"GENERIC","role":"system","content":"trailing system prompt leak"}`,
	}
	d := buildSessionDigest("sess-role-filter", "antigravity sess-role-filter", strings.Join(lines, "\n"))
	joined := strings.Join([]string{d.Request, d.Outcome, strings.Join(d.Errors, " "), strings.Join(d.Decisions, " ")}, "\n")
	for _, leak := range []string{
		"internal thought leak",
		"internal thinking leak",
		"system prompt leak",
		"system source leak",
		"bare system role leak",
		"bare system source leak",
		"trailing system prompt leak",
	} {
		if strings.Contains(joined, leak) {
			t.Errorf("digest leaked skipped/thinking/system step %q:\n%+v", leak, d)
		}
	}
	if !strings.Contains(d.Request, "Implement feature X") {
		t.Errorf("Request = %q, want user request preserved", d.Request)
	}
	if !strings.Contains(d.Outcome, "Implemented feature X cleanly") {
		t.Errorf("Outcome = %q, want assistant outcome preserved", d.Outcome)
	}

	// Isolated system-only transcript must not populate Request, Outcome, Errors, or Decisions.
	sysOnly := buildSessionDigest("sess-sys-only", "antigravity sess-sys-only", `{"type":"GENERIC","role":"system","content":"decision: isolated system error: must skip"}`)
	if sysOnly.Request != "" || sysOnly.Outcome != "" || len(sysOnly.Errors) != 0 || len(sysOnly.Decisions) != 0 {
		t.Errorf("isolated system step leaked into digest: %+v", sysOnly)
	}
}

func TestSessionDigestGenericAssistantAndModelSurvivePriorReadFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		callRole  string
		replyLine string
		wantOut   string
	}{
		{
			name:      "generic_role_assistant_after_planner_read_file",
			callRole:  `"type":"PLANNER_RESPONSE"`,
			replyLine: `{"type":"GENERIC","role":"assistant","content":"Completed generic assistant reply"}`,
			wantOut:   "Completed generic assistant reply",
		},
		{
			name:      "generic_source_model_after_model_read_file",
			callRole:  `"source":"model"`,
			replyLine: `{"type":"GENERIC","source":"MODEL","content":"Completed model source reply"}`,
			wantOut:   "Completed model source reply",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lines := []string{
				`{"type":"USER_INPUT","content":"Inspect and report"}`,
				`{` + tc.callRole + `,"tool_calls":[{"name":"read_file","args":{"Path":"a.go"}}]}`,
				tc.replyLine,
				`{"type":"GENERIC","source":"MODEL","tool":"read_file","content":"Showing lines 1-5 of 5"}`,
				`{"type":"tool","source":"MODEL","content":"trailing tool output should not replace outcome"}`,
			}
			d := buildSessionDigest("sess-"+tc.name, "antigravity sess-"+tc.name, strings.Join(lines, "\n"))
			if !strings.Contains(d.Outcome, tc.wantOut) {
				t.Errorf("Outcome = %q, want %q preserved after read_file and trailing tool step", d.Outcome, tc.wantOut)
			}
			if strings.Contains(d.Outcome, "trailing tool output") {
				t.Errorf("trailing tool output overwrote assistant Outcome: %q", d.Outcome)
			}
		})
	}

	// Tool-bearing GENERIC read_file result must still be skipped when preceded by a model read_file call.
	modelPending := strings.Join([]string{
		`{"type":"USER_INPUT","content":"Read file"}`,
		`{"source":"model","tool_calls":[{"name":"read_file","args":{"Path":"b.go"}}]}`,
		`{"type":"GENERIC","content":"secret file body from read_file"}`,
	}, "\n")
	d := buildSessionDigest("sess-model-pending", "antigravity sess-model-pending", modelPending)
	if strings.Contains(d.Outcome, "secret file body from read_file") {
		t.Errorf("pending read_file from source=model did not skip GENERIC tool result: %+v", d)
	}
}

func TestSessionDigestChecksFailReIncludesDenied(t *testing.T) {
	t.Parallel()
	if !isErrorLine("> **Checks:** go test passed; tool call denied") {
		t.Error("isErrorLine should flag a Checks line containing denied")
	}
	if isErrorLine("> **Checks:** go test passed; no denied calls") {
		t.Error("isErrorLine should exclude a Checks line with negated 'no denied'")
	}
}
