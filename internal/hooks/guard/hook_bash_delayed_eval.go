package guard

import (
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

const maxDelayedEvalSubCmds = 256

type delayedEvalTriggers struct {
	hasArithVar    bool
	hasIntAttr     bool
	hasPromptXform bool
}

func (t delayedEvalTriggers) any() bool {
	return t.hasArithVar || t.hasIntAttr || t.hasPromptXform
}

type delayedEvalCollector struct {
	triggers        delayedEvalTriggers
	rawOperands     []string
	pipeOperands    []string
	hasPipeRead     bool
	hasPrintfVarFmt bool
	subCapExceeded  bool
	subCmds         []string
	seenSubCmds     map[string]struct{}
	allowCRLFCont   bool
}

// inspectDelayedEvalMode catches indirect or delayed Bash evaluations across a
// command tree: declare/typeset/local -i/-n, (( ... )), $(( ... )), $[ ... ], let,
// ${arr[expr]}, arr[expr]=, a=([expr]=), ${var:expr}, ${!var}, dynamic-name
// subscript builtins, [[ ... -eq/-ne/-lt/-le/-gt/-ge ... ]], and ${var@P}
// paired with variable bindings (assignments, compound arrays, for/select,
// printf -v, set --, herestrings, heredocs, and piped/procsub read/mapfile).
func inspectDelayedEvalMode(cmd string, segs []ShellSegment, depth int, inheritedSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	c := delayedEvalCollector{allowCRLFCont: allowCRLFCont}
	c.scanSyntax(cmd, 0)
	if !c.triggers.any() && !c.subCapExceeded && !strings.ContainsAny(cmd, "$`\\") {
		return "", false
	}
	c.collectTree(cmd, segs)
	if c.subCapExceeded {
		if IsRelaySession() {
			return "[RELAY_GUARD] delayed evaluation subshell cap exceeded during fyr relay session (fail-closed)", false
		}
		c.triggers.hasArithVar = true
	}
	if !c.triggers.any() {
		return "", false
	}
	if c.triggers.hasPromptXform && IsRelaySession() {
		return "[RELAY_GUARD] prompt transformation (@P) denied during fyr relay session (fail-closed)", false
	}
	if IsRelaySession() && c.hasPrintfVarFmt && c.hasAnyPrintfTriggerOperand() {
		return "[RELAY_GUARD] formatted printf -v paired with delayed evaluation denied during fyr relay session (fail-closed)", false
	}
	rhsList := c.filteredOperands()
	if len(rhsList) == 0 {
		return "", false
	}
	return inspectDelayedEvalRHSList(rhsList, c.triggers, depth, inheritedSep, exportedPrompt, allowCRLFCont)
}

func (c *delayedEvalCollector) collectTree(cmd string, segs []ShellSegment) {
	c.collectSegments(segs)
	for i := 0; i < len(c.subCmds); i++ {
		var subSegs []ShellSegment
		if c.allowCRLFCont {
			subSegs, _ = SplitShellSegmentsDetailed(c.subCmds[i])
		} else {
			subSegs, _ = SplitShellSegmentsPOSIXLF(c.subCmds[i])
		}
		c.collectSegments(subSegs)
	}
	if c.hasPipeRead {
		c.collectAllHeredocs(cmd)
	}
}

func (c *delayedEvalCollector) collectAllHeredocs(cmd string) {
	c.pipeOperands = append(c.pipeOperands, extractAllHeredocBodies(cmd, c.allowCRLFCont)...)
	for _, sub := range c.subCmds {
		if strings.Contains(sub, "<<") {
			c.pipeOperands = append(c.pipeOperands, extractAllHeredocBodies(sub, c.allowCRLFCont)...)
		}
	}
}

func (c *delayedEvalCollector) hasAnyPrintfTriggerOperand() bool {
	for _, op := range c.rawOperands {
		if strings.ContainsAny(op, "$`[\\") {
			return true
		}
	}
	if c.hasPipeRead {
		for _, op := range c.pipeOperands {
			if strings.ContainsAny(op, "$`[\\") {
				return true
			}
		}
	}
	return false
}

func (c *delayedEvalCollector) filteredOperands() []string {
	all := c.rawOperands
	if c.hasPipeRead && len(c.pipeOperands) > 0 {
		all = append(all, c.pipeOperands...)
	}
	var out []string
	for _, op := range all {
		if strings.ContainsAny(op, "$`") || (c.triggers.hasPromptXform && strings.IndexByte(op, '\\') >= 0) {
			out = append(out, op)
		}
	}
	return out
}

func (c *delayedEvalCollector) collectSegments(segs []ShellSegment) {
	inDB, afterFor := false, false
	for i, seg := range segs {
		if inDB && !isDoubleBracketContSep(seg.PrevSep) {
			inDB = false
		}
		rawSeg, _ := stripSegmentCaseArm(seg.Text, inDB, c.allowCRLFCont)
		c.appendHerestringOperands(rawSeg)
		toks, tokExp, _, redirUnparsed, stripRedirs := tokenizeSegmentForGuardWithExpMode(rawSeg, c.allowCRLFCont)
		if redirUnparsed && len(toks) == 0 {
			toks, _ = tokenizeGuardShellSegmentMode(rawSeg, c.allowCRLFCont)
			tokExp, stripRedirs = nil, true
		}
		if len(toks) == 0 {
			continue
		}
		ur := unwrapSegmentCommandMode(toks, tokExp, rawSeg, stripRedirs, c.allowCRLFCont)
		c.recordSegmentTriggers(ur, toks, tokExp, inDB)
		isPiped := i+1 < len(segs) && (segs[i+1].PrevSep == "|" || segs[i+1].PrevSep == "|&")
		afterFor = c.collectSegmentOperands(ur, afterFor, isPiped)
		if inDB {
			inDB = !hasUnquotedDoubleBracketClose(rawSeg, 0, c.allowCRLFCont)
		} else {
			inDB = ur.opensDoubleBracket
		}
	}
}

func (c *delayedEvalCollector) recordSegmentTriggers(ur unwrapResult, toks []string, tokExp []tokenExpandInfo, inDB bool) {
	if hasAssignSubscriptVar(ur.assignToks, c.allowCRLFCont) ||
		hasBuiltinSubscriptVar(ur.cmd, ur.rest, c.allowCRLFCont) ||
		(inDB && hasBuiltinSubscriptVar("[[", toks, c.allowCRLFCont)) ||
		hasDynamicVarNameBuiltin(ur.cmd, ur.rest, ur.restExp) ||
		(inDB && hasDynamicVarNameBuiltin("[[", toks, tokExp)) ||
		(len(ur.exportArgs) > 0 && hasDynamicVarNameBuiltin("export", ur.exportArgs, ur.exportArgsExp)) {
		c.triggers.hasArithVar = true
	}
	if (ur.cmd == "[[" && hasDBArithOp(ur.rest, c.allowCRLFCont)) || (inDB && hasDBArithOp(toks, c.allowCRLFCont)) {
		c.triggers.hasArithVar = true
	}
	c.recordBuiltinTriggers(ur)
}

func (c *delayedEvalCollector) recordBuiltinTriggers(ur unwrapResult) {
	switch ur.cmd {
	case "let":
		c.triggers.hasArithVar = true
	case "declare", "typeset", "local":
		if hasDeclareShortFlag(ur.rest, 'i') {
			c.triggers.hasIntAttr = true
		}
		if hasDeclareShortFlag(ur.rest, 'n') || hasAssignSubscriptVar(ur.rest, c.allowCRLFCont) || hasDeclareCompoundSubscriptVar(ur.rest, c.allowCRLFCont) {
			c.triggers.hasArithVar = true
		}
	case "readonly":
		if hasAssignSubscriptVar(ur.rest, c.allowCRLFCont) || hasDeclareCompoundSubscriptVar(ur.rest, c.allowCRLFCont) {
			c.triggers.hasArithVar = true
		}
	case "read", "mapfile", "readarray":
		c.hasPipeRead = true
	}
}

func (c *delayedEvalCollector) collectSegmentOperands(ur unwrapResult, afterFor, isPiped bool) bool {
	c.rawOperands = appendSplitAssignRHS(c.rawOperands, ur.assignToks)
	c.rawOperands = appendSplitAssignRHS(c.rawOperands, ur.exportArgs)
	c.collectProducerOperands(ur, isPiped)
	switch ur.cmd {
	case "declare", "typeset", "local", "readonly":
		c.rawOperands = appendDeclareOperands(c.rawOperands, ur.rest)
	case "for", "select":
		if len(ur.rest) >= 3 && ur.rest[1] == "in" {
			c.rawOperands = append(c.rawOperands, ur.rest[2:]...)
			return false
		}
		return len(ur.rest) == 1
	case "in":
		if afterFor {
			c.rawOperands = append(c.rawOperands, ur.rest...)
		}
	case "printf":
		c.collectPrintfVarOperands(ur.rest)
	case "set":
		c.rawOperands = appendSetPositionalOperands(c.rawOperands, ur.rest)
	}
	return false
}

func (c *delayedEvalCollector) collectProducerOperands(ur unwrapResult, isPiped bool) {
	if len(ur.rest) == 0 {
		return
	}
	if !isPiped && ur.cmd != "echo" && ur.cmd != "printf" && ur.cmd != "cat" {
		return
	}
	if ur.cmd == "printf" {
		if _, hasVar := extractPrintfVarVals(ur.rest); hasVar {
			return
		}
		vals := stripPrintfLeadingDashDash(ur.rest)
		c.pipeOperands = append(c.pipeOperands, vals...)
		c.pipeOperands = appendDecodedPrintfArgs(c.pipeOperands, vals)
		return
	}
	c.pipeOperands = append(c.pipeOperands, ur.rest...)
	if ur.cmd == "echo" {
		c.pipeOperands = appendDecodedEchoArgs(c.pipeOperands, ur.rest)
	}
}

func (c *delayedEvalCollector) collectPrintfVarOperands(args []string) {
	vals, hasVar := extractPrintfVarVals(args)
	if !hasVar {
		return
	}
	c.rawOperands = append(c.rawOperands, vals...)
	c.rawOperands = appendDecodedPrintfArgs(c.rawOperands, vals)
	if hasPrintfFormatOrEscape(vals) {
		c.hasPrintfVarFmt = true
	}
}

func appendSplitAssignRHS(dst, toks []string) []string {
	for _, tok := range toks {
		if strings.HasPrefix(tok, "-") && strings.IndexByte(tok, '=') < 0 {
			continue
		}
		if rhs, ok := splitAssignRHS(tok); ok && rhs != "" {
			dst = append(dst, rhs)
		}
	}
	return dst
}

func appendSetPositionalOperands(dst, args []string) []string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(dst, args[i+1:]...)
		}
		if a == "-o" || a == "+o" {
			i++
			continue
		}
		if len(a) > 1 && (a[0] == '-' || a[0] == '+') {
			continue
		}
		return append(dst, args[i:]...)
	}
	return dst
}

