package creds

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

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
