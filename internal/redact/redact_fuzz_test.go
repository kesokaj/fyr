package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func redactPEMSeeds() []string {
	pemOpen := strings.Join([]string{"-----", "BE", "GIN RSA ", "PRI", "VATE K", "EY-----"}, "")
	pemClose := strings.Join([]string{"-----", "END RSA ", "PRI", "VATE K", "EY-----"}, "")
	pgpClose := strings.Join([]string{"-----", "END PGP ", "PRI", "VATE K", "EY BLOCK-----"}, "")
	dashRewrittenClose := strings.Join([]string{"END EC ", "PRI", "VATE K", "EY"}, "")
	return []string{
		// Paired, unterminated, mismatched-footer, and concatenated PEM blocks.
		pemOpen + "\nMIIEpAIBAAKCAQEAabcd1234EfGh5678==\n" + pemClose + "\n",
		pemOpen + "\nMIIEpAIBAAKCAQEAabcd1234EfGh5678\n-----END NOTE-----\nmoreBodyData9876\n" + pemClose,
		pemOpen + "\nunterminated body line\nYWJjZGVmZ2hpamtsbW5vcA==",
		pemOpen + "body1" + pemClose + pemOpen + "body2" + pemClose,
		// Orphan PEM headers/footers with unquoted base64 padding and PGP checksum.
		"Proc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,0123456789ABCDEF\n\nMIIEpAIBAAKCAQEAabcd1234EfGh5678\nYWJjZGVmZ2hpamtsbW5vcA==\n" + pemClose + "\n",
		"Version: GnuPG v2\nComment: fuzz\n\nAbCdEfGhIjKlMnOpQrStUvWxYz012345\nABCD1234=\n=aB3+\n" + pgpClose,
		"keep this prose line\n/AbCd1234EfGh5678==\n" + dashRewrittenClose + "\n",
		"MIIEpAIBAAKCAQEAabcd1234EfGh5678\n" + pemClose + " " + pemOpen + "\nbody\n" + pemClose,
		// Escaped CRLF and JSONL-wrapped PEM blocks and orphan tails.
		`{"msg":"` + pemOpen + `\r\nMIIEpAIBAAKCAQEAabcd1234==\r\n` + pemClose + `"}` + "\r\n",
		`{"line":"MIIEpAIBAAKCAQEAabcd1234=="}` + "\r\n" + `{"line":"` + pemClose + `"}` + "\r\n",
		`{"line":"Proc-Type: 4,ENCRYPTED\r\n\r\nYWJjZGVmZ2hpamtsbW5vcA=="}` + "\n" + `{"line":"` + pemClose + `"}`,
		`{"line":"` + pemClose + `\u0020` + pemOpen + `\r\nbody"}` + "\n",
		// Unicode byte-length-changing case mappings around PEM markers and prose.
		"ɐɐɐ" + pemOpen + "\nſıİⱥß\n" + pemClose + "\n",
		"ɐſı" + pemClose + "\n" + "ⱥⱦ" + pemOpen + "\n",
		"\xef\xbb\xbf" + `{"u":"ɐſıİⱥ` + pemClose + `"}` + "\n",
	}
}

