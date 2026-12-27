// BUG-002 fail-closed parser-differential invariants for internal/hooks/guard:
//   - POSIX line continuations (\<CR><LF>, \<LF>) elide before quote/backslash
//     stripping so env -S / sh -c payloads cannot split protected command targets.
//   - Dynamic/unparsed env & env -S (NAME=VAL after --, lone `-`, wrapper assignToks,
//     inline expansion/subshell taint) fail closed on protected targets.
//   - Curl URL decoding composes glob + %XX + substring in one automaton; CURL_HOME/
//     HOME (.curlrc) taint propagates unless -q/--disable is args[0].
//   - Ratchets: 35/35 prod files (no new files), <= 600 LOC, <= 15 cognitive
//     complexity; run `go test -count=1 .` with `go test ./internal/hooks/...`.

package guard

import (
	"path/filepath"
	"strings"
)

const maxUnwrapSteps = 64

type unwrapResult struct {
	cmd                string
	cmdExp             tokenExpandInfo
	rest               []string
	restExp            []tokenExpandInfo
	exportArgs         []string
	exportArgsExp      []tokenExpandInfo
	assignToks         []string
	braceOv            braceOverflowInfo
	stripRedirs        bool
	opensDoubleBracket bool
	sawWrapper         bool
	sawEnvSplit        bool
	envSplitDynamic    bool
	envDynamicAssign   bool
	stepLimitExceeded  bool
	unparsed           bool
}

type unwrapState struct {
	toks              []string
	tokExp            []tokenExpandInfo
	rawSeg            string
	origRawSeg        string
	exportArgs        []string
	exportArgsExp     []tokenExpandInfo
	assignToks        []string
	braceOv           braceOverflowInfo
	skippedAssigns    int
	stripRedirs       bool
	allowCRLFCont     bool
	disallowDB        bool
	sawFuncHeader     bool
	sawWrapper        bool
	sawEnvSplit       bool
	envSplitDynamic   bool
	envDynamicAssign  bool
	stepLimitExceeded bool
}

func (st *unwrapState) shiftBy(n int) {
	if n >= len(st.toks) {
		st.toks, st.tokExp = nil, nil
		return
	}
	st.toks = st.toks[n:]
	if len(st.tokExp) >= n {
		st.tokExp = st.tokExp[n:]
	} else {
		st.tokExp = nil
	}
}

func (st *unwrapState) shiftToTail(rem []string) {
	st.tokExp = tailExpand(st.tokExp, len(st.toks), len(rem))
	st.toks = rem
}

func unwrapSegmentCommandMode(toks []string, tokExp []tokenExpandInfo, rawSeg string, stripRedirs, allowCRLFCont bool) unwrapResult {
	st := unwrapState{toks: toks, tokExp: tokExp, rawSeg: rawSeg, origRawSeg: rawSeg, stripRedirs: stripRedirs, allowCRLFCont: allowCRLFCont}
	limit := min(max(maxUnwrapSteps, len(toks)+16), 4096)
	for steps := 0; len(st.toks) > 0 && steps < limit; steps++ {
		cmd, cmdExp, done, unparsed := st.stepOnce()
		if st.stepLimitExceeded || unparsed {
			return unwrapResult{cmdExp: noExpand(), braceOv: st.braceOv, stripRedirs: st.stripRedirs, sawWrapper: st.sawWrapper, sawEnvSplit: st.sawEnvSplit, envSplitDynamic: st.envSplitDynamic, envDynamicAssign: st.envDynamicAssign, stepLimitExceeded: st.stepLimitExceeded, unparsed: true}
		}
		if done {
			opensDB := cmd == "[[" && !st.disallowDB && st.opensUnclosedDoubleBracket()
			return unwrapResult{cmd: cmd, cmdExp: cmdExp, rest: st.toks, restExp: st.tokExp, exportArgs: st.exportArgs, exportArgsExp: st.exportArgsExp, assignToks: st.assignToks, braceOv: st.braceOv, stripRedirs: st.stripRedirs, opensDoubleBracket: opensDB, sawWrapper: st.sawWrapper, sawEnvSplit: st.sawEnvSplit, envSplitDynamic: st.envSplitDynamic, envDynamicAssign: st.envDynamicAssign}
		}
	}
	stepExceeded := len(st.toks) > 0
	return unwrapResult{cmdExp: noExpand(), assignToks: st.assignToks, braceOv: st.braceOv, stripRedirs: st.stripRedirs, sawWrapper: st.sawWrapper, sawEnvSplit: st.sawEnvSplit, envSplitDynamic: st.envSplitDynamic, envDynamicAssign: st.envDynamicAssign, stepLimitExceeded: stepExceeded, unparsed: stepExceeded}
}

