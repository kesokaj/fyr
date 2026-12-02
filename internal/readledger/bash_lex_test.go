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
		if hd, _, ok := ParseHeredocDelimDetailed(tc[0], 2); !ok || hd.Word != tc[1] {
			t.Errorf("ParseHeredocDelimDetailed(%q, 2) = (%+v, %v), want word %q", tc[0], hd, ok, tc[1])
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

func TestReadLedgerRound3ParserHardening(t *testing.T) {
	t.Parallel()
	catRead := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1} }
	lossyCat := func(p string) BashFileRead { return BashFileRead{Tool: "cat", Path: p, StartLine: 1, LossyPipe: true} }

	// Bare \r is not a separator or word delimiter; )# starts a comment.
	if got := TokenizeShellSegment("echo x\rcat target.go"); !slices.Equal(got, []string{"echo", "x\rcat", "target.go"}) {
		t.Errorf("TokenizeShellSegment(bare CR) = %#v", got)
	}
	if got := TokenizeShellSegment(`echo "${x:-"'"}" && cat a.go && echo "'"`); !slices.Equal(got, []string{"echo", `${x:-"'"}`, "&&", "cat", "a.go", "&&", "echo", "'"}) {
		t.Errorf("TokenizeShellSegment(dq brace nested quotes) = %#v", got)
	}
	if got := TokenizeShellSegment(`echo "${x:-don't}" && cat a.go && echo "isn't"`); !slices.Equal(got, []string{"echo", "${x:-don't}", "&&", "cat", "a.go", "&&", "echo", "isn't"}) {
		t.Errorf("TokenizeShellSegment(dq brace single apostrophe) = %#v", got)
	}
	if got := TokenizeShellSegment(`echo "${x:-$(echo })}" b.go`); !slices.Equal(got, []string{"echo", `${x:-$(echo })}`, "b.go"}) {
		t.Errorf("TokenizeShellSegment(dq brace inner cmdsub close brace) = %#v", got)
	}
	if idx, q := AdvanceShellQuote(`"${x:-"'"}"`, 1, '"'); idx != 9 || q != '"' {
		t.Errorf("AdvanceShellQuote(dq brace nested quotes) = (%d, %q), want (9, '\"')", idx, q)
	}
	for _, cmd := range []string{
		"echo x\rcat target.go",
		"cat <<EOF\rEOF\ncat target.go\nEOF",
		"(cat a.go)\rcat target.go",
		`echo "${x:-"'"}" ; echo x > a.go && cat a.go && echo "'"`,
		`echo "${x:-$(rm a.go)}" && cat a.go`,
		`echo "${x:-don't}" && cat a.go`,
		"echo ${x:- #}; echo x > a.go; cat a.go",
		`python3 -c 'print(open("\x61.go").read())'`,
		`python3 -c 'print(open("a\x00b.go").read())'`,
	} {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
	validReads := []struct {
		cmd  string
		want []BashFileRead
	}{
		{"cat a.go\r\ncat b.go", []BashFileRead{catRead("a.go"), catRead("b.go")}},
		{"(cat a.go)#; cat secret.go", []BashFileRead{catRead("a.go")}},
		{`echo "${x:-"ok"}" && cat a.go`, []BashFileRead{catRead("a.go")}},
		{"cat a.go | tr a-z A-Z", []BashFileRead{lossyCat("a.go")}},
		{"cat a.go | column -t", []BashFileRead{lossyCat("a.go")}},
		{"cat a.go | expand", []BashFileRead{lossyCat("a.go")}},
		{"cat a.go | fold -w 80", []BashFileRead{lossyCat("a.go")}},
		{"cat a.go | rev", []BashFileRead{lossyCat("a.go")}},
		{"awk 'FNR==1,FNR==5' a.go b.go", []BashFileRead{
			{Tool: "awk", Path: "a.go", StartLine: 1, EndLine: 5},
			{Tool: "awk", Path: "b.go", StartLine: 1, EndLine: 5},
		}},
		{"awk 'FNR>=2 && FNR<=8' a.go b.go", []BashFileRead{
			{Tool: "awk", Path: "a.go", StartLine: 2, EndLine: 8},
			{Tool: "awk", Path: "b.go", StartLine: 2, EndLine: 8},
		}},
		{"awk '{print}' a.go b.go", []BashFileRead{
			{Tool: "awk", Path: "a.go", StartLine: 1},
			{Tool: "awk", Path: "b.go", StartLine: 1},
		}},
		{`python3 -c "print(open('a.go', 'r', encoding='utf-8').read())"`, []BashFileRead{{Tool: "python", Path: "a.go", StartLine: 1}}},
		{`python3 -c "print(open('a.go', mode='r').readlines()[:20])"`, []BashFileRead{{Tool: "python", Path: "a.go", StartLine: 1, EndLine: 20}}},
		{`python3 -c "print(''.join(open('a.go').readlines()[5:]))"`, []BashFileRead{{Tool: "python", Path: "a.go", StartLine: 6}}},
		{`python3 -c 'from pathlib import Path; print("\n".join(Path("a.go").read_text(encoding="utf-8").splitlines()[10:20]))'`, []BashFileRead{{Tool: "python", Path: "a.go", StartLine: 11, EndLine: 20}}},
	}
	for _, tc := range validReads {
		if got := ParseBashFileReads(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("ParseBashFileReads(%q) = %+v, want %+v", tc.cmd, got, tc.want)
		}
	}
	mustReject := []string{
		"awk 'NR==1,NR==5' a.go b.go",
		"awk 'NR>=1 && NR<=5' a.go b.go",
		"awk 'NR==3' a.go b.go",
		"awk 'FNR==1,NR==5' a.go b.go",
		`python3 -c "print(open('a.py').read()); open('a.py', mode=('w'))"`,
		`python3 -c "print(open('a.py').read()); open(file='b.py', mode='w')"`,
		`python3 -c "print(open('a.py').read()); __import__('os').unlink('a.py')"`,
		`python3 -c "print(open('a.py').read()); exec ('pass')"`,
		`python3 -c "open('a.py').write ('x')"`,
		`python3 -c "from pathlib import Path; print(Path('a.py').read_text()); Path('a.py').unlink()"`,
		`python3 -c "print(open('a.py').read(), open('b.py').read())"`,
		`python3 -c "print(''.join(open('a.go').readlines()[-5:]))"`,
		`python3 -c "print(''.join(open('a.go').readlines()[0:10:2]))"`,
		`python3 -c "print(''.join(open('a.go').readlines()[5:5]))"`,
		`python3 -c "print(''.join(open('a.go').readlines()[10:5]))"`,
		`python3 -c "print(open('a.py', mode=('w')).read())"`,
	}
	for _, cmd := range mustReject {
		if got := ParseBashFileReads(cmd); len(got) != 0 {
			t.Errorf("ParseBashFileReads(%q) = %+v, want empty", cmd, got)
		}
	}
}