func (c *delayedEvalCollector) appendHerestringOperands(rawSeg string) {
	if !strings.Contains(rawSeg, "<<<") {
		return
	}
	var q byte
	for i := 0; i < len(rawSeg); i++ {
		if q != 0 {
			next, nextQ, _ := advanceShellQuoteWithSubMode(rawSeg, i, q, 0, c.allowCRLFCont)
			i, q = next, nextQ
			continue
		}
		if rawSeg[i] == '<' && strings.HasPrefix(rawSeg[i:], "<<<") {
			wStart := skipRawCompoundPrefixSpace(rawSeg, i+3, c.allowCRLFCont)
			if wEnd, ok := scanRawTargetWordMode(rawSeg, wStart, c.allowCRLFCont); ok && wEnd > wStart {
				if toks, _ := tokenizeGuardShellSegmentMode(rawSeg[wStart:wEnd], c.allowCRLFCont); len(toks) > 0 {
					c.rawOperands = append(c.rawOperands, toks...)
				}
				i = wEnd - 1
				continue
			}
		}
		i, q = stepRawBraceWordByte(rawSeg, i, c.allowCRLFCont)
	}
}

func inspectDelayedEvalRHSList(rhsList []string, triggers delayedEvalTriggers, depth int, inheritedSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	needGuard, hasDirectSub, hasIndirectArith := false, false, false
	for _, rhs := range rhsList {
		reason, subGuard, direct, indirect := inspectOneDelayedOperand(rhs, triggers.hasPromptXform, depth, inheritedSep, exportedPrompt, allowCRLFCont)
		if reason != "" {
			return reason, false
		}
		needGuard = needGuard || subGuard
		hasDirectSub = hasDirectSub || direct
		hasIndirectArith = hasIndirectArith || indirect
	}
	if IsRelaySession() {
		if triggers.hasPromptXform {
			return "[RELAY_GUARD] prompt transformation (@P) denied during fyr relay session (fail-closed)", false
		}
		if (triggers.hasArithVar && (hasDirectSub || hasIndirectArith)) || (triggers.hasIntAttr && hasIndirectArith) {
			return "[RELAY_GUARD] indirect delayed arithmetic evaluation denied during fyr relay session (fail-closed)", false
		}
	}
	return "", needGuard
}

