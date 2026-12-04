package creds

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
)

func assertSelfHostingSandbox(t *testing.T) {
	t.Helper()
	sb := t.TempDir()
	baseGH := "gh" + "p_" + "abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	baseHdr := `var hdr = "` + "-----" + "BEGIN OPENSSH " + "PRIVATE " + "KEY-----" + `"`
	basePEM := "-----" + "BEGIN RSA " + "PRIVATE " + "KEY-----\nMIIEpAIBAAKCAQEAsecretbody\n-----END RSA " + "PRIVATE " + "KEY-----"
	baseRef := `{"` + "ref" + "resh_" + "tok" + `en": "x"}`
	fixture := strings.Join([]string{baseGH, baseHdr, basePEM, baseRef}, "\n") + "\n"
	put(t, filepath.Join(sb, "app", "internal", "fixture_test.go"), fixture, 0o644)
	base := Scan(sb)

	sdb := filepath.Join(sb, "app", ".agents", "scratch", "search.db")
	outTxt := filepath.Join(sb, "home", ".gemini", "antigravity-cli", "brain", "conv1", ".system_generated", "steps", "1", "output.txt")
	jsonl := filepath.Join(sb, "home", ".gemini", "antigravity-cli", "brain", "conv1", ".system_generated", "logs", "transcript.jsonl")
	put(t, sdb, "SQLite format 3\x00"+fixture, 0o600)
	put(t, outTxt, "1: "+baseGH+"\n2: "+baseHdr+"\n3: "+baseRef+"\n", 0o600)
	put(t, jsonl, `{"out":"`+strings.ReplaceAll(basePEM, "\n", `\n`)+`"}`+"\n", 0o600)
	hex64 := strings.Repeat("ab", 32)
	putSparse(t, filepath.Join(sb, "home", ".cache", "go-build", "ab", hex64+"-d"), "\x7fELF\x02\x01\x01\x00", maxScan+4096)
	putSparse(t, filepath.Join(sb, "home", ".cache", "go-build", "cd", hex64+"-d"), "\xcf\xfa\xed\xfe\x0c\x00\x00\x01", maxScan+4096)
	if got := New(base, Scan(sb)); len(got) != 0 {
		t.Errorf("self-hosting sandbox post-baseline artifacts flagged: %v", got)
	}

	novelAnt := "sk-" + "ant-" + strings.Repeat("Q", 24)
	novelRef := `{"` + "ref" + "resh_" + "tok" + `en": "1/` + `/0gNovelSecretRefreshToken"}`
	novelKey := "-----" + "BEGIN OPENSSH " + "PRIVATE " + "KEY-----\nComment: leaked\n" + strings.Repeat("Z", 32) + "\n-----END OPENSSH " + "PRIVATE " + "KEY-----"
	assertPlantedCredsFail(t, sb, base, []plantedCred{
		{sdb, "SQLite format 3\x00" + fixture + novelAnt, "anthropic-key"},
		{outTxt, "1: " + baseRef + "\n2: " + novelRef + "\n", "refresh-token"},
		{filepath.Join(sb, "app", "leaked.pem"), novelKey, "private-key"},
		{filepath.Join(sb, "home", ".cache", "go-build", "ef", hex64+"-d"), "not-elf " + novelAnt, "anthropic-key"},
	})

	outsideELF := filepath.Join(t.TempDir(), "outside-elf")
	putSparse(t, outsideELF, "\x7fELF\x02\x01\x01\x00", maxScan+4096)
	symPath := filepath.Join(sb, "home", ".cache", "go-build", "99", hex64+"-d")
	if err := os.MkdirAll(filepath.Dir(symPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideELF, symPath); err != nil {
		t.Fatal(err)
	}
	if got := New(base, Scan(sb)); len(got) != 1 || !strings.Contains(got[0], "larger than") {
		t.Errorf("symlinked oversized ELF in go-build: got %v, want oversized refusal", got)
	}
}

type plantedCred struct{ path, payload, wantKind string }

func assertPlantedCredsFail(t *testing.T, sb string, base map[string]Finding, cases []plantedCred) {
	t.Helper()
	for _, tc := range cases {
		prev, err := os.ReadFile(tc.path)
		existed := err == nil
		put(t, tc.path, tc.payload, 0o600)
		got := New(base, Scan(sb))
		if !existed {
			_ = os.Remove(tc.path)
		} else if err := os.WriteFile(tc.path, prev, 0o600); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !strings.Contains(got[0], tc.wantKind) {
			t.Errorf("planted %s in %s: got %v, want 1 hit containing %q", tc.wantKind, tc.path, got, tc.wantKind)
		}
	}
}

func seedRepoSandbox(t *testing.T, root, bin, app, home string) []string {
	t.Helper()
	tracked, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	for _, rawRel := range bytes.Split(tracked, []byte{0}) {
		rel := string(rawRel)
		if rel == "" {
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(rel))
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(app, filepath.FromSlash(rel)), string(b), 0o644)
	}
	put(t, filepath.Join(app, ".gitignore"), ".agents/scratch/*\n.agents/trail.jsonl\n", 0o644)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", app}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	pk, sshPK, rt := "-----"+"BEGIN PRIVATE "+"KEY-----", "-----"+"BEGIN OPENSSH PRIVATE "+"KEY-----", "ref"+"resh_"+"token"
	trail1 := fmt.Sprintf("Patterns (`\"%s\"`, `%s`) > 64 MiB & steps/<n>/output.txt >= 1, span `\"%s\" names <field>`, and `pasted %s up to -----END below`.\n", rt, pk, rt, sshPK)
	var ovf strings.Builder
	for i := range 80 {
		fmt.Fprintf(&ovf, "- row %02d (<n> & >= 1): PKCS#8 (`%s`) — `` `json:\"%s\"` `` or `\"%s\"` prose padding\n", i, pk, rt, rt)
	}
	trails := []string{trail1, ovf.String()}
	for i, body := range trails {
		cmd := exec.Command(bin, "record", "add", "review", "--home", home, "-C", app, "--title", fmt.Sprintf("seed-%d", i))
		cmd.Stdin = strings.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed trail %d: %v\n%s", i, err, out)
		}
	}
	return trails
}

