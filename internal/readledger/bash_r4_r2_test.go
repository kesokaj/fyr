package readledger

import (
	"slices"
	"testing"
)

func TestRound4R2HeredocCRLFExactBashParity(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }

	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"crlf_exact_delim", "cat <<EOF\r\nbody\r\nEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"crlf_delim_ignores_bare_lf_term", "cat <<EOF\r\nbody\nEOF\ncat fake.go\nEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"space_before_crlf_ignores_crlf_term", "cat <<EOF \r\nbody\r\nEOF\r\ncat fake.go\nEOF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"comment_crlf_ignores_crlf_term", "cat <<EOF #\r\nbody\r\nEOF\r\ncat fake.go\nEOF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"ansic_cr_delim_with_crlf_comment", "cat <<$'EOF\\r' #\r\nbody\r\nEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"single_quoted_cr_delim_with_crlf_comment", "cat <<'EOF\r' #\r\nbody\r\nEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"single_quoted_delim_followed_by_crlf", "cat <<'EOF'\r\nbody\nEOF\ncat fake.go\nEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"tab_strip_crlf_exact", "cat <<-EOF\r\n\tbody\r\n\tEOF\r\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"multi_heredoc_mixed_lf_and_crlf", "cat <<E1 <<E2\r\na\nE1\nb\r\nE2\r\ncat real.go", []BashFileRead{catRead("real.go")}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		"cat <<EOF\r\nbody\nEOF\ncat fake.go",
		"cat <<EOF \r\nbody\r\nEOF\r\ncat fake.go",
		"cat <<EOF #\r\nbody\r\nEOF\r\ncat fake.go",
		"cat <<E1 <<E2\r\na\r\nE1\r\nb\r\nE2\r\ncat fake.go",
		"cat <<$'EOF\\r' #\r\nbody\nEOF\ncat fake.go",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}

	// Single-delimiter and multi-delimiter SkipHeredocBodiesChecked calls stay consistent.
	body := "a\nE1\nb\r\nE2\r\nafter"
	d1, d2 := HeredocDelim{Word: "E1"}, HeredocDelim{Word: "E2\r"}
	p1, ok1 := SkipHeredocBodiesChecked(body, 0, []HeredocDelim{d1})
	p2, ok2 := SkipHeredocBodiesChecked(body, p1, []HeredocDelim{d2})
	pAll, okAll := SkipHeredocBodiesChecked(body, 0, []HeredocDelim{d1, d2})
	if !ok1 || !ok2 || !okAll || p2 != pAll || body[pAll:] != "after" {
		t.Errorf("single vs batch heredoc skip mismatch: (%d,%v)->(%d,%v) vs (%d,%v)", p1, ok1, p2, ok2, pAll, okAll)
	}
}

