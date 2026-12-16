package guard

import "strings"

type envSplitScanner struct {
	toks     []string
	cur      strings.Builder
	inTok    bool
	q        byte
	unparsed bool
}

// tokenizeEnvSplitString tokenizes a GNU `env -S` split-string argument directly
// according to GNU coreutils rules (notably \' and \\ inside single quotes and \_
// word splitting outside quotes), reporting unparsed=true on variable expansion,
// comments, trailing backslashes, unclosed quotes, or unsupported escapes.
func tokenizeEnvSplitString(raw string) ([]string, bool) {
	var sc envSplitScanner
	for i := 0; i < len(raw); i++ {
		if sc.q != 0 {
			i = sc.stepQuoted(raw, i)
			continue
		}
		next, stop := sc.stepUnquoted(raw, i)
		if stop {
			break
		}
		i = next
	}
	sc.flush()
	if sc.q != 0 || envSplitStartsWithRedir(raw, sc.toks) {
		sc.unparsed = true
	}
	return sc.toks, sc.unparsed
}

func (sc *envSplitScanner) flush() {
	if !sc.inTok {
		return
	}
	sc.toks = append(sc.toks, sc.cur.String())
	sc.cur.Reset()
	sc.inTok = false
}

func (sc *envSplitScanner) stepQuoted(raw string, i int) int {
	if sc.q == '\'' {
		return sc.stepSingleQuoted(raw, i)
	}
	return sc.stepDoubleQuoted(raw, i)
}

func (sc *envSplitScanner) stepSingleQuoted(raw string, i int) int {
	switch c := raw[i]; c {
	case '\'':
		sc.q = 0
		return i
	case '\\':
		if i+1 >= len(raw) {
			sc.unparsed = true
			return i
		}
		if nxt := raw[i+1]; nxt == '\'' || nxt == '\\' {
			sc.cur.WriteByte(nxt)
			return i + 1
		}
		sc.unparsed = true
		sc.cur.WriteString(raw[i : i+2])
		return i + 1
	default:
		sc.cur.WriteByte(c)
		return i
	}
}

func (sc *envSplitScanner) stepDoubleQuoted(raw string, i int) int {
	switch c := raw[i]; c {
	case '"':
		sc.q = 0
		return i
	case '\\':
		return sc.stepDoubleQuotedEscape(raw, i)
	case '$':
		sc.unparsed = true
		sc.cur.WriteByte(c)
		return i
	default:
		sc.cur.WriteByte(c)
		return i
	}
}

func (sc *envSplitScanner) stepDoubleQuotedEscape(raw string, i int) int {
	if i+1 >= len(raw) {
		sc.unparsed = true
		return i
	}
	switch nxt := raw[i+1]; nxt {
	case '"', '\\', '\'', '$', '#':
		sc.cur.WriteByte(nxt)
	case '_':
		sc.cur.WriteByte(' ')
	default:
		sc.unparsed = true
		sc.cur.WriteByte(nxt)
	}
	return i + 1
}

func (sc *envSplitScanner) stepUnquoted(raw string, i int) (int, bool) {
	switch c := raw[i]; c {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		sc.flush()
		return i, false
	case '\\':
		return sc.stepUnquotedEscape(raw, i)
	case '\'', '"':
		sc.q, sc.inTok = c, true
		return i, false
	case '$':
		sc.unparsed, sc.inTok = true, true
		sc.cur.WriteByte(c)
		return i, false
	case '#':
		if !sc.inTok {
			sc.unparsed = true
			return i, true
		}
		sc.cur.WriteByte('#')
		return i, false
	default:
		sc.inTok = true
		sc.cur.WriteByte(c)
		return i, false
	}
}

func (sc *envSplitScanner) stepUnquotedEscape(raw string, i int) (int, bool) {
	if i+1 >= len(raw) {
		sc.unparsed = true
		return i, false
	}
	switch nxt := raw[i+1]; nxt {
	case 'c':
		sc.flush()
		sc.unparsed = true
		return i + 1, true
	case '_':
		sc.flush()
	case '\'', '"', '\\', '#', '$':
		sc.inTok = true
		sc.cur.WriteByte(nxt)
	default:
		sc.unparsed, sc.inTok = true, true
		sc.cur.WriteByte(nxt)
	}
	return i + 1, false
}

var gnuEnvLongOpts = []string{
	"--argv0", "--block-signal", "--chdir", "--debug", "--default-signal",
	"--help", "--ignore-environment", "--ignore-signal", "--list-signal-handling",
	"--null", "--split-string", "--unset", "--version",
}