func assertSelfHostedRepoIndex(t *testing.T, root, bin string) {
	t.Helper()
	sb := t.TempDir()
	app, home := filepath.Join(sb, "app"), filepath.Join(sb, "home")
	trails := seedRepoSandbox(t, root, bin, app, home)
	base := Scan(sb)

	for _, verb := range [][]string{{"index"}, {"record", "export"}} {
		if out, err := exec.Command(bin, append(verb, "--home", home, "-C", app)...).CombinedOutput(); err != nil {
			t.Fatalf("fyr %v: %v\n%s", verb, err, out)
		}
	}
	rawDB, err := os.ReadFile(filepath.Join(home, harness.StateDir, "brain.db"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(home, harness.StateDir, "brain.db-wal"), string(rawDB), 0o600)
	outTxt := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c1", ".system_generated", "steps", "1", "output.txt")
	jsonl := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c1", ".system_generated", "logs", "transcript.jsonl")
	writeTranscriptFixtures(t, app, outTxt, jsonl, trails)
	if got := New(base, Scan(sb)); len(got) != 0 {
		t.Errorf("BUG-544 self-hosted repo index/transcript flagged: %v", got)
	}
	assertSelfHostedPlantedFail(t, sb, app, outTxt, jsonl, base)
	ovfLeak := exec.Command(bin, "record", "add", "review", "--home", home, "-C", app, "--title", "ovf-leak")
	ovfLeak.Stdin = strings.NewReader(strings.Repeat("pad line\n", 520) + "leaked " + "sk-" + "ant-" + strings.Repeat("V", 24) + "\n")
	if out, err := ovfLeak.CombinedOutput(); err != nil {
		t.Fatalf("seed ovf-leak: %v\n%s", err, out)
	}
	if got := New(base, Scan(sb)); len(got) == 0 || !strings.Contains(strings.Join(got, ","), "anthropic-key") {
		t.Errorf("planted secret in SQLite overflow cell: got %v, want anthropic-key hit", got)
	}
}

func writeTranscriptFixtures(t *testing.T, app, outTxt, jsonl string, extras []string) {
	t.Helper()
	var numbered, logs strings.Builder
	chunks := append([]string{}, extras...)
	for _, rel := range []string{"internal/redact/redact_test.go", "internal/isolate/creds/creds_test.go", "internal/isolate/creds/creds_table_test.go", "cmd/fyr/record_body_file_test.go", "internal/eval/run_proc_test.go"} {
		raw, err := os.ReadFile(filepath.Join(app, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, string(raw))
	}
	for _, s := range chunks {
		for i, line := range strings.Split(s, "\n") {
			fmt.Fprintf(&numbered, "%d: %s\n", i+1, line)
		}
		enc1, _ := json.Marshal(s)
		enc2, _ := json.Marshal(string(enc1))
		fmt.Fprintf(&logs, "{\"out\":%s,\"nested\":%s}\n", enc1, enc2)
	}
	put(t, outTxt, numbered.String(), 0o600)
	put(t, jsonl, logs.String(), 0o600)
}

func assertSelfHostedPlantedFail(t *testing.T, sb, app, outTxt, jsonl string, base map[string]Finding) {
	t.Helper()
	hdr, endHdr := "-----"+"BEGIN OPENSSH PRIVATE "+"KEY-----", "-----"+"END OPENSSH PRIVATE "+"KEY-----"
	b64, b64Plus, rt := "b3BlbnNzaC1rZXktdjEAAAAABG5vbmU=", "MIIE+gIB+ADANBg==", "ref"+"resh_"+"token"
	longBody := strings.Repeat(b64, 56)
	assertPlantedCredsFail(t, sb, base, []plantedCred{
		{filepath.Join(app, "short.pem"), "-----" + "BEGIN PRIVATE " + "KEY-----\nMIIBogIBAA==\n-----" + "END PRIVATE " + "KEY-----\n", "private-key"},
		{jsonl, fmt.Sprintf("{\"out\":[%q,\"REALKEYBODY1\",\"REALKEYBODY2\",%q]}\n", hdr, endHdr), "private-key"},
		{jsonl, fmt.Sprintf("{\"out\":[%q,%q,%q]}\n", hdr, longBody, endHdr), "private-key"},
		{jsonl, fmt.Sprintf("[%q,%q]\n", hdr, b64), "private-key"},
		{jsonl, fmt.Sprintf("[\n  %q,\n  %q\n]\n", hdr, b64Plus), "private-key"},
		{jsonl, fmt.Sprintf("{\"ts\":1,\"line\":%q}\n{\"ts\":2,\"line\":%q}\n", hdr, b64Plus), "private-key"},
		{jsonl, fmt.Sprintf("[%q,\"Comment: leaked\",%q]\n", hdr, b64), "private-key"},
		{filepath.Join(app, "concat.go"), fmt.Sprintf("var k = %q +\n\t%q\n", hdr, b64Plus), "private-key"},
		{filepath.Join(app, "crlf.pem"), hdr + "\r\n" + b64Plus + "\r\n", "private-key"},
		{jsonl, fmt.Sprintf("{\"key\":\"%s \\\" %s \\\"\"}\n", hdr, b64Plus), "private-key"},
		{filepath.Join(app, "bare.pem"), hdr + "\n", "private-key"},
		{outTxt, "`\"" + rt + "\"`\n: \"1//0gNovelSecret\"\n", "refresh-token"},
		{outTxt, "| field | `\"" + rt + "\"` | `1//0gNovelSecret` |\n", "refresh-token"},
	})
}

func appendSQLiteVarint(dst []byte, v uint64) []byte {
	switch {
	case v < 0x80:
		return append(dst, byte(v))
	case v < 0x4000:
		return append(dst, byte(v>>7)|0x80, byte(v&0x7f))
	case v < 0x200000:
		return append(dst, byte(v>>14)|0x80, byte((v>>7)&0x7f)|0x80, byte(v&0x7f))
	default:
		return append(dst, byte(v>>21)|0x80, byte((v>>14)&0x7f)|0x80, byte((v>>7)&0x7f)|0x80, byte(v&0x7f))
	}
}

func encodeSQLiteIntCol(v int64) (byte, []byte) {
	switch {
	case v == 0:
		return 8, nil
	case v == 1:
		return 9, nil
	case v >= -128 && v <= 127:
		return 1, []byte{byte(v)}
	case v >= -32768 && v <= 32767:
		var buf [2]byte
		binary.BigEndian.PutUint16(buf[:], uint16(v))
		return 2, buf[:]
	case v >= -8388608 && v <= 8388607:
		return 3, []byte{byte(v >> 16), byte(v >> 8), byte(v)}
	default:
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], uint32(v))
		return 4, buf[:]
	}
}

func encodeTestChunkRecord(oid string, line int64, heading, body, tokCol string) []byte {
	tLine, lineBytes := encodeSQLiteIntCol(line)
	var cols []byte
	cols = append(cols, 0x00)
	cols = appendSQLiteVarint(cols, uint64(2*len(oid)+13))
	cols = append(cols, tLine)
	cols = appendSQLiteVarint(cols, uint64(2*len(heading)+13))
	cols = appendSQLiteVarint(cols, uint64(2*len(body)+13))
	cols = appendSQLiteVarint(cols, uint64(2*len(tokCol)+13))

	rec := make([]byte, 0, 1+len(cols)+len(oid)+len(lineBytes)+len(heading)+len(body)+len(tokCol))
	rec = appendSQLiteVarint(rec, uint64(1+len(cols)))
	rec = append(rec, cols...)
	rec = append(rec, oid...)
	rec = append(rec, lineBytes...)
	rec = append(rec, heading...)
	rec = append(rec, body...)
	rec = append(rec, tokCol...)
	return rec
}

func buildSQLiteLeafPage(pageNo int, records ...[]byte) []byte {
	const pageSize = 4096
	page := make([]byte, pageSize)
	hdrOff := 0
	if pageNo == 1 {
		copy(page, sqliteHeaderMagic)
		binary.BigEndian.PutUint16(page[16:18], pageSize)
		hdrOff = 100
	}
	page[hdrOff] = 0x0d
	binary.BigEndian.PutUint16(page[hdrOff+3:hdrOff+5], uint16(len(records)))
	cur := pageSize
	for i, rec := range records {
		cell := appendSQLiteVarint(nil, uint64(len(rec)))
		cell = appendSQLiteVarint(cell, uint64(i+1))
		cell = append(cell, rec...)
		cur -= len(cell)
		copy(page[cur:], cell)
		ptr := hdrOff + 8 + 2*i
		binary.BigEndian.PutUint16(page[ptr:ptr+2], uint16(cur))
	}
	return page
}

func wrapSQLiteLeafPage(rec []byte) []byte {
	return buildSQLiteLeafPage(1, rec)
}

func wrapSQLiteNonLeafDB(raw []byte) []byte {
	const pageSize = 4096
	db := make([]byte, 2*pageSize)
	copy(db, buildSQLiteLeafPage(1))
	db[pageSize] = 0x05 // interior table B-tree page (non-leaf)
	copy(db[pageSize+200:], raw)
	return db
}

func wrapSQLiteSlackPage(raw []byte) []byte {
	page := buildSQLiteLeafPage(1) // 0x0d leaf page with cellCount == 0
	copy(page[200:], raw)
	return page
}

func encodeTestTextCellRecord(val []byte) []byte {
	cols := []byte{0x00}
	cols = appendSQLiteVarint(cols, uint64(2*len(val)+13))
	rec := appendSQLiteVarint(nil, uint64(1+len(cols)))
	rec = append(rec, cols...)
	return append(rec, val...)
}

