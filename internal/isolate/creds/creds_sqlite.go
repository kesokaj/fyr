package creds

import (
	"encoding/binary"
	"sort"
	"unicode"
	"unicode/utf8"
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
		cells, spans := extractLeafOverflowCells(b, pageNo, pageSize, usable, nPages, maxPayload, usedPage)
		if len(spans) > 0 {
			usedPage[pageNo] = true
		}
		for _, cell := range cells {
			recordWindowCredsSkip(cell, len(cell), nil, sqliteOrigin{mode: sqliteOverflowCell}, kinds, unparsed, digests)
		}
		covered = append(covered, spans...)
	}
	sort.Slice(covered, func(i, j int) bool { return covered[i][0] < covered[j][0] })
	return covered
}

func sqliteGeometry(b []byte) (pageSize, usable, nPages int, ok bool) {
	if len(b) < 100 || string(b[:16]) != sqliteHeaderMagic {
		return 0, 0, 0, false
	}
	ps := int(binary.BigEndian.Uint16(b[16:18]))
	if ps == 1 {
		ps = 65536
	}
	if ps < 512 || ps > 65536 || ps&(ps-1) != 0 {
		return 0, 0, 0, false
	}
	usable = ps - int(b[20])
	if usable < 480 || len(b) < ps {
		return 0, 0, 0, false
	}
	return ps, usable, len(b) / ps, true
}

func extractLeafOverflowCells(b []byte, pageNo, pageSize, usable, nPages int, maxPayload int64, usedPage map[int]bool) ([][]byte, [][2]int) {
	pOff := (pageNo - 1) * pageSize
	hdrOff := 0
	if pageNo == 1 {
		hdrOff = 100
	}
	if pOff+hdrOff+8 > len(b) || b[pOff+hdrOff] != 0x0d {
		return nil, nil
	}
	cellCount := int(binary.BigEndian.Uint16(b[pOff+hdrOff+3 : pOff+hdrOff+5]))
	if hdrOff+8+2*cellCount > usable {
		return nil, nil
	}
	var cells [][]byte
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
			cells = append(cells, cell)
			spans = append(spans, cSpans...)
		}
	}
	return cells, spans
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

func inCoveredSpan(start, end int, spans [][2]int) bool {
	_, ok := coveredSpanFor(start, end, spans)
	return ok
}

func coveredSpanFor(start, end int, spans [][2]int) ([2]int, bool) {
	if len(spans) == 0 || start < 0 || end < start {
		return [2]int{}, false
	}
	idx := sort.Search(len(spans), func(i int) bool { return spans[i][1] > start })
	if idx < len(spans) && spans[idx][0] <= start && end <= spans[idx][1] {
		return spans[idx], true
	}
	return [2]int{}, false
}

type chunkCols struct {
	headStart, headEnd int
	bodyStart, bodyEnd int
	tokStart, tokEnd   int
}

func stripSQLiteCellBounds(b []byte, origin sqliteOrigin, ps, pe, start, end int) (int, int, int, bool) {
	var cellStart, cellEnd int
	switch origin.mode {
	case sqliteOverflowCell:
		cellStart, cellEnd = 0, len(b)
	case sqliteFile:
		var ok bool
		cellStart, cellEnd, ok = findInlineLeafCell(b, origin, start, end)
		if !ok {
			return ps, pe, len(b), false
		}
	default:
		return ps, pe, len(b), false
	}
	if cs, ce, cEnd, ok := tryChunkRecordAt(b, cellStart, cellEnd, ps, pe, start, end); ok {
		return cs, ce, cEnd, true
	}
	if rs, re, rEnd, ok := tryBrainRecordAt(b, cellStart, cellEnd, ps, pe, start, end); ok {
		return rs, re, rEnd, true
	}
	return ps, pe, len(b), false
}