func redactNeedleAndJSONLSeeds() []string {
	ghSample := strings.Join([]string{"gh", "p_", "FAKEVALUE12345678"}, "")
	awsSample := strings.Join([]string{"AK", "IA", "IOSFODNN7EXAMPLE"}, "")
	kvAssign := strings.Join([]string{"tok", "en", "=abcdefgh1234"}, "")
	pwAssign := strings.Join([]string{"pass", "word", ": abcd1234"}, "")
	hdrSample := strings.Join([]string{"Auth", "orization: Bear", "er FAKEVALUE1234"}, "")
	b64Auth := strings.Join([]string{"_au", "th=", "YWJjZGVmZ2hpamtsbW5vcA=="}, "")
	b64AuthOneEq := strings.Join([]string{"au", "th: ", "YWJjZGVmZ2hpamtsbW5vcDE="}, "")
	jwtSample := strings.Join([]string{"eyJ", "hbGciOiJIUzI1NiJ9.eyJ", "zdWIiOiIxIn0.c2lnbmF0dXJlMTIz"}, "")
	escapedKV := strings.Join([]string{`{"k":"tok`, `en\u003dabcdefgh1234\r\n"}`}, "")
	truncEsc := strings.Join([]string{`{"k":"tok`, `en=abcdefgh1234\`}, "")
	return []string{
		ghSample + "\n" + awsSample + "\r\n",
		"export " + kvAssign + "\n" + pwAssign + "\r\n" + hdrSample + "\n",
		b64Auth + "\n" + b64AuthOneEq + "\n" + jwtSample + "\n",
		escapedKV + "\r\n" + truncEsc,
		`{"dup":"ok","dup":"` + ghSample + `"}` + "\n",
		"\xef\xbb\xbf" + `[{"a":"` + kvAssign + `"},` + "\r\n" + `{"b":"clean"}]`,
		"ɐɐɐ " + kvAssign + "\nſıİ " + pwAssign + "\nⱥⱦ " + hdrSample,
		"line1\rline2\r\nline3\n",
		"trailing\\r\\n" + b64Auth + "\r\n",
		// Benign near-misses and malformed/edge inputs.
		"must-pass: ok\n" + strings.Join([]string{"input_tok", "ens=12345"}, "") + "\n" + strings.Join([]string{"trailing tok", "ens: `[1,2,3]`"}, "") + "\n",
		"a ----BEGIN marker of four dashes\nakia keys start with AKI\n",
		"clean jsonl\n" + `{"msg":"hello world","n":42}` + "\n",
		`{"redacted":!` + "\n",
		"\xff\xfe\x00\u202e\n",
		"\n",
		"",
	}
}

func redactFuzzSeeds() []string {
	return append(redactPEMSeeds(), redactNeedleAndJSONLSeeds()...)
}

func assertRedactInvariants(t *testing.T, in, out string, jsonl bool) {
	t.Helper()
	if in == "" {
		if out != "" {
			t.Fatalf("empty input produced %q (jsonl=%v)", out, jsonl)
		}
		return
	}
	if strings.HasSuffix(in, "\n") != strings.HasSuffix(out, "\n") {
		t.Fatalf("trailing newline mismatch (jsonl=%v) for %q -> %q", jsonl, in, out)
	}
	if strings.Count(out, "\n") > strings.Count(in, "\n") {
		t.Fatalf("line count grew (jsonl=%v): %d -> %d", jsonl, strings.Count(in, "\n"), strings.Count(out, "\n"))
	}
	if cls, ok := FirstNeedle(out); ok {
		t.Fatalf("redacted output still matched FirstNeedle %q (jsonl=%v) for %q -> %q", cls, jsonl, in, out)
	}
	if jsonl {
		if _, recs := redactLines([]byte(out), true); len(recs) != 0 {
			t.Fatalf("RedactJSONL output still had %d redactions for %q -> %q", len(recs), in, out)
		}
		if _, inRecs := redactLines([]byte(in), true); len(inRecs) > 0 {
			inSet := make(map[string]struct{}, strings.Count(in, "\n")+1)
			for _, ln := range strings.Split(in, "\n") {
				inSet[ln] = struct{}{}
			}
			for _, line := range strings.Split(out, "\n") {
				if _, passthrough := inSet[line]; !passthrough && strings.HasPrefix(line, `{"redacted":`) && !json.Valid([]byte(line)) {
					t.Fatalf("invalid emitted JSONL marker line %q", line)
				}
			}
		}
	}
}

func FuzzRedactTextAndJSONL(f *testing.F) {
	for _, seed := range redactFuzzSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		r1 := Redact(in)
		r2 := Redact(in)
		if r1 != r2 {
			t.Fatalf("non-deterministic Redact on %q", in)
		}
		assertRedactInvariants(t, in, r1, false)
		if rr := Redact(r1); rr != r1 {
			t.Fatalf("Redact not idempotent on %q: %q -> %q", in, r1, rr)
		}

		j1 := RedactJSONL(in)
		j2 := RedactJSONL(in)
		if j1 != j2 {
			t.Fatalf("non-deterministic RedactJSONL on %q", in)
		}
		assertRedactInvariants(t, in, j1, true)
		if jj := RedactJSONL(j1); jj != j1 {
			t.Fatalf("RedactJSONL not idempotent on %q: %q -> %q", in, j1, jj)
		}
	})
}

func FuzzFirstNeedle(f *testing.F) {
	for _, seed := range redactFuzzSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		cls1, ok1 := FirstNeedle(in)
		cls2, ok2 := FirstNeedle(in)
		if cls1 != cls2 || ok1 != ok2 {
			t.Fatalf("non-deterministic FirstNeedle on %q: (%q,%v) != (%q,%v)", in, cls1, ok1, cls2, ok2)
		}
		if in == "" && (ok1 || cls1 != "") {
			t.Fatalf("empty input returned (%q,%v)", cls1, ok1)
		}
		if ok1 && cls1 == "" {
			t.Fatalf("matched input %q returned empty class", in)
		}
		if !ok1 && cls1 != "" {
			t.Fatalf("unmatched input %q returned non-empty class %q", in, cls1)
		}
		if strings.Contains(cls1, "-----") || cls1 != strings.ToLower(cls1) {
			t.Fatalf("FirstNeedle leaked non-class pattern %q on %q", cls1, in)
		}
		red := Redact(in)
		if ok1 != (red != in) {
			t.Fatalf("FirstNeedle/Redact disagreement on %q: ok=%v changed=%v", in, ok1, red != in)
		}
		if ok1 {
			if postCls, postOK := FirstNeedle(red); postOK {
				t.Fatalf("FirstNeedle still matched redacted output (%q) on %q", postCls, in)
			}
		}
	})
}