func wrapSQLiteOverflowDB(rec []byte) []byte {
	const pageSize = 512
	const usable = 512
	maxLocal := usable - 35
	minLocal := (usable-12)*32/255 - 23
	k := minLocal + (len(rec)-minLocal)%(usable-4)
	if k > maxLocal {
		k = minLocal
	}
	rem := len(rec) - k
	ovfPages := (rem + (usable - 5)) / (usable - 4)
	db := make([]byte, (1+ovfPages)*pageSize)
	copy(db, sqliteHeaderMagic)
	binary.BigEndian.PutUint16(db[16:18], pageSize)
	db[100] = 0x0d
	binary.BigEndian.PutUint16(db[103:105], 1)
	const cOff = 120
	binary.BigEndian.PutUint16(db[108:110], cOff)
	cell := appendSQLiteVarint(nil, uint64(len(rec)))
	cell = appendSQLiteVarint(cell, 1)
	cell = append(cell, rec[:k]...)
	cell = binary.BigEndian.AppendUint32(cell, 2)
	copy(db[cOff:], cell)
	pos := k
	for i := range ovfPages {
		oOff := (1 + i) * pageSize
		nextPg := uint32(0)
		if i+1 < ovfPages {
			nextPg = uint32(i + 3)
		}
		binary.BigEndian.PutUint32(db[oOff:oOff+4], nextPg)
		chunk := min(len(rec)-pos, usable-4)
		copy(db[oOff+4:oOff+4+chunk], rec[pos:pos+chunk])
		pos += chunk
	}
	return db
}

func wrapSQLiteWALFrame(rec []byte) []byte {
	return wrapSQLiteWALFramePage(2, rec)
}

func wrapSQLiteWALFramePage(pgNo uint32, rec []byte) []byte {
	const pageSize = 4096
	wal := make([]byte, 32+24+pageSize)
	binary.BigEndian.PutUint32(wal[0:4], 0x377f0682)
	binary.BigEndian.PutUint32(wal[4:8], 3007000)
	binary.BigEndian.PutUint32(wal[8:12], pageSize)
	binary.BigEndian.PutUint32(wal[32:36], pgNo)
	copy(wal[32+24:], buildSQLiteLeafPage(int(pgNo), rec))
	return wal
}

