package worker

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseJudgeVerdict(t *testing.T) {
	t.Parallel()
	t.Run("accepts agy envelope and bare JSON", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, raw, wantV, wantR string
		}{
			{
				name:  "envelope with structured_output and telemetry",
				raw:   `{"conversation_id":"c1","status":"SUCCESS","duration_seconds":1.5,"num_turns":1,"json_schema":{"type":"object"},"usage":{"input":10},"structured_output":{"verdict":"PASS","reason":"  all good  "}}`,
				wantV: "PASS", wantR: "all good",
			},
			{
				name:  "envelope response fallback when structured_output absent",
				raw:   `{"conversation_id":"c2","status":"SUCCESS","response":"{\"verdict\":\"PASS\",\"reason\":\"from response\"}"}`,
				wantV: "PASS", wantR: "from response",
			},
			{
				name:  "envelope response fallback when structured_output null",
				raw:   `{"conversation_id":"c3","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"FAIL\",\"reason\":\"missing test\"}"}`,
				wantV: "FAIL", wantR: "missing test",
			},
			{
				name:  "bare verdict JSON",
				raw:   `{"verdict":"PASS","reason":"ok"}`,
				wantV: "PASS", wantR: "ok",
			},
		}
		for _, tc := range cases {
			v, r, err := ParseJudgeVerdict(tc.raw)
			if err != nil || v != tc.wantV || r != tc.wantR {
				t.Errorf("%s: got (%q, %q, %v), want (%q, %q, nil)", tc.name, v, r, err, tc.wantV, tc.wantR)
			}
		}
	})

	t.Run("rejects error status and invalid payloads", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, raw, wantSub string
		}{
			{
				name:    "non-SUCCESS status with error message even if response set",
				raw:     `{"status":"ERROR","error":"rate limited","response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
				wantSub: "judge agy status ERROR: rate limited",
			},
			{
				name:    "non-SUCCESS status without error message",
				raw:     `{"status":"FAILED","response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
				wantSub: "judge agy status FAILED: unsuccessful status",
			},
			{
				name:    "empty status with non-empty error fails closed",
				raw:     `{"error":"rate limited","response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
				wantSub: "judge agy error: rate limited",
			},
			{
				name:    "SUCCESS status with non-empty error fails closed",
				raw:     `{"status":"SUCCESS","error":"quota exceeded","structured_output":{"verdict":"PASS","reason":"ok"}}`,
				wantSub: "judge agy status SUCCESS: quota exceeded",
			},
			{
				name:    "SUCCESS envelope missing structured_output and response",
				raw:     `{"conversation_id":"c4","status":"SUCCESS","structured_output":null,"response":""}`,
				wantSub: "empty structured_output",
			},
			{
				name:    "SUCCESS envelope with denied_actions",
				raw:     `{"conversation_id":"c5","status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Bash"}]}`,
				wantSub: "judge attempted disallowed tool action(s): Bash",
			},
			{
				name:    "bare JSON with unknown inner field",
				raw:     `{"verdict":"PASS","reason":"ok","extra":1}`,
				wantSub: "unknown field",
			},
			{
				name:    "envelope structured_output with unknown inner field",
				raw:     `{"status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok","extra":1}}`,
				wantSub: "unknown field",
			},
			{
				name:    "trailing tokens after bare JSON",
				raw:     `{"verdict":"PASS","reason":"ok"} {"trailing":true}`,
				wantSub: "trailing tokens",
			},
			{
				name:    "concatenated double-JSON verdict strictly rejected (BUG-008)",
				raw:     `{"verdict":"PASS","reason":"ok"}{"verdict":"PASS","reason":"ok"}`,
				wantSub: "trailing tokens",
			},
			{
				name:    "envelope response concatenated double-JSON strictly rejected (BUG-008)",
				raw:     `{"conversation_id":"c6","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
				wantSub: "trailing tokens",
			},
			{
				name:    "empty input",
				raw:     "   \n\t ",
				wantSub: "empty judge response",
			},
			{
				name:    "invalid verdict value",
				raw:     `{"verdict":"MAYBE","reason":"unsure"}`,
				wantSub: "invalid judge verdict",
			},
			{
				name:    "denied_actions beats structured_output PASS",
				raw:     `{"status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok"},"denied_actions":[{"action":"run_command","display_name":"Run shell"}]}`,
				wantSub: "disallowed tool action",
			},
			{
				name:    "denied_actions beats response fallback PASS",
				raw:     `{"status":"SUCCESS","response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}","denied_actions":[{"action":"read_file","display_name":"Read"}]}`,
				wantSub: "disallowed tool action",
			},
		}
		for _, tc := range cases {
			_, _, err := ParseJudgeVerdict(tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("%s: got err=%v, want substring %q", tc.name, err, tc.wantSub)
			}
			if strings.Contains(tc.name, "denied_actions") && !errors.Is(err, ErrJudgeDeniedActions) {
				t.Errorf("%s: err=%v does not wrap ErrJudgeDeniedActions", tc.name, err)
			}
		}
	})

	t.Run("structured agent pins finish and forbids empty tools", func(t *testing.T) {
		t.Parallel()
		if !strings.Contains(judgeStructuredAgentMD, "tools: [finish]") {
			t.Errorf("judgeStructuredAgentMD missing tools: [finish]:\n%s", judgeStructuredAgentMD)
		}
		if strings.Contains(judgeStructuredAgentMD, "tools: []") {
			t.Errorf("judgeStructuredAgentMD must not declare empty tools: []:\n%s", judgeStructuredAgentMD)
		}
	})
}

