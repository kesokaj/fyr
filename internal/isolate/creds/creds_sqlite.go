package creds

import (
	"encoding/binary"
	"sort"
)

const sqliteHeaderMagic = "SQLite format 3\x00"

type sqliteMode uint8

const (
	sqliteNone sqliteMode = iota
	sqliteFile
	sqliteOverflowCell
)

type sqliteOrigin struct {
	mode      sqliteMode
	pageSize  int
	usable    int
	isWAL     bool
	leafCache map[int][][2]int
}

func detectSQLiteOrigin(b []byte) sqliteOrigin {
	if pageSize, usable, _, ok := sqliteGeometry(b); ok {
		return sqliteOrigin{mode: sqliteFile, pageSize: pageSize, usable: usable, leafCache: map[int][][2]int{}}
	}
	if pageSize, ok := sqliteWALPageSize(b); ok {
		return sqliteOrigin{mode: sqliteFile, pageSize: pageSize, usable: pageSize, isWAL: true, leafCache: map[int][][2]int{}}
	}
	return sqliteOrigin{}
}

func sqliteWALPageSize(b []byte) (int, bool) {
	if len(b) < 32 {
		return 0, false
	}
	magic := binary.BigEndian.Uint32(b[0:4])
	if magic != 0x377f0682 && magic != 0x377f0683 {
		return 0, false
	}
	ps := int(binary.BigEndian.Uint32(b[8:12]))
	if ps < 512 || ps > 65536 || ps&(ps-1) != 0 || len(b) < 32+24+ps {
		return 0, false
	}
	return ps, true
}

func leafPageHeader(b []byte, origin sqliteOrigin, start, end int) (pOff, hdrOff, usable int, ok bool) {
	if origin.pageSize <= 0 || start < 0 || end > len(b) {
		return 0, 0, 0, false
	}
	if origin.isWAL {
		return walLeafPageHeader(b, origin.pageSize, start, end)
	}
	pageNo := start/origin.pageSize + 1
	pOff = (pageNo - 1) * origin.pageSize
	if pOff+origin.usable > len(b) || end > pOff+origin.usable {
		return 0, 0, 0, false
	}
	if pageNo == 1 {
		hdrOff = 100
	}
	return pOff, hdrOff, origin.usable, true
}

func walLeafPageHeader(b []byte, pageSize, start, end int) (pOff, hdrOff, usable int, ok bool) {
	if start < 32 {
		return 0, 0, 0, false
	}
	frameSize := 24 + pageSize
	fOff := 32 + ((start-32)/frameSize)*frameSize
	pOff = fOff + 24
	if pOff+pageSize > len(b) || start < pOff || end > pOff+pageSize {
		return 0, 0, 0, false
	}
	pgNo := binary.BigEndian.Uint32(b[fOff : fOff+4])
	if pgNo < 1 {
		return 0, 0, 0, false
	}
	if pgNo == 1 {
		hdrOff = 100
	}
	return pOff, hdrOff, pageSize, true
}

func findInlineLeafCell(b []byte, origin sqliteOrigin, start, end int) (int, int, bool) {
	pOff, hdrOff, usable, ok := leafPageHeader(b, origin, start, end)
	if !ok {
		return 0, 0, false
	}
	cells, cached := origin.leafCache[pOff]
	if !cached {
		cells = loadInlineLeafCells(b, pOff, hdrOff, usable)
		if origin.leafCache != nil {
			origin.leafCache[pOff] = cells
		}
	}
	idx := sort.Search(len(cells), func(i int) bool { return cells[i][1] > start })
	if idx < len(cells) && cells[idx][0] <= start && end <= cells[idx][1] {
		return cells[idx][0], cells[idx][1], true
	}
	return 0, 0, false
}

func loadInlineLeafCells(b []byte, pOff, hdrOff, usable int) [][2]int {
	if pOff+hdrOff+8 > len(b) || b[pOff+hdrOff] != 0x0d {
		return nil
	}
	cellCount := int(binary.BigEndian.Uint16(b[pOff+hdrOff+3 : pOff+hdrOff+5]))
	minCellOff := hdrOff + 8 + 2*cellCount
	if minCellOff > usable {
		return nil
	}
	maxLocal := uint64(usable - 35)
	seen := make(map[int]bool, min(cellCount, 64))
	var cells [][2]int
	for i := range cellCount {
		ptr := pOff + hdrOff + 8 + 2*i
		cOff := int(binary.BigEndian.Uint16(b[ptr : ptr+2]))
		if cOff < minCellOff || cOff >= usable || seen[cOff] {
			continue
		}
		seen[cOff] = true
		if cs, ce, hit := parseInlineCell(b, pOff, cOff, usable, maxLocal); hit {
			cells = append(cells, [2]int{cs, ce})
		}
	}
	return dedupDisjointCells(cells)
}

