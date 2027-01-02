package redact

import (
	"strings"
	"testing"
	"time"
)

func TestRedactEmptyQuoteSuffixSmuggling(t *testing.T) {
	t.Parallel()
	j := func(parts ...string) string { return strings.Join(parts, "") }

	leaks := []struct {
		name   string
		input  string
		needle string
	}{
		{"dquote_empty_suffix", j("pa", `ssword=""`, "SyntheticSmug99"), "SyntheticSmug99"},
		{"squote_empty_suffix", j("pa", `ssword=''`, "SyntheticSmugSq99"), "SyntheticSmugSq99"},
		{"flag_dquote_empty_suffix", j("--pa", `ssword ""`, "SyntheticFlagSmug99"), "SyntheticFlagSmug99"},
		{"json_dquote_empty_suffix", j(`{"pa`, `ssword": ""`, "SyntheticJsonSmug99", `}`), "SyntheticJsonSmug99"},
		{"dquote_empty_short_suffix", j("pa", `ssword=""`, "ab"), "ab"},
		{"dquote_empty_double_quote_suffix", j("pa", `ssword=""`, `"SyntheticAdj99"`), "SyntheticAdj99"},
		{"dquote_empty_squote_concat", j("pa", `ssword=""`, `'SyntheticSqAdj99'`), "SyntheticSqAdj99"},
		{"dquote_empty_triple_quote", j("pa", `ssword="""`, "SyntheticTriple99"), "SyntheticTriple99"},
		{"dquote_empty_empty_squote", j("pa", `ssword=""''`), `""''`},
		{"non_empty_quote_suffix", j("pa", `ssword="x"`, "SyntheticPrefixX99"), "SyntheticPrefixX99"},
		{"token_empty_quote_suffix", j("tok", `en=""`, "SyntheticTokSmug99"), "SyntheticTokSmug99"},
		// R3: unclosed quoted secrets (including escaped quotes).
		{"unclosed_escaped_quote_token", j("tok", `en="a\" SyntheticSecret99`), "SyntheticSecret99"},
		{"unclosed_escaped_quote_password", j("pa", `ssword="\" SyntheticSecret99`), "SyntheticSecret99"},
		{"unclosed_plain_quote_password", j("pa", `ssword="ab SyntheticSecret99`), "SyntheticSecret99"},
		{"unclosed_plain_quote_token", j("tok", `en="abc SyntheticSecret99`), "SyntheticSecret99"},
		// S2(3): cross-quote space suffix smuggling (POSIX shell concatenation).
		{"cross_quote_space_dquote_squote", j("pa", `ssword=""' MySecret99'`), "MySecret99"},
		{"cross_quote_space_squote_dquote", j("pa", `ssword=''" MySecret99"`), "MySecret99"},
		{"cross_quote_possessive_desync", j(`users' list; pa`, `ssword=""' MySecret99'`), "MySecret99"},
		{"cross_quote_inner_dquote_in_squote", j(`note='quote " here' pa`, `ssword=''" MySecret99"`), "MySecret99"},
		{"cross_quote_inner_squote_in_dquote", j(`msg="a 'b" pa`, `ssword=""' MySecret99'`), "MySecret99"},
		{"cross_quote_escaped_dquote_in_dquote", j(`note="esc \" here" pa`, `ssword=""' MySecret99'`), "MySecret99"},
		// S6(1) & Round 3 #10: unbalanced ')' in short bare passwords & paren depth.
		{"short_bare_double_paren", j("pa", "ssword=ab))"), "ab))"},
		{"short_bare_single_paren", j("pa", "ssword=abc)"), "abc)"},
		{"paren_excess_close_paren", j("(pa", "ssword=abc))"), "abc))"},
		{"double_paren_excess_close", j("((pa", "ssword=abc)))"), "abc)))"},
		{"quoted_open_paren_before_bare", j(`msg="(" pa`, "ssword=abc)"), "abc)"},
		// Round 3 #4: escaped quotes outside quotes must not desynchronize quote state.
		{"escaped_json_outside_quotes_cross_quote", j(`{\"k\":\"v\"} pa`, `ssword=''" SyntheticSecret99"`), "SyntheticSecret99"},
		{"escaped_json_outside_quotes_unclosed", j(`{\"k\":\"v\"} pa`, `ssword="unclosed SyntheticSecret99`), "SyntheticSecret99"},
		{"escaped_squote_outside_quotes", j(`echo \' pa`, `ssword=""' SyntheticSecret99'`), "SyntheticSecret99"},
		{"escaped_dquote_echo_outside_quotes", j(`echo \"hi\" pa`, `ssword=''" SyntheticSecret99"`), "SyntheticSecret99"},
		// R3-fix Go/Python parity: delimiter suffix smuggling after empty quotes, mid-token quotes, JSON-escaped values/keys.
		{"empty_quote_comma_smug", j("pa", `ssword="",SyntheticSecret99`), "SyntheticSecret99"},
		{"empty_quote_double_comma_smug", j("pa", `ssword="",,SyntheticSecret99`), "SyntheticSecret99"},
		{"empty_quote_bracket_smug", j("pa", `ssword=""]SyntheticSecret99`), "SyntheticSecret99"},
		{"empty_quote_semi_smug", j("pa", `ssword="";SyntheticSecret99`), "SyntheticSecret99"},
		{"flag_empty_quote_comma_smug", j("--pa", `ssword "",SyntheticSecret99`), "SyntheticSecret99"},
		{"mid_token_dquote_smug", j("pa", `ssword=ab" SyntheticSecret99`), "SyntheticSecret99"},
		{"mid_token_squote_smug", j("pa", `ssword=ab' SyntheticSecret99`), "SyntheticSecret99"},
		{"json_escaped_dquote_pass", j(`{"msg": "pa`, `ssword=\"a SyntheticSecret99\""}`), "SyntheticSecret99"},
		{"json_escaped_dquote_token", j(`{"msg": "tok`, `en=\"ab SyntheticSecret99\""}`), "SyntheticSecret99"},
		{"json_escaped_object_pass_key", j(`{"msg": "{\"pa`, `ssword\":\"SyntheticLiveSecret99\"}"}`), "SyntheticLiveSecret99"},
		{"mid_token_escaped_dquote_pass", j(`{"msg": "pa`, `ssword=a\" SyntheticSecret99\""}`), "SyntheticSecret99"},
		{"mid_token_escaped_dquote_token", j(`{"msg": "tok`, `en=ab\" SyntheticSecret99\""}`), "SyntheticSecret99"},
		{"flag_dash_quote_smug", j("--tok", `en -" SyntheticLiveSecret99"`), "SyntheticLiveSecret99"},
		// Round 4 #9, #11, #7: closed single-quoted contraction prefixes, unquoted \"/\' values, chained flags.
		{"closed_squote_contraction_s_pass", j("pa", `ssword=a's SyntheticSecret99'`), "SyntheticSecret99"},
		{"closed_squote_contraction_t_token", j("tok", `en=don't SyntheticSecret99'`), "SyntheticSecret99"},
		{"closed_squote_contraction_ll_pass", j("pa", `ssword=a'll SyntheticSecret99'`), "SyntheticSecret99"},
		{"escaped_dquote_outside_dq_pass", j("pa", `ssword=\"a SyntheticSecret99\"`), "SyntheticSecret99"},
		{"escaped_squote_inside_sq_pass", j(`msg='{\'pa`, `ssword\': \'a SyntheticSecret99\'}'`), "SyntheticSecret99"},
		{"escaped_squote_outside_sq_pass", j("pa", `ssword=\'a SyntheticSecret99\'`), "SyntheticSecret99"},
		{"chained_flag_password_token", j("cmd --pa", "ssword --tok", "en SyntheticLiveSecret99"), "SyntheticLiveSecret99"},
		{"post_rejected_prose_assign", j("must-pa", "ss:pa", "ssword=SyntheticLiveSecret99"), "SyntheticLiveSecret99"},
		// Round 5 #1a: multi-[REDACTED] chain terminators must be validated to the end.
		{"redacted_chain2_glued_tail", j("pa", `ssword="",[REDACTED],[REDACTED]SyntheticSecret99`), "SyntheticSecret99"},
		{"redacted_chain2_double_comma", j("pa", `ssword="",[REDACTED],[REDACTED],,SyntheticSecret99`), "SyntheticSecret99"},
		{"redacted_chain2_close_brace_tail", j("pa", `ssword="",[REDACTED],[REDACTED]}SyntheticSecret99`), "SyntheticSecret99"},
		{"redacted_chain2_bare_tail", j("pa", `ssword="",[REDACTED],[REDACTED],SyntheticSecret99`), "SyntheticSecret99"},
		{"redacted_chain2_outer_quote_tail", j(`msg="pa`, `ssword="",[REDACTED],[REDACTED]"SyntheticSecret99`), "SyntheticSecret99"},
		{"redacted_array_chain3_glued_tail", j(`[{"pa`, `ssword":"",[REDACTED]},{[REDACTED]},{[REDACTED]},[REDACTED]SyntheticSecret99]`), "SyntheticSecret99"},
		{"redacted_array_chain3_brace_tail", j(`[{"pa`, `ssword":"",[REDACTED]},{[REDACTED]},{[REDACTED]},{[REDACTED]}SyntheticSecret99]`), "SyntheticSecret99"},
		// Round 6 #4 & #10: },[REDACTED] smuggling and quoted-next-key escape parsing.
		{"redacted_closer_comma_glued_tail", j(`[{"pa`, `ssword":""},[REDACTED]SyntheticSecret99]`), "SyntheticSecret99"},
		{"redacted_closer_comma_bare_tail", j(`[{"pa`, `ssword":""},[REDACTED],SyntheticSecret99]`), "SyntheticSecret99"},
		{"quoted_next_key_escaped_bs_smug", j(`msg="pa`, `ssword="",\"LiveSec999\\":1`), "LiveSec999"},
		{"quoted_next_key_unescaped_quote_smug", j("pa", `ssword="","LiveSec999\":1`), "LiveSec999"},
	}
	for _, tc := range leaks {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Redact(tc.input)
			if got == tc.input || strings.Contains(got, tc.needle) {
				t.Errorf("Redact(%q) = %q; want line redacted without %q", tc.input, got, tc.needle)
			}
		})
	}

	benign := []struct {
		name  string
		input string
	}{
		{"bare_empty_dquote", j("pa", `ssword=""`)},
		{"bare_empty_squote", j("pa", `ssword=''`)},
		{"json_empty_dquote", j(`{"pa`, `ssword": ""}`)},
		{"json_empty_dquote_comma", j(`{"pa`, `ssword": "", "ok": true}`)},
		{"enclosed_squote_in_dquote", j(`cmd="cli --pa`, `ssword ''"`)},
		{"enclosed_dquote_in_squote", j(`cmd='cli --pa`, `ssword ""'`)},
		{"enclosed_raw_prefix_squote_in_dquote", j(`cmd=r"cli --pa`, `ssword ''"`)},
		{"enclosed_after_earlier_squote", j(`note='ok' cmd="cli --pa`, `ssword ''"`)},
		{"empty_dquote_then_space", j("pa", `ssword="" other=hello`)},
		{"empty_dquote_semicolon", j("pa", `ssword=""; user=bob`)},
		{"parenthesized_short_pass", j("(pa", "ssword=abc)")},
		{"double_parenthesized_short_pass", j("((pa", "ssword=abc))")},
		{"double_backslash_before_open_dquote", j(`echo \\"cli --pa`, `ssword ''"`)},
		{"source_concat_closing_dquote", j(`Drifts: []string{"drift tok`, `en=" + tok},`)},
		{"source_concat_closing_squote", j(`msg := 'pa`, `ssword=' + pw`)},
		{"json_compact_empty_quote_next_key", j(`{"pa`, `ssword":"","next":1}`)},
		{"json_array_empty_quote_next_obj", j(`[{"pa`, `ssword":""},{"a":1}]`)},
		{"json_escaped_empty_quote_value", j(`{"msg": "pa`, `ssword=\"\""}`)},
		{"json_escaped_object_empty_pass", j(`{"msg": "{\"pa`, `ssword\":\"\"}"}`)},
		{"contraction_bare_token", j("tok", `en=don't fail`)},
		// Round 4 #3, #11: compact [REDACTED] field sep, escaped empty single quotes, 5-backslash JSON-in-JSON.
		{"json_compact_empty_quote_redacted_sibling", j(`{"pa`, `ssword":"",[REDACTED]}`)},
		{"escaped_squote_empty_pass", j(`msg='{\'pa`, `ssword\': \'\', \'ok\': 1}'`)},
		{"json_in_json_five_backslash_then_empty_pass", j(`{"msg": "{\"note\":\"C:\\\\\",\"pa`, `ssword\":\"\"}"}`)},
		// Round 5 #1b & #13: >=2 and >=3-item compact JSON arrays and multi-[REDACTED] chains stay preserved.
		{"json_compact_array_redacted_2item", j(`[{"pa`, `ssword":"",[REDACTED]},{"ok":1}]`)},
		{"json_compact_array_redacted_3item", j(`[{"pa`, `ssword":"",[REDACTED]},{[REDACTED]},{[REDACTED]},{"ok":1}]`)},
		{"empty_quote_redacted_chain3_clean", j("pa", `ssword="",[REDACTED],[REDACTED],[REDACTED]`)},
		// Round 6 #4 & #10: },[REDACTED] idempotency & valid escaped-backslash quoted next key.
		{"json_closer_comma_redacted_array", j(`[{"pa`, `ssword":""},[REDACTED]]`)},
		{"json_closer_comma_redacted_trailing", j(`{"pa`, `ssword":""},[REDACTED]`)},
		{"json_closer_comma_redacted_next_obj", j(`[{"pa`, `ssword":""},[REDACTED],{"ok":1}]`)},
		{"json_escaped_bs_next_key_clean", j(`{"msg": "{\"pa`, `ssword\":\"\",\"k\\\\\":\"v\"}"}`)},
	}
	for _, tc := range benign {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Redact(tc.input); got != tc.input {
				t.Errorf("Redact(%q) = %q; want unchanged", tc.input, got)
			}
		})
	}
}