func inspectOneDelayedOperand(rhs string, isPrompt bool, depth int, inheritedSep string, exportedPrompt, allowCRLFCont bool) (string, bool, bool, bool) {
	direct := hasDelayedSubSigil(rhs)
	indirect := hasIndirectArithDollar(rhs, allowCRLFCont)
	var subs []string
	if _, u := scanArithExpansionsMode(rhs, depth+1, allowCRLFCont, &subs); u {
		indirect = true
	}
	if isPrompt && strings.IndexByte(rhs, '\\') >= 0 {
		dec := decodePromptEscapes(rhs, false)
		direct = direct || hasDelayedSubSigil(dec)
		indirect = indirect || hasIndirectArithDollar(dec, allowCRLFCont)
		if _, u := scanArithExpansionsMode(dec, depth+1, allowCRLFCont, &subs); u {
			indirect = true
		}
	}
	reason, subGuard := inspectBashSubshells(subs, depth, inheritedSep, exportedPrompt, false)
	return reason, subGuard, direct, indirect
}

func (c *delayedEvalCollector) scanSyntax(cmd string, depth int) {
	if depth >= maxGuardBraceDepth {
		return
	}
	var q, prev byte
	for i := 0; i < len(cmd); i++ {
		if q != 0 {
			i, q = c.stepQuoted(cmd, i, q, depth)
			if q == 0 {
				prev = 1
			}
			continue
		}
		i, q, prev = c.stepUnquoted(cmd, i, prev, depth)
	}
}

