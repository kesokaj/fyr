package worker

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

type judgeGoldenPassCase struct {
	name       string
	raw        string
	wantVerd   string
	wantReason string
}

type intentGoldenPassCase struct {
	name string
	raw  string
	want IntentVerdict
}

type goldenFailCase struct {
	name           string
	raw            string
	wantSub        string
	wantDeniedWrap bool
}

func TestJudgeGoldenEnvelopes(t *testing.T) {
	t.Parallel()
	t.Run("judge_single_json_pass", testJudgeGoldenSinglePass)
	t.Run("intent_single_json_pass", testIntentGoldenSinglePass)
	t.Run("judge_concatenated_double_json_bug008", testJudgeGoldenDoubleJSON)
	t.Run("intent_concatenated_double_json_bug008", testIntentGoldenDoubleJSON)
	t.Run("judge_denied_actions_veto_adr002", testJudgeGoldenDeniedActions)
	t.Run("intent_denied_actions_veto_adr002", testIntentGoldenDeniedActions)
	t.Run("judge_markdown_fenced_and_cli_noise", testJudgeGoldenFencedAndNoise)
	t.Run("intent_markdown_fenced_and_cli_noise", testIntentGoldenFencedAndNoise)
	t.Run("judge_malformed_and_truncated", testJudgeGoldenMalformed)
	t.Run("intent_malformed_and_truncated", testIntentGoldenMalformed)
}

func runJudgeGoldenFailCases(t *testing.T, cases []goldenFailCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v, r, err := ParseJudgeVerdict(tc.raw)
			if err == nil {
				t.Fatalf("ParseJudgeVerdict succeeded with (%q, %q), want error containing %q", v, r, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("err = %q, want substring %q", err.Error(), tc.wantSub)
			}
			if tc.wantDeniedWrap && !errors.Is(err, ErrJudgeDeniedActions) {
				t.Errorf("err = %v, want errors.Is(ErrJudgeDeniedActions)", err)
			}
			if !tc.wantDeniedWrap && errors.Is(err, ErrJudgeDeniedActions) {
				t.Errorf("err = %v, unexpected ErrJudgeDeniedActions wrap", err)
			}
			if v != "" || r != "" {
				t.Errorf("expected empty (verdict, reason) on error, got (%q, %q)", v, r)
			}
		})
	}
}

func runIntentGoldenFailCases(t *testing.T, cases []goldenFailCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseIntentVerdict(tc.raw)
			if err == nil {
				t.Fatalf("ParseIntentVerdict succeeded with %+v, want error containing %q", got, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("err = %q, want substring %q", err.Error(), tc.wantSub)
			}
			if tc.wantDeniedWrap && !errors.Is(err, ErrJudgeDeniedActions) {
				t.Errorf("err = %v, want errors.Is(ErrJudgeDeniedActions)", err)
			}
			if !tc.wantDeniedWrap && errors.Is(err, ErrJudgeDeniedActions) {
				t.Errorf("err = %v, unexpected ErrJudgeDeniedActions wrap", err)
			}
			if got.Verdict != "" || got.Confidence != "" || len(got.Drifts) != 0 {
				t.Errorf("expected zero IntentVerdict on error, got %+v", got)
			}
		})
	}
}

