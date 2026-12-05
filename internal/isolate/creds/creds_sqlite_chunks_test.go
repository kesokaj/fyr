package creds

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