func (c *delayedEvalCollector) stepQuoted(cmd string, i int, q byte, depth int) (int, byte) {
	if q == '$' {
		next, nextQ, _ := advanceAnsiCQuote(cmd, i)
		return next, nextQ
	}
	if q == '\'' {
		if cmd[i] == '\'' {
			return i, 0
		}
		return i, q
	}
	switch cmd[i] {
	case '\\':
		if next, ok := skipGuardLineCont(cmd, i, c.allowCRLFCont); ok {
			return next, q
		}
		return min(i+1, len(cmd)-1), q
	case '"':
		return i, 0
	case '$':
		return c.stepDollar(cmd, i, true, depth), q
	case '`':
		return c.scanBacktick(cmd, i, true, depth), q
	default:
		return i, q
	}
}

func (c *delayedEvalCollector) stepUnquoted(cmd string, i int, prev byte, depth int) (int, byte, byte) {
	switch ch := cmd[i]; ch {
	case '\\':
		if next, ok := skipGuardLineCont(cmd, i, c.allowCRLFCont); ok {
			return next, 0, prev
		}
		return min(i+1, len(cmd)-1), 0, 1
	case '\'', '"':
		return i, ch, 1
	case '#':
		if i == 0 || isShellCommentBoundary(cmd[i-1]) {
			return readledger.SkipLineComment(cmd, i), 0, '\n'
		}
	case '`':
		return c.scanBacktick(cmd, i, false, depth), 0, 1
	case '<', '>':
		if j := skipGuardLineConts(cmd, i+1, c.allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
			return c.scanParenSub(cmd, j+1, depth), 0, 1
		}
	case '(':
		return c.stepOpenParen(cmd, i, prev, depth), 0, ')'
	case '$':
		if j := skipGuardLineConts(cmd, i+1, c.allowCRLFCont); j < len(cmd) && cmd[j] == '\'' {
			return j, '$', 1
		}
		return c.stepDollar(cmd, i, false, depth), 0, 1
	default:
		if isArrayAssignBoundary(prev) && isIdentStartByte(ch) {
			c.checkRawArrayAssignSubscript(cmd, i, depth)
		}
	}
	return i, 0, cmd[i]
}