func testJudgeGoldenSinglePass(t *testing.T) {
	t.Parallel()
	cases := []judgeGoldenPassCase{
		{
			name: "real_agy_structured_output_pass_with_telemetry",
			raw: "{\n" +
				`  "conversation_id": "conv-golden-judge-001",` + "\n" +
				`  "status": "SUCCESS",` + "\n" +
				`  "model": "gemini-4-hydrogen-high",` + "\n" +
				`  "duration_seconds": 4.21,` + "\n" +
				`  "num_turns": 1,` + "\n" +
				`  "usage": {"input": 1820, "output": 42, "cached": 512},` + "\n" +
				`  "json_schema": {"type": "object", "required": ["verdict", "reason"]},` + "\n" +
				`  "denied_actions": [],` + "\n" +
				`  "response": "{\"verdict\":\"FAIL\",\"reason\":\"stale response ignored when structured_output present\"}",` + "\n" +
				`  "structured_output": {"verdict": "PASS", "reason": "  all scoped assertions satisfied  "}` + "\n" +
				"}\n",
			wantVerd:   "PASS",
			wantReason: "all scoped assertions satisfied",
		},
		{
			name:       "real_agy_structured_output_fail",
			raw:        `  {"conversation_id":"conv-golden-judge-002","status":"SUCCESS","duration_seconds":2.05,"num_turns":1,"denied_actions":[],"structured_output":{"verdict":"FAIL","reason":"missing negative test for empty input"}}  ` + "\n",
			wantVerd:   "FAIL",
			wantReason: "missing negative test for empty input",
		},
		{
			name:       "real_agy_response_fallback_null_structured_output",
			raw:        `{"conversation_id":"conv-golden-judge-003","status":"SUCCESS","duration_seconds":1.9,"num_turns":1,"structured_output":null,"response":"{\"verdict\":\"PASS\",\"reason\":\"verified from response fallback\"}"}` + "\n",
			wantVerd:   "PASS",
			wantReason: "verified from response fallback",
		},
		{
			name:       "real_agy_response_fallback_omitted_structured_output",
			raw:        `{"conversation_id":"conv-golden-judge-004","status":"SUCCESS","response":"{\"verdict\":\"FAIL\",\"reason\":\"write lease violated\"}"}`,
			wantVerd:   "FAIL",
			wantReason: "write lease violated",
		},
		{
			name:       "bare_single_json_with_surrounding_whitespace",
			raw:        "\n  {\"verdict\":\"PASS\",\"reason\":\"  bare verdict ok  \"}\r\n",
			wantVerd:   "PASS",
			wantReason: "bare verdict ok",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v, r, err := ParseJudgeVerdict(tc.raw)
			if err != nil || v != tc.wantVerd || r != tc.wantReason {
				t.Fatalf("ParseJudgeVerdict = (%q, %q, %v), want (%q, %q, nil)", v, r, err, tc.wantVerd, tc.wantReason)
			}
		})
	}
}

