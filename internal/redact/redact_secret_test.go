package redact

import (
	"strings"
	"testing"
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
		// S6(1): unbalanced ')' in short bare passwords.
		{"short_bare_double_paren", j("pa", "ssword=ab))"), "ab))"},
		{"short_bare_single_paren", j("pa", "ssword=abc)"), "abc)"},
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
		{"source_concat_closing_dquote", j(`Drifts: []string{"drift tok`, `en=" + tok},`)},
		{"source_concat_closing_squote", j(`msg := 'pa`, `ssword=' + pw`)},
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