func (st *unwrapState) dbRawSeg() string {
	if st.rawSeg != "" {
		return st.rawSeg
	}
	if st.sawFuncHeader {
		return st.origRawSeg
	}
	return ""
}

func (st *unwrapState) opensUnclosedDoubleBracket() bool {
	src := st.dbRawSeg()
	if src == "" {
		return false
	}
	afterIdx, ok := hasRawDoubleBracketKeyword(src, st.allowCRLFCont)
	if !ok {
		return false
	}
	return !hasUnquotedDoubleBracketClose(src, afterIdx, st.allowCRLFCont)
}

func (st *unwrapState) stepOnce() (string, tokenExpandInfo, bool, bool) {
	if st.stripRedirs {
		if next, skipped, _, unparsed := skipLeadingRedirectToken(st.toks); skipped || unparsed {
			if unparsed {
				return "", noExpand(), false, true
			}
			st.shiftToTail(next)
			return "", noExpand(), false, false
		}
	}
	rawFirst := st.toks[0]
	t := strings.TrimLeft(rawFirst, "({")
	if t == "export" {
		return st.consumeExportBuiltin()
	}
	if handled, unparsed := st.stepLeadingAssign(t); handled || unparsed {
		return "", noExpand(), false, unparsed
	}
	if len(st.toks) == 1 && isCompoundCloseToken(t) {
		st.toks, st.tokExp = nil, nil
		return "", noExpand(), true, false
	}
	if handled, unparsed := st.stepCompoundOrKeywordPrefix(rawFirst, t); handled || unparsed {
		return "", noExpand(), false, unparsed
	}
	return st.stepWrapperOrCommand(filepath.Base(t), expandAt(st.tokExp, 0))
}

func (st *unwrapState) stepLeadingAssign(t string) (bool, bool) {
	if isCompoundArrayAssignStart(t) {
		handled, unparsed, isScalar := st.unwrapCompoundArrayPrefix()
		if !isScalar {
			st.disallowDB = true
			return handled, unparsed
		}
	}
	if t != "" && !isGuardEnvAssignToken(t) {
		return false, false
	}
	if t != "" {
		st.assignToks = append(st.assignToks, t)
		st.skippedAssigns++
		st.disallowDB = true
	}
	st.shiftBy(1)
	return true, false
}

func (st *unwrapState) consumeExportBuiltin() (string, tokenExpandInfo, bool, bool) {
	argsExp := tailExpand(st.tokExp, len(st.toks), len(st.toks)-1)
	if IsRelaySession() {
		if expandAt(st.tokExp, 0).hasAny() || hasUnsafeRelayExportArg(st.toks[1:], argsExp) {
			return "", noExpand(), false, true
		}
	}
	st.exportArgs, st.exportArgsExp = st.toks[1:], argsExp
	st.toks, st.tokExp = nil, nil
	return "", noExpand(), true, false
}

func hasUnsafeRelayExportArg(args []string, argsExp []tokenExpandInfo) bool {
	pastDash := false
	for i, a := range args {
		aExp := expandAt(argsExp, i)
		if !pastDash && strings.HasPrefix(a, "-") {
			if aExp.hasAny() {
				return true
			}
			if a == "--" {
				pastDash = true
			}
			continue
		}
		if checkRelayGitConfigAssign(a) != "" {
			return true
		}
		if hasExpandBeforeByte(a, aExp.firstExp, 0) || aExp.hasUnquoted {
			return true
		}
	}
	return false
}