func (c *delayedEvalCollector) stepOpenParen(cmd string, i int, prev byte, depth int) int {
	if end, body, ok := matchArithCompoundAt(cmd, i, depth, c.allowCRLFCont); ok {
		if hasArithDynamicToken(body) {
			c.triggers.hasArithVar = true
		}
		c.scanSyntax(body, depth+1)
		return end - 1
	}
	if prev != '=' && !isExtglobPrefixByte(prev) {
		return c.scanParenSub(cmd, i+1, depth)
	}
	return i
}

func (c *delayedEvalCollector) scanParenSub(cmd string, start, depth int) int {
	var local []string
	end, _ := captureGuardParenSubMode(cmd, start, depth+1, c.allowCRLFCont, &local)
	for _, sub := range local {
		c.recordSubCmd(sub, depth)
	}
	return end - 1
}

func (c *delayedEvalCollector) scanBacktick(cmd string, i int, inDQ bool, depth int) int {
	var local []string
	end, _ := captureGuardBacktickMode(cmd, i+1, inDQ, c.allowCRLFCont, &local)
	for _, sub := range local {
		c.recordSubCmd(sub, depth)
	}
	return end - 1
}

func (c *delayedEvalCollector) recordSubCmd(sub string, depth int) {
	if _, seen := c.seenSubCmds[sub]; seen {
		return
	}
	if c.seenSubCmds == nil {
		c.seenSubCmds = make(map[string]struct{}, 8)
	}
	c.seenSubCmds[sub] = struct{}{}
	if len(c.subCmds) >= maxDelayedEvalSubCmds {
		c.subCapExceeded = true
		return
	}
	c.subCmds = append(c.subCmds, sub)
	c.scanSyntax(sub, depth+1)
}

func (c *delayedEvalCollector) checkRawArrayAssignSubscript(cmd string, i, depth int) {
	k := skipGuardLineConts(cmd, i+1, c.allowCRLFCont)
	for k < len(cmd) && isIdentPartByte(cmd[k]) {
		k = skipGuardLineConts(cmd, k+1, c.allowCRLFCont)
	}
	if k >= len(cmd) || cmd[k] != '[' {
		return
	}
	end, _, _ := scanGuardBraceSubscriptMode(cmd, k+1, depth+1, false, false, c.allowCRLFCont, nil)
	if end > k+1 && end <= len(cmd) && cmd[end-1] == ']' && hasArrayAssignOpAt(cmd, end, c.allowCRLFCont) {
		if isArithSubscriptExpr(cmd[k+1:end-1], c.allowCRLFCont) {
			c.triggers.hasArithVar = true
		}
	}
}