func matchGNULongOpt(tok string, opts []string) (canon, val string, hasEq, ok bool) {
	name := tok
	if idx := strings.IndexByte(tok, '='); idx >= 0 {
		name, val, hasEq = tok[:idx], tok[idx+1:], true
	}
	if len(name) < 3 || !strings.HasPrefix(name, "--") {
		return "", "", false, false
	}
	matched := ""
	for _, opt := range opts {
		if opt == name {
			return opt, val, hasEq, true
		}
		if strings.HasPrefix(opt, name) {
			if matched != "" {
				return "", "", false, false
			}
			matched = opt
		}
	}
	return matched, val, hasEq, matched != ""
}

func isGuardEnvAssignToken(tok string) bool {
	if eq := strings.IndexByte(tok, '='); eq > 0 {
		if isValidShellIdent(strings.TrimSuffix(tok[:eq], "+")) {
			return true
		}
	}
	return isGuardArrayAssignToken(tok)
}

func isGuardArrayAssignToken(tok string) bool {
	openIdx := strings.IndexByte(tok, '[')
	if openIdx <= 0 || !isValidShellIdent(tok[:openIdx]) {
		return false
	}
	rest := tok[openIdx+1:]
	return strings.Contains(rest, "]=") || strings.Contains(rest, "]+=")
}

func envSplitStartsWithRedir(raw string, toks []string) bool {
	trimmed := strings.TrimLeft(raw, " \t\n")
	if len(toks) == 0 || trimmed == "" || trimmed[0] == '\'' || trimmed[0] == '"' {
		return false
	}
	isRedir, _, _, _ := parseRedirectToken(toks[0])
	return isRedir
}

func expandEnvSplitArg(toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	a := toks[0]
	if canon, val, hasEq, ok := matchGNULongOpt(a, gnuEnvLongOpts); ok && canon == "--split-string" {
		return expandEnvLongSplitArg(val, hasEq, toks, tokExp)
	}
	if a == "-S" && len(toks) > 1 {
		if relayHasAnyExp(expandAt(tokExp, 0)) {
			return nil, nil, true, true
		}
		return finishEnvSplitExpand(toks[1], expandAt(tokExp, 1), toks, tokExp, toks[2:])
	}
	if strings.HasPrefix(a, "-S") && len(a) > 2 {
		return finishEnvSplitExpand(a[2:], expandAt(tokExp, 0), toks, tokExp, toks[1:])
	}
	return nil, nil, false, false
}

func expandEnvLongSplitArg(val string, hasEq bool, toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	if hasEq {
		return finishEnvSplitExpand(val, expandAt(tokExp, 0), toks, tokExp, toks[1:])
	}
	if len(toks) < 2 || relayHasAnyExp(expandAt(tokExp, 0)) {
		return nil, nil, true, true
	}
	return finishEnvSplitExpand(toks[1], expandAt(tokExp, 1), toks, tokExp, toks[2:])
}

func expandShortSplitCluster(tail string, toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	var raw string
	var rest []string
	var rawExp tokenExpandInfo
	if tail != "" {
		raw, rest, rawExp = tail, toks[1:], expandAt(tokExp, 0)
	} else if len(toks) > 1 {
		if IsRelaySession() && expandAt(tokExp, 0).hasAny() {
			return nil, nil, true, true
		}
		raw, rest, rawExp = toks[1], toks[2:], expandAt(tokExp, 1)
	} else {
		return nil, nil, false, false
	}
	return finishEnvSplitExpand(raw, rawExp, toks, tokExp, rest)
}

func finishEnvSplitExpand(raw string, rawExp tokenExpandInfo, origToks []string, origExp []tokenExpandInfo, rest []string) ([]string, []tokenExpandInfo, bool, bool) {
	subToks, unparsed := tokenizeEnvSplitString(raw)
	if IsRelaySession() && (unparsed || rawExp.hasAny() || checkRelayGitConfigEnv(subToks) != "") {
		return nil, nil, true, true
	}
	outToks := append(subToks, rest...)
	outExp := alignExpandedToks(len(subToks), origToks, origExp, rest)
	return outToks, outExp, true, false
}

type envUnwrapResult struct {
	toks              []string
	tokExp            []tokenExpandInfo
	assignToks        []string
	sawEnvSplit       bool
	stepLimitExceeded bool
	unparsed          bool
}

