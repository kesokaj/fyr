package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

type caseFrame struct {
	baseDepth  int
	state      uint8 // 0=waitWord, 1=waitIn, 2=pattern, 3=body
	sawSubject bool
	patStarted bool
}

type parenFrameKind uint8

const (
	parenFrameSubshell parenFrameKind = iota
	parenFrameWord
	parenFrameArith
	parenFrameArithGroup
)

type parenScanner struct {
	frames        []parenFrameKind
	nestDepth     int
	allowCRLFCont bool
	q             byte
	prevLogical   byte
	cmdPos        bool
	cases         []caseFrame
	heredocs      []readledger.HeredocDelim
	unparsed      bool
}

func (sc *parenScanner) depth() int {
	return len(sc.frames)
}

func (sc *parenScanner) inArith() bool {
	if len(sc.frames) == 0 {
		return false
	}
	top := sc.frames[len(sc.frames)-1]
	return top == parenFrameArith || top == parenFrameArithGroup
}

func scanBalancedParenAtom(cmd string, pos int) (int, bool) {
	return scanBalancedParenAtomMode(cmd, pos, 0, true)
}

func scanBalancedParenAtomMode(cmd string, pos, depth int, allowCRLFCont bool) (int, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), true
	}
	sc := parenScanner{frames: []parenFrameKind{parenFrameSubshell}, nestDepth: depth, allowCRLFCont: allowCRLFCont, cmdPos: true}
	for i := pos; i < len(cmd); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(cmd, i, sc.q, sc.nestDepth+1, sc.allowCRLFCont)
			sc.unparsed = sc.unparsed || u
			i, sc.q = next, nextQ
			if sc.q == 0 {
				sc.prevLogical = 1
				sc.markWordSeen()
			}
			continue
		}
		var done bool
		if i, done = sc.stepUnquoted(cmd, i); done {
			return i, sc.unparsed || len(sc.heredocs) > 0
		}
	}
	return len(cmd), true
}

func (sc *parenScanner) topCase() *caseFrame {
	if len(sc.cases) == 0 {
		return nil
	}
	return &sc.cases[len(sc.cases)-1]
}

func (sc *parenScanner) markWordSeen() {
	if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth {
		if top.state == 0 {
			top.sawSubject = true
		} else if top.state == 2 {
			top.patStarted = true
		}
	}
	sc.cmdPos = false
}

func (sc *parenScanner) stepUnquoted(cmd string, i int) (int, bool) {
	switch c := cmd[i]; c {
	case '\\':
		return sc.stepBackslash(cmd, i), false
	case ' ', '\t':
		sc.stepWhitespace(c)
	case '\r':
		if i+1 < len(cmd) && cmd[i+1] == '\n' {
			sc.stepWhitespace(c)
			return i, false
		}
		return sc.stepDefaultByte(cmd, i, c), false
	case '\n':
		return sc.stepNewline(cmd, i), false
	case '#':
		return sc.stepHash(cmd, i), false
	case '`':
		sc.prevLogical = 1
		sc.markWordSeen()
		end, u := scanBacktickAtomCheckedMode(cmd, i+1, sc.allowCRLFCont)
		sc.unparsed = sc.unparsed || u
		return end - 1, false
	case '\'', '"':
		sc.q, sc.prevLogical = c, 1
		sc.markWordSeen()
	case '$', '<', '>':
		return sc.stepSigil(cmd, i), false
	case ';':
		return sc.stepSemicolon(cmd, i), false
	case '&', '|':
		sc.stepAmpOrPipe(c)
	case '(':
		return sc.stepOpenParen(cmd, i), false
	case ')':
		return sc.stepCloseParen(i)
	default:
		return sc.stepDefaultByte(cmd, i, c), false
	}
	return i, false
}

func (sc *parenScanner) stepBackslash(cmd string, i int) int {
	if next, ok := skipGuardLineCont(cmd, i, sc.allowCRLFCont); ok {
		return next
	}
	sc.prevLogical = 1
	sc.markWordSeen()
	return min(i+1, len(cmd)-1)
}

func (sc *parenScanner) stepWhitespace(c byte) {
	if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth && top.state == 0 && top.sawSubject {
		top.state = 1
	}
	if c == '\n' {
		sc.cmdPos = true
	}
	if c == '\r' {
		c = ' '
	}
	sc.prevLogical = c
}