func (c *delayedEvalCollector) stepDollar(cmd string, i int, inDQ bool, depth int) int {
	j := skipGuardLineConts(cmd, i+1, c.allowCRLFCont)
	if j >= len(cmd) {
		return i
	}
	switch cmd[j] {
	case '(':
		if end, body, ok := matchArithCompoundAt(cmd, j, depth, c.allowCRLFCont); ok {
			if hasArithDynamicToken(body) {
				c.triggers.hasArithVar = true
			}
			c.scanSyntax(body, depth+1)
			return end - 1
		}
		return c.scanParenSub(cmd, j+1, depth)
	case '[':
		end, innerEnd, _ := scanArithBracketAtomMode(cmd, j+1, depth+1, c.allowCRLFCont)
		body := cmd[j+1 : innerEnd]
		if hasArithDynamicToken(body) {
			c.triggers.hasArithVar = true
		}
		c.scanSyntax(body, depth+1)
		return end - 1
	case '{':
		return c.scanBraceParam(cmd, j+1, inDQ, depth)
	default:
		return i
	}
}

func (c *delayedEvalCollector) scanBraceParam(cmd string, pos int, inDQ bool, depth int) int {
	if isBraceIndirectParam(cmd, pos, c.allowCRLFCont) {
		c.triggers.hasArithVar = true
	}
	i, afterSub := c.scanBraceParamSubscript(cmd, pos, inDQ, depth)
	if isBracePromptTransform(cmd, i, afterSub, c.allowCRLFCont) {
		c.triggers.hasPromptXform = true
	}
	end := scanBraceParamEnd(cmd, pos, inDQ, depth, c.allowCRLFCont)
	bodyEnd := braceParamBodyEnd(cmd, pos, end)
	c.scanBraceParamSlice(cmd, i, bodyEnd, afterSub)
	if bodyEnd > pos && strings.ContainsAny(cmd[pos:bodyEnd], "$`(") {
		c.scanSyntax(cmd[pos:bodyEnd], depth+1)
	}
	return end - 1
}

func (c *delayedEvalCollector) scanBraceParamSubscript(cmd string, pos int, inDQ bool, depth int) (int, bool) {
	subStart, ok := detectBraceSubscriptStart(cmd, pos, c.allowCRLFCont)
	if !ok {
		return pos, false
	}
	subEnd, _, _ := scanGuardBraceSubscriptMode(cmd, subStart+1, depth+1, inDQ, true, c.allowCRLFCont, nil)
	if subEnd > subStart+1 && subEnd <= len(cmd) && cmd[subEnd-1] == ']' {
		if isArithSubscriptExpr(cmd[subStart+1:subEnd-1], c.allowCRLFCont) {
			c.triggers.hasArithVar = true
		}
	}
	return subEnd, true
}

func (c *delayedEvalCollector) scanBraceParamSlice(cmd string, i, bodyEnd int, afterSub bool) {
	sliceStart, ok := detectBraceSliceStart(cmd, i, afterSub, c.allowCRLFCont)
	if ok && sliceStart < bodyEnd && isArithSliceExpr(cmd[sliceStart:bodyEnd], c.allowCRLFCont) {
		c.triggers.hasArithVar = true
	}
}

func scanBraceParamEnd(cmd string, pos int, inDQ bool, depth int, allowCRLFCont bool) int {
	if inDQ {
		end, _, _ := scanGuardDoubleQuotedBraceParamMode(cmd, pos, depth+1, allowCRLFCont, nil)
		return end
	}
	end, _, _ := scanGuardUnquotedBraceParamMode(cmd, pos, depth+1, allowCRLFCont, nil)
	return end
}

func braceParamBodyEnd(cmd string, pos, end int) int {
	if end > pos && cmd[end-1] == '}' {
		return end - 1
	}
	return end
}
