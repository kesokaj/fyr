package readledger

import (
	"path/filepath"
	"strings"
)

type bashReadStmt struct {
	text       string
	hasHeredoc bool
	isSubshell bool
	hasOrTrue  bool
}

type readSplitStep struct {
	nextIdx     int
	nextQ       byte
	heredocs    []HeredocDelim
	addedHD     bool
	orTrue      bool
	didFlush    bool
	ok          bool
	prevLogical byte
}

type readSplitState struct {
	out           []bashReadStmt
	heredocs      []HeredocDelim
	cur           strings.Builder
	stmtHeredoc   bool
	stmtOrTrue    bool
	allowCRLFCont bool
	q             byte
	prevLogical   byte
}

func (st *readSplitState) flush() {
	if s := strings.TrimSpace(st.cur.String()); s != "" {
		st.out = append(st.out, bashReadStmt{text: s, hasHeredoc: st.stmtHeredoc, hasOrTrue: st.stmtOrTrue})
	}
	st.cur.Reset()
	st.stmtHeredoc, st.stmtOrTrue = false, false
}

func (st *readSplitState) step(cmd string, i int, allowSubshell bool) (int, bool) {
	if st.q != 0 {
		var ok bool
		i, st.q, ok = stepReadSplitQuoted(cmd, i, st.q, st.allowCRLFCont, &st.cur)
		if st.q == 0 {
			st.prevLogical = 1
		}
		return i, ok
	}
	if cmd[i] == '(' && allowSubshell && !st.stmtHeredoc && strings.TrimSpace(st.cur.String()) == "" {
		inner, closeIdx, ok := extractSimpleSubshell(cmd, i, st.allowCRLFCont)
		if !ok {
			return i, false
		}
		st.out = append(st.out, bashReadStmt{text: inner, isSubshell: true})
		st.cur.Reset()
		st.prevLogical = ')'
		return closeIdx, true
	}
	res := stepReadSplitUnquoted(cmd, i, st.prevLogical, st.heredocs, st.allowCRLFCont, &st.cur)
	if !res.ok {
		return i, false
	}
	st.q, st.heredocs, st.prevLogical = res.nextQ, res.heredocs, res.prevLogical
	st.stmtHeredoc = st.stmtHeredoc || res.addedHD
	st.stmtOrTrue = st.stmtOrTrue || res.orTrue
	if res.didFlush {
		st.flush()
	}
	return res.nextIdx, true
}

func parseBashFileReadsExtended(cmd string) []BashFileRead {
	reads := parseBashFileReadsInDir(cmd, "", false, true, true)
	if !strings.Contains(cmd, "\\\r\n") {
		return reads
	}
	posixReads := parseBashFileReadsInDir(cmd, "", false, true, false)
	return mergeDualDialectReads(reads, posixReads)
}

func mergeDualDialectReads(primary, secondary []BashFileRead) []BashFileRead {
	if len(primary) == 0 {
		return secondary
	}
	secCounts := make(map[BashFileRead]int, len(secondary))
	for _, r := range secondary {
		secCounts[r]++
	}
	out := append([]BashFileRead(nil), secondary...)
	for _, r := range primary {
		if secCounts[r] > 0 {
			secCounts[r]--
			continue
		}
		r.LossyPipe = true
		if secCounts[r] > 0 {
			secCounts[r]--
			continue
		}
		out = append(out, r)
	}
	return out
}

func parseBashFileReadsInDir(cmd, cwd string, unknown, allowSubshell, allowCRLFCont bool) []BashFileRead {
	stmts, ok := splitBashReadStatementsMode(cmd, allowSubshell, allowCRLFCont)
	if !ok {
		return nil
	}
	var out []BashFileRead
	for _, stmt := range stmts {
		if stmt.isSubshell {
			out = append(out, parseBashFileReadsInDir(stmt.text, cwd, unknown, false, allowCRLFCont)...)
			continue
		}
		var reads []BashFileRead
		var stop bool
		reads, cwd, unknown, stop = parseSingleBashReadStmt(stmt, cwd, unknown, allowCRLFCont)
		out = append(out, reads...)
		if stop {
			break
		}
	}
	return out
}

