package creds

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stampValidSQLiteHeader(db []byte, pageSize int) []byte {
	out := append([]byte(nil), db...)
	out[18] = 1 // format write version (legacy/journal)
	out[19] = 1 // format read version
	if pageSize > 0 && len(out)%pageSize == 0 {
		binary.BigEndian.PutUint32(out[28:32], uint32(len(out)/pageSize))
	}
	return out
}

func TestScanCredsLargeSQLiteBounded(t *testing.T) {
	t.Parallel()
	opts := Options{MaxScan: 2048, MaxSQLiteScan: 16384}

	sb := t.TempDir()
	privHdr := strings.Join([]string{"-----", "BEGIN OPENSSH ", "PRIVATE ", "KEY-----"}, "")
	baseLine := `var hdr = "` + privHdr + `"`
	put(t, filepath.Join(sb, "app", "sample_test.go"), baseLine+"\n", 0o644)
	base := ScanWith(sb, opts)

	sdb := filepath.Join(sb, "app", ".agents", "scratch", "search.db")
	oid := strings.Repeat("a1b2c3d4", 5)
	cleanRec := encodeTestChunkRecord(oid, 1, "app/sample_test.go :: Sample", baseLine+"\n", "hdr")
	cleanDB := stampValidSQLiteHeader(wrapSQLiteLeafPage(cleanRec), 4096) // 4096 B > MaxScan (2048), <= MaxSQLiteScan (16384)
	put(t, sdb, string(cleanDB), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 0 {
		t.Fatalf("clean oversized search.db flagged: %v", got)
	}

	// Oversized WAL stays capped at MaxScan so unreassembled WAL overflow cells
	// cannot expand beyond MaxScan.
	wal := sdb + "-wal"
	put(t, wal, string(wrapSQLiteWALFrame(cleanRec)), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "larger than 2048") {
		t.Fatalf("oversized search.db-wal = %v, want MaxScan larger-than failure", got)
	}
	_ = os.Remove(wal)

	// Planted novel credential inside oversized search.db fails closed.
	novelAnt := strings.Join([]string{"sk", "ant", strings.Repeat("Q", 24)}, "-")
	dirtyRec := encodeTestChunkRecord(oid, 1, "app/sample_test.go :: Sample", baseLine+"\n"+novelAnt+"\n", "hdr")
	put(t, sdb, string(stampValidSQLiteHeader(wrapSQLiteLeafPage(dirtyRec), 4096)), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "(anthropic-key)") {
		t.Fatalf("planted credential in oversized search.db = %v, want anthropic-key failure", got)
	}

	// Planted novel credential split directly across an overflow page boundary
	// inside a cell whose payload exceeds opts.MaxScan (2048 B) must be reassembled
	// and fail closed (regression for capped maxPayload bypass).
	var ovfDB []byte
	for pad := 300; pad < 900; pad += 7 {
		ovfBody := strings.Repeat("x", pad) + novelAnt + "\n" + strings.Repeat("y", 3000-pad)
		ovfRec := encodeTestChunkRecord(oid, 1, "app/sample_test.go :: Sample", ovfBody, "hdr")
		if len(ovfRec) <= int(opts.MaxScan) {
			continue
		}
		cand := stampValidSQLiteHeader(wrapSQLiteOverflowDB(ovfRec), 512)
		if !strings.Contains(string(cand), novelAnt) {
			ovfDB = cand
			break
		}
	}
	if len(ovfDB) == 0 {
		t.Fatalf("test fixture bug: failed to split novelAnt across overflow page boundary")
	}
	put(t, sdb, string(ovfDB), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "(anthropic-key)") {
		t.Fatalf("boundary-straddling overflow credential in >MaxScan cell = %v, want anthropic-key failure", got)
	}

	// Extreme MaxSQLiteScan (math.MaxInt64) is clamped safely without panic or wrap.
	extremeOpts := Options{MaxScan: 2048, MaxSQLiteScan: math.MaxInt64}
	put(t, sdb, string(cleanDB), 0o600)
	if got := New(base, ScanWith(sb, extremeOpts)); len(got) != 0 {
		t.Fatalf("clean search.db with MaxInt64 MaxSQLiteScan = %v, want clean", got)
	}
	put(t, sdb, string(ovfDB), 0o600)
	if got := New(base, ScanWith(sb, extremeOpts)); len(got) != 1 || !strings.Contains(got[0], "(anthropic-key)") {
		t.Fatalf("dirty search.db with MaxInt64 MaxSQLiteScan = %v, want anthropic-key", got)
	}

	// Exceeding MaxSQLiteScan fails closed even with a valid SQLite header.
	hugeDB := append(append([]byte(nil), cleanDB...), make([]byte, int(opts.MaxSQLiteScan))...)
	hugeDB = stampValidSQLiteHeader(hugeDB, 4096)
	put(t, sdb, string(hugeDB), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "larger than") {
		t.Fatalf("search.db > MaxSQLiteScan = %v, want larger-than failure", got)
	}

	// Trailing non-page-multiple bytes or invalid format version fail closed at MaxScan.
	trailing := append(append([]byte(nil), cleanDB...), "trailing-garbage"...)
	put(t, sdb, string(trailing), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "larger than 2048") {
		t.Fatalf("non-page-multiple search.db = %v, want MaxScan larger-than failure", got)
	}
	badVer := append([]byte(nil), cleanDB...)
	badVer[18] = 0
	put(t, sdb, string(badVer), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "larger than 2048") {
		t.Fatalf("invalid format version search.db = %v, want MaxScan larger-than failure", got)
	}

	// Non-SQLite file at search.db > MaxScan fails closed at MaxScan.
	put(t, sdb, strings.Repeat("not a sqlite file\n", 200), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "larger than 2048") {
		t.Fatalf("non-SQLite oversized search.db = %v, want MaxScan larger-than failure", got)
	}
	_ = os.Remove(sdb)

	// Unallowlisted oversized SQLite path fails closed at MaxScan.
	other := filepath.Join(sb, "app", "other.db")
	put(t, other, string(cleanDB), 0o600)
	if got := New(base, ScanWith(sb, opts)); len(got) != 1 || !strings.Contains(got[0], "larger than 2048") {
		t.Fatalf("unallowlisted oversized SQLite file = %v, want MaxScan larger-than failure", got)
	}
	_ = os.Remove(other)

	// Leaf symlink at search.db fails closed.
	realDB := filepath.Join(sb, "app", "real.bin")
	put(t, realDB, string(cleanDB), 0o600)
	if err := os.Symlink(realDB, sdb); err != nil {
		t.Fatal(err)
	}
	if got := New(base, ScanWith(sb, opts)); len(got) == 0 || !strings.Contains(strings.Join(got, ","), "larger than 2048") {
		t.Fatalf("symlinked oversized search.db = %v, want MaxScan larger-than failure", got)
	}
	_ = os.Remove(sdb)
	_ = os.Remove(realDB)

	// Intermediate parent-directory symlink pointing outside root fails closed.
	outsideDir := t.TempDir()
	put(t, filepath.Join(outsideDir, "search.db"), string(cleanDB), 0o600)
	scratchDir := filepath.Join(sb, "app", ".agents", "scratch")
	if err := os.Remove(scratchDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, scratchDir); err != nil {
		t.Fatal(err)
	}
	if got := New(base, ScanWith(sb, opts)); len(got) == 0 || !strings.Contains(strings.Join(got, ","), "link to a directory") {
		t.Fatalf("parent-symlinked scratch dir = %v, want directory-link failure", got)
	}
}
