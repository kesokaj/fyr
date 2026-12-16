package guard

import (
	"slices"
	"strings"
)

var arraySubscriptBuiltins = []string{
	"unset", "let", "declare", "typeset", "local", "export",
	"readonly", "printf", "read", "test", "[", "[[",
}

// scanDollarParenAtomMode scans $(...) or $((...)) starting immediately after "$(".
// If the construct is a valid $((...)) arithmetic expansion closing with "))",
// bit-shift "<<" tokens inside it are not misclassified as heredocs.
func scanDollarParenAtomMode(cmd string, pos, depth int, allowCRLFCont bool) (int, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), true
	}
	if j := skipGuardLineConts(cmd, pos, allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
		if end, _, isArith, u := scanArithParenAtomMode(cmd, j+1, depth+1, allowCRLFCont); isArith {
			return end, u
		}
	}
	return scanBalancedParenAtomMode(cmd, pos, depth+1, allowCRLFCont)
}

// scanArithParenAtomMode attempts to scan an arithmetic ((...)) or $((...)) body
// starting immediately after the second "(". It returns isArith=true only when
// the balanced body closes with a matching "))" pair.
func scanArithParenAtomMode(cmd string, start, depth int, allowCRLFCont bool) (int, int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), start, false, true
	}
	sc := parenScanner{frames: []parenFrameKind{parenFrameArith}, nestDepth: depth, allowCRLFCont: allowCRLFCont}
	for i := start; i < len(cmd); i++ {
		if sc.q != 0 {
			next, nextQ, u := advanceShellQuoteWithSubMode(cmd, i, sc.q, sc.nestDepth+1, allowCRLFCont)
			sc.unparsed = sc.unparsed || u
			i, sc.q = next, nextQ
			if sc.q == 0 {
				sc.prevLogical = 1
			}
			continue
		}
		next, done := sc.stepUnquoted(cmd, i)
		if !done {
			i = next
			continue
		}
		closeIdx := next - 1
		if k := skipGuardLineConts(cmd, closeIdx+1, allowCRLFCont); k < len(cmd) && cmd[k] == ')' {
			return k + 1, closeIdx, true, sc.unparsed || len(sc.heredocs) > 0
		}
		return 0, 0, false, false
	}
	return 0, 0, false, false
}

// captureGuardDollarParenMode scans $(...) or $((...)) starting after "$(".
// Arithmetic $((...)) extracts nested command/brace/backtick expansions without
// enqueueing the raw arithmetic expression itself as a subshell command.
func captureGuardDollarParenMode(cmd string, start, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	if j := skipGuardLineConts(cmd, start, allowCRLFCont); j < len(cmd) && cmd[j] == '(' {
		if end, innerEnd, isArith, u := scanArithParenAtomMode(cmd, j+1, depth+1, allowCRLFCont); isArith {
			_, innerU := scanArithExpansionsMode(cmd[j+1:innerEnd], depth+1, allowCRLFCont, subs)
			return end, true, u || innerU
		}
	}
	end, u := captureGuardParenSubMode(cmd, start, depth+1, allowCRLFCont, subs)
	return end, true, u
}

// scanArithExpansionsMode scans an arithmetic expression body under Bash
// double-quote expansion semantics: single quotes and $'...' do not suppress
// nested command substitutions, backticks, or ${...} expansions, and backslash
// escaping applies only to line continuations, \$, \`, and \\.
func scanArithExpansionsMode(body string, depth int, allowCRLFCont bool, subs *[]string) (bool, bool) {
	if depth >= maxGuardBraceDepth {
		return false, true
	}
	hasExp, unparsed := false, false
	for i := 0; i < len(body); i++ {
		var exp, u bool
		i, exp, u = stepArithExpansionByte(body, i, depth, allowCRLFCont, subs)
		hasExp, unparsed = hasExp || exp, unparsed || u
	}
	return hasExp, unparsed
}

