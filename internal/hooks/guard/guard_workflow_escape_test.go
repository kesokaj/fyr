package guard

import (
	"bytes"
	"strings"
	"testing"
)

func TestUnquotePythonLiteralRejectsBackslashes(t *testing.T) {
	t.Parallel()
	t.Run("unquote_direct", testUnquotePythonLiteralDirect)
	t.Run("workflow_type_name_bypasses", testWorkflowTypeNameBackslashBypasses)
}

func testUnquotePythonLiteralDirect(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		wantVal string
		wantOK  bool
	}{
		{name: "hex_escape_double", raw: `"rev\x69ewer"`, wantOK: false},
		{name: "hex_escape_single", raw: `'rev\x69ewer'`, wantOK: false},
		{name: "unicode_escape", raw: `"revi\u0065wer"`, wantOK: false},
		{name: "line_continuation", raw: "\"rev\\\niewer\"", wantOK: false},
		{name: "raw_backslash_double", raw: `r"rev\x69ewer"`, wantOK: false},
		{name: "raw_backslash_single", raw: `R'rev\x69ewer'`, wantOK: false},
		{name: "unicode_prefix_escape", raw: `u"revi\u0065wer"`, wantOK: false},
		{name: "plain_double", raw: `"reviewer"`, wantVal: "reviewer", wantOK: true},
		{name: "plain_single", raw: `'reviewer'`, wantVal: "reviewer", wantOK: true},
		{name: "raw_plain_double", raw: `r"reviewer"`, wantVal: "reviewer", wantOK: true},
		{name: "raw_plain_single", raw: `R'reviewer'`, wantVal: "reviewer", wantOK: true},
		{name: "unicode_plain", raw: `u"reviewer"`, wantVal: "reviewer", wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := unquotePythonLiteral(tc.raw)
			if ok != tc.wantOK || got != tc.wantVal {
				t.Fatalf("unquotePythonLiteral(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.wantVal, tc.wantOK)
			}
		})
	}
}

func testWorkflowTypeNameBackslashBypasses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, script, wantDec, wantSubstr string
		fast                              bool
	}{
		{"hex_escape_flash_denied", `agent("a", "b", "c", type_name="rev\x69ewer", model="flash")`, `"decision":"deny"`, "[MODEL_OVERRIDE]", false},
		{"unicode_escape_flash_denied", `agent("a", "b", "c", type_name="revi\u0065wer", model="flash")`, `"decision":"deny"`, "[MODEL_OVERRIDE]", false},
		{"line_continuation_flash_denied", "agent(\"a\", \"b\", \"c\", type_name=\"rev\\\niewer\", model=\"flash\")", `"decision":"deny"`, "[MODEL_OVERRIDE]", false},
		{"raw_backslash_flash_denied", `agent("a", "b", "c", type_name=r"rev\x69ewer", model="flash")`, `"decision":"deny"`, "[MODEL_OVERRIDE]", false},
		{"plain_reviewer_inherit_allowed", `agent("a", "b", "c", type_name="reviewer", model="inherit")`, `"decision":"allow"`, "", true},
		{"raw_reviewer_inherit_allowed", `agent("a", "b", "c", type_name=r"reviewer", model="inherit")`, `"decision":"allow"`, "", true},
		{"raw_reviewer_flash_denied", `agent("a", "b", "c", type_name=r"reviewer", model="flash")`, `"decision":"deny"`, "[MODEL_OVERRIDE]", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			if err := HandlePreToolWorkflow(WorkflowInput{ToolArgs: map[string]any{"script": tc.script}}, testWorkflowDeps(tc.fast), &buf); err != nil {
				t.Fatalf("HandlePreToolWorkflow error: %v", err)
			}
			out := buf.String()
			if !strings.Contains(out, tc.wantDec) {
				t.Fatalf("script=%q got %s, want %s", tc.script, out, tc.wantDec)
			}
			if tc.wantSubstr != "" && !strings.Contains(out, tc.wantSubstr) {
				t.Fatalf("script=%q got %s, want substring %q", tc.script, out, tc.wantSubstr)
			}
		})
	}
}