func unwrapEnvOrExecDetailed(kind string, toks []string, tokExp []tokenExpandInfo, stripRedirs bool) envUnwrapResult {
	limit := min(max(maxUnwrapSteps, len(toks)+16), 4096)
	sawSplit := false
	var assigns []string
	for steps := 0; len(toks) > 0; steps++ {
		if steps >= limit {
			return envUnwrapResult{toks: toks, tokExp: tokExp, assignToks: assigns, sawEnvSplit: sawSplit, stepLimitExceeded: true, unparsed: true}
		}
		next, nextExp, assignTok, stepSplit, done, unparsed := stepEnvUnwrapOnce(kind, toks, tokExp, stripRedirs)
		if assignTok != "" {
			assigns = append(assigns, assignTok)
		}
		sawSplit = sawSplit || stepSplit
		if done || unparsed {
			return envUnwrapResult{toks: next, tokExp: nextExp, assignToks: assigns, sawEnvSplit: sawSplit, unparsed: unparsed}
		}
		toks, tokExp = next, nextExp
	}
	return envUnwrapResult{assignToks: assigns, sawEnvSplit: sawSplit}
}

func stepEnvUnwrapOnce(kind string, toks []string, tokExp []tokenExpandInfo, stripRedirs bool) ([]string, []tokenExpandInfo, string, bool, bool, bool) {
	next, skipped, unparsed := trySkipEnvRedirect(toks, stripRedirs)
	if unparsed {
		return toks, tokExp, "", false, true, true
	}
	if skipped {
		return next, tailExpand(tokExp, len(toks), len(next)), "", false, false, false
	}
	if toks[0] == "--" {
		if relayHasAnyExp(expandAt(tokExp, 0)) {
			return toks, tokExp, "", false, true, true
		}
		rem := toks[1:]
		return rem, tailExpand(tokExp, len(toks), len(rem)), "", false, true, false
	}
	head := toks[0]
	rem, remExp, sawSplit, consumed, stepUnparsed := stepEnvOrExecToken(kind, toks, tokExp)
	if stepUnparsed {
		return toks, tokExp, "", sawSplit, true, true
	}
	assignTok := ""
	if consumed && !sawSplit && isGuardEnvAssignToken(head) {
		assignTok = head
	}
	return rem, remExp, assignTok, sawSplit, !consumed, false
}

func trySkipEnvRedirect(toks []string, stripRedirs bool) ([]string, bool, bool) {
	if !stripRedirs {
		return toks, false, false
	}
	next, skipped, _, unparsed := skipLeadingRedirectToken(toks)
	return next, skipped, unparsed
}

func stepEnvOrExecToken(kind string, toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool) {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if kind == "env" {
		return stepEnvToken(toks, tokExp)
	}
	if kind == "exec" {
		rem, remExp, consumed, unparsed := stepExecToken(toks, tokExp, a, aExp)
		return rem, remExp, false, consumed, unparsed
	}
	if isGuardEnvAssignToken(a) {
		rem, remExp, consumed, unparsed := stepEnvAssignToken(toks, tokExp, a, aExp)
		return rem, remExp, false, consumed, unparsed
	}
	if isIgnoredEnvExecFlag(kind, a) || (kind == "command" && len(a) > 1 && a[0] == '-' && strings.TrimLeft(a[1:], "p") == "") {
		if IsRelaySession() && aExp.hasAny() {
			return toks, tokExp, false, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), false, true, false
	}
	if strings.HasPrefix(a, "-") && a != "-" {
		if IsRelaySession() {
			return toks, tokExp, false, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), false, true, false
	}
	return toks, tokExp, false, false, false
}