func parseSingleBashReadStmt(stmt bashReadStmt, cwd string, unknown, allowCRLFCont bool) ([]BashFileRead, string, bool, bool) {
	if stmt.hasHeredoc {
		nextDir, nextUnknown, stop := handleHeredocReadStmt(stmt.text, cwd, unknown, allowCRLFCont)
		return nil, nextDir, nextUnknown, stop
	}
	if isBenignBashPrefixStmt(stmt.text, allowCRLFCont) {
		return nil, cwd, unknown, false
	}
	stages, hadStderrRedir, sawWrite, ok := splitReadOnlyPipeStages(stmt.text, allowCRLFCont)
	if sawWrite {
		return nil, cwd, unknown, true
	}
	if !ok || len(stages) != 1 || hadStderrRedir || stmt.hasOrTrue {
		if statementStartsWithDirChange(stmt.text, allowCRLFCont) {
			return nil, "", true, false
		}
		if !ok || len(stages) == 0 {
			return nil, cwd, unknown, false
		}
	} else if handled, nextDir, nextUnknown := stepTrackedBashDir(cwd, unknown, stages[0]); handled {
		return nil, nextDir, nextUnknown, false
	}
	if reads, ok := parseBashReadPipelineMulti(stages); ok {
		return appendResolvedBashReads(nil, reads, cwd, unknown), cwd, unknown, false
	}
	return nil, cwd, unknown, false
}

func handleHeredocReadStmt(text, cwd string, unknown, allowCRLFCont bool) (string, bool, bool) {
	if statementHasWriteRedirectMode(text, allowCRLFCont) {
		return cwd, unknown, true
	}
	if statementStartsWithDirChange(text, allowCRLFCont) {
		return "", true, false
	}
	return cwd, unknown, false
}

func appendResolvedBashReads(out, reads []BashFileRead, cwd string, unknown bool) []BashFileRead {
	for _, r := range reads {
		if r.Path == "" || (!filepath.IsAbs(r.Path) && unknown) {
			continue
		}
		if !filepath.IsAbs(r.Path) {
			r.Path = filepath.ToSlash(filepath.Clean(filepath.Join(cwd, r.Path)))
		}
		out = append(out, r)
	}
	return out
}

func statementStartsWithDirChange(stmt string, allowCRLFCont bool) bool {
	head := firstUnquotedPipeStage(stmt, allowCRLFCont)
	rawToks, _ := tokenizeShellSegmentMode(head, allowCRLFCont)
	toks := stripLeadingEnvAndRedirects(rawToks)
	if len(toks) == 0 {
		return false
	}
	cmdTok := unwrapRedirectedCommandTok(toks)
	return cmdTok == "cd" || cmdTok == "pushd" || cmdTok == "popd"
}

func firstUnquotedPipeStage(stmt string, allowCRLFCont bool) string {
	head := stmt
	scanUnquotedShellCharsMode(stmt, allowCRLFCont, func(i int, ch byte) bool {
		if ch == '|' {
			head = stmt[:i]
			return true
		}
		return false
	})
	return head
}

func stripLeadingEnvAndRedirects(toks []string) []string {
	for len(toks) > 0 {
		if IsEnvAssignToken(toks[0]) {
			toks = toks[1:]
			continue
		}
		if skip := leadingRedirectSkip(toks); skip > 0 {
			toks = toks[skip:]
			continue
		}
		break
	}
	return toks
}

func unwrapRedirectedCommandTok(toks []string) string {
	for len(toks) > 1 {
		toks = skipLeadingRedirects(toks)
		cmdTok := trimRedirectSuffix(toks[0])
		if cmdTok != "builtin" && cmdTok != "command" {
			return cmdTok
		}
		isCommand := cmdTok == "command"
		toks = skipLeadingRedirects(toks[1:])
		for isCommand && len(toks) > 1 && isCommandDefaultPathFlag(toks[0]) {
			toks = skipLeadingRedirects(toks[1:])
		}
		if len(toks) > 1 && toks[0] == "--" {
			toks = skipLeadingRedirects(toks[1:])
		}
	}
	return trimRedirectSuffix(toks[0])
}

func skipLeadingRedirects(toks []string) []string {
	for len(toks) > 1 {
		skip := leadingRedirectSkip(toks)
		if skip <= 0 || skip >= len(toks) {
			break
		}
		toks = toks[skip:]
	}
	return toks
}

func leadingRedirectSkip(toks []string) int {
	t := toks[0]
	idx := strings.IndexAny(t, "<>")
	if idx < 0 {
		return 0
	}
	for i := 0; i < idx; i++ {
		if t[i] < '0' || t[i] > '9' {
			return 0
		}
	}
	if strings.TrimLeft(t[idx:], "<>&") == "" && len(toks) > 1 {
		return 2
	}
	return 1
}

func trimRedirectSuffix(tok string) string {
	if idx := strings.IndexAny(tok, "<>"); idx >= 0 {
		return tok[:idx]
	}
	return tok
}

func splitBashReadStatements(cmd string, allowSubshell bool) ([]bashReadStmt, bool) {
	return splitBashReadStatementsMode(cmd, allowSubshell, true)
}