func (st *unwrapState) stepWrapperOrCommand(base string, cmdExp tokenExpandInfo) (string, tokenExpandInfo, bool, bool) {
	if IsRelaySession() && cmdExp.hasAny() {
		st.shiftBy(1)
		return base, cmdExp, true, false
	}
	rest := st.toks[1:]
	restExp := tailExpand(st.tokExp, len(st.toks), len(rest))
	if base == "command" && isCommandLookupOnly(rest) {
		st.shiftBy(1)
		return base, cmdExp, true, false
	}
	if base == "command" || base == "env" || base == "exec" || base == "time" {
		res := unwrapEnvOrExecDetailed(base, rest, restExp, st.stripRedirs)
		st.applyEnvUnwrapResult(base, res)
		return "", noExpand(), false, res.unparsed
	}
	if rem, remExp, ok, unparsed := unwrapPassThroughWrapperDetailed(base, rest, restExp, st.stripRedirs); ok || unparsed {
		st.toks, st.tokExp = rem, remExp
		st.sawWrapper = true
		st.disallowDB, st.rawSeg, st.skippedAssigns = true, "", 0
		return "", noExpand(), false, unparsed
	}
	st.shiftBy(1)
	return base, cmdExp, true, false
}

func (st *unwrapState) applyEnvUnwrapResult(base string, res envUnwrapResult) {
	st.toks, st.tokExp = res.toks, res.tokExp
	st.assignToks = append(st.assignToks, res.assignToks...)
	st.sawWrapper = true
	st.sawEnvSplit = st.sawEnvSplit || res.sawEnvSplit
	st.envSplitDynamic = st.envSplitDynamic || res.envSplitDynamic
	st.envDynamicAssign = st.envDynamicAssign || res.envDynamicAssign
	st.stepLimitExceeded = st.stepLimitExceeded || res.stepLimitExceeded
	if base != "time" {
		st.disallowDB, st.rawSeg, st.skippedAssigns = true, "", 0
	}
}

func isCompoundCloseToken(t string) bool {
	return t == "}" || t == ")" || t == "fi" || t == "done" || t == "esac"
}

func isLeadingCommandKeyword(t string) bool {
	switch t {
	case "!", "then", "else", "do", "if", "elif", "while", "until":
		return true
	default:
		return false
	}
}

func (st *unwrapState) stepCompoundOrKeywordPrefix(rawFirst, t string) (bool, bool) {
	if handled, unparsed := st.stepLeadingKeywordOrConstruct(t); handled || unparsed {
		return handled, unparsed
	}
	if rem, ok, unparsed := unwrapFunctionHeaderTokens(t, st.toks); ok || unparsed {
		if !unparsed {
			st.applyFuncHeaderShift(rem)
		}
		return ok, unparsed
	}
	rem, ok, unparsed := stepCaseArmClosingToken(rawFirst, st.toks, st.stripRedirs)
	if ok && !unparsed {
		st.shiftToTail(rem)
		st.rawSeg, st.skippedAssigns = "", 0
	}
	return ok, unparsed
}

func (st *unwrapState) applyFuncHeaderShift(rem []string) {
	st.rawSeg = advanceRawPastFuncHeader(st.rawSeg, st.allowCRLFCont)
	st.skippedAssigns, st.sawFuncHeader = 0, true
	if len(rem) < len(st.toks) {
		st.shiftToTail(rem)
		return
	}
	if len(rem) == len(st.toks) && len(st.tokExp) == len(st.toks) && len(rem) > 0 {
		nextExp := append([]tokenExpandInfo(nil), st.tokExp...)
		if nextExp[0].hasAny() {
			nextExp[0].firstExp = 0
		}
		st.tokExp = nextExp
	} else {
		st.tokExp = nil
	}
	st.toks = rem
}

