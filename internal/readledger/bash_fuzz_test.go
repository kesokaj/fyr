package readledger

import (
	"slices"
	"strings"
	"testing"
)

func parseBashFileReadsFuzzSeeds() []string {
	return []string{
		// Stdin/stderr/write redirects and heredocs.
		`cat < a.go`,
		`cat <a.go`,
		`cat < 'a b.go'`,
		`cat < "a.go"`,
		`0< a.go cat`,
		`3< a.go cat`,
		`cat < a.go < b.go`,
		`cat < a.go 2>/dev/null`,
		`cat a.go 2>&1 | head -n 10`,
		`cat a.go 2>&-`,
		`cat a.go > out.go`,
		`cat a.go >> out.go`,
		`cat <> rw.go`,
		`cat <<< "hello"`,
		`cat <(echo a.go)`,
		"cat <<EOF\nbody\nEOF\ncat real.go",
		"cat <<EOF\r\nbody\r\nEOF\r\ncat real.go",
		"cat <<EOF\r\nbody\nEOF\ncat fake.go",
		"cat <<-EOF\r\n\tbody\r\n\tEOF\r\ncat real.go",
		// Line continuations (LF and CRLF).
		"ca\\\nt a.go",
		"ca\\\r\nt a.go",
		"cat <\\\na.go",
		"cat <\\\r\na.go",
		"echo a\\\r\ncat secret.go",
		"cd sub && echo a\\\r\ncat secret.go",
		"cat \"a\\\nb.go\"",
		"cat \"a\\\r\nb.go\"",
		"cat 'a\\\r\nb.go'",
		"0\\\n< a.go cat",
		"0\\\r\n< a.go cat",
		// Bare \r edge cases.
		"cat < a.go\r",
		"cat < a.go\rfoo",
		"cat a.go\rcat b.go",
		"cat < 'a\rb.go'",
		"cat <<$'EOF\\r' #\r\nbody\r\nEOF\r\ncat real.go",
		// Quoting, ANSI-C escapes, NUL bytes, and malformed quotes.
		`cat "a\"b\\c.go"`,
		`cat $'\x61.go'`,
		`cat $'\141.go'`,
		`cat $'\u0061.go' && cat $'\U00000062.go'`,
		`cat $'a.go\0'`,
		`cat $'a.go\x00'`,
		`cat $'a.go\ud800'`,
		`cat 'unclosed`,
		`cat "unclosed\`,
		"cat a\x00.go",
		// Glob and shell expansions.
		`cat *.go`,
		`cat a?.go`,
		`cat a[0-9].go`,
		`cat {a,b}.go`,
		`cat ~user/a.go`,
		`cat $FILE`,
		`cat "${FILE}"`,
		`cat $(echo a.go)`,
		"cat `echo a.go`",
		`cat < *.go`,
		`cat < "$FILE"`,
		`cat < ~a.go`,
		// Pipelines, cd tracking, and supported reader tools.
		`cd sub && cat a.go | sed -n '1,10p'`,
		`sed -n -s '1,10p' a.go b.go`,
		`tail -n 50 a.go | tail -n 10`,
		`tail -n +10 a.go | head -n 5`,
		`nl -ba a.go | wc -l`,
		`bat -r 10:20 a.go`,
		`awk 'NR>=1 && NR<=10 {print $0}' a.go`,
		`python3 -c "print(\"\n\".join(open('a.go').read().splitlines()[10:20]))"`,
		`cat a.go | cat -- -`,
		`cat a.go | cat -- other.go`,
		``,
		`;;;`,
	}
}

func assertBashFileReadValid(t *testing.T, cmd string, r BashFileRead) {
	t.Helper()
	switch r.Tool {
	case "cat", "nl", "bat", "head", "tail", "sed", "awk", "gawk", "mawk", "nawk", "grep", "egrep", "fgrep", "rg", "python":
	default:
		t.Fatalf("unexpected Tool %q for %q: %+v", r.Tool, cmd, r)
	}
	if r.Path == "" || r.Path == "-" || strings.ContainsRune(r.Path, 0) {
		t.Fatalf("invalid Path %q for %q: %+v", r.Path, cmd, r)
	}
	if r.TailLines < 0 {
		t.Fatalf("negative TailLines for %q: %+v", cmd, r)
	}
	if r.TailLines > 0 {
		if r.StartLine != -r.TailLines || r.EndLine != 0 {
			t.Fatalf("inconsistent tail bounds for %q: %+v", cmd, r)
		}
		return
	}
	if r.StartLine < 1 || (r.EndLine != 0 && r.EndLine < r.StartLine) {
		t.Fatalf("invalid line range for %q: %+v", cmd, r)
	}
}

func FuzzParseBashFileReads(f *testing.F) {
	for _, cmd := range parseBashFileReadsFuzzSeeds() {
		f.Add(cmd)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		got1 := ParseBashFileReads(cmd)
		got2 := ParseBashFileReads(cmd)
		if !slices.Equal(got1, got2) {
			t.Fatalf("non-deterministic ParseBashFileReads on %q: %+v != %+v", cmd, got1, got2)
		}
		for _, r := range got1 {
			assertBashFileReadValid(t, cmd, r)
		}
	})
}

func scanBenignStdinRedirectFuzzSeeds() []struct {
	stmt          string
	allowCRLFCont bool
} {
	return []struct {
		stmt          string
		allowCRLFCont bool
	}{
		{`cat < a.go`, true},
		{`cat <a.go`, false},
		{`cat < 'a b.go'`, true},
		{`cat < "a.go"`, true},
		{`cat < $'\x61.go'`, true},
		{`0< a.go`, true},
		{`3< a.go`, false},
		{"0\\\n< a.go", true},
		{"0\\\r\n< a.go", true},
		{"0\\\r\n< a.go", false},
		{"cat <\\\na.go", true},
		{"cat <\\\r\na.go", true},
		{"cat <\\\r\na.go", false},
		{"cat < \\\n a.go", false},
		{"cat < \\\r\n a.go", true},
		{"cat < a.go\r", true},
		{"cat < a.go\rfoo", true},
		{"cat < a.go\r\n", true},
		{"cat < a.go\n", false},
		{"cat <\ra.go", true},
		{"cat < \ra.go", false},
		{"cat < 'a\rb.go'", true},
		{"cat < \"a\\\nb.go\"", true},
		{"cat < \"a\\\r\nb.go\"", true},
		{"cat < \"a\\\r\nb.go\"", false},
		{`cat < 'unclosed`, true},
		{`cat < *.go`, true},
		{`cat < a?.go`, true},
		{`cat < a[0-9].go`, true},
		{`cat < {a,b}.go`, true},
		{`cat < ~user/a.go`, true},
		{`cat < $FILE`, true},
		{`cat < "$FILE"`, true},
		{`cat < $(echo a.go)`, true},
		{"cat < `echo a.go`", true},
		{"cat < a\x00.go", true},
		{`cat <<EOF`, true},
		{`cat <<< str`, true},
		{`cat <(echo a)`, true},
		{`cat <> rw.go`, true},
		{`cat <&0`, true},
		{`cat < #comment`, true},
		{`cat < a.go | head -n 5`, true},
		{`cat < a.go 2>/dev/null`, true},
		{`cat < a.go > out.go`, true},
		{`cat <`, true},
		{`< a.go; echo hi`, true},
		{``, false},
	}
}

