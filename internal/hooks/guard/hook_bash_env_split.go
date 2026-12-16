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

func isEnvCommandAssignToken(tok string, pastOpts bool) bool {
	if pastOpts {
		return strings.IndexByte(tok, '=') >= 0
	}
	return !strings.HasPrefix(tok, "-") && strings.IndexByte(tok, '=') >= 0
}

func envSplitStartsWithRedir(raw string, toks []string) bool {
	trimmed := strings.TrimLeft(raw, " \t\n")
	if len(toks) == 0 || trimmed == "" || trimmed[0] == '\'' || trimmed[0] == '"' {
		return false
	}
	isRedir, _, _, _ := parseRedirectToken(toks[0])
	return isRedir
}

func expandEnvSplitArg(toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool) {
	a := toks[0]
	if canon, val, hasEq, ok := matchGNULongOpt(a, gnuEnvLongOpts); ok && canon == "--split-string" {
		return expandEnvLongSplitArg(val, hasEq, toks, tokExp)
	}
	if a == "-S" && len(toks) > 1 {
		if relayHasAnyExp(expandAt(tokExp, 0)) {
			return nil, nil, true, true, true
		}
		return finishEnvSplitExpand(toks[1], expandAt(tokExp, 1), toks, tokExp, toks[2:], expandAt(tokExp, 0).hasAny())
	}
	if strings.HasPrefix(a, "-S") && len(a) > 2 {
		return finishEnvSplitExpand(a[2:], expandAt(tokExp, 0), toks, tokExp, toks[1:], false)
	}
	return nil, nil, false, false, false
}

func expandEnvLongSplitArg(val string, hasEq bool, toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool) {
	if hasEq {
		return finishEnvSplitExpand(val, expandAt(tokExp, 0), toks, tokExp, toks[1:], false)
	}
	if len(toks) < 2 || relayHasAnyExp(expandAt(tokExp, 0)) {
		return nil, nil, true, true, true
	}
	return finishEnvSplitExpand(toks[1], expandAt(tokExp, 1), toks, tokExp, toks[2:], expandAt(tokExp, 0).hasAny())
}

func expandShortSplitCluster(tail string, toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool) {
	var raw string
	var rest []string
	var rawExp tokenExpandInfo
	flagDyn := false
	if tail != "" {
		raw, rest, rawExp = tail, toks[1:], expandAt(tokExp, 0)
	} else if len(toks) > 1 {
		if IsRelaySession() && expandAt(tokExp, 0).hasAny() {
			return nil, nil, true, true, true
		}
		flagDyn = expandAt(tokExp, 0).hasAny()
		raw, rest, rawExp = toks[1], toks[2:], expandAt(tokExp, 1)
	} else {
		return nil, nil, false, false, false
	}
	return finishEnvSplitExpand(raw, rawExp, toks, tokExp, rest, flagDyn)
}

func finishEnvSplitExpand(raw string, rawExp tokenExpandInfo, origToks []string, origExp []tokenExpandInfo, rest []string, flagDyn bool) ([]string, []tokenExpandInfo, bool, bool, bool) {
	subToks, unparsed := tokenizeEnvSplitString(raw)
	splitDyn := flagDyn || unparsed || rawExp.hasAny()
	if IsRelaySession() && (splitDyn || checkRelayGitConfigEnv(subToks) != "") {
		return nil, nil, true, true, true
	}
	outToks := append(subToks, rest...)
	outExp := alignExpandedToks(len(subToks), origToks, origExp, rest)
	return outToks, outExp, true, false, splitDyn
}

type envUnwrapResult struct {
	toks              []string
	tokExp            []tokenExpandInfo
	assignToks        []string
	sawEnvSplit       bool
	envSplitDynamic   bool
	envDynamicAssign  bool
	stepLimitExceeded bool
	unparsed          bool
}

type envStepRes struct {
	toks         []string
	tokExp       []tokenExpandInfo
	assignTok    string
	sawSplit     bool
	splitDyn     bool
	dynAssign    bool
	pastDashDash bool
	consumed     bool
	unparsed     bool
}