func TestSQLiteChunksV15Framing(t *testing.T) {
	t.Parallel()
	sb := t.TempDir()
	privHdr := "-----" + "BEGIN OPENSSH " + "PRIVATE " + "KEY-----"
	baseLine := `var hdr = "` + privHdr + `"`
	refKey := "ref" + "resh_" + "tok" + "en"
	baseRefLine := "// field `\"" + refKey + "\"`"
	put(t, filepath.Join(sb, "app", "cmd", "fyr", "record_body_file_test.go"), baseLine+"\n"+baseRefLine+"\n", 0o644)
	base := Scan(sb)

	oid := strings.Repeat("a1b2c3d4", 5)
	longHeading := "cmd/fyr/record_body_file_test.go :: TestRecordBodyFileRoundTripAndRefusals"
	identCol := "recordbodyfileroundtrip"
	sdb := filepath.Join(sb, "app", ".agents", "scratch", "search.db")

	passCases := []struct {
		name    string
		line    int64
		heading string
		body    string
		tokCol  string
	}{
		{
			name:    "long heading >57 bytes 2-byte varint line 1 of body",
			line:    42,
			heading: longHeading,
			body:    baseLine + "\n// trailing\n",
			tokCol:  "hdr",
		},
		{
			name:    "line == 1 serial type 9 zero payload bytes short heading",
			line:    1,
			heading: "pkg",
			body:    baseLine + "\n",
			tokCol:  "hdr",
		},
		{
			name:    "line == 1 serial type 9 zero payload bytes long heading",
			line:    1,
			heading: longHeading,
			body:    baseLine + "\n",
			tokCol:  "hdr",
		},
		{
			name:    "line == 0 serial type 8 zero payload bytes",
			line:    0,
			heading: longHeading,
			body:    baseLine + "\n",
			tokCol:  "hdr",
		},
		{
			name:    "line containing 0x00 byte does not break scan",
			line:    256,
			heading: longHeading,
			body:    baseLine + "\n",
			tokCol:  "hdr",
		},
		{
			name:    "line containing 0x00 0x5d bytes does not fool scan",
			line:    0x01005d,
			heading: longHeading,
			body:    baseLine + "\n",
			tokCol:  "hdr",
		},
		{
			name:    "marker only line of body immediately followed by lowercase ident col",
			line:    1,
			heading: longHeading,
			body:    baseLine,
			tokCol:  identCol,
		},
		{
			name:    "marker last line of body no newline followed by lowercase ident col clamps pe",
			line:    12,
			heading: longHeading,
			body:    "// lead\n" + baseLine,
			tokCol:  identCol + " extra123",
		},
		{
			name:    "marker last line of body with newline followed by lowercase ident col clamps outerTail",
			line:    12,
			heading: longHeading,
			body:    "// lead\n" + baseLine + "\n",
			tokCol:  identCol,
		},
		{
			name:    "refresh marker in body followed by lowercase ident col passes",
			line:    2,
			heading: longHeading,
			body:    baseRefLine + "\n",
			tokCol:  "field refresh",
		},
	}
	for _, tc := range passCases {
		t.Run("pass/"+tc.name, func(t *testing.T) {
			rec := encodeTestChunkRecord(oid, tc.line, tc.heading, tc.body, tc.tokCol)
			put(t, sdb, string(wrapSQLiteLeafPage(rec)), 0o600)
			got := New(base, Scan(sb))
			_ = os.Remove(sdb)
			if len(got) != 0 {
				t.Errorf("valid v15 chunks row flagged: %v", got)
			}
		})
	}

	t.Run("pass/reassembled overflow cell", func(t *testing.T) {
		ovfBody := strings.Repeat("// pad line for overflow\n", 24) + baseLine + "\n"
		rec := encodeTestChunkRecord(oid, 25, longHeading, ovfBody, identCol)
		put(t, sdb, string(wrapSQLiteOverflowDB(rec)), 0o600)
		got := New(base, Scan(sb))
		_ = os.Remove(sdb)
		if len(got) != 0 {
			t.Errorf("valid v15 chunks overflow cell flagged: %v", got)
		}
	})

	t.Run("pass/valid SQLite WAL frame", func(t *testing.T) {
		for _, pgNo := range []uint32{1, 2} {
			rec := encodeTestChunkRecord(oid, 12, longHeading, baseLine+"\n", identCol)
			wal := sdb + "-wal"
			put(t, wal, string(wrapSQLiteWALFramePage(pgNo, rec)), 0o600)
			got := New(base, Scan(sb))
			_ = os.Remove(wal)
			if len(got) != 0 {
				t.Errorf("valid v15 chunks WAL frame (pgNo=%d) flagged: %v", pgNo, got)
			}
		}
	})

	t.Run("sqliteIntSerialLen table", func(t *testing.T) {
		want := map[byte]int{0: 0, 1: 1, 2: 2, 3: 3, 4: 4, 5: 6, 6: 8, 8: 0, 9: 0}
		for b := range 256 {
			gotLen, ok := sqliteIntSerialLen(byte(b))
			expLen, expOK := want[byte(b)]
			if ok != expOK || gotLen != expLen {
				t.Errorf("sqliteIntSerialLen(%d) = (%d, %v), want (%d, %v)", b, gotLen, ok, expLen, expOK)
			}
		}
	})

	malformedHdrSize := append([]byte(nil), encodeTestChunkRecord(oid, 1, longHeading, baseLine, "hdr")...)
	malformedHdrSize[0]++

	malformedLineType := append([]byte(nil), encodeTestChunkRecord(oid, 1, longHeading, baseLine, "hdr")...)
	malformedLineType[3] = 7

	malformedTokType := append([]byte(nil), encodeTestChunkRecord(oid, 1, longHeading, baseLine, "hdr")...)
	malformedTokType[int(malformedTokType[0])-1] = 12

	malformedNonHexOID := encodeTestChunkRecord(strings.Repeat("Z", 40), 1, longHeading, baseLine, "hdr")

	truncatedHdr := []byte{0x09, 0x00, 0x5d, 0x09, 0x81}
	truncatedPayload := append(append([]byte(nil), truncatedHdr...), []byte(longHeading+baseLine)...)

	fullTailRec := encodeTestChunkRecord(oid, 12, longHeading, baseLine+"\n", identCol+strings.Repeat("a", 80))
	truncatedTailRec := fullTailRec[:len(fullTailRec)-60]

	novelB64 := "MIIEpAIBAAKCAQEAnovelkeybody"
	novelAssign := `: "1/` + `/0gNovel` + `Sec` + `ret"`
	forgedEmptyTokKey := append(encodeTestChunkRecord(oid, 1, longHeading, baseLine+"\n", ""), []byte(novelB64)...)
	forgedEmptyTokRef := append(encodeTestChunkRecord(oid, 1, longHeading, baseRefLine+"\n", ""), []byte(novelAssign)...)

	failCases := []struct {
		name     string
		filePath string
		rawFile  []byte
		wantKind string
	}{
		{
			name:     "novel quoted private-key line inside valid chunks row",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 1, longHeading, `var novel = "`+privHdr+`"`, identCol)),
			wantKind: "private-key",
		},
		{
			name:     "bare private-key header inside chunks body",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 1, longHeading, privHdr+"\n", identCol)),
			wantKind: "private-key",
		},
		{
			name:     "bare private-key header cannot borrow quotes from heading and trailing col",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 1, longHeading+`var x = "`, privHdr, `"`+identCol)),
			wantKind: "private-key",
		},
		{
			name:     "private-key header followed by base64 continuation inside chunks body",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 1, longHeading, baseLine+"\n"+novelB64+"\n", "hdr")),
			wantKind: "private-key",
		},
		{
			name:     "malformed hdrSize does not strip heading bytes",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(malformedHdrSize),
			wantKind: "private-key",
		},
		{
			name:     "malformed line serial type does not strip heading bytes",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(malformedLineType),
			wantKind: "private-key",
		},
		{
			name:     "malformed trailing col serial type does not strip heading bytes",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(malformedTokType),
			wantKind: "private-key",
		},
		{
			name:     "malformed non-hex oid does not strip heading bytes",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(malformedNonHexOID),
			wantKind: "private-key",
		},
		{
			name:     "truncated chunks header does not strip bytes",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(truncatedPayload),
			wantKind: "private-key",
		},
		{
			name:     "truncated chunks header does not suppress bare private-key detection",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(append(append([]byte(nil), truncatedHdr...), []byte(privHdr+"\n")...)),
			wantKind: "private-key",
		},
		{
			name:     "forged chunks header in non-SQLite file before private-key with base64 continuation",
			filePath: filepath.Join(sb, "app", "forged-key.bin"),
			rawFile:  encodeTestChunkRecord(oid, 1, longHeading, baseLine+"\n", novelB64),
			wantKind: "private-key",
		},
		{
			name:     "forged chunks header in non-SQLite file before private-key with valid lowercase col",
			filePath: filepath.Join(sb, "app", "forged-key-lower.bin"),
			rawFile:  encodeTestChunkRecord(oid, 1, longHeading, baseLine+"\n", identCol),
			wantKind: "private-key",
		},
		{
			name:     "forged chunks header in non-SQLite file before refresh marker with novel assign",
			filePath: filepath.Join(sb, "app", "forged-ref.bin"),
			rawFile:  encodeTestChunkRecord(oid, 1, longHeading, baseRefLine+"\n", novelAssign),
			wantKind: "refresh-token",
		},
		{
			name:     "valid SQLite DB chunks row with uppercase base64 payload in trailing col",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 12, longHeading, baseLine+"\n", novelB64)),
			wantKind: "private-key",
		},
		{
			name:     "valid SQLite DB chunks row with refresh assignment in trailing col",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 12, longHeading, baseRefLine+"\n", novelAssign)),
			wantKind: "refresh-token",
		},
		{
			name:     "truncated chunks record where trailing col end exceeds page and file len",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(truncatedTailRec),
			wantKind: "private-key",
		},
		{
			name:     "bare marker in chunks heading cannot borrow quotes from chunks body",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 1, "pkg\n"+`var hdr = "`+privHdr, "\"\n// rest", identCol)),
			wantKind: "private-key",
		},
		{
			name:     "bare marker in chunks trailing col cannot borrow quotes from chunks body",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestChunkRecord(oid, 1, longHeading, "// lead\n"+`var hdr = "`, privHdr+`"`+"\n")),
			wantKind: "private-key",
		},
		{
			name:     "forged empty-tok chunks record plus base64 body in SQLite non-leaf page",
			filePath: sdb,
			rawFile:  wrapSQLiteNonLeafDB(forgedEmptyTokKey),
			wantKind: "private-key",
		},
		{
			name:     "forged empty-tok chunks record plus refresh assign in SQLite non-leaf page",
			filePath: sdb,
			rawFile:  wrapSQLiteNonLeafDB(forgedEmptyTokRef),
			wantKind: "refresh-token",
		},
		{
			name:     "forged empty-tok chunks record plus base64 body inside another table TEXT cell",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestTextCellRecord(forgedEmptyTokKey)),
			wantKind: "private-key",
		},
		{
			name:     "forged empty-tok chunks record plus refresh assign inside another table TEXT cell",
			filePath: sdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestTextCellRecord(forgedEmptyTokRef)),
			wantKind: "refresh-token",
		},
		{
			name:     "forged empty-tok chunks record in unreferenced leaf page slack space",
			filePath: sdb,
			rawFile:  wrapSQLiteSlackPage(forgedEmptyTokKey),
			wantKind: "private-key",
		},
		{
			name:     "forged empty-tok chunks record in fake-header file",
			filePath: filepath.Join(sb, "app", "fake-hdr.db"),
			rawFile:  append([]byte(sqliteHeaderMagic), forgedEmptyTokKey...),
			wantKind: "private-key",
		},
	}
	for _, tc := range failCases {
		t.Run("fail/"+tc.name, func(t *testing.T) {
			put(t, tc.filePath, string(tc.rawFile), 0o600)
			got := New(base, Scan(sb))
			_ = os.Remove(tc.filePath)
			if len(got) != 1 || !strings.Contains(got[0], tc.wantKind) {
				t.Errorf("got %v, want 1 hit containing %q", got, tc.wantKind)
			}
		})
	}
}

func encodeTestBrainRecord(scope, id, kind, status, date, title, body, project, updated string) []byte {
	fields := []string{scope, id, kind, status, date, title, body, project, updated}
	cols := []byte{0x00}
	for _, f := range fields {
		cols = appendSQLiteVarint(cols, uint64(2*len(f)+13))
	}
	rec := appendSQLiteVarint(nil, uint64(1+len(cols)))
	rec = append(rec, cols...)
	for _, f := range fields {
		rec = append(rec, f...)
	}
	return rec
}

