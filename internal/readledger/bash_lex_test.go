package readledger

import (
	"slices"
	"testing"
)

func TestSkipLineContinuationBoundsAndGuard(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, s string
		i, want int
		ok      bool
	}{
		{"neg", "\\\n", -1, -1, false}, {"eof", "\\\n", 2, 2, false}, {"past", "\\\n", 5, 5, false},
		{"non_bs_lf", "a\n", 0, 0, false}, {"non_bs_crlf", "a\r\n", 0, 0, false},
		{"bs_char", "\\x", 0, 0, false}, {"trailing_bs", "\\", 0, 0, false},
		{"valid_lf", "a\\\nb", 1, 2, true}, {"valid_crlf", "a\\\r\nb", 1, 3, true},
	}
	for _, tc := range cases {
		if gotI, gotOK := SkipLineContinuation(tc.s, tc.i); gotI != tc.want || gotOK != tc.ok {
			t.Errorf("%s: SkipLineContinuation(%q, %d) = (%d, %v), want (%d, %v)", tc.name, tc.s, tc.i, gotI, gotOK, tc.want, tc.ok)
		}
	}
}

func TestParseHeredocDelimAndReadsRound2(t *testing.T) {
	t.Parallel()
	valid := [][2]string{
		{"<<E\\\nOF\nbody", "EOF"}, {"<<E\\\r\nOF\nbody", "EOF"}, {"<<\"E\\\nOF\"\nbody", "EOF"},
		{"<<\"E\\\"OF\"\nbody", `E"OF`}, {"<<\"E\\\\OF\"\nbody", `E\OF`},
		{"<<\"E\\$OF\"\nbody", `E$OF`}, {"<<\"E\\aOF\"\nbody", `E\aOF`},
		{"<<$'EOF'\nbody", "EOF"}, {"<<$'E\\'OF'\nbody", "E'OF"},
		{"<<$'E\\\\OF'\nbody", `E\OF`}, {"<<$\\\n'EOF'\nbody", "EOF"},
	}
	for _, tc := range valid {
		if got, _ := ParseHeredocDelim(tc[0], 2); got != tc[1] {
			t.Errorf("ParseHeredocDelim(%q, 2) = %q, want %q", tc[0], got, tc[1])
		}
	}
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	readCases := []struct {
		cmd  string
		want []BashFileRead
	}{
		{"cat <<E\\\nOF\ncat fake.go\nEOF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"cat <<\"E\\\"OF\"\ncat fake.go\nE\"OF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"cat <<$'EOF'\ncat fake.go\nEOF\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"echo hi <<< 'ok'\ncat real.go", []BashFileRead{catRead("real.go")}},
		{"cat a.go\\\n#; cat b.go", []BashFileRead{catRead("a.go#"), catRead("b.go")}},
		{"cat a.go \\\n# cat fake.go\ncat b.go", []BashFileRead{catRead("a.go"), catRead("b.go")}},
		{"echo $\\\n'\\''; cat real.go", []BashFileRead{catRead("real.go")}},
		{"cat a.go &\\\n& cat b.go", []BashFileRead{catRead("a.go"), catRead("b.go")}},
	}
	for _, tc := range readCases {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("ParseBashFileReads(%q) = %+v, want %+v", tc.cmd, got, tc.want)
		}
	}
	mustFail := []string{
		"cat <<EOF\ncat fake.go\ncat real.go", "cat <<'EOF\ncat fake.go\nEOF\ncat real.go",
		"cat <<\"EOF\ncat fake.go\nEOF\ncat real.go", "cat <<\ncat real.go",
		"cat <<EOF\n\tEOF\ncat real.go", "cat \"$\\\n(echo a.go)\"",
		"cat $\\\n(echo a.go)", "cat <\\\n(echo a.go)",
	}
	for _, cmd := range mustFail {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
	if got := TokenizeShellSegment("echo $\\\n'\\''"); !slices.Equal(got, []string{"echo", "'"}) {
		t.Errorf("TokenizeShellSegment(ANSI-C cont) = %#v, want [echo ']", got)
	}
	pipePos := -1
	ScanUnquotedShellChars("echo $\\\n'a|b' | cat", func(i int, ch byte) bool {
		if ch == '|' {
			pipePos = i
			return true
		}
		return false
	})
	if pipePos != 14 {
		t.Errorf("ScanUnquotedShellChars(ANSI-C cont pipe) pos = %d, want 14", pipePos)
	}
	for _, bad := range []string{"<<'EOF", "<<\"EOF", "<<$'EOF", "<<\n", "<< ", "<<E\\", "<<$\"EOF\"", "<<$'E\\nOF'"} {
		if _, _, ok := ParseHeredocDelimDetailed(bad, 2); ok {
			t.Errorf("ParseHeredocDelimDetailed(%q, 2) ok=true, want false", bad)
		}
	}
	if _, ok := SkipHeredocBodiesChecked("body\n", 0, []HeredocDelim{{Word: "EOF"}}); ok {
		t.Error("SkipHeredocBodiesChecked(unterminated) ok=true, want false")
	}
	if _, ok := SkipHeredocBodiesChecked("\tEOF\n", 0, []HeredocDelim{{Word: "EOF"}}); ok {
		t.Error("SkipHeredocBodiesChecked(tab without StripTabs) ok=true, want false")
	}
	if pos, ok := SkipHeredocBodiesChecked("\tEOF\nafter", 0, []HeredocDelim{{Word: "EOF", StripTabs: true}}); !ok || pos != 5 {
		t.Errorf("SkipHeredocBodiesChecked(tab with StripTabs) = (%d, %v), want (5, true)", pos, ok)
	}
}
