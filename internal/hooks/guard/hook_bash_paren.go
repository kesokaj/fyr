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

type parenScanner struct {
	depth       int
	q           byte
	prevLogical byte
	cmdPos      bool
	cases       []caseFrame
}

func scanBalancedParenAtom(cmd string, pos int) int {
	sc := parenScanner{depth: 1, cmdPos: true}
	for i := pos; i < len(cmd); i++ {
		if sc.q != 0 {
			i, sc.q = advanceShellQuoteWithSub(cmd, i, sc.q)
			if sc.q == 0 {
				sc.prevLogical = 1
				sc.markWordSeen()
			}
			continue
		}
		var done bool
		if i, done = sc.stepUnquoted(cmd, i); done {
			return i
		}
	}
	return len(cmd)
}

func advanceShellQuoteWithSub(s string, i int, q byte) (int, byte) {
	if q == '"' {
		if s[i] == '$' {
			if j := readledger.SkipLineContinuations(s, i+1); j < len(s) && s[j] == '(' {
				return scanBalancedParenAtom(s, j+1) - 1, q
			}
		}
		if s[i] == '`' {
			return scanBacktickAtom(s, i+1) - 1, q
		}
	}
	return readledger.AdvanceShellQuote(s, i, q)
}

func (sc *parenScanner) topCase() *caseFrame {
	if len(sc.cases) == 0 {
		return nil
	}
	return &sc.cases[len(sc.cases)-1]
}

func (sc *parenScanner) markWordSeen() {
	if top := sc.topCase(); top != nil && sc.depth == top.baseDepth {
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
	case ' ', '\t', '\r', '\n':
		sc.stepWhitespace(c)
	case '#':
		return sc.stepHash(cmd, i), false
	case '`':
		sc.prevLogical = 1
		sc.markWordSeen()
		return scanBacktickAtom(cmd, i+1) - 1, false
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
		sc.stepOpenParen()
	case ')':
		return sc.stepCloseParen(i)
	default:
		return sc.stepDefaultByte(cmd, i, c), false
	}
	return i, false
}

func (sc *parenScanner) stepBackslash(cmd string, i int) int {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next
	}
	sc.prevLogical = 1
	sc.markWordSeen()
	return min(i+1, len(cmd)-1)
}

func (sc *parenScanner) stepWhitespace(c byte) {
	if top := sc.topCase(); top != nil && sc.depth == top.baseDepth && top.state == 0 && top.sawSubject {
		top.state = 1
	}
	if c == '\n' {
		sc.cmdPos = true
	}
	sc.prevLogical = c
}

func (sc *parenScanner) stepHash(cmd string, i int) int {
	if isShellCommentBoundary(sc.prevLogical) {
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
	if top := sc.topCase(); top != nil && sc.depth == top.baseDepth && top.state == 2 && c == '|' {
		return
	}
	if !(c == '&' && (prev == '>' || prev == '<')) {
		sc.cmdPos = true
	}
}

func (sc *parenScanner) stepOpenParen() {
	if top := sc.topCase(); top != nil && sc.depth == top.baseDepth && top.state == 2 && !top.patStarted {
		top.patStarted, sc.prevLogical = true, '('
		return
	}
	sc.depth++
	sc.cmdPos, sc.prevLogical = true, '('
}

func (sc *parenScanner) stepDefaultByte(cmd string, i int, c byte) int {
	if isParenWordBoundary(sc.prevLogical) && ((c >= 'a' && c <= 'z') || c == '!' || c == '{') {
		return sc.stepWord(cmd, i)
	}
	sc.prevLogical = c
	sc.markWordSeen()
	return i
}

func isParenWordBoundary(prev byte) bool {
	return prev == 0 || strings.ContainsRune(" \t\r\n;|&({)", rune(prev))
}

func (sc *parenScanner) stepSigil(cmd string, i int) int {
	c, j := cmd[i], readledger.SkipLineContinuations(cmd, i+1)
	if c == '$' && j < len(cmd) && cmd[j] == '\'' {
		sc.q, sc.prevLogical = '$', 1
		sc.markWordSeen()
		return j
	}
	if j < len(cmd) && cmd[j] == '(' {
		sc.markWordSeen()
		sc.depth++
		sc.cmdPos, sc.prevLogical = true, '('
		return j
	}
	sc.prevLogical = c
	sc.markWordSeen()
	return i
}

func (sc *parenScanner) stepSemicolon(cmd string, i int) int {
	j, top := readledger.SkipLineContinuations(cmd, i+1), sc.topCase()
	if top != nil && sc.depth == top.baseDepth && top.state == 3 && j < len(cmd) && (cmd[j] == ';' || cmd[j] == '&') {
		end := j
		if cmd[j] == ';' {
			if k := readledger.SkipLineContinuations(cmd, j+1); k < len(cmd) && cmd[k] == '&' {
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
	if top := sc.topCase(); top != nil && sc.depth == top.baseDepth && top.state == 2 {
		top.state, sc.cmdPos, sc.prevLogical = 3, true, ')'
		return i, false
	}
	if sc.depth-1 == 0 {
		return i + 1, true
	}
	wasEmpty := sc.prevLogical == '('
	sc.depth--
	sc.cmdPos, sc.prevLogical = wasEmpty, ')'
	return i, false
}

func (sc *parenScanner) stepWord(cmd string, start int) int {
	var b strings.Builder
	i := start
	for i < len(cmd) {
		if cmd[i] == '\\' {
			if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
				i = next + 1
				continue
			}
			sc.prevLogical = cmd[start]
			sc.markWordSeen()
			return start
		}
		if strings.ContainsRune(" \t\r\n;|&()'\"`<>", rune(cmd[i])) {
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
	if top := sc.topCase(); top != nil && sc.depth == top.baseDepth {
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
		sc.cases, sc.cmdPos = append(sc.cases, caseFrame{baseDepth: sc.depth}), false
		return
	}
	switch word {
	case "if", "then", "else", "elif", "do", "while", "until", "!", "{", "time", "coproc":
	default:
		sc.cmdPos = false
	}
}

func isShellCommentBoundary(prev byte) bool {
	return prev == 0 || strings.ContainsRune(" \t\n\r;|&(", rune(prev))
}