func parseInlineCell(b []byte, pOff, cOff, usable int, maxLocal uint64) (int, int, bool) {
	pLen, n1 := sqliteVarint9(b, pOff+cOff, pOff+usable)
	_, n2 := sqliteVarint9(b, pOff+cOff+n1, pOff+usable)
	if n1 == 0 || n2 == 0 || pLen == 0 || pLen > maxLocal {
		return 0, 0, false
	}
	cellStart := pOff + cOff + n1 + n2
	cellEnd := cellStart + int(pLen)
	if cellEnd > pOff+usable {
		return 0, 0, false
	}
	return cellStart, cellEnd, true
}

func dedupDisjointCells(cells [][2]int) [][2]int {
	if len(cells) < 2 {
		return cells
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i][0] != cells[j][0] {
			return cells[i][0] < cells[j][0]
		}
		return cells[i][1] < cells[j][1]
	})
	for i := 1; i < len(cells); i++ {
		if cells[i][0] < cells[i-1][1] {
			return nil
		}
	}
	return cells
}

// scanSQLiteOverflow reassembles overflowed table B-tree leaf cells (0x0d) in
// SQLite database files so multi-kilobyte records or chunks split across 4 KiB
// overflow page headers produce the same line/token digests as unsplit exports,
// returning the sorted file byte intervals already scanned in reassembled cells.
func scanSQLiteOverflow(b []byte, maxPayload int64, kinds, unparsed map[string]int, digests map[string]map[[32]byte]int) [][2]int {
	pageSize, usable, nPages, ok := sqliteGeometry(b)
	if !ok {
		return nil
	}
	usedPage := map[int]bool{}
	var covered [][2]int
	for pageNo := 1; pageNo <= nPages; pageNo++ {
		if usedPage[pageNo] {
			continue
		}
		spans := scanLeafOverflowCells(b, pageNo, pageSize, usable, nPages, maxPayload, usedPage, func(cell []byte) {
			recordWindowCredsSkip(cell, len(cell), nil, sqliteOrigin{mode: sqliteOverflowCell}, kinds, unparsed, digests)
		})
		if len(spans) > 0 {
			usedPage[pageNo] = true
		}
		covered = append(covered, spans...)
	}
	sort.Slice(covered, func(i, j int) bool { return covered[i][0] < covered[j][0] })
	return covered
}

func sqliteDBHeader(hdr []byte) (pageSize, usable int, ok bool) {
	if len(hdr) < 100 || string(hdr[:16]) != sqliteHeaderMagic {
		return 0, 0, false
	}
	ps := int(binary.BigEndian.Uint16(hdr[16:18]))
	if ps == 1 {
		ps = 65536
	}
	if ps < 512 || ps > 65536 || ps&(ps-1) != 0 {
		return 0, 0, false
	}
	usable = ps - int(hdr[20])
	if usable < 480 {
		return 0, 0, false
	}
	return ps, usable, true
}

func sqliteGeometry(b []byte) (pageSize, usable, nPages int, ok bool) {
	ps, usable, ok := sqliteDBHeader(b)
	if !ok || len(b) < ps {
		return 0, 0, 0, false
	}
	return ps, usable, len(b) / ps, true
}

func extractLeafOverflowCells(b []byte, pageNo, pageSize, usable, nPages int, maxPayload int64, usedPage map[int]bool) ([][]byte, [][2]int) {
	var cells [][]byte
	spans := scanLeafOverflowCells(b, pageNo, pageSize, usable, nPages, maxPayload, usedPage, func(cell []byte) {
		cells = append(cells, cell)
	})
	return cells, spans
}