func (st *unwrapState) stepLeadingKeywordOrConstruct(t string) (bool, bool) {
	switch {
	case isLeadingCommandKeyword(t):
		st.shiftBy(1)
		return true, false
	case t == "builtin":
		rem, unparsed := unwrapGuardBuiltinTokens(st.toks[1:], tailExpand(st.tokExp, len(st.toks), len(st.toks)-1))
		st.sawWrapper = true
		if !unparsed {
			st.shiftToTail(rem)
			st.disallowDB, st.rawSeg, st.skippedAssigns = true, "", 0
		}
		return true, unparsed
	case t == "coproc":
		rem, unparsed := unwrapCoprocTokens(st.toks[1:])
		st.sawWrapper = true
		if !unparsed {
			st.shiftToTail(rem)
			st.rawSeg = advanceRawPastCoproc(st.rawSeg, st.allowCRLFCont)
			st.skippedAssigns = 0
		}
		return true, unparsed
	case t == "case":
		rem, remExp, nextRaw, unparsed, caseStrip, caseOv := unwrapCaseHeaderTokensMode(st.toks[1:], st.dbRawSeg(), st.allowCRLFCont)
		st.braceOv = mergeBraceOverflow(st.braceOv, caseOv)
		if !unparsed {
			st.toks, st.tokExp, st.rawSeg, st.skippedAssigns = rem, remExp, nextRaw, 0
			st.stripRedirs = st.stripRedirs || caseStrip
		}
		return true, unparsed
	default:
		return false, false
	}
}

func stepCaseArmClosingToken(rawFirst string, toks []string, stripRedirs bool) ([]string, bool, bool) {
	if !strings.HasSuffix(rawFirst, ")") || strings.HasSuffix(rawFirst, "()") {
		return nil, false, false
	}
	if len(toks) == 1 {
		if !strings.HasPrefix(rawFirst, "(") {
			return nil, true, false
		}
		return nil, false, false
	}
	rem := toks[1:]
	if stripRedirs {
		var unparsed bool
		if rem, unparsed = skipAllLeadingRedirects(rem); unparsed {
			return nil, true, true
		}
	}
	if len(rem) > 0 || !strings.HasPrefix(rawFirst, "(") {
		return rem, true, false
	}
	return nil, false, false
}

func skipAllLeadingRedirects(rem []string) ([]string, bool) {
	for len(rem) > 0 {
		next, skipped, _, unparsed := skipLeadingRedirectToken(rem)
		if unparsed {
			return nil, true
		}
		if !skipped {
			break
		}
		rem = next
	}
	return rem, false
}

func unwrapGuardBuiltinTokens(rest []string, restExp []tokenExpandInfo) ([]string, bool) {
	if len(rest) == 0 {
		return nil, false
	}
	if rest[0] == "--" {
		if IsRelaySession() && expandAt(restExp, 0).hasAny() {
			return rest, true
		}
		return rest[1:], false
	}
	if strings.HasPrefix(rest[0], "-") && rest[0] != "-" {
		if IsRelaySession() {
			return rest, true
		}
		return rest[1:], false
	}
	return rest, false
}

func unwrapCoprocTokens(rest []string) ([]string, bool) {
	if len(rest) == 0 {
		return nil, true
	}
	if len(rest) >= 2 && isValidShellIdent(rest[0]) && startsCompoundCommand(rest[1]) {
		return rest[1:], false
	}
	return rest, false
}

func unwrapFunctionHeaderTokens(t string, toks []string) ([]string, bool, bool) {
	if t == "function" {
		if len(toks) < 2 || toks[1] == "" {
			return nil, false, true
		}
		if toks[1] == "--" && !hasFuncBodyAfterDashDash(toks[2:]) {
			return nil, false, true
		}
		rem, unparsed := stripFuncParensAfterName(toks[1], toks[2:])
		return rem, true, unparsed
	}
	if rem, ok := unwrapAttachedFuncHeader(t, toks[1:]); ok {
		return rem, true, false
	}
	rem, ok := unwrapSpacedFuncHeader(t, toks)
	return rem, ok, false
}