func splitBashReadStatementsMode(cmd string, allowSubshell, allowCRLFCont bool) ([]bashReadStmt, bool) {
	st := readSplitState{allowCRLFCont: allowCRLFCont}
	for i := 0; i < len(cmd); i++ {
		var ok bool
		if i, ok = st.step(cmd, i, allowSubshell); !ok {
			return nil, false
		}
	}
	if st.q != 0 || len(st.heredocs) > 0 {
		return nil, false
	}
	st.flush()
	return st.out, len(st.out) > 0
}

func stepReadSplitUnquoted(cmd string, i int, prevLogical byte, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	switch ch := cmd[i]; ch {
	case '\\':
		return stepReadSplitBackslash(cmd, i, prevLogical, heredocs, allowCRLFCont, cur)
	case '#':
		if prevLogical == 0 || strings.ContainsRune(" \t\n;&|)", rune(prevLogical)) {
			return readSplitStep{nextIdx: SkipLineComment(cmd, i), heredocs: heredocs, ok: true, prevLogical: 1}
		}
		return stepReadSplitControl(cmd, i, prevLogical, heredocs, allowCRLFCont, cur)
	case '`', '(', ')':
		return readSplitStep{nextIdx: i, heredocs: heredocs}
	case '$', '<', '>':
		return stepReadSplitSigil(cmd, i, prevLogical, heredocs, allowCRLFCont, cur)
	case '\'', '"':
		cur.WriteByte(ch)
		return readSplitStep{nextIdx: i, nextQ: ch, heredocs: heredocs, ok: true, prevLogical: 1}
	default:
		return stepReadSplitControl(cmd, i, prevLogical, heredocs, allowCRLFCont, cur)
	}
}

func stepReadSplitSigil(cmd string, i int, prevLogical byte, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	ch := cmd[i]
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j < len(cmd) && cmd[j] == '(' {
		return readSplitStep{nextIdx: i, heredocs: heredocs}
	}
	if ch == '$' && j < len(cmd) && cmd[j] == '\'' {
		cur.WriteString("$'")
		return readSplitStep{nextIdx: j, nextQ: '$', heredocs: heredocs, ok: true, prevLogical: 1}
	}
	if ch == '$' && j < len(cmd) && cmd[j] == '{' {
		end, hasSub, ok := scanUnquotedBraceParamMode(cmd, j+1, allowCRLFCont)
		if !ok || hasSub {
			return readSplitStep{nextIdx: i, heredocs: heredocs}
		}
		cur.WriteString(cmd[i:end])
		return readSplitStep{nextIdx: end - 1, heredocs: heredocs, ok: true, prevLogical: 1}
	}
	if ch == '<' && j < len(cmd) && cmd[j] == '<' {
		return stepReadSplitHeredoc(cmd, i, j, heredocs, allowCRLFCont, cur)
	}
	return stepReadSplitControl(cmd, i, prevLogical, heredocs, allowCRLFCont, cur)
}

func stepReadSplitHeredoc(cmd string, i, j int, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	if k := skipLineContsMode(cmd, j+1, allowCRLFCont); k < len(cmd) && cmd[k] == '<' {
		cur.WriteString("<<<")
		return readSplitStep{nextIdx: k, heredocs: heredocs, ok: true, prevLogical: '<'}
	}
	hd, next, ok := parseHeredocDelimDetailed(cmd, j+1, allowCRLFCont)
	if !ok {
		return readSplitStep{nextIdx: i, heredocs: heredocs}
	}
	cur.WriteString(cmd[i:next])
	return readSplitStep{nextIdx: next - 1, heredocs: append(heredocs, hd), addedHD: true, ok: true, prevLogical: 1}
}

func stepReadSplitBackslash(cmd string, i int, prevLogical byte, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	if i+1 >= len(cmd) {
		return readSplitStep{nextIdx: i, heredocs: heredocs}
	}
	if next, ok := skipLineContMode(cmd, i, allowCRLFCont); ok {
		return readSplitStep{nextIdx: next, heredocs: heredocs, ok: true, prevLogical: prevLogical}
	}
	cur.WriteString(cmd[i : i+2])
	return readSplitStep{nextIdx: i + 1, heredocs: heredocs, ok: true, prevLogical: 1}
}

func stepReadSplitControl(cmd string, i int, prevLogical byte, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	switch ch := cmd[i]; ch {
	case '\r':
		if i+1 < len(cmd) && cmd[i+1] == '\n' {
			return stepReadSplitNewline(cmd, i, i+2, heredocs)
		}
		cur.WriteByte(ch)
		return readSplitStep{nextIdx: i, heredocs: heredocs, ok: true, prevLogical: ch}
	case '\n':
		return stepReadSplitNewline(cmd, i, i+1, heredocs)
	case ';':
		return readSplitStep{nextIdx: i, heredocs: heredocs, didFlush: true, ok: true, prevLogical: ';'}
	case '&':
		return stepReadSplitAmp(cmd, i, prevLogical, heredocs, allowCRLFCont, cur)
	case '|':
		return stepReadSplitPipe(cmd, i, heredocs, allowCRLFCont, cur)
	default:
		cur.WriteByte(ch)
		return readSplitStep{nextIdx: i, heredocs: heredocs, ok: true, prevLogical: ch}
	}
}