func TestParseIntentVerdict(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, raw string
		want      IntentVerdict
	}{
		{"envelope ALIGNED", `{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"  matches goal ","drifts":[],"course_correction":""}}`, IntentVerdict{Verdict: "ALIGNED", Confidence: "high", Summary: "matches goal", Drifts: []string{}}},
		{"response fallback DRIFT", `{"conversation_id":"c2","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"DRIFT\",\"confidence\":\"medium\",\"summary\":\"extra package\",\"drifts\":[\"  touched foo.go \",\"\"],\"course_correction\":\"  revert foo.go \"}"}`, IntentVerdict{Verdict: "DRIFT", Confidence: "medium", Summary: "extra package", Drifts: []string{"touched foo.go"}, CourseCorrection: "revert foo.go"}},
		{"bare BLOCKED", `{"verdict":"BLOCKED","confidence":"low","summary":"truncated","drifts":["incomplete"],"course_correction":"narrow"}`, IntentVerdict{Verdict: "BLOCKED", Confidence: "low", Summary: "truncated", Drifts: []string{"incomplete"}, CourseCorrection: "narrow"}},
	} {
		got, err := ParseIntentVerdict(tc.raw)
		if err != nil || got.Verdict != tc.want.Verdict || got.Confidence != tc.want.Confidence ||
			got.Summary != tc.want.Summary || got.CourseCorrection != tc.want.CourseCorrection || !slices.Equal(got.Drifts, tc.want.Drifts) {
			t.Errorf("%s: got %+v err=%v, want %+v", tc.name, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ name, raw, wantSub string }{
		{"empty", "  \n ", "empty judge response"},
		{"error status", `{"status":"ERROR","error":"timeout","response":"{}"}`, "judge agy status ERROR: timeout"},
		{"denied actions", `{"status":"SUCCESS","response":"","denied_actions":[{"action":"edit","display_name":"Edit"}]}`, "disallowed tool action"},
		{"denied actions beats structured_output ALIGNED", `{"status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""},"denied_actions":[{"action":"run_command","display_name":"Run shell"}]}`, "disallowed tool action"},
		{"empty structured_output", `{"status":"SUCCESS","structured_output":null,"response":""}`, "empty structured_output"},
		{"unknown bare", `{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":"","extra":1}`, "unknown field"},
		{"unknown envelope", `{"status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":"","extra":1}}`, "unknown field"},
		{"trailing", `{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""} {"a":1}`, "trailing tokens"},
		{"bad verdict PASS", `{"verdict":"PASS","confidence":"high","summary":"ok","drifts":[],"course_correction":""}`, "invalid intent verdict"},
		{"empty verdict", `{"confidence":"high","summary":"ok","drifts":[],"course_correction":""}`, "invalid intent verdict"},
		{"bad confidence", `{"verdict":"ALIGNED","confidence":"certain","summary":"ok","drifts":[],"course_correction":""}`, "invalid intent confidence"},
		{"empty confidence", `{"verdict":"ALIGNED","summary":"ok","drifts":[],"course_correction":""}`, "invalid intent confidence"},
		{"null", `null`, "invalid intent verdict"},
		{"array", `[]`, "invalid intent JSON"},
	} {
		if _, err := ParseIntentVerdict(tc.raw); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Errorf("%s: got err=%v, want %q", tc.name, err, tc.wantSub)
		}
	}
}

func TestParseIntentVerdictDeniedActionsPrecedence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "denied_actions beats structured_output ALIGNED",
			raw:  `{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"looks good","drifts":[],"course_correction":""},"denied_actions":[{"action":"read_file","display_name":"Read file"}]}`,
		},
		{
			name: "denied_actions beats response ALIGNED with null structured_output",
			raw:  `{"conversation_id":"c2","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}","denied_actions":[{"action":"run_command","display_name":"Run shell"}]}`,
		},
		{
			name: "denied_actions beats response ALIGNED with omitted structured_output",
			raw:  `{"conversation_id":"c3","status":"SUCCESS","response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}","denied_actions":[{"action":"grep_search"}]}`,
		},
		{
			name: "denied_actions beats both structured_output and response ALIGNED",
			raw:  `{"conversation_id":"c4","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""},"response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}","denied_actions":[{"action":"view_file","display_name":"View file"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseIntentVerdict(tc.raw)
			if !errors.Is(err, ErrJudgeDeniedActions) {
				t.Fatalf("ParseIntentVerdict() got=(%+v, %v), want ErrJudgeDeniedActions", got, err)
			}
			if got.Verdict != "" {
				t.Errorf("expected zero IntentVerdict on ErrJudgeDeniedActions, got %+v", got)
			}
		})
	}
}

func TestParseJudgeVerdictDeniedActionsTakesPrecedenceOverErrorAndStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		wantSub string
	}{
		{
			name:    "denied_actions_with_error_message",
			raw:     `{"status":"ERROR","error":"permission blocked","denied_actions":[{"action":"run_command","display_name":"Run Command"}]}`,
			wantSub: "error: permission blocked",
		},
		{
			name:    "denied_actions_with_non_success_status",
			raw:     `{"status":"FAILED","denied_actions":[{"action":"read_file","display_name":"Read File"}]}`,
			wantSub: "status FAILED",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := ParseJudgeVerdict(tc.raw)
			if !errors.Is(err, ErrJudgeDeniedActions) {
				t.Fatalf("ParseJudgeVerdict err = %v, want errors.Is(ErrJudgeDeniedActions)", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("err = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