func stepArithExpansionByte(body string, i, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	switch body[i] {
	case '\\':
		if next, ok := skipGuardLineCont(body, i, allowCRLFCont); ok {
			return next, false, false
		}
		if i+1 < len(body) && (body[i+1] == '$' || body[i+1] == '`' || body[i+1] == '\\') {
			return i + 1, false, false
		}
		return i, false, false
	case '`':
		end, u := captureGuardBacktickMode(body, i+1, false, allowCRLFCont, subs)
		return end - 1, true, u
	case '$':
		return stepArithExpansionDollar(body, i, depth, allowCRLFCont, subs)
	default:
		return i, false, false
	}
}

func stepArithExpansionDollar(body string, i, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	j := skipGuardLineConts(body, i+1, allowCRLFCont)
	if j >= len(body) {
		return i, false, false
	}
	switch body[j] {
	case '(':
		end, exp, u := captureGuardDollarParenMode(body, j+1, depth+1, allowCRLFCont, subs)
		return end - 1, exp, u
	case '{':
		end, exp, u := scanGuardDoubleQuotedBraceParamMode(body, j+1, depth+1, allowCRLFCont, subs)
		return end - 1, exp, u
	case '[':
		end, exp, u := captureGuardDollarBracketMode(body, j+1, depth+1, allowCRLFCont, subs)
		return end - 1, exp, u
	default:
		return i, false, false
	}
}

func advanceShellQuoteWithSubMode(s string, i int, q byte, depth int, allowCRLFCont bool) (int, byte, bool) {
	if q == '$' {
		return advanceAnsiCQuote(s, i)
	}
	if q == '"' {
		if next, u, ok := advanceDoubleQuoteSubMode(s, i, depth, allowCRLFCont); ok {
			return next, q, u
		}
		if s[i] == '\\' {
			if next, ok := skipGuardLineCont(s, i, allowCRLFCont); ok {
				return next, q, false
			}
			return min(i+1, len(s)-1), q, false
		}
	}
	next, nextQ := advanceGuardShellQuote(s, i, q, allowCRLFCont)
	return next, nextQ, false
}

func advanceDoubleQuoteSubMode(s string, i, depth int, allowCRLFCont bool) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(s) - 1, true, true
	}
	if s[i] == '$' {
		j := skipGuardLineConts(s, i+1, allowCRLFCont)
		if j < len(s) && s[j] == '(' {
			end, u := scanDollarParenAtomMode(s, j+1, depth+1, allowCRLFCont)
			return end - 1, u, true
		}
		if j < len(s) && s[j] == '{' {
			end, _, u := scanGuardDoubleQuotedBraceParamMode(s, j+1, depth+1, allowCRLFCont, nil)
			return end - 1, u, true
		}
		if j < len(s) && s[j] == '[' {
			end, _, u := scanArithBracketAtomMode(s, j+1, depth+1, allowCRLFCont)
			return end - 1, u, true
		}
	}
	if s[i] == '`' {
		end, u := scanBacktickAtomCheckedMode(s, i+1, allowCRLFCont)
		return end - 1, u, true
	}
	return i, false, false
}

// scanArithBracketAtomMode scans deprecated Bash $[ ... ] arithmetic expansion
// starting immediately after "$[". Returns (endAfterClose, innerEnd, unparsed).
func scanArithBracketAtomMode(cmd string, start, depth int, allowCRLFCont bool) (int, int, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), start, true
	}
	bDepth, unparsed := 1, false
	for i := start; i < len(cmd); i++ {
		next, u, done := stepArithBracketByte(cmd, i, depth, &bDepth, allowCRLFCont)
		unparsed = unparsed || u
		if done {
			return next, i, unparsed
		}
		i = next
	}
	return len(cmd), len(cmd), true
}

func stepArithBracketByte(cmd string, i, depth int, bDepth *int, allowCRLFCont bool) (int, bool, bool) {
	switch cmd[i] {
	case '[':
		*bDepth++
		return i, false, false
	case ']':
		if *bDepth--; *bDepth == 0 {
			return i + 1, false, true
		}
		return i, false, false
	case '\\':
		if next, ok := skipGuardLineCont(cmd, i, allowCRLFCont); ok {
			return next, false, false
		}
		return min(i+1, len(cmd)-1), false, false
	case '`':
		end, u := scanBacktickAtomCheckedMode(cmd, i+1, allowCRLFCont)
		return end - 1, u, false
	case '$':
		return stepArithBracketDollar(cmd, i, depth, allowCRLFCont)
	default:
		return i, false, false
	}
}