func hasFuncBodyAfterDashDash(rem []string) bool {
	if len(rem) == 0 {
		return false
	}
	return strings.HasPrefix(rem[0], "()") || rem[0] == "(" || startsCompoundCommand(rem[0])
}

func unwrapAttachedFuncHeader(t string, rest []string) ([]string, bool) {
	idx := strings.Index(t, "()")
	if idx <= 0 {
		return nil, false
	}
	tail := t[idx+2:]
	if tail == "" || tail == "{" {
		return rest, true
	}
	if startsCompoundCommand(tail) {
		return prependNonEmpty(tail, rest), true
	}
	return nil, false
}

func unwrapSpacedFuncHeader(t string, toks []string) ([]string, bool) {
	if len(toks) >= 2 && strings.HasPrefix(toks[1], "()") {
		return unwrapSpacedParenPair(toks[1][2:], toks[2:])
	}
	if len(toks) >= 3 && strings.HasSuffix(t, "(") && len(t) > 1 && toks[1] == ")" && startsCompoundCommand(toks[2]) {
		return toks[2:], true
	}
	if len(toks) >= 4 && toks[1] == "(" && toks[2] == ")" && startsCompoundCommand(toks[3]) {
		return toks[3:], true
	}
	return nil, false
}

func unwrapSpacedParenPair(tail string, rest []string) ([]string, bool) {
	if tail == "{" || (tail != "" && startsCompoundCommand(tail)) {
		return prependNonEmpty(strings.TrimPrefix(tail, "{"), rest), true
	}
	if tail == "" && len(rest) >= 1 && startsCompoundCommand(rest[0]) {
		return rest, true
	}
	return nil, false
}

func stripFuncParensAfterName(name string, rem []string) ([]string, bool) {
	if idx := strings.Index(name, "()"); idx >= 0 {
		if idx == 0 {
			return nil, true
		}
		return unwrapFuncParenTail(name[idx+2:], rem)
	}
	if len(rem) == 0 {
		return rem, false
	}
	if tail, ok := strings.CutPrefix(rem[0], "()"); ok {
		return unwrapFuncParenTail(tail, rem[1:])
	}
	if strings.HasSuffix(name, "(") && len(name) > 1 {
		if tail, ok := strings.CutPrefix(rem[0], ")"); ok {
			return unwrapFuncParenTail(tail, rem[1:])
		}
		return nil, true
	}
	if rem[0] == "(" {
		if len(rem) >= 2 {
			if tail, ok := strings.CutPrefix(rem[1], ")"); ok {
				return unwrapFuncParenTail(tail, rem[2:])
			}
		}
		return nil, true
	}
	return rem, false
}

func unwrapFuncParenTail(tail string, rest []string) ([]string, bool) {
	if tail == "" || tail == "{" {
		return rest, false
	}
	if startsCompoundCommand(tail) {
		return prependNonEmpty(strings.TrimPrefix(tail, "{"), rest), false
	}
	return nil, true
}

func prependNonEmpty(head string, tail []string) []string {
	if head == "" {
		return tail
	}
	out := make([]string, 0, len(tail)+1)
	out = append(out, head)
	return append(out, tail...)
}

func isValidShellIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func startsCompoundCommand(tok string) bool {
	if tok == "" {
		return false
	}
	if tok[0] == '{' || tok[0] == '(' {
		return true
	}
	switch tok {
	case "if", "for", "while", "until", "case", "select", "[[", "((":
		return true
	default:
		return false
	}
}

func isCommandLookupOnly(args []string) bool {
	for _, a := range args {
		if a == "--" || !strings.HasPrefix(a, "-") || a == "-" || strings.HasPrefix(a, "--") {
			return false
		}
		if strings.TrimLeft(a[1:], "pVv") != "" {
			return false
		}
		if strings.ContainsAny(a[1:], "vV") {
			return true
		}
	}
	return false
}