func TestRedactSecretScanCursorLinearTime(t *testing.T) {
	t.Parallel()
	j := func(parts ...string) string { return strings.Join(parts, "") }
	cases := []struct {
		name  string
		input string
	}{
		{"repeated_parenthesized_short_pass", strings.Repeat(j("(pa", "ssword=abc) "), longLineRepeatCount)},
		{"repeated_enclosed_empty_quotes", strings.Repeat(j(`cmd="cli --pa`, `ssword ''" `), longLineRepeatCount)},
		{"repeated_escaped_json_and_empty_quotes", strings.Repeat(j(`{\"k\":\"v\"} pa`, `ssword="" `), longLineRepeatCount)},
		{"repeated_redacted_chain_clean", j("pa", `ssword=""`) + strings.Repeat(",[REDACTED]", longLineRepeatCount)},
	}
	start := time.Now()
	for _, tc := range cases {
		if got := Redact(tc.input); got != tc.input {
			t.Errorf("%s: benign line unexpectedly redacted", tc.name)
		}
	}
	if elapsed := time.Since(start); elapsed > longLineLinearBudget {
		t.Errorf("cursor linear-time cases (n=%d) took %v, want < %v", longLineRepeatCount, elapsed, longLineLinearBudget)
	}
}

func TestStepEscapedQuoteEscapeMod4Parity(t *testing.T) {
	t.Parallel()
	// 5 backslashes + quote (\\\\\"): first 4 backslashes advance by 4, leaving \" to close cleanly.
	five := `\\\\\"`
	next, closed := stepEscapedQuoteEscape(five, 0, '"')
	if next != 4 || closed {
		t.Fatalf("stepEscapedQuoteEscape(5bs, 0) = (%d, %v), want (4, false)", next, closed)
	}
	next, closed = stepEscapedQuoteEscape(five, 4, '"')
	if next != 6 || !closed {
		t.Fatalf("stepEscapedQuoteEscape(5bs, 4) = (%d, %v), want (6, true)", next, closed)
	}
	// 7 backslashes + quote (\\\\\\\"): stays open across 4 + 4.
	seven := `\\\\\\\"`
	next, closed = stepEscapedQuoteEscape(seven, 0, '"')
	if next != 4 || closed {
		t.Fatalf("stepEscapedQuoteEscape(7bs, 0) = (%d, %v), want (4, false)", next, closed)
	}
	next, closed = stepEscapedQuoteEscape(seven, 4, '"')
	if next != 8 || closed {
		t.Fatalf("stepEscapedQuoteEscape(7bs, 4) = (%d, %v), want (8, false)", next, closed)
	}
	// Same parity for escaped single quotes.
	fiveSq := `\\\\\'`
	next, closed = stepEscapedQuoteEscape(fiveSq, 0, '\'')
	if next != 4 || closed {
		t.Fatalf("stepEscapedQuoteEscape(5bs sq, 0) = (%d, %v), want (4, false)", next, closed)
	}
	next, closed = stepEscapedQuoteEscape(fiveSq, 4, '\'')
	if next != 6 || !closed {
		t.Fatalf("stepEscapedQuoteEscape(5bs sq, 4) = (%d, %v), want (6, true)", next, closed)
	}
}