func stepArithBracketDollar(cmd string, i, depth int, allowCRLFCont bool) (int, bool, bool) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) {
		return i, false, false
	}
	switch cmd[j] {
	case '(':
		end, u := scanDollarParenAtomMode(cmd, j+1, depth+1, allowCRLFCont)
		return end - 1, u, false
	case '{':
		end, _, u := scanGuardDoubleQuotedBraceParamMode(cmd, j+1, depth+1, allowCRLFCont, nil)
		return end - 1, u, false
	case '[':
		end, _, u := scanArithBracketAtomMode(cmd, j+1, depth+1, allowCRLFCont)
		return end - 1, u, false
	default:
		return i, false, false
	}
}

func captureGuardDollarBracketMode(cmd string, start, depth int, allowCRLFCont bool, subs *[]string) (int, bool, bool) {
	if depth >= maxGuardBraceDepth {
		return len(cmd), false, true
	}
	end, innerEnd, u := scanArithBracketAtomMode(cmd, start, depth+1, allowCRLFCont)
	_, innerU := scanArithExpansionsMode(cmd[start:innerEnd], depth+1, allowCRLFCont, subs)
	return end, true, u || innerU
}

func (g bashGuardCtx) inspectBuiltinArraySubscripts(cmd string, args []string, depth int, chainSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	if !slices.Contains(arraySubscriptBuiltins, cmd) || len(args) == 0 {
		return "", false
	}
	needGuard := false
	for i, arg := range args {
		expr, ok := extractBuiltinArithExpr(cmd, arg, i)
		if !ok {
			continue
		}
		reason, subGuard := g.inspectArithExprArg(expr, depth, chainSep, exportedPrompt, allowCRLFCont)
		if reason != "" {
			return reason, false
		}
		needGuard = needGuard || subGuard
	}
	return "", needGuard
}

func extractBuiltinArithExpr(cmd, arg string, idx int) (string, bool) {
	if cmd == "let" {
		if idx == 0 && arg == "--" {
			return "", false
		}
		return arg, true
	}
	openIdx := strings.IndexByte(arg, '[')
	closeIdx := strings.LastIndexByte(arg, ']')
	if openIdx < 0 || closeIdx <= openIdx {
		return "", false
	}
	return arg[openIdx+1 : closeIdx], true
}

func (g bashGuardCtx) inspectArithExprArg(expr string, depth int, chainSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	var subs []string
	_, unparsed := scanArithExpansionsMode(expr, 0, allowCRLFCont, &subs)
	if allowCRLFCont && strings.Contains(expr, "\\\r\n") {
		var lfSubs []string
		_, lfU := scanArithExpansionsMode(expr, 0, false, &lfSubs)
		subs = mergeUniqueStrings(subs, lfSubs)
		unparsed = unparsed || lfU
	}
	if unparsed {
		if reason := relayFailClosed("[RELAY_GUARD] malformed arithmetic subscript expansion denied during fyr relay session (fail-closed)"); reason != "" {
			return reason, false
		}
	}
	return g.inspectBashSubshells(subs, depth, chainSep, exportedPrompt, false)
}

func (g bashGuardCtx) inspectAssignSubscripts(assignToks []string, depth int, chainSep string, exportedPrompt, allowCRLFCont bool) (string, bool) {
	needGuard := false
	for _, tok := range assignToks {
		rhs, ok := splitAssignRHS(tok)
		if !ok {
			continue
		}
		openIdx := strings.IndexByte(rhs, '[')
		closeIdx := strings.LastIndexByte(rhs, ']')
		if openIdx < 0 || closeIdx <= openIdx {
			continue
		}
		inner := rhs[openIdx+1 : closeIdx]
		if !hasSubscriptExpansionSigil(inner) {
			continue
		}
		reason, subGuard := g.inspectArithExprArg(inner, depth, chainSep, exportedPrompt, allowCRLFCont)
		if reason != "" {
			return reason, false
		}
		needGuard = needGuard || subGuard
	}
	return "", needGuard
}