func TestRound4R2CRLFContinuationDualDialectParity(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	lossyCat := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1, LossyPipe: true} }

	// Checked tokenizer fails closed on dialect-ambiguous \<CRLF> while unchecked preserves compatibility.
	for _, ambig := range []string{
		"ca\\\r\nt a.go",
		"cmd \\\r\narg .",
		"cat \"a\\\r\nb.go\"",
		"echo $\\\r\n'x'",
		"echo ${a\\\r\nb}",
		"echo \"${a\\\r\nb}\"",
	} {
		if got, ok := TokenizeShellSegmentChecked(ambig); ok || got != nil {
			t.Errorf("TokenizeShellSegmentChecked(%q) = (%#v, %v), want (nil, false)", ambig, got, ok)
		}
	}
	if got, ok := TokenizeShellSegmentChecked("cat 'a\\\r\nb.go'"); !ok || !slices.Equal(got, []string{"cat", "a\\\r\nb.go"}) {
		t.Errorf("TokenizeShellSegmentChecked(sq crlf) = (%#v, %v), want literal", got, ok)
	}

	validReads := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"posix_lf_split_catches_hidden_cmd", "echo a\\\r\ncat secret.go", []BashFileRead{catRead("secret.go")}},
		{"posix_lf_split_with_cd_prefix", "cd sub && echo a\\\r\ncat secret.go", []BashFileRead{catRead("sub/secret.go")}},
		{"posix_lf_split_in_subshell", "(echo a\\\r\ncat secret.go)", []BashFileRead{catRead("secret.go")}},
		{"posix_lf_split_after_and_and", "echo a &&\\\r\ncat secret.go", []BashFileRead{catRead("secret.go")}},
		{"posix_lf_split_dedups_shared_read", "cat a.go && echo b\\\r\ncat secret.go", []BashFileRead{catRead("a.go"), catRead("secret.go")}},
		{"sq_crlf_no_duplicate", "cat 'a\\\r\nb.go'", []BashFileRead{catRead("a\\\r\nb.go")}},
		{"dq_crlf_literal_path_not_elided", "cat \"a\\\r\nb.go\"", []BashFileRead{catRead("a\\\r\nb.go")}},
		{"dq_crlf_head_literal_path_not_elided", "head -n 5 \"a\\\r\nb.go\"", []BashFileRead{{Tool: "head", Path: "a\\\r\nb.go", StartLine: 1, EndLine: 5}}},
		{"dq_crlf_skipped_but_later_cmd_tracked", "echo \"a\\\r\nb\" && cat real.go", []BashFileRead{catRead("real.go")}},
		{"crlf_cont_compat_preserved", "ca\\\r\nt a.go", []BashFileRead{lossyCat("a.go")}},
	}
	for _, tc := range validReads {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		"echo a > b.go\\\r\ncat b.go",
		"echo a\\\r\n> b.go && cat b.go",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
}

func TestRound4R2NULBraceParamExpansionsAndAnsiCDEL(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }

	invalidToks := []string{
		"cat a\\\x00.go",
		"cat \"a\\\x00.go\"",
		"echo ${a\x00b}",
		"echo \"${a\x00b}\"",
		"echo ${a\\\x00b}",
		"cat ${unclosed",
		"cat ${a'unclosed}",
		"cat \"${unclosed\"",
		"cat \"${x:-don't}\"",
		"cat a.go\\",
		"cat $'a.go\\c\x7f'",
	}
	for _, bad := range invalidToks {
		if got, ok := TokenizeShellSegmentChecked(bad); ok || got != nil {
			t.Errorf("TokenizeShellSegmentChecked(%q) = (%#v, %v), want (nil, false)", bad, got, ok)
		}
	}

	badHeredocs := []string{
		"<<E\x00OF\n",
		"<<'E\x00OF'\n",
		"<<\"E\x00OF\"\n",
		"<<E\\\x00OF\n",
		"<<\"E\\\x00OF\"\n",
		"<<$'E\\c\x7fOF'\n",
	}
	for _, hd := range badHeredocs {
		if _, _, ok := ParseHeredocDelimDetailed(hd, 2); ok {
			t.Errorf("ParseHeredocDelimDetailed(%q) ok=true, want false", hd)
		}
	}

	mustRejectReads := []string{
		"cat a\\\x00.go",
		"cat \"a\\\x00.go\"",
		"cat $'a.go\\c\x7f'",
		"cat {a.go,b.go}",
		"cat {a.go,/dev/null}",
		"cat a{1,2}.go",
		"cat a}.go",
		"cat ~/a.go",
		"cat ~+/a.go",
		"cat ~-/a.go",
		"cat \\\n~/a.go",
		"cat a.go\\",
	}
	for _, cmd := range mustRejectReads {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}

	validReads := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"midword_tilde_allowed", "cat a~b.go", []BashFileRead{catRead("a~b.go")}},
		{"escaped_tilde_allowed", `cat \~/a.go`, []BashFileRead{catRead("~/a.go")}},
		{"escaped_braces_allowed", `cat \{a,b\}.go`, []BashFileRead{catRead("{a,b}.go")}},
		{"quoted_braces_and_tilde_allowed", `cat '{a,b}.go' "~/c.go"`, []BashFileRead{catRead("{a,b}.go"), catRead("~/c.go")}},
	}
	for _, tc := range validReads {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	if _, _, unsafe := stepDoubleQuotedUnsafe("a\x00b\"", 1, true); !unsafe {
		t.Error("stepDoubleQuotedUnsafe(NUL) unsafe=false, want true")
	}
	if _, _, unsafe := stepDoubleQuotedUnsafe("a\\\x00b\"", 1, true); !unsafe {
		t.Error("stepDoubleQuotedUnsafe(escaped NUL) unsafe=false, want true")
	}
	if _, _, unsafe := stepDoubleQuotedUnsafe("a\\\r\nb\"", 1, true); !unsafe {
		t.Error("stepDoubleQuotedUnsafe(dq crlf) unsafe=false, want true")
	}
}

