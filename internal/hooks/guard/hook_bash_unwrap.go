package guard

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

const maxUnwrapSteps = 64

func unwrapSegmentCommandOpts(toks []string, rawSeg string, stripRedirs bool) (string, []string, bool) {
	for steps := 0; len(toks) > 0 && steps < maxUnwrapSteps; steps++ {
		cmd, rem, done, unparsed := stepUnwrapSegmentOnce(toks, rawSeg, stripRedirs)
		if unparsed {
			return "", nil, true
		}
		if done {
			return cmd, rem, false
		}
		toks = rem
	}
	return "", nil, len(toks) > 0
}

func stepUnwrapSegmentOnce(toks []string, rawSeg string, stripRedirs bool) (string, []string, bool, bool) {
	if stripRedirs {
		if next, skipped, _, unparsed := skipLeadingRedirectToken(toks); skipped || unparsed {
			return "", next, false, unparsed
		}
	}
	rawFirst := toks[0]
	t := strings.TrimLeft(rawFirst, "({")
	if t == "" || readledger.IsEnvAssignToken(t) || t == "export" {
		return "", toks[1:], false, false
	}
	if len(toks) == 1 && isCompoundCloseToken(t) {
		return "", nil, true, false
	}
	if rem, ok, unparsed := stepCompoundOrKeywordPrefix(rawFirst, t, toks, rawSeg, stripRedirs); ok || unparsed {
		return "", rem, false, unparsed
	}
	return stepWrapperOrCommand(filepath.Base(t), toks[1:], stripRedirs)
}