func stepReadSplitNewline(cmd string, i, next int, heredocs []HeredocDelim) readSplitStep {
	if len(heredocs) > 0 {
		var ok bool
		if next, ok = SkipHeredocBodiesChecked(cmd, next, heredocs); !ok {
			return readSplitStep{nextIdx: i, heredocs: heredocs}
		}
		heredocs = nil
	}
	return readSplitStep{nextIdx: next - 1, heredocs: heredocs, didFlush: true, ok: true, prevLogical: '\n'}
}

func stepReadSplitAmp(cmd string, i int, prevLogical byte, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	if prevLogical == '>' || prevLogical == '<' {
		cur.WriteByte('&')
		return readSplitStep{nextIdx: i, heredocs: heredocs, ok: true, prevLogical: '&'}
	}
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j < len(cmd) && cmd[j] == '&' {
		if k := skipLineContsMode(cmd, j+1, allowCRLFCont); k >= len(cmd) || cmd[k] != '&' {
			return readSplitStep{nextIdx: j, heredocs: heredocs, didFlush: true, ok: true, prevLogical: '&'}
		}
	}
	return readSplitStep{nextIdx: i, heredocs: heredocs}
}

func stepReadSplitPipe(cmd string, i int, heredocs []HeredocDelim, allowCRLFCont bool, cur *strings.Builder) readSplitStep {
	j := skipLineContsMode(cmd, i+1, allowCRLFCont)
	if j < len(cmd) && cmd[j] == '|' {
		if next, ok := matchTrailingOrTrue(cmd, j+1); ok {
			return readSplitStep{nextIdx: next, heredocs: heredocs, orTrue: true, didFlush: true, ok: true, prevLogical: ';'}
		}
		return readSplitStep{nextIdx: i, heredocs: heredocs}
	}
	if j < len(cmd) && cmd[j] == '&' {
		return readSplitStep{nextIdx: i, heredocs: heredocs}
	}
	cur.WriteByte('|')
	return readSplitStep{nextIdx: i, heredocs: heredocs, ok: true, prevLogical: '|'}
}

func matchTrailingOrTrue(cmd string, pos int) (int, bool) {
	j := skipHorizontalSpace(cmd, pos)
	var end int
	switch {
	case strings.HasPrefix(cmd[j:], "true"):
		end = j + 4
	case j < len(cmd) && cmd[j] == ':':
		end = j + 1
	default:
		return 0, false
	}
	if end < len(cmd) && !isOrTrueBoundaryByte(cmd, end) {
		return 0, false
	}
	return matchTrailingOrTrueFollow(cmd, end)
}

func isOrTrueBoundaryByte(cmd string, pos int) bool {
	c := cmd[pos]
	if c == '\r' {
		return pos+1 < len(cmd) && cmd[pos+1] == '\n'
	}
	return strings.IndexByte(" \t;&\n#", c) >= 0
}

func matchTrailingOrTrueFollow(cmd string, end int) (int, bool) {
	k := skipHorizontalSpace(cmd, end)
	if k == len(cmd) {
		return k - 1, true
	}
	switch cmd[k] {
	case ';', '\n':
		return k - 1, true
	case '\r':
		return k - 1, k+1 < len(cmd) && cmd[k+1] == '\n'
	case '#':
		return SkipLineComment(cmd, k), true
	case '&':
		if k+1 < len(cmd) && cmd[k+1] == '&' && (k+2 >= len(cmd) || cmd[k+2] != '&') {
			return k + 1, true
		}
	}
	return 0, false
}

func skipHorizontalSpace(s string, pos int) int {
	for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
		pos++
	}
	return pos
}

func isBenignBashPrefixStmt(stmt string, allowCRLFCont bool) bool {
	if hasUnquotedCharMode(stmt, "<>|", allowCRLFCont) {
		return false
	}
	toks, _ := tokenizeShellSegmentMode(stmt, allowCRLFCont)
	if len(toks) == 0 || toks[0] == "export" || toks[0] == "unset" {
		return true
	}
	if toks[0] == "set" {
		return len(toks) >= 2 && (strings.HasPrefix(toks[1], "-") || strings.HasPrefix(toks[1], "+"))
	}
	for _, tok := range toks {
		if !IsEnvAssignToken(tok) {
			return false
		}
	}
	return true
}