func testIntentGoldenSinglePass(t *testing.T) {
	t.Parallel()
	cases := []intentGoldenPassCase{
		{
			name: "real_agy_structured_output_aligned",
			raw: "{\n" +
				`  "conversation_id": "conv-golden-intent-001",` + "\n" +
				`  "status": "SUCCESS",` + "\n" +
				`  "duration_seconds": 3.12,` + "\n" +
				`  "num_turns": 1,` + "\n" +
				`  "denied_actions": [],` + "\n" +
				`  "structured_output": {"verdict":"ALIGNED","confidence":"high","summary":"  diff matches slice scope  ","drifts":[],"course_correction":""}` + "\n" +
				"}\n",
			want: IntentVerdict{
				Verdict:    "ALIGNED",
				Confidence: "high",
				Summary:    "diff matches slice scope",
				Drifts:     []string{},
			},
		},
		{
			name: "real_agy_response_fallback_drift",
			raw:  `{"conversation_id":"conv-golden-intent-002","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"DRIFT\",\"confidence\":\"medium\",\"summary\":\"  modified unleased package  \",\"drifts\":[\"  edited cmd/fyr/main.go \",\"   \"],\"course_correction\":\"  revert cmd/fyr/main.go  \"}"}`,
			want: IntentVerdict{
				Verdict:          "DRIFT",
				Confidence:       "medium",
				Summary:          "modified unleased package",
				Drifts:           []string{"edited cmd/fyr/main.go"},
				CourseCorrection: "revert cmd/fyr/main.go",
			},
		},
		{
			name: "real_agy_structured_output_blocked",
			raw:  `{"conversation_id":"conv-golden-intent-003","status":"SUCCESS","structured_output":{"verdict":"BLOCKED","confidence":"low","summary":"diff truncated before tests","drifts":["incomplete patch"],"course_correction":"narrow diff"}}`,
			want: IntentVerdict{
				Verdict:          "BLOCKED",
				Confidence:       "low",
				Summary:          "diff truncated before tests",
				Drifts:           []string{"incomplete patch"},
				CourseCorrection: "narrow diff",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseIntentVerdict(tc.raw)
			if err != nil {
				t.Fatalf("ParseIntentVerdict unexpected error: %v", err)
			}
			if got.Verdict != tc.want.Verdict || got.Confidence != tc.want.Confidence ||
				got.Summary != tc.want.Summary || got.CourseCorrection != tc.want.CourseCorrection ||
				!slices.Equal(got.Drifts, tc.want.Drifts) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func testJudgeGoldenDoubleJSON(t *testing.T) {
	t.Parallel()
	runJudgeGoldenFailCases(t, []goldenFailCase{
		{
			name:    "bare_concatenated_double_json",
			raw:     `{"verdict":"PASS","reason":"clean"}{"verdict":"PASS","reason":"clean"}`,
			wantSub: "trailing tokens",
		},
		{
			name:    "envelope_response_concatenated_double_json",
			raw:     `{"conversation_id":"conv-golden-bug008-1","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
			wantSub: "trailing tokens",
		},
		{
			name:    "envelope_response_newline_separated_double_json",
			raw:     `{"conversation_id":"conv-golden-bug008-2","status":"SUCCESS","response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}\n{\"verdict\":\"FAIL\",\"reason\":\"second\"}"}`,
			wantSub: "trailing tokens",
		},
		{
			name: "concatenated_double_agy_envelopes",
			raw: `{"conversation_id":"conv-golden-bug008-3","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"first"}}` + "\n" +
				`{"conversation_id":"conv-golden-bug008-3","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"second"}}`,
			wantSub: "unknown field",
		},
	})
}

func testIntentGoldenDoubleJSON(t *testing.T) {
	t.Parallel()
	const oneIntent = `{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""}`
	runIntentGoldenFailCases(t, []goldenFailCase{
		{
			name:    "bare_concatenated_double_intent_json",
			raw:     oneIntent + oneIntent,
			wantSub: "trailing tokens",
		},
		{
			name:    "envelope_response_concatenated_double_intent_json",
			raw:     `{"conversation_id":"conv-golden-bug008-4","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}"}`,
			wantSub: "trailing tokens",
		},
		{
			name: "concatenated_double_agy_intent_envelopes",
			raw: `{"conversation_id":"conv-golden-bug008-5","status":"SUCCESS","structured_output":` + oneIntent + `}` +
				`{"conversation_id":"conv-golden-bug008-5","status":"SUCCESS","structured_output":` + oneIntent + `}`,
			wantSub: "unknown field",
		},
	})
}

func testJudgeGoldenDeniedActions(t *testing.T) {
	t.Parallel()
	runJudgeGoldenFailCases(t, []goldenFailCase{
		{
			name:           "vetoes_structured_output_pass",
			raw:            `{"conversation_id":"conv-golden-adr002-1","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"looks good"},"denied_actions":[{"action":"run_command","display_name":"Run shell"}]}`,
			wantSub:        "Run shell",
			wantDeniedWrap: true,
		},
		{
			name:           "vetoes_response_fallback_pass_multiple_actions",
			raw:            `{"conversation_id":"conv-golden-adr002-2","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}","denied_actions":[{"action":"read_file","display_name":"Read file"},{"action":"grep_search"}]}`,
			wantSub:        "Read file, grep_search",
			wantDeniedWrap: true,
		},
		{
			name:           "empty_denied_action_metadata_formats_unknown",
			raw:            `{"conversation_id":"conv-golden-adr002-3","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok"},"denied_actions":[{}]}`,
			wantSub:        "unknown",
			wantDeniedWrap: true,
		},
		{
			name:           "takes_precedence_over_error_status_and_message",
			raw:            `{"conversation_id":"conv-golden-adr002-4","status":"ERROR","error":"policy denied command","structured_output":{"verdict":"PASS","reason":"ok"},"denied_actions":[{"action":"run_command","display_name":"Bash"}]}`,
			wantSub:        "Bash (error: policy denied command)",
			wantDeniedWrap: true,
		},
		{
			name:           "takes_precedence_over_failed_status_without_error",
			raw:            `{"conversation_id":"conv-golden-adr002-5","status":"FAILED","denied_actions":[{"action":"edit_file","display_name":"Edit File"}]}`,
			wantSub:        "Edit File (status FAILED)",
			wantDeniedWrap: true,
		},
	})
}

func testIntentGoldenDeniedActions(t *testing.T) {
	t.Parallel()
	const aligned = `{"verdict":"ALIGNED","confidence":"high","summary":"aligned","drifts":[],"course_correction":""}`
	runIntentGoldenFailCases(t, []goldenFailCase{
		{
			name:           "vetoes_structured_output_aligned",
			raw:            `{"conversation_id":"conv-golden-adr002-6","status":"SUCCESS","structured_output":` + aligned + `,"denied_actions":[{"action":"run_command","display_name":"Run shell"}]}`,
			wantSub:        "Run shell",
			wantDeniedWrap: true,
		},
		{
			name:           "vetoes_response_fallback_aligned",
			raw:            `{"conversation_id":"conv-golden-adr002-7","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}","denied_actions":[{"action":"view_file","display_name":"View file"}]}`,
			wantSub:        "View file",
			wantDeniedWrap: true,
		},
		{
			name:           "takes_precedence_over_error_status",
			raw:            `{"conversation_id":"conv-golden-adr002-8","status":"ERROR","error":"sandbox blocked tool","denied_actions":[{"action":"write_file","display_name":"Write File"}]}`,
			wantSub:        "Write File (error: sandbox blocked tool)",
			wantDeniedWrap: true,
		},
	})
}

func testJudgeGoldenFencedAndNoise(t *testing.T) {
	t.Parallel()
	runJudgeGoldenFailCases(t, []goldenFailCase{
		{
			name:    "top_level_markdown_fenced_json",
			raw:     "```json\n{\"verdict\":\"PASS\",\"reason\":\"fenced\"}\n```\n",
			wantSub: "invalid judge JSON",
		},
		{
			name:    "envelope_response_markdown_fenced_json",
			raw:     "{\"conversation_id\":\"conv-golden-fence-1\",\"status\":\"SUCCESS\",\"structured_output\":null,\"response\":\"```json\\n{\\\"verdict\\\":\\\"PASS\\\",\\\"reason\\\":\\\"fenced\\\"}\\n```\"}",
			wantSub: "invalid judge JSON",
		},
		{
			name:    "leading_cli_update_banner_before_envelope",
			raw:     "Notice: agy v1.9.0 is available.\n{\"conversation_id\":\"conv-golden-noise-1\",\"status\":\"SUCCESS\",\"structured_output\":{\"verdict\":\"PASS\",\"reason\":\"ok\"}}\n",
			wantSub: "invalid judge JSON",
		},
		{
			name:    "leading_ansi_spinner_before_bare_json",
			raw:     "\x1b[32mThinking...\x1b[0m\r{\"verdict\":\"PASS\",\"reason\":\"ok\"}",
			wantSub: "invalid judge JSON",
		},
		{
			name:    "trailing_cli_warning_after_envelope",
			raw:     "{\"conversation_id\":\"conv-golden-noise-2\",\"status\":\"SUCCESS\",\"structured_output\":{\"verdict\":\"PASS\",\"reason\":\"ok\"}}\n[warn] telemetry flush skipped\n",
			wantSub: "unknown field",
		},
		{
			name:    "trailing_prose_after_bare_json",
			raw:     "{\"verdict\":\"PASS\",\"reason\":\"ok\"}\nEvaluation complete.",
			wantSub: "trailing tokens",
		},
		{
			name:    "envelope_response_with_leading_prose",
			raw:     `{"conversation_id":"conv-golden-noise-3","status":"SUCCESS","structured_output":null,"response":"Here is the verdict:\n{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
			wantSub: "invalid judge JSON",
		},
	})
}

func testIntentGoldenFencedAndNoise(t *testing.T) {
	t.Parallel()
	const aligned = `{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""}`
	runIntentGoldenFailCases(t, []goldenFailCase{
		{
			name:    "top_level_markdown_fenced_intent_json",
			raw:     "```json\n" + aligned + "\n```\n",
			wantSub: "invalid intent JSON",
		},
		{
			name:    "envelope_response_markdown_fenced_intent_json",
			raw:     "{\"conversation_id\":\"conv-golden-fence-2\",\"status\":\"SUCCESS\",\"structured_output\":null,\"response\":\"```json\\n{\\\"verdict\\\":\\\"ALIGNED\\\",\\\"confidence\\\":\\\"high\\\",\\\"summary\\\":\\\"ok\\\",\\\"drifts\\\":[],\\\"course_correction\\\":\\\"\\\"}\\n```\"}",
			wantSub: "invalid intent JSON",
		},
		{
			name:    "leading_cli_noise_before_envelope",
			raw:     "Connecting to model endpoint...\n{\"conversation_id\":\"conv-golden-noise-4\",\"status\":\"SUCCESS\",\"structured_output\":" + aligned + "}\n",
			wantSub: "invalid intent JSON",
		},
		{
			name:    "trailing_cli_footer_after_envelope",
			raw:     "{\"conversation_id\":\"conv-golden-noise-5\",\"status\":\"SUCCESS\",\"structured_output\":" + aligned + "}\nDone in 2.1s\n",
			wantSub: "unknown field",
		},
		{
			name:    "envelope_response_with_trailing_commentary",
			raw:     `{"conversation_id":"conv-golden-noise-6","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}\nAll checks passed."}`,
			wantSub: "trailing tokens",
		},
	})
}

func testJudgeGoldenMalformed(t *testing.T) {
	t.Parallel()
	runJudgeGoldenFailCases(t, []goldenFailCase{
		{
			name:    "empty_whitespace_only",
			raw:     " \r\n\t ",
			wantSub: "empty judge response",
		},
		{
			name:    "truncated_agy_envelope_mid_structured_output",
			raw:     `{"conversation_id":"conv-golden-trunc-1","status":"SUCCESS","structured_output":{"verdict":"PA`,
			wantSub: "invalid judge JSON",
		},
		{
			name:    "truncated_json_inside_envelope_response",
			raw:     `{"conversation_id":"conv-golden-trunc-2","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"PASS\",\"reas"}`,
			wantSub: "invalid judge JSON",
		},
		{
			name:    "truncated_bare_json",
			raw:     `{"verdict":"PASS","reason":"cut off`,
			wantSub: "invalid judge JSON",
		},
		{
			name:    "success_envelope_with_null_structured_output_and_blank_response",
			raw:     `{"conversation_id":"conv-golden-empty-1","status":"SUCCESS","structured_output":null,"response":"   "}`,
			wantSub: "empty structured_output",
		},
		{
			name:    "success_status_with_error_field_fails_closed",
			raw:     `{"conversation_id":"conv-golden-err-1","status":"SUCCESS","error":"quota exhausted","structured_output":{"verdict":"PASS","reason":"ok"}}`,
			wantSub: "judge agy status SUCCESS: quota exhausted",
		},
		{
			name:    "error_status_with_message",
			raw:     `{"conversation_id":"conv-golden-err-2","status":"ERROR","error":"upstream 503","response":"{\"verdict\":\"PASS\",\"reason\":\"ok\"}"}`,
			wantSub: "judge agy status ERROR: upstream 503",
		},
		{
			name:    "unknown_field_in_structured_output",
			raw:     `{"conversation_id":"conv-golden-unk-1","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok","score":100}}`,
			wantSub: "unknown field",
		},
		{
			name:    "invalid_verdict_enum_approve",
			raw:     `{"conversation_id":"conv-golden-enum-1","status":"SUCCESS","structured_output":{"verdict":"APPROVE","reason":"ok"}}`,
			wantSub: "invalid judge verdict",
		},
		{
			name:    "empty_json_object",
			raw:     `{}`,
			wantSub: "invalid judge verdict",
		},
	})
}

func testIntentGoldenMalformed(t *testing.T) {
	t.Parallel()
	runIntentGoldenFailCases(t, []goldenFailCase{
		{
			name:    "empty_whitespace_only",
			raw:     "\n\t  ",
			wantSub: "empty judge response",
		},
		{
			name:    "truncated_agy_envelope",
			raw:     `{"conversation_id":"conv-golden-itrunc-1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confid`,
			wantSub: "invalid intent JSON",
		},
		{
			name:    "truncated_json_inside_envelope_response",
			raw:     `{"conversation_id":"conv-golden-itrunc-2","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"DRIFT\",\"confidence\":\"high\""}`,
			wantSub: "invalid intent JSON",
		},
		{
			name:    "unsuccessful_status_without_error_message",
			raw:     `{"conversation_id":"conv-golden-ierr-1","status":"TIMEOUT","response":"{}"}`,
			wantSub: "judge agy status TIMEOUT: unsuccessful status",
		},
		{
			name:    "unknown_field_in_structured_output",
			raw:     `{"conversation_id":"conv-golden-iunk-1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":"","extra":true}}`,
			wantSub: "unknown field",
		},
		{
			name:    "wrong_verdict_enum_pass",
			raw:     `{"conversation_id":"conv-golden-ienum-1","status":"SUCCESS","structured_output":{"verdict":"PASS","confidence":"high","summary":"ok","drifts":[],"course_correction":""}}`,
			wantSub: "invalid intent verdict",
		},
		{
			name:    "wrong_confidence_enum",
			raw:     `{"conversation_id":"conv-golden-ienum-2","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"very_high","summary":"ok","drifts":[],"course_correction":""}}`,
			wantSub: "invalid intent confidence",
		},
	})
}

func TestJudgeGoldenTestFileNoSecretNeedles(t *testing.T) {
	t.Parallel()
	// Regression guard: verifies judge_golden_test.go stays free of
	// redact.FirstNeedle matches (such as fyr gate [secrets] "secret assignment").
	badShape := strings.Join([]string{`"cached_`, "tok", `ens": 512},` + "`"}, "")
	if cls, hit := redact.FirstNeedle(badShape); !hit || cls != "secret assignment" {
		t.Fatalf("FirstNeedle(badShape) = (%q, %v), want (\"secret assignment\", true)", cls, hit)
	}
	raw, err := os.ReadFile("judge_golden_test.go")
	if err != nil {
		t.Fatalf("read judge_golden_test.go: %v", err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if cls, hit := redact.FirstNeedle(line); hit {
			t.Errorf("judge_golden_test.go:%d matched secret needle %q", i+1, cls)
		}
	}
}