func scanLeafOverflowCells(b []byte, pageNo, pageSize, usable, nPages int, maxPayload int64, usedPage map[int]bool, visit func([]byte)) [][2]int {
	pOff := (pageNo - 1) * pageSize
	hdrOff := 0
	if pageNo == 1 {
		hdrOff = 100
	}
	if pOff+hdrOff+8 > len(b) || b[pOff+hdrOff] != 0x0d {
		return nil
	}
	cellCount := int(binary.BigEndian.Uint16(b[pOff+hdrOff+3 : pOff+hdrOff+5]))
	if hdrOff+8+2*cellCount > usable {
		return nil
	}
	var spans [][2]int
	var pageLocals [][2]int
	seen := make(map[int]bool, cellCount)
	for i := range cellCount {
		ptr := pOff + hdrOff + 8 + 2*i
		cOff := int(binary.BigEndian.Uint16(b[ptr : ptr+2]))
		if cOff < hdrOff+8+2*cellCount || cOff >= usable || seen[cOff] {
			continue
		}
		seen[cOff] = true
		cell, cSpans, ok := reassembleOverflowCell(b, pOff, cOff, pageSize, usable, nPages, maxPayload, usedPage, pageLocals)
		if ok {
			pageLocals = append(pageLocals, cSpans[0])
			if visit != nil {
				visit(cell)
			}
			spans = append(spans, cSpans...)
		}
	}
	return spans
}

func reassembleOverflowCell(b []byte, pOff, cOff, pageSize, usable, nPages int, maxPayload int64, usedPage map[int]bool, pageLocals [][2]int) ([]byte, [][2]int, bool) {
	pLen, n1 := sqliteVarint9(b, pOff+cOff, pOff+usable)
	_, n2 := sqliteVarint9(b, pOff+cOff+n1, pOff+usable)
	maxLocal := usable - 35
	if n1 == 0 || n2 == 0 || pLen <= uint64(maxLocal) || pLen > uint64(maxPayload) || pLen > uint64(len(b)) {
		return nil, nil, false
	}
	minLocal := ((usable-12)*32/255 - 23)
	k := minLocal + (int(pLen)-minLocal)%(usable-4)
	if k > maxLocal {
		k = minLocal
	}
	if cOff+n1+n2+k+4 > usable {
		return nil, nil, false
	}
	lStart, lEnd := pOff+cOff+n1+n2, pOff+cOff+n1+n2+k
	if overlapsAny(lStart, lEnd, pageLocals) {
		return nil, nil, false
	}
	nextPg := int(binary.BigEndian.Uint32(b[lEnd : lEnd+4]))
	return followOverflowChain(b, int(pLen), lStart, lEnd, nextPg, pageSize, usable, nPages, usedPage)
}

func followOverflowChain(b []byte, total, lStart, lEnd, nextPg, pageSize, usable, nPages int, usedPage map[int]bool) ([]byte, [][2]int, bool) {
	rem := total - (lEnd - lStart)
	if rem <= 0 || int64(rem) > int64(max(0, nPages-1))*int64(usable-4) {
		return nil, nil, false
	}
	spans := [][2]int{{lStart, lEnd}}
	var chain []int
	seenPg := map[int]bool{lStart/pageSize + 1: true}
	for rem > 0 {
		if nextPg < 2 || nextPg > nPages || usedPage[nextPg] || seenPg[nextPg] {
			return nil, nil, false
		}
		oOff := (nextPg - 1) * pageSize
		chunk := min(rem, usable-4)
		if oOff+4+chunk > len(b) {
			return nil, nil, false
		}
		seenPg[nextPg] = true
		chain = append(chain, nextPg)
		spans = append(spans, [2]int{oOff + 4, oOff + 4 + chunk})
		rem -= chunk
		nextPg = int(binary.BigEndian.Uint32(b[oOff : oOff+4]))
	}
	if nextPg != 0 {
		return nil, nil, false
	}
	buf := make([]byte, 0, total)
	for _, sp := range spans {
		buf = append(buf, b[sp[0]:sp[1]]...)
	}
	for _, pg := range chain {
		usedPage[pg] = true
	}
	return buf, spans, true
}

func sqliteVarint9(b []byte, pos, limit int) (uint64, int) {
	var v uint64
	for i := range 9 {
		if pos+i >= limit || pos+i >= len(b) {
			return 0, 0
		}
		c := b[pos+i]
		if i == 8 {
			return (v << 8) | uint64(c), 9
		}
		v = (v << 7) | uint64(c&0x7f)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func overlapsAny(lo, hi int, spans [][2]int) bool {
	for _, s := range spans {
		if lo < s[1] && s[0] < hi {
			return true
		}
	}
	return false
}
