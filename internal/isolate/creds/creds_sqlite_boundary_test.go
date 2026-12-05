package creds

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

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
	for _, rel := range []string{
		"creds_span.go",
		"creds_sqlite_record.go",
		"creds_sqlite_test.go",
		"creds_sqlite_chunks_test.go",
		"creds_sqlite_brain_test.go",
		"creds_sqlite_boundary_test.go",
	} {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matched redact.Redact (would trip fyr gate [secrets])", rel, i+1)
			}
		}
	}
}