func assertScanBenignStdinAt(t *testing.T, s string, idx int, allowCRLFCont bool) {
	t.Helper()
	end1, tgt1, ok1 := scanBenignStdinRedirect(s, idx, allowCRLFCont)
	end2, tgt2, ok2 := scanBenignStdinRedirect(s, idx, allowCRLFCont)
	if end1 != end2 || tgt1 != tgt2 || ok1 != ok2 {
		t.Fatalf("non-deterministic scanBenignStdinRedirect(%q, %d, %v): (%d,%q,%v) != (%d,%q,%v)", s, idx, allowCRLFCont, end1, tgt1, ok1, end2, tgt2, ok2)
	}
	if !ok1 {
		if end1 != 0 || tgt1 != "" {
			t.Fatalf("failed scan returned non-zero (%d, %q) for (%q, %d, %v)", end1, tgt1, s, idx, allowCRLFCont)
		}
		return
	}
	if end1 <= idx || end1 > len(s) || tgt1 == "" || strings.ContainsRune(tgt1, 0) {
		t.Fatalf("invalid accepted redirect (%d, %q) for (%q, %d, %v)", end1, tgt1, s, idx, allowCRLFCont)
	}
	if precededByBashIONumber(s, idx, allowCRLFCont) {
		t.Fatalf("accepted IO-numbered redirect for (%q, %d, %v)", s, idx, allowCRLFCont)
	}
	if end1 < len(s) {
		b := s[end1]
		if b == '\r' && !isCRLFAt(s, end1) {
			t.Fatalf("accepted bare CR boundary for (%q, %d, %v)", s, idx, allowCRLFCont)
		}
		if strings.IndexByte(" \t\n|<>", b) < 0 && !isCRLFAt(s, end1) {
			t.Fatalf("invalid boundary byte %q at %d for (%q, %d, %v)", b, end1, s, idx, allowCRLFCont)
		}
	}
}

func FuzzScanBenignStdinRedirect(f *testing.F) {
	for _, s := range scanBenignStdinRedirectFuzzSeeds() {
		f.Add(s.stmt, s.allowCRLFCont)
	}
	f.Fuzz(func(t *testing.T, stmt string, allowCRLFCont bool) {
		foundLT := false
		for i := 0; i < len(stmt); i++ {
			if stmt[i] == '<' {
				foundLT = true
				assertScanBenignStdinAt(t, stmt, i, allowCRLFCont)
			}
		}
		if !foundLT {
			assertScanBenignStdinAt(t, "<"+stmt, 0, allowCRLFCont)
		}
		c1, t1, ok1 := stripBenignReadRedirects(stmt, allowCRLFCont)
		c2, t2, ok2 := stripBenignReadRedirects(stmt, allowCRLFCont)
		if c1 != c2 || t1 != t2 || ok1 != ok2 {
			t.Fatalf("non-deterministic stripBenignReadRedirects(%q, %v)", stmt, allowCRLFCont)
		}
		if ok1 && strings.ContainsRune(t1, 0) {
			t.Fatalf("stripBenignReadRedirects returned NUL target for (%q, %v)", stmt, allowCRLFCont)
		}
	})
}