func TestSQLiteBrainRecordAndOriginHardening(t *testing.T) {
	t.Parallel()
	sb := t.TempDir()
	privHdr := "-----" + "BEGIN OPENSSH " + "PRIVATE " + "KEY-----"
	baseLine := `var hdr = "` + privHdr + `"`
	refKey := "ref" + "resh_" + "tok" + "en"
	baseRefLine := "// field `\"" + refKey + "\"`"
	put(t, filepath.Join(sb, "app", "sample_test.go"), baseLine+"\n"+baseRefLine+"\n", 0o644)
	base := Scan(sb)

	bdb := filepath.Join(sb, "app", ".agents", "scratch", "brain.db")
	validUpd := "2026-12-04T08:00:00Z"
	novelB64 := "MIIEpAIBAAKCAQEAnovelkeybody"
	novelAssign := `: "1/` + `/0gNovel` + `Sec` + `ret"`

	t.Run("pass/valid brain record in SQLite page", func(t *testing.T) {
		rec := encodeTestBrainRecord("project", "BUG-1", "bug", "open", "2026-12-04", "t", baseLine+"\n", "", validUpd)
		put(t, bdb, string(wrapSQLiteLeafPage(rec)), 0o600)
		got := New(base, Scan(sb))
		_ = os.Remove(bdb)
		if len(got) != 0 {
			t.Errorf("valid brain record flagged: %v", got)
		}
	})

	t.Run("pass/valid brain record in overflow cell", func(t *testing.T) {
		body := strings.Repeat("// pad line for brain overflow\n", 20) + baseLine + "\n"
		rec := encodeTestBrainRecord("project", "BUG-2", "bug", "open", "2026-12-04", "t", body, "", validUpd)
		put(t, bdb, string(wrapSQLiteOverflowDB(rec)), 0o600)
		got := New(base, Scan(sb))
		_ = os.Remove(bdb)
		if len(got) != 0 {
			t.Errorf("valid brain overflow cell flagged: %v", got)
		}
	})

	t.Run("pass/valid brain record in WAL frame", func(t *testing.T) {
		rec := encodeTestBrainRecord("project", "BUG-2W", "bug", "open", "2026-12-04", "t", baseLine+"\n", "", validUpd)
		wal := bdb + "-wal"
		put(t, wal, string(wrapSQLiteWALFrame(rec)), 0o600)
		got := New(base, Scan(sb))
		_ = os.Remove(wal)
		if len(got) != 0 {
			t.Errorf("valid brain WAL frame flagged: %v", got)
		}
	})

	fullBrain := encodeTestBrainRecord("project", "BUG-3", "bug", "open", "2026-12-04", "t", baseLine+"\n", "recordbodyfileroundtrip", validUpd)
	truncBrain := fullBrain[:len(fullBrain)-10]
	ovfPad := strings.Repeat("// pad line for brain overflow\n", 20)

	failCases := []struct {
		name     string
		filePath string
		rawFile  []byte
		wantKind string
	}{
		{
			name:     "forged brain record in non-SQLite file",
			filePath: filepath.Join(sb, "app", "forged-brain.bin"),
			rawFile:  encodeTestBrainRecord("project", "BUG-4", "bug", "open", "2026-12-04", "t", baseLine+"\n", novelB64, validUpd),
			wantKind: "private-key",
		},
		{
			name:     "valid SQLite DB brain record with non-ISO updated col",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestBrainRecord("project", "BUG-5", "bug", "open", "2026-12-04", "t", baseLine+"\n", "", novelB64)),
			wantKind: "private-key",
		},
		{
			name:     "valid SQLite DB brain record with ISO-prefixed updated col smuggling base64 body",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestBrainRecord("project", "BUG-5B", "bug", "open", "2026-12-04", "t", baseLine+"\n", "", validUpd+"\n"+novelB64)),
			wantKind: "private-key",
		},
		{
			name:     "truncated brain record exceeding cell end",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(truncBrain),
			wantKind: "private-key",
		},
		{
			name:     "valid leaf page brain record with non-empty project carrying base64 body",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestBrainRecord("project", "BUG-6", "bug", "open", "2026-12-04", "t", baseLine+"\n", novelB64, validUpd)),
			wantKind: "private-key",
		},
		{
			name:     "valid leaf page brain record with non-empty project carrying refresh assign",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestBrainRecord("project", "BUG-7", "bug", "open", "2026-12-04", "t", baseRefLine+"\n", novelAssign, validUpd)),
			wantKind: "refresh-token",
		},
		{
			name:     "valid overflow cell brain record with non-empty project carrying base64 body",
			filePath: bdb,
			rawFile:  wrapSQLiteOverflowDB(encodeTestBrainRecord("project", "BUG-8", "bug", "open", "2026-12-04", "t", ovfPad+baseLine+"\n", novelB64, validUpd)),
			wantKind: "private-key",
		},
		{
			name:     "valid overflow cell brain record with non-empty project carrying refresh assign",
			filePath: bdb,
			rawFile:  wrapSQLiteOverflowDB(encodeTestBrainRecord("project", "BUG-9", "bug", "open", "2026-12-04", "t", ovfPad+baseRefLine+"\n", novelAssign, validUpd)),
			wantKind: "refresh-token",
		},
		{
			name:     "bare marker in brain title cannot borrow closing quote from body",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestBrainRecord("project", "BUG-10", "bug", "open", "2026-12-04", "t\n"+`var hdr = "`+privHdr, "\"\n// rest", "", validUpd)),
			wantKind: "private-key",
		},
		{
			name:     "bare marker in brain project cannot borrow opening quote from body",
			filePath: bdb,
			rawFile:  wrapSQLiteLeafPage(encodeTestBrainRecord("project", "BUG-11", "bug", "open", "2026-12-04", "t", "// lead\n"+`var hdr = "`, privHdr+"\"\n", validUpd)),
			wantKind: "private-key",
		},
	}
	for _, tc := range failCases {
		t.Run("fail/"+tc.name, func(t *testing.T) {
			put(t, tc.filePath, string(tc.rawFile), 0o600)
			got := New(base, Scan(sb))
			_ = os.Remove(tc.filePath)
			if len(got) != 1 || !strings.Contains(got[0], tc.wantKind) {
				t.Errorf("got %v, want 1 hit containing %q", got, tc.wantKind)
			}
		})
	}

	t.Run("isIdentTokensCol", func(t *testing.T) {
		for _, okCase := range []string{"", "hdr", "cmd fyr record 123", "café naïve 9"} {
			if !isIdentTokensCol([]byte(okCase)) {
				t.Errorf("isIdentTokensCol(%q) = false, want true", okCase)
			}
		}
		badCases := [][]byte{
			[]byte("Upper"), []byte("a:b"), []byte("a=b"), []byte("a/b"), []byte("a+b"),
			[]byte(`a"b`), []byte("a'b"), []byte("a\nb"), []byte("a\rb"), []byte("a\tb"), {0xff},
		}
		for _, bad := range badCases {
			if isIdentTokensCol(bad) {
				t.Errorf("isIdentTokensCol(%q) = true, want false", bad)
			}
		}
	})

	t.Run("detectSQLiteOrigin WAL validation", func(t *testing.T) {
		for _, magic := range []uint32{0x377f0682, 0x377f0683} {
			wal := wrapSQLiteWALFrame([]byte("x"))
			binary.BigEndian.PutUint32(wal[0:4], magic)
			got := detectSQLiteOrigin(wal)
			if got.mode != sqliteFile || !got.isWAL || got.pageSize != 4096 {
				t.Errorf("magic %#x: got %+v, want WAL pageSize=4096", magic, got)
			}
		}
		shortWAL := wrapSQLiteWALFrame([]byte("x"))[:100]
		if got := detectSQLiteOrigin(shortWAL); got.mode != sqliteNone {
			t.Errorf("truncated WAL: got %+v, want sqliteNone", got)
		}
		badPS := wrapSQLiteWALFrame([]byte("x"))
		binary.BigEndian.PutUint32(badPS[8:12], 3000)
		if got := detectSQLiteOrigin(badPS); got.mode != sqliteNone {
			t.Errorf("non-power-of-two WAL page size: got %+v, want sqliteNone", got)
		}
	})
}

func build64KDuplicatePtrLeafPage(dupCount int, rec []byte) []byte {
	const pageSize = 65536
	page := make([]byte, pageSize)
	copy(page, sqliteHeaderMagic)
	binary.BigEndian.PutUint16(page[16:18], 1) // SQLite encodes 65536 as 1
	const hdrOff = 100
	page[hdrOff] = 0x0d
	binary.BigEndian.PutUint16(page[hdrOff+3:hdrOff+5], uint16(dupCount))
	cell := appendSQLiteVarint(nil, uint64(len(rec)))
	cell = appendSQLiteVarint(cell, 1)
	cell = append(cell, rec...)
	cOff := pageSize - len(cell)
	copy(page[cOff:], cell)
	for i := range dupCount {
		ptr := hdrOff + 8 + 2*i
		binary.BigEndian.PutUint16(page[ptr:ptr+2], uint16(cOff))
	}
	return page
}