func TestRound4R2AwkSafetyAndCoLocatedLows(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	lossyCat := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1, LossyPipe: true} }
	measureCat := func(p string) BashFileRead {
		return BashFileRead{Tool: "cat", Path: p, StartLine: 1, LossyPipe: true, MeasureOnly: true}
	}

	mustReject := []string{
		// Awk @load/@include and variable overrides.
		`cat a.go | awk '@load "filefuncs"'`,
		`cat a.go | awk '@LOAD "filefuncs"'`,
		`cat a.go | awk '@ load "filefuncs"'`,
		`cat a.go | awk '@include "evil.awk"'`,
		`cat a.go | awk '@INCLUDE "evil.awk"'`,
		`cat a.go | awk '@ include "evil.awk"'`,
		`cat a.go | awk -- '@load "filefuncs"'`,
		`awk '@load "filefuncs" {print}' a.go`,
		`awk '@include "evil.awk" {print}' a.go`,
		`awk -v RS=NONE 'NR==1' a.go`,
		`awk -vRS=NONE 'NR==1' a.go`,
		`awk --assign NR=999 'NR==1' a.go`,
		`awk --assign=NR=999 'NR==1' a.go`,
		`awk 'FNR==1' RS=NONE a.go`,
		`awk 'NR>=1 && NR<=10' NR=50 a.go`,
		`awk -- 'FNR==1' RS=NONE a.go`,
		// rg -h / -G.
		"rg -h '^' a.go",
		"rg -nh '^' a.go",
		"rg -G '^' a.go",
		"rg -nG '^' a.go",
		// Repeated builtin/command wrappers on unknown cd.
		`command -p cd "$DIR" && cat a.go`,
		`builtin builtin cd "$DIR" && cat a.go`,
		`builtin command -p -- builtin cd "$DIR" && cat a.go`,
		`builtin 2>/dev/null cd sub && cat a.go`,
		// Chained TrimPrefix double-prefixed flags.
		"bat --line-range=-r1:10 a.go",
		"bat -r--line-range=1:10 a.go",
		"head -n--lines=5 a.go",
		"head --lines=-n5 a.go",
		"tail -n--lines=5 a.go",
		"tail --lines=-n5 a.go",
		// /dev/null prefix write-redirect boundary.
		"echo hi > /dev/null_copy; cat a.go",
		"echo hi > /dev/null/foo && cat a.go",
		"echo hi > /dev/null#x && cat a.go",
		"echo hi >&10 && cat a.go",
		// Pipe filter abbreviated long options, clustered -e, and jq arg bounds.
		"cat a.go | sort --out=out.txt",
		"cat a.go | sort --o=out.txt",
		"cat a.go | sort --comp=sh",
		"cat a.go | sort --files0=list.txt",
		"cat a.go | sort --random-source=/dev/zero",
		"cat a.go | sort -k",
		"cat a.go | sort --key",
		"cat a.go | wc --files0=list.txt",
		"cat a.go | wc --fi=list.txt",
		"cat a.go | wc --f=list.txt",
		"cat a.go | grep -nefoo other.go",
		"cat a.go | grep -ne foo other.go",
		"cat a.go | grep -ne",
		"cat a.go | grep --reg=foo other.go",
		"cat a.go | grep -nf pats.txt",
		"cat a.go | rg -nefoo other.go",
		"cat a.go | jq --arg",
		"cat a.go | jq --arg k",
		"cat a.go | jq --argjson k",
		"cat a.go | jq --indent",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}

	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"awk_field_sep_still_allowed", "awk -F: 'NR>=1 && NR<=10' a.go", []BashFileRead{{Tool: "awk", Path: "a.go", StartLine: 1, EndLine: 10}}},
		{"awk_pipe_assign_still_lossy", "cat a.go | awk -v sep=: '{print $1 sep $2}'", []BashFileRead{lossyCat("a.go")}},
		{"grep_h_and_G_still_allowed", "grep -hG '^' a.go", []BashFileRead{{Tool: "grep", Path: "a.go", StartLine: 1}}},
		{"command_p_cd_tracks_dir", "command -p cd sub && cat a.go", []BashFileRead{catRead("sub/a.go")}},
		{"repeated_builtin_cd_tracks_dir", "builtin command -p -- builtin cd sub && cat a.go", []BashFileRead{catRead("sub/a.go")}},
		{"command_v_cd_not_dir_change", "command -v cd && cat a.go", []BashFileRead{catRead("a.go")}},
		{"bat_and_head_valid_flags", "bat --line-range=2:8 a.go && head --lines=5 b.go", []BashFileRead{
			{Tool: "bat", Path: "a.go", StartLine: 2, EndLine: 8},
			{Tool: "head", Path: "b.go", StartLine: 1, EndLine: 5},
		}},
		{"benign_dev_null_boundary_allowed", "echo hi > /dev/null && cat a.go", []BashFileRead{catRead("a.go")}},
		{"sort_safe_long_and_short_flags", "cat a.go | sort -u --numeric-sort --key=1,1", []BashFileRead{lossyCat("a.go")}},
		{"wc_safe_long_and_short_flags", "cat a.go | wc --lines -c", []BashFileRead{measureCat("a.go")}},
		{"grep_clustered_e_stdin_only", "cat a.go | grep -nefoo", []BashFileRead{lossyCat("a.go")}},
		{"grep_e_with_f_in_pattern", "cat a.go | grep -efoo", []BashFileRead{lossyCat("a.go")}},
		{"jq_valid_arg_and_indent", "cat a.go | jq --arg k v --indent 2 '.'", []BashFileRead{lossyCat("a.go")}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}
}