func tryChunkRecordAt(b []byte, cellStart, cellEnd, ps, pe, start, end int) (int, int, int, bool) {
	if cellStart < 0 || cellStart+7 > cellEnd || b[cellStart+1] != 0x00 || b[cellStart+2] != 0x5d {
		return ps, pe, len(b), false
	}
	hdrSize, n := readVarint(b, cellStart)
	if n != 1 || hdrSize < 7 || hdrSize > 16 || cellStart+int(hdrSize) > cellEnd {
		return ps, pe, len(b), false
	}
	cols, ok := parseChunkRecordCols(b, cellStart+3, cellStart+int(hdrSize), cellEnd)
	if !ok {
		return ps, pe, len(b), false
	}
	return clampChunkCol(cols, b, ps, pe, start, end)
}

func parseChunkRecordCols(b []byte, pos, payload, cellEnd int) (chunkCols, bool) {
	if pos >= payload {
		return chunkCols{}, false
	}
	lineLen, ok := sqliteIntSerialLen(b[pos])
	if !ok {
		return chunkCols{}, false
	}
	pos++
	var textLens [3]int
	for i := range 3 {
		v, n := readVarint(b, pos)
		if n == 0 || v < 13 || v%2 != 1 || pos+n > payload {
			return chunkCols{}, false
		}
		textLens[i] = int(v-13) / 2
		pos += n
	}
	if pos != payload || payload+40 > cellEnd || !isLowerHex40(b[payload:payload+40]) {
		return chunkCols{}, false
	}
	headStart := payload + 40 + lineLen
	bodyStart := headStart + textLens[0]
	bodyEnd := bodyStart + textLens[1]
	tokEnd := bodyEnd + textLens[2]
	if tokEnd != cellEnd {
		return chunkCols{}, false
	}
	return chunkCols{headStart, bodyStart, bodyStart, bodyEnd, bodyEnd, tokEnd}, true
}

func clampChunkCol(c chunkCols, b []byte, ps, pe, start, end int) (int, int, int, bool) {
	switch {
	case c.bodyStart <= start && end <= c.bodyEnd:
		colEnd := c.tokEnd
		if isIdentTokensCol(b[c.tokStart:c.tokEnd]) {
			colEnd = c.bodyEnd
		}
		return max(ps, c.bodyStart), min(pe, c.bodyEnd), colEnd, true
	case c.headStart <= start && end <= c.headEnd:
		return max(ps, c.headStart), min(pe, c.headEnd), len(b), true
	case c.tokStart <= start && end <= c.tokEnd:
		return max(ps, c.tokStart), min(pe, c.tokEnd), len(b), true
	default:
		return ps, pe, len(b), false
	}
}

func isIdentTokensCol(s []byte) bool {
	for len(s) > 0 {
		r, size := utf8.DecodeRune(s)
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if r != ' ' && !unicode.IsLower(r) && !unicode.IsDigit(r) {
			return false
		}
		s = s[size:]
	}
	return true
}

func sqliteIntSerialLen(t byte) (int, bool) {
	switch t {
	case 0, 8, 9:
		return 0, true
	case 1, 2, 3, 4:
		return int(t), true
	case 5:
		return 6, true
	case 6:
		return 8, true
	}
	return 0, false
}

func sqliteSerialLen(v uint64) (int, bool) {
	switch {
	case v <= 9:
		if v == 7 {
			return 8, true
		}
		return sqliteIntSerialLen(byte(v))
	case v >= 12:
		return int((v - 12) / 2), true
	default:
		return 0, false
	}
}

func tryBrainRecordAt(b []byte, cellStart, cellEnd, ps, pe, start, end int) (int, int, int, bool) {
	if cellStart < 0 || cellStart+11 > cellEnd || b[cellStart+1] != 0x00 {
		return ps, pe, len(b), false
	}
	hdrSize, n := readVarint(b, cellStart)
	if n != 1 || hdrSize < 11 || hdrSize > 32 || cellStart+int(hdrSize) > cellEnd {
		return ps, pe, len(b), false
	}
	colStart, colEnd, outerEnd, ok := parseBrainRecordCols(b, cellStart+2, cellStart+int(hdrSize), cellEnd, start, end)
	if !ok {
		return ps, pe, len(b), false
	}
	return max(ps, colStart), min(pe, colEnd), outerEnd, true
}

