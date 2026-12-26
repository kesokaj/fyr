package readledger

import (
	"slices"
	"testing"
)

func TestRound4DoubleQuoteAndAnsiCTokenizer(t *testing.T) {
	t.Parallel()
	validToks := []struct {
		name string
		in   string
		want []string
	}{
		{"dq_preserve_non_special_backslash", `cat "a\b.go" "a\nb.go"`, []string{"cat", `a\b.go`, `a\nb.go`}},
		{"dq_unescape_four_specials", `cat "a\"b\\c\$d\` + "`" + `e"`, []string{"cat", "a\"b\\c$d`e"}},
		{"dq_line_continuation", "cat \"a\\\nb.go\"", []string{"cat", "ab.go"}},
		{"ansic_simple_escapes", `echo $'\'\"\\\?\a\b\e\E\f\n\r\t\v'`, []string{"echo", "'\"\\?\a\b\x1b\x1b\f\n\r\t\v"}},
		{"ansic_hex_and_octal", `cat $'\x61.go' $'\x9' $'\141.go' $'\61' $'\7' $'\560ush'`, []string{"cat", "a.go", "\t", "a.go", "1", "\a", "push"}},
		{"ansic_unicode", `echo $'\u0061' $'\u41g' $'\u00e9' $'\U0001f600' $'\U0010ffff'`, []string{"echo", "a", "Ag", "é", "😀", string(rune(0x10ffff))}},
		{"ansic_control", `echo $'\cA' $'\ca' $'\c?' $'\c[' $'\c\\' $'\c_'`, []string{"echo", "\x01", "\x01", "\x7f", "\x1b", "\x1c", "\x1f"}},
		{"ansic_backslash_newline_literal", "echo $'a\\\nb' $'c\\\r\nd'", []string{"echo", "a\\\nb", "c\\\r\nd"}},
		{"ansic_unknown_printable_literal", `echo $'a\zb' $'a\8b'`, []string{"echo", `a\zb`, `a\8b`}},
	}
	for _, tc := range validToks {
		got, ok := TokenizeShellSegmentChecked(tc.in)
		if !ok || !slices.Equal(got, tc.want) {
			t.Errorf("%s: TokenizeShellSegmentChecked(%q) = (%#v, %v), want (%#v, true)", tc.name, tc.in, got, ok, tc.want)
		}
	}

	invalidToks := []string{
		`cat $'a.go\0'`, `cat $'a.go\00'`, `cat $'a.go\000'`, `cat $'a.go\400'`,
		`cat $'a.go\x0'`, `cat $'a.go\x00'`, `cat $'a.go\u0'`, `cat $'a.go\u0000'`,
		`cat $'a.go\U0'`, `cat $'a.go\U00000000'`, `cat $'a.go\c@'`, `cat $'a.go\c '`,
		"cat $'a.go\\c`'", `cat $'a.go\ud800'`, `cat $'a.go\udfff'`, `cat $'a.go\U0000d800'`,
		`cat $'a.go\U00110000'`, `cat $'a.go\xg'`, `cat $'a.go\x'`, `cat $'a.go\ug'`,
		`cat $'a.go\u'`, `cat $'a.go\Ug'`, `cat $'a.go\U'`, `cat $'a.go\c'`,
		`cat $'a.go\c\'x'`, "cat $'a.go\\c\n'", "cat $'a.go\\c\x80'",
		"cat a\x00.go", "cat 'a\x00.go'", "cat \"a\x00.go\"", "cat $'a\x00.go'",
		"cat 'unclosed", `cat "unclosed`, `cat "unclosed\`, "cat $'unclosed", `cat $'unclosed\`,
	}
	for _, bad := range invalidToks {
		if got, ok := TokenizeShellSegmentChecked(bad); ok || got != nil {
			t.Errorf("TokenizeShellSegmentChecked(%q) = (%#v, %v), want (nil, false)", bad, got, ok)
		}
	}
}

func TestRound4DoubleQuoteAndAnsiCReadsAndCd(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"dq_backslash_preserved", `cat "a\b.go"`, []BashFileRead{catRead(`a\b.go`)}},
		{"dq_escaped_specials", `cat "a\"b\\c.go"`, []BashFileRead{catRead(`a"b\c.go`)}},
		{"dq_python_join_newline", `python3 -c "print(\"\n\".join(open('a.go').read().splitlines()[10:20]))"`, []BashFileRead{{Tool: "python", Path: "a.go", StartLine: 11, EndLine: 20}}},
		{"ansic_hex_file", `cat $'\x61.go'`, []BashFileRead{catRead("a.go")}},
		{"ansic_octal_file", `cat $'\141.go'`, []BashFileRead{catRead("a.go")}},
		{"ansic_unicode_file", `cat $'\u0061.go' && cat $'\U00000062.go'`, []BashFileRead{catRead("a.go"), catRead("b.go")}},
		{"ansic_cd_parent", `cd sub && cd $'\x2e\x2e' && cat a.go`, []BashFileRead{catRead("a.go")}},
		{"ansic_cd_subdir", `cd $'\x73\x75\x62' && cat a.go`, []BashFileRead{catRead("sub/a.go")}},
		{"ansic_bad_cd_keeps_abs", `cd $'sub\x00' && cat rel.go && cat /abs/a.go`, []BashFileRead{catRead("/abs/a.go")}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		`cat $'a.go\0'`, `cat $'a.go\400'`, `cat $'a.go\x00'`, `cat $'a.go\u0000'`,
		`cat $'a.go\U00000000'`, `cat $'a.go\c@'`, `cat $'a.go\c '`, "cat $'a.go\\c`'",
		`cat $'a.go\ud800'`, `cat $'a.go\U00110000'`, `cat $'a.go\xg'`, `cat $'a.go\ug'`,
		`cat $'a.go\Ug'`, `cat $'a.go\c'`, `cat $'a.go\c\'x'`,
		`cd $'sub\x00' && cat a.go`, `cd $'sub\0' && cat a.go`, `cd $'sub\u0000' && cat a.go`,
		`cd $'sub\U00000000' && cat a.go`, `cd $'sub\c@' && cat a.go`,
		`cd $'\ud800' && cat a.go`, `cd $'\xg' && cat a.go`,
		`$'\x63\x64' $'sub\x00' && cat a.go`,
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
	if dir, unknown := resolveTrackedCdTarget("sub", false, false, []string{"cd", "a\x00b"}); !unknown || dir != "" {
		t.Errorf("resolveTrackedCdTarget(NUL) = (%q, %v), want (\"\", true)", dir, unknown)
	}
	if hd, _, ok := ParseHeredocDelimDetailed("<<$'E\\u004fF'\n", 2); !ok || hd.Word != "EOF" {
		t.Errorf("ParseHeredocDelimDetailed unicode = (%+v, %v), want EOF/true", hd, ok)
	}
	for _, badHD := range []string{"<<$'E\\u000aOF'\n", "<<$'E\\cJOF'\n", "<<$'E\\x00OF'\n", "<<$'E\\ud800OF'\n", "<<$'E\\\nOF'\n"} {
		if _, _, ok := ParseHeredocDelimDetailed(badHD, 2); ok {
			t.Errorf("ParseHeredocDelimDetailed(%q) ok=true, want false", badHD)
		}
	}
}

func TestRound4SedMultiFileAndQuitRules(t *testing.T) {
	t.Parallel()
	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"sed_separate_short", "sed -n -s '1,10p' a.go b.go", []BashFileRead{
			{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 10},
			{Tool: "sed", Path: "b.go", StartLine: 1, EndLine: 10},
		}},
		{"sed_separate_long", "sed -n --separate '1,10p' a.go b.go", []BashFileRead{
			{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 10},
			{Tool: "sed", Path: "b.go", StartLine: 1, EndLine: 10},
		}},
		{"sed_separate_cluster", "sed -ns '1,10p' a.go b.go", []BashFileRead{
			{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 10},
			{Tool: "sed", Path: "b.go", StartLine: 1, EndLine: 10},
		}},
		{"sed_separate_cluster_expr", "sed -sne'1,10p' a.go b.go", []BashFileRead{
			{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 10},
			{Tool: "sed", Path: "b.go", StartLine: 1, EndLine: 10},
		}},
		{"sed_trailing_quit_eq_end", "sed -n '10,50p;50q' a.go", []BashFileRead{{Tool: "sed", Path: "a.go", StartLine: 10, EndLine: 50}}},
		{"sed_trailing_quit_gt_end", "sed -n '10,50p;51q' a.go", []BashFileRead{{Tool: "sed", Path: "a.go", StartLine: 10, EndLine: 50}}},
		{"sed_line1_bare_quit", "sed -n '1p;q' a.go", []BashFileRead{{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 1}}},
		{"sed_multi_expr_trailing_quit", "sed -n -e '1,10p' -e '20,30p;30q' a.go", []BashFileRead{
			{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 10},
			{Tool: "sed", Path: "a.go", StartLine: 20, EndLine: 30},
		}},
		{"pipe_sed_trailing_quit_lossless", "cat a.go | sed -n '1,50p;50q'", []BashFileRead{{Tool: "cat", Path: "a.go", StartLine: 1, EndLine: 50}}},
		{"pipe_sed_early_quit_lossy", "cat a.go | sed -n '1,100p;2q'", []BashFileRead{{Tool: "cat", Path: "a.go", StartLine: 1, LossyPipe: true}}},
		{"pipe_sed_leading_quit_lossy", "cat a.go | sed -n 'q; 1,500p'", []BashFileRead{{Tool: "cat", Path: "a.go", StartLine: 1, LossyPipe: true}}},
		{"pipe_sed_open_end_quit_lossy", "cat a.go | sed -n '1,$p;50q'", []BashFileRead{{Tool: "cat", Path: "a.go", StartLine: 1, LossyPipe: true}}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		"sed -n '1,10p' a.go b.go",
		"sed -n -e '1,10p' a.go b.go",
		"sed -n '1,$p' a.go b.go",
		"sed -n -s '1,10p;11q' a.go b.go",
		"sed -ns '1,10p;10q' a.go b.go",
		"sed -n --separate '1,10p;11q' a.go b.go",
		"sed -n 'q; 1,500p' a.go",
		"sed -n '1q; 1,500p' a.go",
		"sed -n '1,100p;2q' a.go",
		"sed -n '10,50p;1q' a.go",
		"sed -n '10,50p;q' a.go",
		"sed -n '1,10p;11q;20,30p' a.go",
		"sed -n -e '1,10p;11q' -e '20,30p' a.go",
		"sed -n -e '20,30p' -e '1,10p;15q' a.go",
		"sed -n '1,$p;50q' a.go",
		"sed -n '1,10p;+11q' a.go",
		"sed -n '5,+10p' a.go",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
}

func TestRound4StreamRangesSubshellCommentsAndCoLocatedLows(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"disjoint_head_sed_lossy", "head -n 5 a.go | sed -n '10,20p'", []BashFileRead{{Tool: "head", Path: "a.go", StartLine: 1, EndLine: 5, LossyPipe: true}}},
		{"disjoint_head_tail_plus_lossy", "head -n 5 a.go | tail -n +10", []BashFileRead{{Tool: "head", Path: "a.go", StartLine: 1, EndLine: 5, LossyPipe: true}}},
		{"disjoint_stays_lossy_downstream", "head -n 5 a.go | sed -n '10,20p' | head -n 1", []BashFileRead{{Tool: "head", Path: "a.go", StartLine: 1, EndLine: 5, LossyPipe: true}}},
		{"bounded_head_tail_lossy", "head -n 200 a.go | tail -n 5", []BashFileRead{{Tool: "head", Path: "a.go", StartLine: 1, EndLine: 200, LossyPipe: true}}},
		{"bounded_sed_tail_lossy", "sed -n '1,200p' a.go | tail -n 5", []BashFileRead{{Tool: "sed", Path: "a.go", StartLine: 1, EndLine: 200, LossyPipe: true}}},
		{"offset_tail_plus_then_tail_lossy", "tail -n +15 a.go | tail -n 10", []BashFileRead{{Tool: "tail", Path: "a.go", StartLine: 15, LossyPipe: true}}},
		{"valid_head_sed_narrow", "head -n 50 a.go | sed -n '10,20p'", []BashFileRead{{Tool: "head", Path: "a.go", StartLine: 10, EndLine: 20}}},
		{"valid_head_tail_plus_narrow", "head -n 50 a.go | tail -n +10", []BashFileRead{{Tool: "head", Path: "a.go", StartLine: 10, EndLine: 50}}},
		{"subshell_comment_hides_close_paren", "(cat a.go # ) ; cat secret.go\n) && cat ok.go", []BashFileRead{catRead("a.go"), catRead("ok.go")}},
		{"subshell_leading_comment", "(# )\ncat a.go)", []BashFileRead{catRead("a.go")}},
		{"subshell_semi_comment", "(cat a.go;# )\ncat b.go)", []BashFileRead{catRead("a.go"), catRead("b.go")}},
		{"subshell_midword_hash", "(cat a#b.go)", []BashFileRead{catRead("a#b.go")}},
		{"subshell_cont_midword_hash", "(cat a.go\\\n#)", []BashFileRead{catRead("a.go#")}},
		{"grep_E_still_allowed", "grep -E '^' a.go", []BashFileRead{{Tool: "grep", Path: "a.go", StartLine: 1}}},
		{"egrep_E_still_allowed", "egrep -E '^' a.go", []BashFileRead{{Tool: "grep", Path: "a.go", StartLine: 1}}},
		{"stderr_redir_even_backslashes", `cat foo\\ 2>/dev/null`, []BashFileRead{catRead(`foo\`)}},
		{"stderr_redir_escaped_then_real_space", `cat foo\  2>/dev/null`, []BashFileRead{catRead("foo ")}},
		{"head_plus_n_and_tail_minus_n", "head -n +5 a.go && tail -n -5 b.go", []BashFileRead{
			{Tool: "head", Path: "a.go", StartLine: 1, EndLine: 5},
			{Tool: "tail", Path: "b.go", StartLine: -5, TailLines: 5},
		}},
		{"lf_heredoc_ignores_crlf_delim", "cat <<EOF\nbody\nEOF\r\ncat secret.go\nEOF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"lf_tab_heredoc_ignores_crlf_delim", "cat <<-EOF\n\tEOF\r\ncat secret.go\n\tEOF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"crlf_heredoc_accepts_crlf_delim", "cat <<EOF\r\nbody\r\nEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"crlf_multi_heredoc_matches_bash", "cat <<E1 <<E2\r\na\nE1\nb\r\nE2\r\ncat real.go", []BashFileRead{catRead("real.go")}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		"(cat a.go # ) ; cat secret.go\n# )",
		"(cat a.go \\\n# ) ; cat secret.go\n# )",
		"head --10 a.go",
		"head -+5 a.go",
		"tail --10 a.go",
		"tail -+5 a.go",
		"head -0 a.go",
		"tail -0 a.go",
		"head -n ++5 a.go",
		"tail -n --5 a.go",
		"cat a.go | head --10",
		"cat a.go | tail -+5",
		"rg -E '^' a.go",
		"rg -nE '^' a.go",
		"rg -Eutf-8 '^' a.go",
		"rg -E utf-8 '^' a.go",
		`cat foo\ 2>/dev/null`,
		`cat foo\\\ 2>/dev/null`,
		`cat foo\|2>/dev/null`,
		"cat foo\\\t2>/dev/null",
		"cat <<EOF\nbody\nEOF\r\ncat secret.go",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
	if _, ok := SkipHeredocBodiesChecked("body\nEOF\r\nafter", 0, []HeredocDelim{{Word: "EOF"}}); ok {
		t.Error("SkipHeredocBodiesChecked(LF pos=0, EOF\\r\\n) ok=true, want false")
	}
	if _, ok := SkipHeredocBodiesChecked("cat <<EOF\r\nbody\r\nEOF\r\nafter", 11, []HeredocDelim{{Word: "EOF"}}); ok {
		t.Error("SkipHeredocBodiesChecked(Word=EOF, EOF\\r\\n) ok=true, want false")
	}
	if pos, ok := SkipHeredocBodiesChecked("cat <<EOF\r\nbody\r\nEOF\r\nafter", 11, []HeredocDelim{{Word: "EOF\r"}}); !ok || pos != 22 {
		t.Errorf("SkipHeredocBodiesChecked(Word=EOF\\r) = (%d, %v), want (22, true)", pos, ok)
	}
}

func TestRound4StdinRedirectReads(t *testing.T) {
	t.Parallel()
	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"cat_spaced", "cat < file.go", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1}}},
		{"cat_attached", "cat <file.go", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1}}},
		{"cat_flags", "cat -n < file.go", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1}}},
		{"cat_leading_redir", "< file.go cat", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1}}},
		{"head_spaced", "head -n 20 < file.go", []BashFileRead{{Tool: "head", Path: "file.go", StartLine: 1, EndLine: 20}}},
		{"head_attached", "head -n 20 <file.go", []BashFileRead{{Tool: "head", Path: "file.go", StartLine: 1, EndLine: 20}}},
		{"tail_spaced", "tail -n 30 < file.go", []BashFileRead{{Tool: "tail", Path: "file.go", StartLine: -30, TailLines: 30}}},
		{"nl_spaced", "nl -ba < file.go", []BashFileRead{{Tool: "nl", Path: "file.go", StartLine: 1}}},
		{"bat_range", "bat -r 5:25 < file.go", []BashFileRead{{Tool: "bat", Path: "file.go", StartLine: 5, EndLine: 25}}},
		{"sed_range", "sed -n '1,10p' < file.go", []BashFileRead{{Tool: "sed", Path: "file.go", StartLine: 1, EndLine: 10}}},
		{"sed_quit_attached", "sed -n '1,10p;11q' <file.go", []BashFileRead{{Tool: "sed", Path: "file.go", StartLine: 1, EndLine: 10}}},
		{"sed_expr_flag", "sed -n -e '1,10p' < file.go", []BashFileRead{{Tool: "sed", Path: "file.go", StartLine: 1, EndLine: 10}}},
		{"quoted_space_path", `cat < "my dir/a.go"`, []BashFileRead{{Tool: "cat", Path: "my dir/a.go", StartLine: 1}}},
		{"quoted_lt_path", `cat < 'a<b.go'`, []BashFileRead{{Tool: "cat", Path: "a<b.go", StartLine: 1}}},
		{"cd_prefix", "cd sub && cat < file.go", []BashFileRead{{Tool: "cat", Path: "sub/file.go", StartLine: 1}}},
		{"pipe_narrow", "cat < file.go | head -n 20", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1, EndLine: 20}}},
		{"pipe_lossy", "cat < file.go | grep foo", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1, LossyPipe: true}}},
		{"pipe_measure", "cat < file.go | wc -l", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1, LossyPipe: true, MeasureOnly: true}}},
		{"with_stderr_after", "cat < file.go 2>/dev/null", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1}}},
		{"with_stderr_before", "cat 2>/dev/null < file.go", []BashFileRead{{Tool: "cat", Path: "file.go", StartLine: 1}}},
		{"chain_two_stdin_reads", "cat < a.go && cat < b.go", []BashFileRead{{Tool: "cat", Path: "a.go", StartLine: 1}, {Tool: "cat", Path: "b.go", StartLine: 1}}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		"cat <<EOF",
		"cat <<EOF\nhi\nEOF",
		"cat <<<hi",
		"cat <&3",
		"cat <(cmd)",
		"cat <> file.go",
		"cat < $VAR",
		`cat < "$VAR"`,
		"cat < *.go",
		"cat < a?.go",
		"cat < [ab].go",
		"cat < ~/a.go",
		"cat a.go < b.go",
		"cat < a.go b.go",
		"cat < a.go < b.go",
		"cat - < b.go",
		"cat < -",
		"cat < ''",
		"cat <",
		"cat 3< file.go",
		"cat 0< file.go",
		"head -n 20 a.go < b.go",
		"sed -n '1,10p' a.go < b.go",
		"cat a.go | head -n 20 < b.go",
		"cat < a.go > out.txt",
		"cat < a.go >> out.txt",
		"cat < a.go >| out.txt",
		"cat < a.go > out.txt && cat b.go",
		"cat < 2>/dev/null",
		"cat <2>/dev/null",
		"cat < 2>&1",
		"grep '^' < a.go",
		"awk '1' < a.go",
		"< file.go",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
}