func TestRound4R2IONumberLineContAndBareCRRedirectParity(t *testing.T) {
	t.Parallel()

	// POSIX \<LF> line continuations inside or after an IO_NUMBER attach the digits
	// to '<' (e.g. fd 20<), not stdin redirect; must not emit a false-positive read.
	for _, cmd := range []string{
		"head -n 20\\\n< file.go",
		"head -n 2\\\n0\\\n< file.go",
		"2\\\n< file.go",
	} {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty (IO_NUMBER across line continuation)", cmd, got)
		}
		if _, _, _, ok := splitReadOnlyPipeStages(cmd, false); ok {
			t.Errorf("splitReadOnlyPipeStages(%q) ok=true, want false (IO_NUMBER across line continuation)", cmd)
		}
	}

	// Space before \<LF> separates argument 20 from '<', so stdin redirect still parses.
	wantHead := []BashFileRead{{Tool: "head", Path: "file.go", StartLine: 1, EndLine: 20}}
	if got := ParseBashFileReads("head -n 20 \\\n< file.go"); !slices.Equal(got, wantHead) {
		t.Errorf("space before line-cont stdin redirect = %+v, want %+v", got, wantHead)
	}

	// Bare CR (not followed by LF) is part of the POSIX word, never a redirect terminator.
	wantBareCR := []BashFileRead{{Tool: "cat", Path: "a.go\rbar.go", StartLine: 1}}
	if got := ParseBashFileReads("cat < a.go\rbar.go"); !slices.Equal(got, wantBareCR) {
		t.Errorf("bare CR inside redirect target = %+v, want %+v", got, wantBareCR)
	}
	// CRLF still terminates a stdin redirect cleanly.
	wantCRLF := []BashFileRead{{Tool: "cat", Path: "a.go", StartLine: 1}}
	if got := ParseBashFileReads("cat < a.go\r\n"); !slices.Equal(got, wantCRLF) {
		t.Errorf("CRLF after redirect target = %+v, want %+v", got, wantCRLF)
	}
}