func parseBrainRecordCols(b []byte, pos, payload, cellEnd, start, end int) (int, int, int, bool) {
	lens, pos, ok := parseBrainFixedLens(b, pos, payload)
	if !ok {
		return 0, 0, 0, false
	}
	starts, off, mStart, mEnd, mCol, ok := matchBrainCoreCols(lens, payload, cellEnd, start, end)
	if !ok || !isISODate(b[starts[4]:starts[4]+10]) {
		return 0, 0, 0, false
	}
	tStart, tEnd, tHit, ok := matchTrailingCols(b, pos, payload, off, cellEnd, start, end)
	if !ok || (mCol < 0 && !tHit) {
		return 0, 0, 0, false
	}
	if mCol < 0 {
		mStart, mEnd = tStart, tEnd
	}
	outerEnd := len(b)
	if mCol == 6 && isISOTimestamp(b[starts[8]:starts[8]+lens[8]]) {
		outerEnd = starts[8]
	} else if mCol == 6 {
		outerEnd = cellEnd
	}
	return mStart, mEnd, outerEnd, true
}

func parseBrainFixedLens(b []byte, pos, payload int) ([9]int, int, bool) {
	var lens [9]int
	for i := range 9 {
		v, n := readVarint(b, pos)
		if n == 0 || v < 13 || v%2 != 1 || pos+n > payload {
			return lens, 0, false
		}
		lens[i] = int(v-13) / 2
		pos += n
	}
	return lens, pos, lens[4] == 10 && lens[8] >= 20
}

func matchBrainCoreCols(lens [9]int, payload, cellEnd, start, end int) (starts [9]int, off, mStart, mEnd, mCol int, ok bool) {
	off, mCol = payload, -1
	for i, l := range lens {
		if l > cellEnd-off {
			return starts, 0, 0, 0, -1, false
		}
		starts[i] = off
		if off <= start && end <= off+l {
			mStart, mEnd, mCol = off, off+l, i
		}
		off += l
	}
	return starts, off, mStart, mEnd, mCol, true
}

func matchTrailingCols(b []byte, pos, payload, off, cellEnd, start, end int) (int, int, bool, bool) {
	var mStart, mEnd int
	matched := false
	for pos < payload {
		v, n := readVarint(b, pos)
		if n == 0 || pos+n > payload {
			return 0, 0, false, false
		}
		colLen, ok := sqliteSerialLen(v)
		if !ok || colLen > cellEnd-off {
			return 0, 0, false, false
		}
		if off <= start && end <= off+colLen {
			mStart, mEnd, matched = off, off+colLen, true
		}
		off += colLen
		pos += n
	}
	return mStart, mEnd, matched, pos == payload && off == cellEnd
}

func readVarint(b []byte, pos int) (uint64, int) {
	var v uint64
	for i := 0; i < 4 && pos+i < len(b); i++ {
		c := b[pos+i]
		v = (v << 7) | uint64(c&0x7f)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func isISODate(s []byte) bool {
	if len(s) != 10 || s[0] != '2' || s[1] != '0' || s[4] != '-' || s[7] != '-' {
		return false
	}
	for _, i := range [...]int{2, 3, 5, 6, 8, 9} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isISOTimestamp(s []byte) bool {
	if len(s) < 20 || len(s) > 35 || !isISODate(s[:10]) || (s[10] != 'T' && s[10] != ' ') {
		return false
	}
	for _, c := range s[11:] {
		if (c < '0' || c > '9') && c != ':' && c != '.' && c != '-' && c != '+' && c != 'Z' {
			return false
		}
	}
	return true
}

func isLowerHex40(s []byte) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return len(s) == 40
}