func unwrapEnvOrExecDetailed(kind string, toks []string, tokExp []tokenExpandInfo, stripRedirs bool) envUnwrapResult {
	limit := min(max(maxUnwrapSteps, len(toks)+16), 4096)
	sawSplit, splitDyn, dynAssign, pastDash := false, false, false, false
	var assigns []string
	for steps := 0; len(toks) > 0; steps++ {
		if steps >= limit {
			return envUnwrapResult{toks: toks, tokExp: tokExp, assignToks: assigns, sawEnvSplit: sawSplit, envSplitDynamic: splitDyn, envDynamicAssign: dynAssign, stepLimitExceeded: true, unparsed: true}
		}
		sr := stepEnvUnwrapOnce(kind, toks, tokExp, stripRedirs, pastDash)
		if sr.assignTok != "" {
			assigns = append(assigns, sr.assignTok)
		}
		sawSplit = sawSplit || sr.sawSplit
		splitDyn = splitDyn || sr.splitDyn
		dynAssign = dynAssign || sr.dynAssign
		pastDash = pastDash || sr.pastDashDash
		if !sr.consumed || sr.unparsed {
			return envUnwrapResult{toks: sr.toks, tokExp: sr.tokExp, assignToks: assigns, sawEnvSplit: sawSplit, envSplitDynamic: splitDyn, envDynamicAssign: dynAssign, unparsed: sr.unparsed}
		}
		toks, tokExp = sr.toks, sr.tokExp
	}
	return envUnwrapResult{assignToks: assigns, sawEnvSplit: sawSplit, envSplitDynamic: splitDyn, envDynamicAssign: dynAssign}
}

func stepEnvUnwrapOnce(kind string, toks []string, tokExp []tokenExpandInfo, stripRedirs, pastDash bool) envStepRes {
	next, skipped, unparsed := trySkipEnvRedirect(toks, stripRedirs)
	if unparsed {
		return envStepRes{toks: toks, tokExp: tokExp, unparsed: true}
	}
	if skipped {
		return envStepRes{toks: next, tokExp: tailExpand(tokExp, len(toks), len(next)), consumed: true}
	}
	if !pastDash && toks[0] == "--" {
		if relayHasAnyExp(expandAt(tokExp, 0)) {
			return envStepRes{toks: toks, tokExp: tokExp, unparsed: true}
		}
		rem := toks[1:]
		if kind == "env" {
			return envStepRes{toks: rem, tokExp: tailExpand(tokExp, len(toks), len(rem)), pastDashDash: true, consumed: true}
		}
		return envStepRes{toks: rem, tokExp: tailExpand(tokExp, len(toks), len(rem))}
	}
	head, headExp := toks[0], expandAt(tokExp, 0)
	sr := stepEnvOrExecToken(kind, toks, tokExp, pastDash)
	if sr.unparsed {
		return envStepRes{toks: toks, tokExp: tokExp, sawSplit: sr.sawSplit, splitDyn: sr.splitDyn, dynAssign: sr.dynAssign, unparsed: true}
	}
	recordEnvAssignToken(kind, head, headExp, pastDash, &sr)
	return sr
}

func recordEnvAssignToken(kind, head string, headExp tokenExpandInfo, pastOpts bool, sr *envStepRes) {
	if !sr.consumed || sr.sawSplit {
		return
	}
	if !isGuardEnvAssignToken(head) && !(kind == "env" && isEnvCommandAssignToken(head, pastOpts)) {
		return
	}
	sr.assignTok = head
	if kind == "env" {
		sr.pastDashDash = true
		if headExp.hasUnquoted || hasExpandBeforeByte(head, headExp.firstExp, 0) {
			sr.dynAssign = true
		}
	}
}

func trySkipEnvRedirect(toks []string, stripRedirs bool) ([]string, bool, bool) {
	if !stripRedirs {
		return toks, false, false
	}
	next, skipped, _, unparsed := skipLeadingRedirectToken(toks)
	return next, skipped, unparsed
}