func TestRound4R3POSIXLFHelpersSubshellAndLossyMerge(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	lossyCat := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1, LossyPipe: true} }

	if next, ok := SkipLineContinuationLF("a\\\nb", 1); !ok || next != 2 {
		t.Errorf("SkipLineContinuationLF(LF) = (%d, %v), want (2, true)", next, ok)
	}
	if next, ok := SkipLineContinuationLF("a\\\r\nb", 1); ok || next != 1 {
		t.Errorf("SkipLineContinuationLF(CRLF) = (%d, %v), want (1, false)", next, ok)
	}
	if next, ok := SkipLineContinuationLF("\\\n", -1); ok || next != -1 {
		t.Errorf("SkipLineContinuationLF(neg) = (%d, %v), want (-1, false)", next, ok)
	}
	if got := SkipLineContinuationsLF("\\\n\\\r\nx", 0); got != 2 {
		t.Errorf("SkipLineContinuationsLF(LF+CRLF) = %d, want 2", got)
	}

	if hd, _, ok := ParseHeredocDelimDetailedLF("<<E\\\nOF\nbody", 2); !ok || hd.Word != "EOF" {
		t.Errorf("ParseHeredocDelimDetailedLF(LF) = (%+v, %v), want EOF", hd, ok)
	}
	smuggle := "<<EOF\\\r\nEOF\r\ncmd\nEOFEOF\r\n"
	if hd, next, ok := ParseHeredocDelimDetailedLF(smuggle, 2); !ok || hd.Word != "EOF\r" || smuggle[next] != '\n' {
		t.Errorf("ParseHeredocDelimDetailedLF(CRLF smuggle) = (%+v, %d, %v), want Word=EOF\\r at newline", hd, next, ok)
	}
	if _, _, ok := ParseHeredocDelimDetailedLF("<<\"E\\\r\nOF\"\n", 2); ok {
		t.Error("ParseHeredocDelimDetailedLF(dq CRLF) ok=true, want false")
	}

	cases := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"subshell_crlf_comment_catches_inner_read", "(echo a\\\r\n# )\ncat secret.go\n)", []BashFileRead{catRead("secret.go")}},
		{"subshell_crlf_comment_no_trailing_nl", "(echo a\\\r\n# )\ncat secret.go)", []BashFileRead{catRead("secret.go")}},
		{"subshell_crlf_comment_outer_not_lossless", "(echo a\\\r\n# ) && cat b.go", []BashFileRead{lossyCat("b.go")}},
		{"heredoc_crlf_pass1_only_not_lossless", "cat <<END\\\r\n ; cat secret.go\nEND\nEND\r\n", []BashFileRead{lossyCat("secret.go")}},
		{"split_cmd_crlf_pass1_only_not_lossless", "ca\\\r\nt secret.go", []BashFileRead{lossyCat("secret.go")}},
		{"mixed_matched_lossless_and_pass1_lossy", "cat a.go && ca\\\r\nt secret.go", []BashFileRead{catRead("a.go"), lossyCat("secret.go")}},
	}
	for _, tc := range cases {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	if got := mergeDualDialectReads([]BashFileRead{catRead("a.go")}, []BashFileRead{lossyCat("a.go")}); !slices.Equal(got, []BashFileRead{lossyCat("a.go")}) {
		t.Errorf("mergeDualDialectReads(lossless vs lossy) = %+v, want single lossy read", got)
	}
}

