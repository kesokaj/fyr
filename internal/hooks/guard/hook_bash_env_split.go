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
		return sc.stepUnquotedEscape(raw, i), false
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

func (sc *envSplitScanner) stepUnquotedEscape(raw string, i int) int {
	if i+1 >= len(raw) {
		sc.unparsed = true
		return i
	}
	switch nxt := raw[i+1]; nxt {
	case '_':
		sc.flush()
	case '\'', '"', '\\', '#', '$':
		sc.inTok = true
		sc.cur.WriteByte(nxt)
	default:
		sc.unparsed, sc.inTok = true, true
		sc.cur.WriteByte(nxt)
	}
	return i + 1
}

func envSplitStartsWithRedir(raw string, toks []string) bool {
	trimmed := strings.TrimLeft(raw, " \t\n")
	if len(toks) == 0 || trimmed == "" || trimmed[0] == '\'' || trimmed[0] == '"' {
		return false
	}
	isRedir, _, _, _ := parseRedirectToken(toks[0])
	return isRedir
}

func expandEnvSplitArg(toks []string, tokExp []int) ([]string, []int, bool, bool) {
	a := toks[0]
	var raw string
	var rest []string
	var rawExp int
	switch {
	case (a == "-S" || a == "--split-string") && len(toks) > 1:
		raw, rest, rawExp = toks[1], toks[2:], expandAt(tokExp, 1)
	case strings.HasPrefix(a, "--split-string="):
		raw, rest, rawExp = strings.TrimPrefix(a, "--split-string="), toks[1:], expandAt(tokExp, 0)
	case strings.HasPrefix(a, "-S") && len(a) > 2:
		raw, rest, rawExp = a[2:], toks[1:], expandAt(tokExp, 0)
	default:
		return nil, nil, false, false
	}
	return finishEnvSplitExpand(raw, rawExp, toks, tokExp, rest)
}

func expandShortSplitCluster(tail string, toks []string, tokExp []int) ([]string, []int, bool, bool) {
	var raw string
	var rest []string
	var rawExp int
	if tail != "" {
		raw, rest, rawExp = tail, toks[1:], expandAt(tokExp, 0)
	} else if len(toks) > 1 {
		raw, rest, rawExp = toks[1], toks[2:], expandAt(tokExp, 1)
	} else {
		return nil, nil, false, false
	}
	return finishEnvSplitExpand(raw, rawExp, toks, tokExp, rest)
}

func finishEnvSplitExpand(raw string, rawExp int, origToks []string, origExp []int, rest []string) ([]string, []int, bool, bool) {
	subToks, unparsed := tokenizeEnvSplitString(raw)
	if IsRelaySession() && (unparsed || rawExp >= 0 || checkRelayGitConfigEnv(subToks) != "") {
		return nil, nil, true, true
	}
	outToks := append(subToks, rest...)
	outExp := alignExpandedToks(len(subToks), origToks, origExp, rest)
	return outToks, outExp, true, false
}

func unwrapEnvOrExecDetailed(kind string, toks []string, tokExp []int, stripRedirs bool) ([]string, []int, bool) {
	for steps := 0; len(toks) > 0; steps++ {
		if steps >= maxUnwrapSteps {
			return toks, tokExp, true
		}
		next, skipped, unparsed := trySkipEnvRedirect(toks, stripRedirs)
		if unparsed {
			return toks, tokExp, true
		}
		if skipped {
			tokExp, toks = tailExpand(tokExp, len(toks), len(next)), next
			continue
		}
		if toks[0] == "--" {
			rem := toks[1:]
			return rem, tailExpand(tokExp, len(toks), len(rem)), false
		}
		next, nextExp, consumed, stepUnparsed := stepEnvOrExecToken(kind, toks, tokExp)
		if stepUnparsed {
			return toks, tokExp, true
		}
		if !consumed {
			return toks, tokExp, false
		}
		toks, tokExp = next, nextExp
	}
	return nil, nil, false
}

func trySkipEnvRedirect(toks []string, stripRedirs bool) ([]string, bool, bool) {
	if !stripRedirs {
		return toks, false, false
	}
	next, skipped, _, unparsed := skipLeadingRedirectToken(toks)
	return next, skipped, unparsed
}

func stepEnvOrExecToken(kind string, toks []string, tokExp []int) ([]string, []int, bool, bool) {
	a := toks[0]
	if kind == "env" {
		return stepEnvToken(toks, tokExp)
	}
	if kind == "exec" {
		if next, ok := stepExecShortCluster(toks); ok {
			return next, tailExpand(tokExp, len(toks), len(next)), true, false
		}
		if isIgnoredEnvExecFlag(kind, a) {
			return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			return toks, tokExp, false, true
		}
		return toks, tokExp, false, false
	}
	if isIgnoredEnvExecFlag(kind, a) {
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if kind == "command" && len(a) > 1 && a[0] == '-' && strings.TrimLeft(a[1:], "p") == "" {
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if strings.HasPrefix(a, "-") && a != "-" {
		return toks, tokExp, false, true
	}
	return toks, tokExp, false, false
}

func stepEnvToken(toks []string, tokExp []int) ([]string, []int, bool, bool) {
	a := toks[0]
	if expanded, expandedExp, ok, unparsed := expandEnvSplitArg(toks, tokExp); ok {
		return expanded, expandedExp, !unparsed, unparsed
	}
	if a == "-S" || a == "--split-string" {
		return toks, tokExp, false, true
	}
	if a == "--unset" || a == "--chdir" || a == "--argv0" {
		if len(toks) > 1 {
			return toks[2:], tailExpand(tokExp, len(toks), len(toks)-2), true, false
		}
		return toks, tokExp, false, true
	}
	if next, nextExp, ok, unparsed := stepEnvShortCluster(toks, tokExp); ok {
		return next, nextExp, !unparsed, unparsed
	}
	if isIgnoredEnvExecFlag("env", a) {
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if strings.HasPrefix(a, "-") {
		return toks, tokExp, false, true
	}
	return toks, tokExp, false, false
}

func stepEnvShortCluster(toks []string, tokExp []int) ([]string, []int, bool, bool) {
	a := toks[0]
	if a == "-" {
		return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
	}
	if len(a) < 2 || a[0] != '-' || a[1] == '-' {
		return nil, nil, false, false
	}
	cl := a[1:]
	for j := 0; j < len(cl); j++ {
		switch cl[j] {
		case 'i', '0', 'v':
			continue
		case 'u', 'C', 'a':
			rem, ok := consumeShortFlagArg(cl[j+1:], toks)
			return rem, tailExpand(tokExp, len(toks), len(rem)), ok, false
		case 'S':
			return expandShortSplitCluster(cl[j+1:], toks, tokExp)
		default:
			return nil, nil, false, false
		}
	}
	return toks[1:], tailExpand(tokExp, len(toks), len(toks)-1), true, false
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