func stepEnvOrExecToken(kind string, toks []string, tokExp []tokenExpandInfo, pastDash bool) envStepRes {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if kind == "env" {
		return stepEnvToken(toks, tokExp, pastDash)
	}
	if kind == "exec" {
		rem, remExp, consumed, unparsed := stepExecToken(toks, tokExp, a, aExp)
		return envStepRes{toks: rem, tokExp: remExp, consumed: consumed, unparsed: unparsed}
	}
	if isGuardEnvAssignToken(a) {
		rem, remExp, consumed, unparsed := stepEnvAssignToken(toks, tokExp, a, aExp)
		return envStepRes{toks: rem, tokExp: remExp, consumed: consumed, unparsed: unparsed}
	}
	if isIgnoredEnvExecFlag(kind, a) || (kind == "command" && len(a) > 1 && a[0] == '-' && strings.TrimLeft(a[1:], "p") == "") {
		if IsRelaySession() && aExp.hasAny() {
			return envStepRes{toks: toks, tokExp: tokExp, unparsed: true}
		}
		return envStepRes{toks: toks[1:], tokExp: tailExpand(tokExp, len(toks), len(toks)-1), consumed: true}
	}
	if strings.HasPrefix(a, "-") && a != "-" {
		if IsRelaySession() {
			return envStepRes{toks: toks, tokExp: tokExp, unparsed: true}
		}
		return envStepRes{toks: toks[1:], tokExp: tailExpand(tokExp, len(toks), len(toks)-1), consumed: true}
	}
	return envStepRes{toks: toks, tokExp: tokExp}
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

func stepEnvToken(toks []string, tokExp []tokenExpandInfo, pastDash bool) envStepRes {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if isGuardEnvAssignToken(a) || isEnvCommandAssignToken(a, pastDash) {
		rem, remExp, consumed, unparsed := stepEnvAssignToken(toks, tokExp, a, aExp)
		return envStepRes{toks: rem, tokExp: remExp, pastDashDash: consumed, consumed: consumed, unparsed: unparsed}
	}
	if pastDash {
		return envStepRes{toks: toks, tokExp: tokExp}
	}
	if a == "-" {
		return stepEnvLoneDash(toks, tokExp, aExp)
	}
	if expanded, expandedExp, ok, unparsed, splitDyn := expandEnvSplitArg(toks, tokExp); ok {
		return envStepRes{toks: expanded, tokExp: expandedExp, sawSplit: true, splitDyn: splitDyn, consumed: !unparsed, unparsed: unparsed}
	}
	if a == "-S" {
		return envStepRes{toks: toks, tokExp: tokExp, sawSplit: true, splitDyn: true, unparsed: true}
	}
	if next, nextExp, ok, unparsed := stepEnvLongOpt(toks, tokExp, a, aExp); ok || unparsed {
		optDyn := envOptConsumedDynamic(toks, tokExp, len(next))
		return envStepRes{toks: next, tokExp: nextExp, splitDyn: optDyn, dynAssign: optDyn, consumed: !unparsed, unparsed: unparsed}
	}
	if next, nextExp, sawSplit, splitDyn, ok, unparsed := stepEnvShortCluster(toks, tokExp); ok || unparsed {
		optDyn := splitDyn || (!sawSplit && envOptConsumedDynamic(toks, tokExp, len(next)))
		return envStepRes{toks: next, tokExp: nextExp, sawSplit: sawSplit, splitDyn: optDyn, dynAssign: optDyn, consumed: !unparsed, unparsed: unparsed}
	}
	if strings.HasPrefix(a, "-") {
		if IsRelaySession() {
			return envStepRes{toks: toks, tokExp: tokExp, unparsed: true}
		}
		return envStepRes{toks: toks[1:], tokExp: tailExpand(tokExp, len(toks), len(toks)-1), splitDyn: true, dynAssign: true, consumed: true}
	}
	return envStepRes{toks: toks, tokExp: tokExp}
}

func stepEnvLoneDash(toks []string, tokExp []tokenExpandInfo, aExp tokenExpandInfo) envStepRes {
	if IsRelaySession() && aExp.hasAny() {
		return envStepRes{toks: toks, tokExp: tokExp, unparsed: true}
	}
	return envStepRes{toks: toks[1:], tokExp: tailExpand(tokExp, len(toks), len(toks)-1), splitDyn: aExp.hasAny(), dynAssign: aExp.hasAny(), pastDashDash: true, consumed: true}
}

func envOptConsumedDynamic(toks []string, tokExp []tokenExpandInfo, nextLen int) bool {
	if expandAt(tokExp, 0).hasAny() {
		return true
	}
	return len(toks)-nextLen >= 2 && expandAt(tokExp, 1).hasAny()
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

func stepEnvShortCluster(toks []string, tokExp []tokenExpandInfo) ([]string, []tokenExpandInfo, bool, bool, bool, bool) {
	a, aExp := toks[0], expandAt(tokExp, 0)
	if len(a) < 2 || a[0] != '-' || a[1] == '-' {
		return nil, nil, false, false, false, false
	}
	cl := a[1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'i', '0', 'v':
			continue
		case 'u', 'C', 'a':
			rem, remExp, ok, unparsed := consumeShortFlagArgChecked(cl[j+1:], j+1, toks, tokExp, aExp)
			return rem, remExp, false, false, ok, unparsed
		case 'S':
			if IsRelaySession() && aExp.hasAny() && aExp.firstExp <= j+1 {
				return toks, tokExp, true, true, false, true
			}
			rem, remExp, ok, unparsed, splitDyn := expandShortSplitCluster(cl[j+1:], toks, tokExp)
			return rem, remExp, true, splitDyn, ok, unparsed
		default:
			return nil, nil, false, false, false, false
		}
	}
	if IsRelaySession() && aExp.hasAny() {
		return toks, tokExp, false, false, false, true
	}
	return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), false, false, true, false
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