func splitAssignRHS(tok string) (string, bool) {
	openIdx := strings.IndexByte(tok, '[')
	eqIdx := strings.IndexByte(tok, '=')
	if eqIdx < 0 {
		return "", false
	}
	if openIdx > 0 && openIdx < eqIdx && isValidShellIdent(tok[:openIdx]) {
		if closeEq := strings.Index(tok[openIdx+1:], "]="); closeEq >= 0 {
			return tok[openIdx+1+closeEq+2:], true
		}
		if closePlusEq := strings.Index(tok[openIdx+1:], "]+="); closePlusEq >= 0 {
			return tok[openIdx+1+closePlusEq+3:], true
		}
	}
	return tok[eqIdx+1:], true
}

func hasSubscriptExpansionSigil(s string) bool {
	return strings.Contains(s, "$(") || strings.Contains(s, "${") || strings.Contains(s, "$[") || strings.IndexByte(s, '`') >= 0 || strings.Contains(s, "$\\")
}

func matchArithCompoundAt(cmd string, i, depth int, allowCRLFCont bool) (int, string, bool) {
	j := skipGuardLineConts(cmd, i+1, allowCRLFCont)
	if j >= len(cmd) || cmd[j] != '(' {
		return 0, "", false
	}
	end, innerEnd, isArith, _ := scanArithParenAtomMode(cmd, j+1, depth+1, allowCRLFCont)
	if !isArith {
		return 0, "", false
	}
	return end, cmd[j+1 : innerEnd], true
}

func hasAssignSubscriptVar(toks []string, allowCRLFCont bool) bool {
	for _, tok := range toks {
		openIdx := strings.IndexByte(tok, '[')
		if openIdx < 0 {
			continue
		}
		if openIdx > 0 && !isValidShellIdent(tok[:openIdx]) {
			continue
		}
		closeIdx, ok := findAssignSubscriptClose(tok, openIdx)
		if ok && isArithSubscriptExpr(tok[openIdx+1:closeIdx], allowCRLFCont) {
			return true
		}
	}
	return false
}

func findAssignSubscriptClose(tok string, openIdx int) (int, bool) {
	rest := tok[openIdx+1:]
	if idx := strings.Index(rest, "]="); idx > 0 {
		return openIdx + 1 + idx, true
	}
	if idx := strings.Index(rest, "]+="); idx > 0 {
		return openIdx + 1 + idx, true
	}
	return 0, false
}

func hasBuiltinSubscriptVar(cmd string, args []string, allowCRLFCont bool) bool {
	if !slices.Contains(arraySubscriptBuiltins, cmd) {
		return false
	}
	for _, arg := range args {
		openIdx := strings.IndexByte(arg, '[')
		closeIdx := strings.LastIndexByte(arg, ']')
		if openIdx > 0 && closeIdx > openIdx && isValidShellIdent(arg[:openIdx]) &&
			isArithSubscriptExpr(arg[openIdx+1:closeIdx], allowCRLFCont) {
			return true
		}
	}
	return false
}

func hasDelayedSubSigil(s string) bool {
	return strings.Contains(s, "$(") ||
		strings.Contains(s, "$[") ||
		strings.Contains(s, "<(") ||
		strings.Contains(s, ">(") ||
		strings.IndexByte(s, '`') >= 0
}

func hasIndirectArithDollarWithBracket(s string, hasBracket, allowCRLFCont bool) bool {
	if !hasBracket {
		hasBracket = strings.IndexByte(s, '[') >= 0
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		next, suspicious := stepIndirectDollarCheck(s, i, hasBracket, allowCRLFCont)
		if suspicious {
			return true
		}
		i = next
	}
	return false
}

func stepIndirectDollarCheck(s string, i int, hasBracket, allowCRLFCont bool) (int, bool) {
	if i+1 >= len(s) {
		return i, true
	}
	switch s[i+1] {
	case '(':
		end, u := scanDollarParenAtomMode(s, i+2, 0, allowCRLFCont)
		return end - 1, u
	case '[':
		end, _, u := scanArithBracketAtomMode(s, i+2, 0, allowCRLFCont)
		return end - 1, u
	case '{':
		if hasBracket {
			return i, true
		}
		end, ok := scanSimpleBracedIdentEnd(s, i+2)
		return end, !ok
	default:
		nxt := s[i+1]
		if !isIdentStartByte(nxt) && (nxt < '0' || nxt > '9') {
			return i, true
		}
		return i + 1, hasBracket
	}
}

