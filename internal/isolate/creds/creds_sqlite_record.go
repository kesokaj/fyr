package creds

import (
	"unicode"
	"unicode/utf8"
)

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