func TestSQLiteLeafCellCacheAndDoS(t *testing.T) {
	t.Parallel()
	sb := t.TempDir()
	privHdr := "-----" + "BEGIN OPENSSH " + "PRIVATE " + "KEY-----"
	baseLine := `var hdr = "` + privHdr + `"`
	put(t, filepath.Join(sb, "app", "sample_test.go"), baseLine+"\n", 0o644)
	base := Scan(sb)

	oid := strings.Repeat("a1b2c3d4", 5)
	longHeading := "app/sample_test.go :: TestSample"
	identCol := "recordbodyfileroundtrip"
	novelB64 := "MIIEpAIBAAKCAQEAnovelkeybody"
	sdb := filepath.Join(sb, "app", ".agents", "scratch", "search.db")

	const dupPtrs = 12000
	manyLines := strings.Repeat(baseLine+"\n", 250)

	t.Run("pass/64KiB page with duplicate cell pointers and 250 markers stays fast", func(t *testing.T) {
		rec := encodeTestChunkRecord(oid, 1, longHeading, manyLines, identCol)
		db := build64KDuplicatePtrLeafPage(dupPtrs, rec)
		put(t, sdb, string(db), 0o600)
		start := time.Now()
		got := New(base, Scan(sb))
		elapsed := time.Since(start)
		_ = os.Remove(sdb)
		if len(got) != 0 {
			t.Errorf("valid 64KiB page flagged: %v", got)
		}
		if elapsed >= time.Second {
			t.Errorf("64KiB duplicate-pointer page took %v, want < 1s", elapsed)
		}
		origin := detectSQLiteOrigin(db)
		if origin.leafCache == nil {
			t.Fatalf("detectSQLiteOrigin returned nil leafCache for valid SQLite DB")
		}
		markerAt := bytes.Index(db, []byte(privHdr))
		if _, _, ok := findInlineLeafCell(db, origin, markerAt, markerAt+len(privHdr)); !ok {
			t.Fatalf("findInlineLeafCell missed valid cell on 64KiB page")
		}
		if len(origin.leafCache[0]) != 1 {
			t.Errorf("leafCache[0] len = %d, want 1 deduplicated cell", len(origin.leafCache[0]))
		}
	})

	t.Run("fail/64KiB page with duplicate cell pointers still flags novel key fast", func(t *testing.T) {
		rec := encodeTestChunkRecord(oid, 1, longHeading, manyLines, novelB64)
		db := build64KDuplicatePtrLeafPage(dupPtrs, rec)
		put(t, sdb, string(db), 0o600)
		start := time.Now()
		got := New(base, Scan(sb))
		elapsed := time.Since(start)
		_ = os.Remove(sdb)
		if len(got) != 1 || !strings.Contains(got[0], "private-key") {
			t.Errorf("got %v, want 1 hit containing private-key", got)
		}
		if elapsed >= time.Second {
			t.Errorf("64KiB duplicate-pointer fail case took %v, want < 1s", elapsed)
		}
	})

	t.Run("fail/overlapping distinct cell pointers on 0x0d page fail closed", func(t *testing.T) {
		const pageSize = 4096
		page := make([]byte, pageSize)
		copy(page, sqliteHeaderMagic)
		binary.BigEndian.PutUint16(page[16:18], pageSize)
		const hdrOff = 100
		page[hdrOff] = 0x0d
		binary.BigEndian.PutUint16(page[hdrOff+3:hdrOff+5], 2)

		forged := encodeTestChunkRecord(oid, 1, longHeading, baseLine+"\n", "")
		innerCell := appendSQLiteVarint(nil, uint64(len(forged)))
		innerCell = appendSQLiteVarint(innerCell, 1)
		innerCell = append(innerCell, forged...)

		outerPayload := append(append([]byte(nil), innerCell...), novelB64...)
		outerRec := encodeTestTextCellRecord(outerPayload)
		outerCell := appendSQLiteVarint(nil, uint64(len(outerRec)))
		outerCell = appendSQLiteVarint(outerCell, 2)
		outerCell = append(outerCell, outerRec...)

		outerOff := pageSize - len(outerCell)
		copy(page[outerOff:], outerCell)
		innerOff := bytes.Index(page[outerOff:], innerCell) + outerOff

		// Put overlapping inner pointer first so a naive linear scan would pick it.
		binary.BigEndian.PutUint16(page[hdrOff+8:hdrOff+10], uint16(innerOff))
		binary.BigEndian.PutUint16(page[hdrOff+10:hdrOff+12], uint16(outerOff))

		put(t, sdb, string(page), 0o600)
		got := New(base, Scan(sb))
		_ = os.Remove(sdb)
		if len(got) != 1 || !strings.Contains(got[0], "private-key") {
			t.Errorf("overlapping distinct cell pointers: got %v, want 1 hit containing private-key", got)
		}
	})
}