func (sc *parenScanner) stepNewline(cmd string, i int) int {
	sc.stepWhitespace('\n')
	if len(sc.heredocs) == 0 {
		return i
	}
	next, ok := readledger.SkipHeredocBodiesChecked(cmd, i+1, sc.heredocs)
	sc.heredocs = nil
	if !ok {
		sc.unparsed = true
		return len(cmd) - 1
	}
	return next - 1
}

func (sc *parenScanner) stepHash(cmd string, i int) int {
	if !sc.inArith() && isShellCommentBoundary(sc.prevLogical) {
		sc.prevLogical = 1
		return readledger.SkipLineComment(cmd, i)
	}
	sc.prevLogical = '#'
	sc.markWordSeen()
	return i
}

func (sc *parenScanner) stepAmpOrPipe(c byte) {
	prev := sc.prevLogical
	sc.prevLogical = c
	if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth && top.state == 2 && c == '|' {
		return
	}
	if !(c == '&' && (prev == '>' || prev == '<')) {
		sc.cmdPos = true
	}
}

func (sc *parenScanner) stepOpenParen(cmd string, i int) int {
	if sc.inArith() {
		sc.frames = append(sc.frames, parenFrameArithGroup)
		sc.prevLogical = '('
		return i
	}
	if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth && top.state == 2 && !top.patStarted {
		top.patStarted, sc.prevLogical = true, '('
		return i
	}
	if j := skipGuardLineConts(cmd, i+1, sc.allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
		if end, _, isArith, u := scanArithParenAtomMode(cmd, j+1, sc.nestDepth+1, sc.allowCRLFCont); isArith {
			sc.unparsed = sc.unparsed || u
			sc.cmdPos, sc.prevLogical = false, ')'
			sc.markWordSeen()
			return end - 1
		}
	}
	isWord := sc.prevLogical == '@' || sc.prevLogical == '*' || sc.prevLogical == '+' || sc.prevLogical == '?' ||
		(len(sc.frames) > 0 && sc.frames[len(sc.frames)-1] == parenFrameWord && sc.prevLogical == '(')
	if isWord {
		sc.frames = append(sc.frames, parenFrameWord)
	} else {
		sc.frames = append(sc.frames, parenFrameSubshell)
	}
	sc.cmdPos, sc.prevLogical = !isWord, '('
	return i
}

func (sc *parenScanner) stepDefaultByte(cmd string, i int, c byte) int {
	if c == '[' {
		if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth && top.state == 2 {
			closeIdx, ok, u := scanShellBracketExpr(cmd, i+1, sc.nestDepth+1)
			sc.unparsed = sc.unparsed || u
			if ok {
				sc.prevLogical = 1
				sc.markWordSeen()
				return closeIdx
			}
		}
	}
	if !sc.inArith() && isParenWordBoundary(sc.prevLogical) && ((c >= 'a' && c <= 'z') || c == '!' || c == '{') {
		return sc.stepWord(cmd, i)
	}
	sc.prevLogical = c
	sc.markWordSeen()
	return i
}

func isParenWordBoundary(prev byte) bool {
	return prev == 0 || strings.ContainsRune(" \t\n;|&({)", rune(prev))
}

func (sc *parenScanner) stepSigil(cmd string, i int) int {
	c, j := cmd[i], skipGuardLineConts(cmd, i+1, sc.allowCRLFCont)
	if c == '$' && j < len(cmd) && cmd[j] == '\'' {
		sc.q, sc.prevLogical = '$', 1
		sc.markWordSeen()
		return j
	}
	if c == '$' && j < len(cmd) && cmd[j] == '{' {
		end, _, u := scanGuardUnquotedBraceParam(cmd, j+1, sc.nestDepth+1, nil)
		sc.unparsed = sc.unparsed || u
		sc.prevLogical = 1
		sc.markWordSeen()
		return end - 1
	}
	if c == '<' && j < len(cmd) && cmd[j] == '<' {
		if sc.inArith() {
			sc.prevLogical = '<'
			return j
		}
		return sc.stepHeredoc(cmd, j)
	}
	if j < len(cmd) && cmd[j] == '(' {
		sc.markWordSeen()
		if c == '$' {
			end, u := scanDollarParenAtomMode(cmd, j+1, sc.nestDepth+1, sc.allowCRLFCont)
			sc.unparsed = sc.unparsed || u
			sc.cmdPos, sc.prevLogical = false, 1
			return end - 1
		}
		sc.frames = append(sc.frames, parenFrameWord)
		sc.cmdPos, sc.prevLogical = true, '('
		return j
	}
	sc.prevLogical = c
	sc.markWordSeen()
	return i
}