func scanSimpleBracedIdentEnd(s string, pos int) (int, bool) {
	if pos >= len(s) || !isIdentStartByte(s[pos]) {
		return pos, false
	}
	j := pos + 1
	for j < len(s) && isIdentPartByte(s[j]) {
		j++
	}
	if j < len(s) && s[j] == '}' {
		return j, true
	}
	return pos, false
}

func isArithSubscriptExpr(raw string, allowCRLFCont bool) bool {
	s := strings.TrimSpace(stripUnquotedBraceLineConts(raw, allowCRLFCont))
	if s == "" || s == "@" || s == "*" {
		return false
	}
	return hasArithDynamicToken(s)
}

func isArithSliceExpr(raw string, allowCRLFCont bool) bool {
	s := strings.TrimSpace(stripUnquotedBraceLineConts(raw, allowCRLFCont))
	return s != "" && hasArithDynamicToken(s)
}

func hasArithDynamicToken(s string) bool {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '$' || ch == '`' || ch == '\'' || ch == '"' || ch == '\\' {
			return true
		}
		if isIdentStartByte(ch) {
			if i == 0 || (!isIdentPartByte(s[i-1]) && (s[i-1] < '0' || s[i-1] > '9')) {
				return true
			}
		}
	}
	return false
}

type delayedOperandSignals struct {
	hasBracket    bool
	hasParen      bool
	hasBacktick   bool
	hasDollarOrBT bool
}

func scanDelayedOperandSignals(operands []string) delayedOperandSignals {
	var sig delayedOperandSignals
	for _, op := range operands {
		if strings.IndexByte(op, '[') >= 0 {
			sig.hasBracket = true
		}
		if strings.IndexByte(op, '(') >= 0 {
			sig.hasParen = true
		}
		if strings.IndexByte(op, '`') >= 0 {
			sig.hasBacktick = true
			sig.hasDollarOrBT = true
		}
		if strings.IndexByte(op, '$') >= 0 {
			sig.hasDollarOrBT = true
		}
	}
	return sig
}

func extractSplitSubCandidates(operands []string, limit int, allowCRLFCont bool) []string {
	var out []string
	seen := make(map[string]struct{}, 8)
	for _, op := range operands {
		if len(out) >= limit {
			break
		}
		out = appendOperandSplitCandidates(out, op, seen, limit, allowCRLFCont)
	}
	return out
}

func appendOperandSplitCandidates(out []string, op string, seen map[string]struct{}, limit int, allowCRLFCont bool) []string {
	if bt := strings.IndexByte(op, '`'); bt > 0 {
		out = appendUniqueSplitCand(out, op[:bt], seen, limit)
	}
	for i := 0; i < len(op) && len(out) < limit; i++ {
		if op[i] != '(' {
			continue
		}
		end, _ := scanBalancedParenAtomMode(op, i+1, 0, allowCRLFCont)
		innerEnd := end
		if innerEnd > i+1 && innerEnd <= len(op) && op[innerEnd-1] == ')' {
			innerEnd--
		}
		out = appendUniqueSplitCand(out, op[i+1:innerEnd], seen, limit)
		if end > i {
			i = end - 1
		}
	}
	return out
}

func appendUniqueSplitCand(out []string, cand string, seen map[string]struct{}, limit int) []string {
	cand = strings.TrimSpace(cand)
	if cand == "" || len(out) >= limit {
		return out
	}
	if _, ok := seen[cand]; ok {
		return out
	}
	seen[cand] = struct{}{}
	return append(out, cand)
}

func isDelayedEvalSynthesizer(cmd string) bool {
	switch cmd {
	case "awk", "gawk", "mawk", "nawk", "sed", "tr",
		"perl", "python", "python3", "ruby", "node",
		"jq", "xxd", "base64", "od":
		return true
	default:
		return false
	}
}