func stepExecToken(toks []string, tokExp []tokenExpandInfo, a string, aExp tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	if isGuardEnvAssignToken(a) {
		return stepEnvAssignToken(toks, tokExp, a, aExp)
	}
	if next, ok, unparsed := stepExecShortCluster(toks, tokExp); ok || unparsed {
		return next, tailExpand(tokExp, len(toks), len(next)), !unparsed, unparsed
	}
	if isIgnoredEnvExecFlag("exec", a) {
		if IsRelaySession() && aExp.hasAny() {
			return toks, tokExp, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if strings.HasPrefix(a, "-") && a != "-" {
		if IsRelaySession() {
			return toks, tokExp, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	return toks, tokExp, false, false
}

func stepEnvAssignToken(toks []string, tokExp []tokenExpandInfo, a string, aExp tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	if IsRelaySession() && (hasExpandBeforeByte(a, aExp.firstExp, 0) || aExp.hasUnquoted) {
		return toks, tokExp, false, true
	}
	return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
}

func stepEnvToken(toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool) {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if isGuardEnvAssignToken(a) {
		rem, remExp, consumed, unparsed := stepEnvAssignToken(toks, tokExp, a, aExp)
		return rem, remExp, false, consumed, unparsed
	}
	if expanded, expandedExp, ok, unparsed := expandEnvSplitArg(toks, tokExp); ok {
		return expanded, expandedExp, true, !unparsed, unparsed
	}
	if a == "-S" {
		return toks, tokExp, true, false, true
	}
	if next, nextExp, ok, unparsed := stepEnvLongOpt(toks, tokExp, a, aExp); ok || unparsed {
		return next, nextExp, false, !unparsed, unparsed
	}
	if next, nextExp, sawSplit, ok, unparsed := stepEnvShortCluster(toks, tokExp); ok || unparsed {
		return next, nextExp, sawSplit, !unparsed, unparsed
	}
	if strings.HasPrefix(a, "-") {
		if IsRelaySession() {
			return toks, tokExp, false, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), false, true, false
	}
	return toks, tokExp, false, false, false
}

func stepEnvLongOpt(toks []string, tokExp []tokenExpandInfo, a string, aExp tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	canon, _, hasEq, ok := matchGNULongOpt(a, gnuEnvLongOpts)
	if !ok {
		return nil, nil, false, false
	}
	switch canon {
	case "--unset", "--chdir", "--argv0":
		return consumeEnvLongValOpt(toks, tokExp, a, aExp, hasEq)
	case "--block-signal", "--default-signal", "--ignore-signal":
		if IsRelaySession() && (hasExpandBeforeByte(a, aExp.firstExp, 0) || aExp.hasUnquoted) {
			return toks, tokExp, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	default:
		if hasEq || (IsRelaySession() && aExp.hasAny()) {
			return toks, tokExp, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
}

func consumeEnvLongValOpt(toks []string, tokExp []tokenExpandInfo, a string, aExp tokenExpandInfo, hasEq bool) ([]string, []tokenExpandInfo, bool, bool) {
	if hasEq {
		if IsRelaySession() && (hasExpandBeforeByte(a, aExp.firstExp, 0) || aExp.hasUnquoted) {
			return toks, tokExp, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if len(toks) < 2 {
		return toks, tokExp, false, true
	}
	if IsRelaySession() && (aExp.hasAny() || expandAt(tokExp, 1).hasUnquoted) {
		return toks, tokExp, false, true
	}
	return toks[2:], tailExpand(tokExp, len(toks), len(toks)-2), true, false
}

func stepEnvShortCluster(toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool) {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if a == "-" {
		if IsRelaySession() && aExp.hasAny() {
			return toks, tokExp, false, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), false, true, false
	}
	if len(a) < 2 || a[0] != '-' || a[1] == '-' {
		return nil, nil, false, false, false
	}
	cl := a[1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'i', '0', 'v':
			continue
		case 'u', 'C', 'a':
			rem, remExp, ok, unparsed := consumeShortFlagArgChecked(cl[j+1:], j+1, toks, tokExp, aExp)
			return rem, remExp, false, ok, unparsed
		case 'S':
			if IsRelaySession() && aExp.hasAny() && aExp.firstExp <= j+1 {
				return toks, tokExp, true, false, true
			}
			rem, remExp, ok, unparsed := expandShortSplitCluster(cl[j+1:], toks, tokExp)
			return rem, remExp, true, ok, unparsed
		default:
			return nil, nil, false, false, false
		}
	}
	if IsRelaySession() && aExp.hasAny() {
		return toks, tokExp, false, false, true
	}
	return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), false, true, false
}

func consumeShortFlagArgChecked(tail string, flagEnd int, toks []string, tokExp []tokenExpandInfo, aExp tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool) {
	if tail != "" {
		if IsRelaySession() && (aExp.hasUnquoted || (aExp.hasAny() && aExp.firstExp <= flagEnd)) {
			return toks, tokExp, false, true
		}
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if len(toks) < 2 {
		return toks, tokExp, false, true
	}
	if IsRelaySession() && (aExp.hasAny() || expandAt(tokExp, 1).hasUnquoted) {
		return toks, tokExp, false, true
	}
	return toks[2:], tailExpand(tokExp, len(toks), len(toks)-2), true, false
}

func stepExecShortCluster(toks []string, tokExp []tokenExpandInfo) ([]string, bool, bool) {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if len(a) < 2 || a[0] != '-' || a[1] == '-' {
		return nil, false, false
	}
	cl := a[1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'c', 'l':
			continue
		case 'a':
			rem, _, ok, unparsed := consumeShortFlagArgChecked(cl[j+1:], j+1, toks, tokExp, aExp)
			return rem, ok, unparsed
		default:
			return nil, false, false
		}
	}
	if IsRelaySession() && aExp.hasAny() {
		return toks, false, true
	}
	return toks[1:], true, false
}