func (sc *parenScanner) stepHeredoc(cmd string, j int) int {
	if k := skipGuardLineConts(cmd, j+1, sc.allowCRLFCont); k < len(cmd) && cmd[k] == '<' {
		sc.prevLogical = '<'
		sc.markWordSeen()
		return k
	}
	hd, next, ok := parseGuardHeredocDelim(cmd, j+1, sc.allowCRLFCont)
	if !ok {
		sc.unparsed = true
		sc.prevLogical = '<'
		sc.markWordSeen()
		return j
	}
	sc.heredocs = append(sc.heredocs, hd)
	sc.prevLogical = 1
	sc.markWordSeen()
	return next - 1
}

func (sc *parenScanner) stepSemicolon(cmd string, i int) int {
	j, top := skipGuardLineConts(cmd, i+1, sc.allowCRLFCont), sc.topCase()
	if top != nil && sc.depth() == top.baseDepth && top.state == 3 && j < len(cmd) && (cmd[j] == ';' || cmd[j] == '&') {
		end := j
		if cmd[j] == ';' {
			if k := skipGuardLineConts(cmd, j+1, sc.allowCRLFCont); k < len(cmd) && cmd[k] == '&' {
				end = k
			}
		}
		top.state, top.patStarted, sc.cmdPos, sc.prevLogical = 2, false, true, ';'
		return end
	}
	sc.cmdPos, sc.prevLogical = true, ';'
	return i
}

func (sc *parenScanner) stepCloseParen(i int) (int, bool) {
	if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth && top.state == 2 {
		top.state, sc.cmdPos, sc.prevLogical = 3, true, ')'
		return i, false
	}
	if len(sc.frames) <= 1 {
		if len(sc.heredocs) > 0 {
			sc.unparsed = true
		}
		return i + 1, true
	}
	wasEmpty := sc.prevLogical == '('
	top := sc.frames[len(sc.frames)-1]
	sc.frames = sc.frames[:len(sc.frames)-1]
	if top == parenFrameWord || top == parenFrameArithGroup {
		sc.cmdPos, sc.prevLogical = false, 1
	} else {
		sc.cmdPos, sc.prevLogical = wasEmpty, ')'
	}
	return i, false
}

func isParenWordStop(cmd string, i int) bool {
	if cmd[i] == '\r' {
		return i+1 < len(cmd) && cmd[i+1] == '\n'
	}
	return strings.ContainsRune(" \t\n;|&()'\"`<>", rune(cmd[i]))
}

func (sc *parenScanner) stepWord(cmd string, start int) int {
	var b strings.Builder
	i := start
	for i < len(cmd) {
		if cmd[i] == '\\' {
			if next, ok := skipGuardLineCont(cmd, i, sc.allowCRLFCont); ok {
				i = next + 1
				continue
			}
			sc.prevLogical = cmd[start]
			sc.markWordSeen()
			return start
		}
		if isParenWordStop(cmd, i) {
			break
		}
		b.WriteByte(cmd[i])
		i++
	}
	if i < len(cmd) && (cmd[i] == '\'' || cmd[i] == '"' || cmd[i] == '`') {
		sc.prevLogical = cmd[start]
		sc.markWordSeen()
		return start
	}
	sc.applyKeywordWord(b.String())
	sc.prevLogical = 1
	return i - 1
}

func (sc *parenScanner) applyKeywordWord(word string) {
	if top := sc.topCase(); top != nil && sc.depth() == top.baseDepth {
		switch {
		case top.state == 0:
			top.sawSubject, sc.cmdPos = true, false
			return
		case top.state == 1 && word == "in":
			top.state, top.patStarted, sc.cmdPos = 2, false, false
			return
		case word == "esac" && ((top.state == 2 && !top.patStarted) || (top.state == 3 && sc.cmdPos)):
			sc.cases, sc.cmdPos = sc.cases[:len(sc.cases)-1], false
			return
		case top.state == 2:
			top.patStarted, sc.cmdPos = true, false
			return
		}
	}
	if sc.cmdPos && word == "case" {
		sc.cases, sc.cmdPos = append(sc.cases, caseFrame{baseDepth: sc.depth()}), false
		return
	}
	switch word {
	case "if", "then", "else", "elif", "do", "while", "until", "!", "{", "time", "coproc":
	default:
		sc.cmdPos = false
	}
}

func isShellCommentBoundary(prev byte) bool {
	return prev == 0 || strings.ContainsRune(" \t\n;|&()", rune(prev))
}