func TestRound4R4POSIXLFQuoteBraceAndSubshellParity(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }

	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"dq_dollar_crlf_paren", "echo \"$\\\r\n(x)\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_dollar_crlf_open_paren", "echo \"$\\\r\n(\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_dollar_crlf_brace", "echo \"$\\\r\n{a\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"subshell_dq_dollar_crlf_paren", "(echo \"$\\\r\n(x)\" && cat secret.go)", []BashFileRead{catRead("secret.go")}},
		{"subshell_dq_dollar_crlf_brace", "(echo \"$\\\r\n{a\" && cat secret.go)", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_ansic_crlf", "echo ${a:-$\\\r\n'\\'} ; cat secret.go # '}", []BashFileRead{catRead("secret.go")}},
		{"subshell_unquoted_brace_ansic_crlf", "(echo ${a:-$\\\r\n'\\'} ; cat secret.go # '}\n)", []BashFileRead{catRead("secret.go")}},
		{"dq_dollar_crlf_brace_hiding_subshell", "echo \"$\\\r\n{a\" ; (cat secret.go) ; echo \"b}\"", []BashFileRead{catRead("secret.go")}},
		{"dq_dollar_crlf_brace_hiding_cmd", "echo \"$\\\r\n{a\" ; cat secret.go ; echo \"b}\"", []BashFileRead{catRead("secret.go")}},
		{"subshell_dq_dollar_crlf_brace_hiding_cmd", "(echo \"$\\\r\n{a\" ; cat secret.go ; echo \"b}\")", []BashFileRead{catRead("secret.go")}},
		{"dq_brace_inner_dq_dollar_crlf_paren", "echo \"${a:-\"$\\\r\n(x)\"}\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_brace_inner_dq_dollar_crlf_brace", "echo \"${a:-\"$\\\r\n{b\"}\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_brace_inner_dollar_crlf_paren", "echo \"${a:-$\\\r\n(x)}\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_brace_inner_dollar_crlf_brace", "echo \"${a:-$\\\r\n{b}\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_inner_dollar_crlf_paren", "echo ${a:-$\\\r\n(x)} && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_inner_dollar_crlf_brace", "echo ${a:-$\\\r\n{b} && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_nested_dq_dollar_crlf_paren", "echo ${a:-\"$\\\r\n(x)\"} && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_brace_inner_crlf_escape", "echo \"${a:-x\\\r\n}\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_inner_crlf_escape", "echo ${a:-x\\\r\n} && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_nested_dq_crlf_escquote", "echo ${a:-\"x\\\r\n\\\"\"} && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_dollar_crlf_sq_semi", "echo $\\\r\n'\\' ; cat secret.go # '", []BashFileRead{catRead("secret.go")}},
		{"dq_dollar_lf_then_crlf_paren", "echo \"$\\\n\\\r\n(x)\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"dq_dollar_lf_then_crlf_brace", "echo \"$\\\n\\\r\n{a\" && cat secret.go", []BashFileRead{catRead("secret.go")}},
		{"unquoted_brace_lf_then_crlf_ansic", "echo ${a:-$\\\n\\\r\n'\\'} ; cat secret.go # '}", []BashFileRead{catRead("secret.go")}},
		{"env_dq_dollar_crlf_brace_cd_abs_only", "FOO=\"$\\\r\n{a\" cd sub && cat rel.go && cat /abs/secret.go", []BashFileRead{catRead("/abs/secret.go")}},
		{"env_unquoted_brace_ansic_crlf_cd_abs_only", "FOO=${a:-$\\\r\n'\\'} cd sub && cat rel.go && cat /abs/secret.go # '}", []BashFileRead{catRead("/abs/secret.go")}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustReject := []string{
		"echo \"$\\\r\n{a\" > secret.go && cat secret.go",
		"export a=\"$\\\r\n{a\" > secret.go && cat secret.go",
		"cat <<EOF \"$\\\r\n{a\" > secret.go\nEOF\ncat secret.go",
		"FOO=\"$\\\r\n{a\" cd sub && cat secret.go",
		"FOO=${a:-$\\\r\n'\\'} cd sub && cat secret.go # '}",
		"echo \"${a:-$(echo \"$\\\r\n{a\")}\" && cat secret.go",
		"echo \"${a:-`echo x\\\r\n`}\" && cat secret.go",
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}

	// Direct unit assertions on exported POSIX \<LF>-only quote/brace helpers.
	if idx, q := AdvanceShellQuoteLF("\"$\\\r\n{a\" && cat b", 1, '"'); idx != 1 || q != '"' {
		t.Errorf("AdvanceShellQuoteLF($\\\\r\\n{) = (%d, %q), want (1, '\"')", idx, q)
	}
	if idx, q := AdvanceShellQuoteLF("\"a\\\r\nb\"", 2, '"'); idx != 3 || q != '"' {
		t.Errorf("AdvanceShellQuoteLF(\\\\r\\n) = (%d, %q), want (3, '\"')", idx, q)
	}
	if idx, q := AdvanceShellQuoteLF("\"a\\\nb\"", 2, '"'); idx != 3 || q != '"' {
		t.Errorf("AdvanceShellQuoteLF(\\\\n) = (%d, %q), want (3, '\"')", idx, q)
	}
	if end, hasSub, ok := ScanDoubleQuotedBraceParamLF("a:-$\\\r\n(x)} rest", 0); !ok || hasSub || end != 11 {
		t.Errorf("ScanDoubleQuotedBraceParamLF($\\\\r\\n() = (%d, %v, %v), want (11, false, true)", end, hasSub, ok)
	}
	if end, hasSub, ok := ScanDoubleQuotedBraceParamLF("a:-$\\\r\n{b} rest", 0); !ok || hasSub || end != 10 {
		t.Errorf("ScanDoubleQuotedBraceParamLF($\\\\r\\n{) = (%d, %v, %v), want (10, false, true)", end, hasSub, ok)
	}
	if end, hasSub, ok := ScanDoubleQuotedBraceParamLF("a:-x\\\r\n} rest", 0); !ok || hasSub || end != 8 {
		t.Errorf("ScanDoubleQuotedBraceParamLF(escape \\\\r\\n) = (%d, %v, %v), want (8, false, true)", end, hasSub, ok)
	}
	unqBrace := "a:-$\\\r\n'\\'} ; cat secret.go # '}"
	if end, hasSub, ok := ScanUnquotedBraceParamLF(unqBrace, 0); !ok || hasSub || unqBrace[end:] != " ; cat secret.go # '}" {
		t.Errorf("ScanUnquotedBraceParamLF(ansic crlf) = (%d, %v, %v) tail=%q", end, hasSub, ok, unqBrace[end:])
	}
	if end, hasSub, ok := ScanUnquotedBraceParamLF("a:-$\\\r\n(x)} rest", 0); !ok || hasSub || end != 11 {
		t.Errorf("ScanUnquotedBraceParamLF($\\\\r\\n() = (%d, %v, %v), want (11, false, true)", end, hasSub, ok)
	}
	if _, hasSub, ok := ScanDoubleQuotedBraceParamLF("a:-`echo hi\\\r\n`} rest", 0); !ok || !hasSub {
		t.Errorf("ScanDoubleQuotedBraceParamLF(backtick crlf) = (hasSub=%v, ok=%v), want (true, true)", hasSub, ok)
	}
}

func TestRound4R5POSIXLFStageAndDoubleQuoteCRLFParity(t *testing.T) {
	t.Parallel()
	lossyCat := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1, LossyPipe: true} }

	valid := []struct {
		name string
		cmd  string
		want []BashFileRead
	}{
		{"cat_pipe_grep_v_dq_crlf", "cat secret.go | grep -v \"a\\\r\nb\"", []BashFileRead{lossyCat("secret.go")}},
		{"cat_pipe_awk_v_dq_crlf", "cat secret.go | awk -v x=\"a\\\r\nb\" '1'", []BashFileRead{lossyCat("secret.go")}},
		{"awk_field_sep_dq_crlf", "awk -F \"a\\\r\nb\" '1' secret.go", []BashFileRead{{Tool: "awk", Path: "secret.go", StartLine: 1}}},
		{"sed_pipe_grep_v_dq_crlf", "sed -n '1,10p' secret.go | grep -v \"a\\\r\nb\"", []BashFileRead{{Tool: "sed", Path: "secret.go", StartLine: 1, EndLine: 10, LossyPipe: true}}},
		{"multi_stage_pipe_dq_crlf", "cat secret.go | grep -v \"a\\\r\nb\" | head -n 5", []BashFileRead{lossyCat("secret.go")}},
	}
	for _, tc := range valid {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ParseBashFileReads(%q) = %+v, want %+v", tc.name, tc.cmd, got, tc.want)
		}
	}

	mustDeny := []string{
		"cat secret.go | grep -v \"a\\\r\n$X\"",
		"cat secret.go | grep -v \"a\\\r\n$(id)\"",
		"cat secret.go | grep -v \"a\\\r\n`id`\"",
		"cat secret.go | grep -v \"a\\\r\nb",
		"cat secret.go | grep -v \"a\\\r\n\x00b\"",
		"cat secret.go | tee \"a\\\r\nb\"",
		"awk -v x=\"a\\\r\nb\" '1' secret.go",
	}
	for _, cmd := range mustDeny {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}

	if next, closed, unsafe := stepDoubleQuotedUnsafe("a\\\r\nb\"", 1, false); next != 2 || closed || unsafe {
		t.Errorf("stepDoubleQuotedUnsafe(lf dq crlf) = (%d, %v, %v), want (2, false, false)", next, closed, unsafe)
	}
	if _, _, unsafe := stepDoubleQuotedUnsafe("a\\\x00b\"", 1, false); !unsafe {
		t.Error("stepDoubleQuotedUnsafe(lf escaped NUL) unsafe=false, want true")
	}
	if hasUnsafeReadExpansionOrGlob("cat a\\\r\nb.go", false) || !hasUnsafeReadExpansionOrGlob("cat a\\\r\nb.go", true) {
		t.Error("hasUnsafeReadExpansionOrGlob unquoted \\r\\n mode mismatch")
	}
	if !hasUnsafeReadExpansionOrGlob("cat a\\\r\n~foo", false) {
		t.Error("hasUnsafeReadExpansionOrGlob(lf unquoted \\r\\n~foo) = false, want true")
	}
	stages, _, _, ok := splitReadOnlyPipeStages("cat secret.go | grep -v \"a\\\r\nb\"", false)
	if !ok || len(stages) != 2 || !slices.Equal(stages[0], []string{"cat", "secret.go"}) || !slices.Equal(stages[1], []string{"grep", "-v", "a\\\r\nb"}) {
		t.Errorf("splitReadOnlyPipeStages(lf dq crlf) = (%#v, %v), want literal grep arg", stages, ok)
	}
	if _, _, _, crlfOK := splitReadOnlyPipeStages("cat secret.go | grep -v \"a\\\r\nb\"", true); crlfOK {
		t.Error("splitReadOnlyPipeStages(crlf dq crlf) ok=true, want false")
	}
}