func TestScanSQLiteOverflowCraftedNoOOM(t *testing.T) {
	const pageSize = 65536
	const cellCount = 32
	page := make([]byte, pageSize)
	copy(page, sqliteHeaderMagic)
	binary.BigEndian.PutUint16(page[16:18], 1) // 1 encodes 65536 in SQLite header
	const hdrOff = 100
	page[hdrOff] = 0x0d
	binary.BigEndian.PutUint16(page[hdrOff+3:hdrOff+5], cellCount)

	// One crafted overflow cell claiming pLen = 16 MiB and bogus nextPg = 999999.
	pLen := uint64(16 << 20)
	usable := pageSize
	minLocal := (usable-12)*32/255 - 23
	maxLocal := usable - 35
	k := minLocal + (int(pLen)-minLocal)%(usable-4)
	if k > maxLocal {
		k = minLocal
	}
	cellHdr := appendSQLiteVarint(nil, pLen)
	cellHdr = appendSQLiteVarint(cellHdr, 1)
	cOff := usable - (len(cellHdr) + k + 4)
	copy(page[cOff:], cellHdr)
	binary.BigEndian.PutUint32(page[cOff+len(cellHdr)+k:cOff+len(cellHdr)+k+4], 999999)
	for i := range cellCount {
		ptr := hdrOff + 8 + 2*i
		binary.BigEndian.PutUint16(page[ptr:ptr+2], uint16(cOff))
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	cells, spans := extractLeafOverflowCells(page, 1, pageSize, usable, 1, 64<<20, map[int]bool{})
	runtime.ReadMemStats(&after)

	if len(cells) != 0 || len(spans) != 0 {
		t.Fatalf("crafted invalid overflow cell reassembled: cells=%d spans=%d", len(cells), len(spans))
	}
	allocDelta := after.TotalAlloc - before.TotalAlloc
	if allocDelta > 2<<20 {
		t.Fatalf("crafted overflow page allocated %d bytes (> 2 MiB); followOverflowChain pre-allocated or failed to deduplicate cOff", allocDelta)
	}

	// Self-referential overflow page on leaf page 2 (nextPg == pageNo) must also fail closed.
	const ps4 = 4096
	twoPage := make([]byte, 2*ps4)
	copy(twoPage, sqliteHeaderMagic)
	binary.BigEndian.PutUint16(twoPage[16:18], ps4)
	p2 := ps4
	twoPage[p2] = 0x0d
	binary.BigEndian.PutUint16(twoPage[p2+3:p2+5], 1)
	pLen2 := uint64(ps4 + 100)
	minL2 := (ps4-12)*32/255 - 23
	maxL2 := ps4 - 35
	k2 := minL2 + (int(pLen2)-minL2)%(ps4-4)
	if k2 > maxL2 {
		k2 = minL2
	}
	h2 := appendSQLiteVarint(nil, pLen2)
	h2 = appendSQLiteVarint(h2, 1)
	cOff2 := ps4 - (len(h2) + k2 + 4)
	copy(twoPage[p2+cOff2:], h2)
	binary.BigEndian.PutUint32(twoPage[p2+cOff2+len(h2)+k2:p2+cOff2+len(h2)+k2+4], 2) // points to itself (leaf page 2)
	binary.BigEndian.PutUint16(twoPage[p2+8:p2+10], uint16(cOff2))
	if c2, s2 := extractLeafOverflowCells(twoPage, 2, ps4, ps4, 2, 64<<20, map[int]bool{}); len(c2) != 0 || len(s2) != 0 {
		t.Fatalf("self-referential overflow on leaf page 2 succeeded: cells=%d spans=%d", len(c2), len(s2))
	}
}

func runtimeJoin(parts ...string) string {
	return strings.Join(parts, "")
}

// buildOverflowBoundaryDB constructs a valid SQLite DB with one overflowed leaf
// cell on page 1. When reserved > 0 it writes page[20] = reserved and places
// tail immediately into the reserved bytes at the end of overflow page 2 (with
// optional continuation bytes on overflow page 3); when reserved == 0 it places
// tail immediately into the trailing page slack of the final overflow page.
func buildOverflowBoundaryDB(t *testing.T, pageSize, reserved int, chunkEndPayload, nextChunkPayload, tail []byte) ([]byte, int) {
	t.Helper()
	usable := pageSize - reserved
	maxLocal := usable - 35
	minLocal := (usable-12)*32/255 - 23
	chunkCap := usable - 4

	var rec []byte
	var tailOff int
	if reserved == 0 {
		// Single overflow page (page 2): local part + partial overflow chunk + slack.
		// Choose rem > maxLocal-minLocal so SQLite wraps k back to minLocal and leaves
		// trailing slack [pageSize+4+rem, 2*pageSize) right after chunkEndPayload.
		rem := chunkCap - max(len(tail)+16, 64)
		if rem <= maxLocal-minLocal {
			rem = maxLocal - minLocal + 1
		}
		if pageSize-(4+rem) < len(tail) || rem <= len(chunkEndPayload) {
			t.Fatalf("chunkEndPayload (%d) + tail (%d) do not fit pageSize %d slack", len(chunkEndPayload), len(tail), pageSize)
		}
		totalLen := minLocal + rem
		padLen := totalLen - len(chunkEndPayload)
		rec = make([]byte, 0, totalLen)
		rec = append(rec, bytes.Repeat([]byte("a"), padLen)...)
		rec = append(rec, chunkEndPayload...)
		tailOff = pageSize + 4 + rem
	} else {
		// One full overflow page (nextChunkPayload empty) or two full overflow pages
		// (nextChunkPayload padded to chunkCap) so k == minLocal and page 2's chunk
		// ends at exact offset pageSize+usable, immediately before the reserved bytes.
		if len(tail) > reserved {
			t.Fatalf("tail (%d) exceeds reserved (%d)", len(tail), reserved)
		}
		if len(chunkEndPayload) > chunkCap {
			t.Fatalf("chunkEndPayload (%d) exceeds chunkCap (%d)", len(chunkEndPayload), chunkCap)
		}
		firstChunkEnd := minLocal + chunkCap
		padLen := firstChunkEnd - len(chunkEndPayload)
		rec = make([]byte, 0, firstChunkEnd+chunkCap)
		rec = append(rec, bytes.Repeat([]byte("a"), padLen)...)
		rec = append(rec, chunkEndPayload...)
		if len(nextChunkPayload) > 0 {
			if len(nextChunkPayload) > chunkCap {
				t.Fatalf("nextChunkPayload (%d) exceeds chunkCap (%d)", len(nextChunkPayload), chunkCap)
			}
			rec = append(rec, nextChunkPayload...)
			rec = append(rec, bytes.Repeat([]byte(" "), chunkCap-len(nextChunkPayload))...)
		}
		tailOff = pageSize + usable
	}

	k := minLocal + (len(rec)-minLocal)%chunkCap
	if k > maxLocal {
		k = minLocal
	}
	rem := len(rec) - k
	ovfPages := (rem + chunkCap - 1) / chunkCap
	db := make([]byte, (1+ovfPages)*pageSize)
	copy(db, sqliteHeaderMagic)
	binary.BigEndian.PutUint16(db[16:18], uint16(pageSize))
	db[20] = byte(reserved)
	db[100] = 0x0d
	binary.BigEndian.PutUint16(db[103:105], 1)
	const cOff = 120
	binary.BigEndian.PutUint16(db[108:110], cOff)
	cell := appendSQLiteVarint(nil, uint64(len(rec)))
	cell = appendSQLiteVarint(cell, 1)
	cell = append(cell, rec[:k]...)
	cell = binary.BigEndian.AppendUint32(cell, 2)
	copy(db[cOff:], cell)

	pos := k
	for i := range ovfPages {
		oOff := (1 + i) * pageSize
		nextPg := uint32(0)
		if i+1 < ovfPages {
			nextPg = uint32(i + 3)
		}
		binary.BigEndian.PutUint32(db[oOff:oOff+4], nextPg)
		chunk := min(len(rec)-pos, chunkCap)
		copy(db[oOff+4:oOff+4+chunk], rec[pos:pos+chunk])
		pos += chunk
	}
	copy(db[tailOff:], tail)
	if !bytes.HasSuffix(db[pageSize+4:tailOff], chunkEndPayload) {
		t.Fatalf("fixture error: chunkEndPayload does not end immediately before tailOff=%d", tailOff)
	}
	return db, tailOff
}

func TestSQLiteOverflowBoundarySmuggling(t *testing.T) {
	t.Parallel()
	sb := t.TempDir()

	privHdr := runtimeJoin("-----", "BEGIN ", "OPENSSH ", "PRIVATE ", "KEY-----")
	privEnd := runtimeJoin("-----", "END ", "OPENSSH ", "PRIVATE ", "KEY-----")
	basePrivLine := `var hdr = "` + privHdr + `"`
	refKey := runtimeJoin("ref", "resh_", "tok", "en")
	baseRefLine := "// field `\"" + refKey + "\"`"
	baseUnquotedRef := `{"` + refKey + `": x}`
	baseGH := runtimeJoin("gh", "p_", strings.Repeat("A", 36))

	put(t, filepath.Join(sb, "app", "sample_test.go"), strings.Join([]string{
		basePrivLine,
		baseRefLine,
		baseUnquotedRef,
		baseGH,
	}, "\n")+"\n", 0o644)
	base := Scan(sb)

	sdb := filepath.Join(sb, "app", ".agents", "scratch", "search.db")

	// Runtime non-constant synthetic tokens so no literal secrets fold into the test binary.
	awsPre, awsSuf := runtimeJoin("AK", "IA"), runtimeJoin("Q3EGRK", "7TNZ2B", "XW4M")
	ghPre, ghSuf := runtimeJoin("gh", "p_"), strings.Repeat("K", 36)
	antPre, antSuf := runtimeJoin("sk-", "ant-"), strings.Repeat("M", 24)
	gapiPre, gapiSuf := runtimeJoin("AI", "za"), strings.Repeat("N", 35)
	glPre, glSuf := runtimeJoin("gl", "pat-"), strings.Repeat("P", 24)
	yaPre, yaSuf := runtimeJoin("ya", "29."), strings.Repeat("R", 24)
	pemPre, pemSuf := runtimeJoin("-----", "BEGIN ", "OPENSSH "), runtimeJoin("PRIVATE ", "KEY-----")
	refPre, refSuf := runtimeJoin("\"", "ref", "resh_"), runtimeJoin("tok", "en\"", `: "1/`, `/0gNovelSecret"`)
	novelB64 := runtimeJoin("MIIEpAIBAA", "KCAQEAnovel", "keybodydata")
	novelRefColon := runtimeJoin(`: "1/`, `/0gNovel`, `SecretTok"`)
	novelRefEq := runtimeJoin(`= "1/`, `/0gNovel`, `SecretEq"`)

	type boundaryMode struct {
		name      string
		pageSize  int
		reserved  int
		nextChunk []byte
	}
	modes := []boundaryMode{
		{name: "slack", pageSize: 1024, reserved: 0},
		{name: "reserved-single", pageSize: 1024, reserved: 64},
		{name: "reserved-chained", pageSize: 1024, reserved: 64, nextChunk: []byte("// benign continuation line\n")},
	}

	splitCases := []struct {
		name     string
		prefix   string
		suffix   string
		wantKind string
	}{
		{"aws-key", "\n" + awsPre, awsSuf + "\n", "aws-key"},
		{"github-token", "\n" + ghPre, ghSuf + "\n", "github-token"},
		{"anthropic-key", "\n" + antPre, antSuf + "\n", "anthropic-key"},
		{"google-api-key", "\n" + gapiPre, gapiSuf + "\n", "google-api-key"},
		{"gitlab-token", "\n" + glPre, glSuf + "\n", "gitlab-token"},
		{"google-access-token", "\n" + yaPre, yaSuf + "\n", "google-access-token"},
		{"PEM BEGIN header", "\n" + pemPre, pemSuf + "\n", "private-key"},
		{"refresh-token marker", "\n" + refPre, refSuf + "\n", "refresh-token"},
	}

	for _, mode := range modes {
		for _, tc := range splitCases {
			t.Run("split/"+mode.name+"/"+tc.name, func(t *testing.T) {
				db, tailOff := buildOverflowBoundaryDB(t, mode.pageSize, mode.reserved, []byte(tc.prefix), mode.nextChunk, []byte(tc.suffix))
				// Verify scanSQLiteOverflow genuinely produced a covered span ending at tailOff.
				covered := scanSQLiteOverflow(db, maxScan, map[string]int{}, map[string]int{}, map[string]map[[32]byte]int{})
				foundEdge := false
				for _, sp := range covered {
					if sp[1] == tailOff {
						foundEdge = true
						break
					}
				}
				if !foundEdge {
					t.Fatalf("fixture error: no covered span ended at tailOff=%d (covered=%v)", tailOff, covered)
				}
				put(t, sdb, string(db), 0o600)
				got := New(base, Scan(sb))
				_ = os.Remove(sdb)
				if len(got) != 1 || !strings.Contains(got[0], tc.wantKind) {
					t.Errorf("%s/%s: got %v, want 1 hit containing %q", mode.name, tc.name, got, tc.wantKind)
				}
			})
		}
	}

	smuggleCases := []struct {
		name     string
		inChunk  string
		inTail   string
		wantKind string
	}{
		{"baseline private-key + base64 body", "\n" + basePrivLine + "\n", novelB64 + "\n", "private-key"},
		{"baseline private-key no-nl + base64 body", "\n" + basePrivLine, "\n" + novelB64 + "\n", "private-key"},
		{"baseline private-key + PEM span", "\n" + basePrivLine + "\n", "secret-body\n" + privEnd, "private-key"},
		{"baseline refresh-token + colon assign", "\n" + baseRefLine + "\n", novelRefColon + "\n", "refresh-token"},
		{"baseline refresh-token + equals assign", "\n" + baseRefLine + "\n", novelRefEq + "\n", "refresh-token"},
		{"baseline refresh-token + ws then colon", "\n" + baseRefLine + "\n   ", novelRefColon + "\n", "refresh-token"},
		{"baseline refresh-token no-nl + vtab colon", "\n" + baseRefLine, "\v" + novelRefColon + "\n", "refresh-token"},
		{"baseline refresh-token no-nl + vtab equals", "\n" + baseRefLine, "\v" + novelRefEq + "\n", "refresh-token"},
		{"baseline refresh-token no-nl + ff colon", "\n" + baseRefLine, "\f" + novelRefColon + "\n", "refresh-token"},
		{"baseline refresh-token no-nl + ff equals", "\n" + baseRefLine, "\f" + novelRefEq + "\n", "refresh-token"},
		{"baseline unquoted refresh value + tail", "\n" + `{"` + refKey + `": x`, "NovelSecret}\n", "refresh-token"},
		{"baseline unquoted refresh value + nul tail", "\n" + `{"` + refKey + `": x`, "\x00NovelSecret}\n", "refresh-token"},
	}

	for _, mode := range modes {
		for _, tc := range smuggleCases {
			t.Run("smuggle/"+mode.name+"/"+tc.name, func(t *testing.T) {
				db, _ := buildOverflowBoundaryDB(t, mode.pageSize, mode.reserved, []byte(tc.inChunk), mode.nextChunk, []byte(tc.inTail))
				put(t, sdb, string(db), 0o600)
				got := New(base, Scan(sb))
				_ = os.Remove(sdb)
				if len(got) != 1 || !strings.Contains(got[0], tc.wantKind) {
					t.Errorf("%s/%s: got %v, want 1 hit containing %q", mode.name, tc.name, got, tc.wantKind)
				}
			})
		}
	}

	// Non-regression: legitimate overflow cells with zeroed slack or zeroed reserved bytes pass.
	for _, mode := range modes {
		t.Run("pass/"+mode.name+"/benign baseline markers with zeroed boundary", func(t *testing.T) {
			benign := "\n" + basePrivLine + "\n" + baseRefLine + "\n"
			db, _ := buildOverflowBoundaryDB(t, mode.pageSize, mode.reserved, []byte(benign), mode.nextChunk, nil)
			put(t, sdb, string(db), 0o600)
			got := New(base, Scan(sb))
			_ = os.Remove(sdb)
			if len(got) != 0 {
				t.Errorf("%s benign overflow cell flagged: %v", mode.name, got)
			}
		})
	}

	t.Run("pass/baseline token split across legitimate chained overflow chunks", func(t *testing.T) {
		db, _ := buildOverflowBoundaryDB(t, 1024, 64, []byte("\n"+baseGH[:10]), []byte(baseGH[10:]+"\n"), nil)
		put(t, sdb, string(db), 0o600)
		got := New(base, Scan(sb))
		_ = os.Remove(sdb)
		if len(got) != 0 {
			t.Errorf("legitimate split baseline token flagged: %v", got)
		}
	})

	t.Run("inCoveredSpan requires full single-span containment", func(t *testing.T) {
		spans := [][2]int{{100, 200}, {300, 400}}
		if !inCoveredSpan(100, 200, spans) || !inCoveredSpan(120, 180, spans) || !inCoveredSpan(300, 350, spans) {
			t.Errorf("inCoveredSpan rejected fully contained intervals")
		}
		for _, bad := range [][2]int{{99, 120}, {180, 201}, {199, 201}, {150, 350}, {200, 250}, {400, 420}} {
			if inCoveredSpan(bad[0], bad[1], spans) {
				t.Errorf("inCoveredSpan(%d, %d) = true, want false", bad[0], bad[1])
			}
		}
	})
}

func TestCredsSQLiteTestFileNoSecretPatterns(t *testing.T) {
	t.Parallel()
	// Confirm redact.Redact catches bare vendor prefixes that trip fyr gate [secrets].
	for _, needle := range []string{
		runtimeJoin("AK", "IA"),
		runtimeJoin("gh", "p_"),
		runtimeJoin("sk-", "ant-"),
		runtimeJoin("AI", "za"),
		runtimeJoin("gl", "pat-"),
		runtimeJoin("ya", "29."),
	} {
		sample := `{"case ` + needle + `"}`
		if redact.Redact(sample) == sample {
			t.Fatalf("expected redact.Redact to flag bare prefix %q", needle)
		}
	}
	raw, err := os.ReadFile("creds_sqlite_test.go")
	if err != nil {
		t.Fatalf("read creds_sqlite_test.go: %v", err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if redact.Redact(line) != line {
			t.Errorf("creds_sqlite_test.go:%d matched redact.Redact (would trip fyr gate [secrets])", i+1)
		}
	}
}