func stepWrapperOrCommand(base string, rest []string, stripRedirs bool) (string, []string, bool, bool) {
	if base == "command" && isCommandLookupOnly(rest) {
		return base, rest, true, false
	}
	if base == "command" || base == "env" || base == "exec" || base == "time" {
		rem, unparsed := unwrapEnvOrExecDetailed(base, rest, stripRedirs)
		return "", rem, false, unparsed
	}
	if rem, ok, unparsed := unwrapPassThroughWrapperDetailed(base, rest, stripRedirs); ok || unparsed {
		return "", rem, false, unparsed
	}
	return base, rest, true, false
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

func stepCompoundOrKeywordPrefix(rawFirst, t string, toks []string, rawSeg string, stripRedirs bool) ([]string, bool, bool) {
	if rem, ok, unparsed := stepLeadingKeywordOrConstruct(t, toks, rawSeg); ok || unparsed {
		return rem, ok, unparsed
	}
	if rem, ok, unparsed := unwrapFunctionHeaderTokens(t, toks); ok || unparsed {
		return rem, ok, unparsed
	}
	return stepCaseArmClosingToken(rawFirst, toks, stripRedirs)
}

func stepLeadingKeywordOrConstruct(t string, toks []string, rawSeg string) ([]string, bool, bool) {
	switch {
	case isLeadingCommandKeyword(t):
		return toks[1:], true, false
	case t == "builtin":
		rem, unparsed := unwrapGuardBuiltinTokens(toks[1:])
		return rem, true, unparsed
	case t == "coproc":
		rem, unparsed := unwrapCoprocTokens(toks[1:])
		return rem, true, unparsed
	case t == "case":
		rem, unparsed := unwrapCaseHeaderTokens(toks[1:], rawSeg)
		return rem, true, unparsed
	default:
		return nil, false, false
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

func unwrapGuardBuiltinTokens(rest []string) ([]string, bool) {
	if len(rest) == 0 {
		return nil, false
	}
	if rest[0] == "--" {
		return rest[1:], false
	}
	if strings.HasPrefix(rest[0], "-") && rest[0] != "-" {
		return rest, true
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

func unwrapCaseHeaderTokens(rest []string, rawSeg string) ([]string, bool) {
	if rawSeg != "" {
		if body, ok, unparsed := unwrapRawCaseHeader(rawSeg); ok {
			if unparsed {
				return nil, true
			}
			if body == "" {
				return nil, false
			}
			rem, _, rUnparsed := tokenizeSegmentForGuard(body)
			return rem, rUnparsed
		}
	}
	if len(rest) < 2 {
		return nil, true
	}
	inRel := slices.Index(rest[1:], "in")
	if inRel < 0 {
		return nil, true
	}
	afterIn := rest[inRel+2:]
	if len(afterIn) == 0 {
		return nil, false
	}
	for j, tok := range afterIn {
		if idx := strings.IndexByte(tok, ')'); idx >= 0 {
			return prependNonEmpty(tok[idx+1:], afterIn[j+1:]), false
		}
	}
	return nil, true
}

func unwrapFunctionHeaderTokens(t string, toks []string) ([]string, bool, bool) {
	if t == "function" {
		if len(toks) < 2 || strings.HasPrefix(toks[1], "-") {
			return nil, false, true
		}
		rem, unparsed := stripFuncParensAfterName(toks[1], toks[2:])
		return rem, true, unparsed
	}
	if strings.HasPrefix(t, "-") {
		return nil, false, false
	}
	if rem, ok := unwrapAttachedFuncHeader(t, toks[1:]); ok {
		return rem, true, false
	}
	rem, ok := unwrapSpacedFuncHeader(t, toks)
	return rem, ok, false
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

func unwrapEnvOrExecDetailed(kind string, toks []string, stripRedirs bool) ([]string, bool) {
	for len(toks) > 0 {
		next, skipped, unparsed := trySkipEnvRedirect(toks, stripRedirs)
		if unparsed {
			return toks, true
		}
		if skipped {
			toks = next
			continue
		}
		if toks[0] == "--" {
			return toks[1:], false
		}
		next, consumed, stepUnparsed := stepEnvOrExecToken(kind, toks)
		if stepUnparsed {
			return toks, true
		}
		if !consumed {
			return toks, false
		}
		toks = next
	}
	return nil, false
}

func trySkipEnvRedirect(toks []string, stripRedirs bool) ([]string, bool, bool) {
	if !stripRedirs {
		return toks, false, false
	}
	next, skipped, _, unparsed := skipLeadingRedirectToken(toks)
	return next, skipped, unparsed
}

func stepEnvOrExecToken(kind string, toks []string) ([]string, bool, bool) {
	a := toks[0]
	if kind == "env" {
		return stepEnvToken(toks)
	}
	if kind == "exec" {
		if next, ok := stepExecShortCluster(toks); ok {
			return next, true, false
		}
		if isIgnoredEnvExecFlag(kind, a) {
			return toks[1:], true, false
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			return toks, false, true
		}
		return toks, false, false
	}
	if isIgnoredEnvExecFlag(kind, a) {
		return toks[1:], true, false
	}
	if kind == "command" && len(a) > 1 && a[0] == '-' && strings.TrimLeft(a[1:], "p") == "" {
		return toks[1:], true, false
	}
	if strings.HasPrefix(a, "-") && a != "-" {
		return toks, false, true
	}
	return toks, false, false
}

func stepEnvToken(toks []string) ([]string, bool, bool) {
	a := toks[0]
	if expanded, ok, unparsed := expandEnvSplitArg(toks); ok {
		return expanded, !unparsed, unparsed
	}
	if a == "-S" || a == "--split-string" {
		return toks, false, true
	}
	if a == "--unset" || a == "--chdir" || a == "--argv0" {
		if len(toks) > 1 {
			return toks[2:], true, false
		}
		return toks, false, true
	}
	if next, ok, unparsed := stepEnvShortCluster(toks); ok {
		return next, !unparsed, unparsed
	}
	if isIgnoredEnvExecFlag("env", a) {
		return toks[1:], true, false
	}
	if strings.HasPrefix(a, "-") {
		return toks, false, true
	}
	return toks, false, false
}

func stepEnvShortCluster(toks []string) ([]string, bool, bool) {
	a := toks[0]
	if a == "-" {
		return toks[1:], true, false
	}
	if len(a) < 2 || a[0] != '-' || a[1] == '-' {
		return nil, false, false
	}
	cl := a[1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'i', '0', 'v':
			continue
		case 'u', 'C', 'a':
			rem, ok := consumeShortFlagArg(cl[j+1:], toks)
			return rem, ok, false
		case 'S':
			return expandShortSplitCluster(cl[j+1:], toks)
		default:
			return nil, false, false
		}
	}
	return toks[1:], true, false
}

func consumeShortFlagArg(tail string, toks []string) ([]string, bool) {
	if tail != "" {
		return toks[1:], true
	}
	if len(toks) > 1 {
		return toks[2:], true
	}
	return nil, false
}

func expandShortSplitCluster(tail string, toks []string) ([]string, bool, bool) {
	var raw string
	var rest []string
	if tail != "" {
		raw, rest = tail, toks[1:]
	} else if len(toks) > 1 {
		raw, rest = toks[1], toks[2:]
	} else {
		return nil, false, false
	}
	subToks, unparsed := tokenizeEnvSplitString(raw)
	if unparsed && IsRelaySession() {
		return nil, true, true
	}
	return append(subToks, rest...), true, false
}

func stepExecShortCluster(toks []string) ([]string, bool) {
	a := toks[0]
	if len(a) < 2 || a[0] != '-' || a[1] == '-' {
		return nil, false
	}
	cl := a[1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'c', 'l':
			continue
		case 'a':
			return consumeShortFlagArg(cl[j+1:], toks)
		default:
			return nil, false
		}
	}
	return toks[1:], true
}
