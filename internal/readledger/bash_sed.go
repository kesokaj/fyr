package readledger

import "strings"

type sedParsedArgs struct {
	quiet    bool
	separate bool
	scripts  []string
	pos      []string
}

type sedMultiRangeState struct {
	ranges     [][2]int
	maxEnd     int
	hasOpenEnd bool
	sawQuit    bool
}

func parseBashSedMulti(args []string) ([]BashFileRead, bool) {
	parsed, ok := parseSedArgs(args, -1)
	if !ok || !parsed.quiet || len(parsed.scripts) == 0 || len(parsed.pos) == 0 {
		return nil, false
	}
	if len(parsed.pos) > 1 && !parsed.separate {
		return nil, false
	}
	ranges, hasQuit, ok := parseSedMultiRanges(parsed.scripts)
	if !ok || (len(parsed.pos) > 1 && hasQuit) {
		return nil, false
	}
	return buildSedFileReads(parsed.pos, ranges)
}

func buildSedFileReads(files []string, ranges [][2]int) ([]BashFileRead, bool) {
	out := make([]BashFileRead, 0, len(files)*len(ranges))
	for _, f := range files {
		if f == "" || f == "-" {
			return nil, false
		}
		for _, rg := range ranges {
			out = append(out, BashFileRead{Tool: "sed", Path: f, StartLine: rg[0], EndLine: rg[1]})
		}
	}
	return out, true
}

func isSedClauseSep(r rune) bool {
	return r == ';' || r == '\n'
}

func parseSedMultiRanges(scripts []string) ([][2]int, bool, bool) {
	var st sedMultiRangeState
	for _, sc := range scripts {
		for _, raw := range strings.FieldsFunc(sc, isSedClauseSep) {
			if !st.stepClause(strings.TrimSpace(raw)) {
				return nil, false, false
			}
		}
	}
	return st.ranges, st.sawQuit, len(st.ranges) > 0
}

func (st *sedMultiRangeState) stepClause(clause string) bool {
	if clause == "" {
		return true
	}
	if st.sawQuit {
		return false
	}
	if qLine, isQuit, ok := parseSedQuitClause(clause); isQuit {
		if !ok || len(st.ranges) == 0 || st.hasOpenEnd || qLine < st.maxEnd {
			return false
		}
		st.sawQuit = true
		return true
	}
	s, e, ok := parseSedRangeScript(clause)
	if !ok {
		return false
	}
	st.ranges = append(st.ranges, [2]int{s, e})
	if e == 0 {
		st.hasOpenEnd = true
	} else if e > st.maxEnd {
		st.maxEnd = e
	}
	return true
}

func parseSedQuitClause(clause string) (int, bool, bool) {
	if !strings.HasSuffix(clause, "q") {
		return 0, false, false
	}
	pref := strings.TrimSpace(strings.TrimSuffix(clause, "q"))
	if pref == "" {
		return 1, true, true
	}
	n, ok := parseStrictPosInt(pref)
	return n, true, ok
}

func applyStdinSedStage(cur BashFileRead, lineMapped bool, args []string) (BashFileRead, bool, bool) {
	quiet, scripts, ok := parseStdinSedArgs(args)
	if !ok || !quiet || len(scripts) == 0 {
		return BashFileRead{}, false, false
	}
	if len(scripts) == 1 {
		if s, e, ok := parseSedRangeScript(scripts[0]); ok {
			if lineMapped && cur.TailLines == 0 {
				next, mapped := refineStreamRange(cur, s, e)
				return next, mapped, true
			}
			cur.LossyPipe = true
			return cur, false, true
		}
	}
	if !allSafeReadOnlySedScripts(scripts) {
		return BashFileRead{}, false, false
	}
	cur.LossyPipe = true
	return cur, false, true
}

func parseStdinSedArgs(args []string) (bool, []string, bool) {
	parsed, ok := parseSedArgs(args, 0)
	return parsed.quiet, parsed.scripts, ok && len(parsed.pos) == 0
}

func parseSedArgs(args []string, maxFiles int) (sedParsedArgs, bool) {
	var parsed sedParsedArgs
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			parsed.pos = append(parsed.pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			var ok bool
			if i, ok = stepSedFlag(args, i, &parsed); !ok {
				return sedParsedArgs{}, false
			}
			continue
		}
		parsed.pos = append(parsed.pos, a)
	}
	return finalizeSedArgs(parsed, maxFiles)
}

func finalizeSedArgs(parsed sedParsedArgs, maxFiles int) (sedParsedArgs, bool) {
	if len(parsed.scripts) == 0 && len(parsed.pos) > 0 && parsed.pos[0] != "-" {
		if (maxFiles < 0 && len(parsed.pos) >= 2) || (maxFiles >= 0 && len(parsed.pos) == maxFiles+1) {
			parsed.scripts, parsed.pos = []string{parsed.pos[0]}, parsed.pos[1:]
		}
	}
	if maxFiles < 0 {
		return parsed, len(parsed.pos) >= 1
	}
	return parsed, len(parsed.pos) <= maxFiles
}

func stepSedFlag(args []string, i int, parsed *sedParsedArgs) (int, bool) {
	switch a := args[i]; {
	case a == "-n" || a == "--quiet" || a == "--silent":
		parsed.quiet = true
		return i, true
	case a == "-s" || a == "--separate":
		parsed.separate = true
		return i, true
	case a == "-e" || a == "--expression":
		if i+1 >= len(args) {
			return i, false
		}
		parsed.scripts = append(parsed.scripts, args[i+1])
		return i + 1, true
	case strings.HasPrefix(a, "--expression="):
		parsed.scripts = append(parsed.scripts, strings.TrimPrefix(a, "--expression="))
		return i, true
	case a == "-E" || a == "-r" || a == "-u" || a == "--regexp-extended" || a == "--unbuffered" || a == "--posix" || a == "--sandbox":
		return i, true
	case strings.HasPrefix(a, "--"):
		return i, false
	default:
		return parseShortSedFlags(args, i, parsed)
	}
}

func parseShortSedFlags(args []string, i int, parsed *sedParsedArgs) (int, bool) {
	a := args[i]
	for j := 1; j < len(a); j++ {
		switch a[j] {
		case 'n':
			parsed.quiet = true
		case 's':
			parsed.separate = true
		case 'E', 'r', 'u':
		case 'e':
			nextIdx, sc, ok := consumeShortClusterArg(args, i, a[j+1:])
			if ok {
				parsed.scripts = append(parsed.scripts, sc)
			}
			return nextIdx, ok
		default:
			return i, false
		}
	}
	return i, true
}

func allSafeReadOnlySedScripts(scripts []string) bool {
	if len(scripts) == 0 {
		return false
	}
	for _, sc := range scripts {
		if !isSafeReadOnlySedScript(sc) {
			return false
		}
	}
	return true
}

func isSafeReadOnlySedScript(sc string) bool {
	depth, sawCmd := 0, false
	for i := 0; i < len(sc); {
		i = skipSedSpace(sc, i)
		if i >= len(sc) {
			break
		}
		var cmd, ok bool
		i, depth, cmd, ok = stepSafeSedToken(sc, i, depth)
		if !ok {
			return false
		}
		sawCmd = sawCmd || cmd
	}
	return depth == 0 && sawCmd
}

func stepSafeSedToken(sc string, i, depth int) (int, int, bool, bool) {
	if sc[i] == ';' || sc[i] == '\n' {
		return i + 1, depth, false, true
	}
	if sc[i] == '}' {
		return i + 1, depth - 1, false, depth > 0
	}
	next, hasAddr, ok := skipSedAddrRange(sc, i)
	if !ok {
		return 0, 0, false, false
	}
	i = skipSedSpace(sc, next)
	if hasAddr && i < len(sc) && sc[i] == '!' {
		i = skipSedSpace(sc, i+1)
	}
	if i >= len(sc) {
		return 0, 0, false, false
	}
	if sc[i] == '{' {
		return i + 1, depth + 1, false, true
	}
	after, ok := stepSafeSedCmd(sc, i)
	return after, depth, ok, ok
}

func stepSafeSedCmd(sc string, i int) (int, bool) {
	switch sc[i] {
	case 'p', 'P', '=', 'd', 'D', 'n', 'N', 'h', 'H', 'g', 'G', 'x':
		i++
	case 'q', 'Q', 'l':
		i = skipSedDigits(sc, skipSedSpace(sc, i+1))
	default:
		return 0, false
	}
	i = skipSedSpace(sc, i)
	if i < len(sc) && sc[i] != ';' && sc[i] != '\n' && sc[i] != '}' {
		return 0, false
	}
	return i, true
}

func skipSedSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func skipSedDigits(s string, i int) int {
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

func skipSedAddrRange(s string, i int) (int, bool, bool) {
	next, has1, ok := skipSedAddr(s, i, false)
	if !ok || !has1 {
		return i, false, ok
	}
	after := skipSedSpace(s, next)
	if after >= len(s) || s[after] != ',' {
		return next, true, true
	}
	after = skipSedSpace(s, after+1)
	end, has2, ok := skipSedAddr(s, after, true)
	if !ok || !has2 {
		return 0, false, false
	}
	return end, true, true
}

func skipSedAddr(s string, i int, allowRel bool) (int, bool, bool) {
	if i >= len(s) {
		return i, false, true
	}
	if s[i] == '$' {
		return i + 1, true, true
	}
	if s[i] == '/' {
		end, ok := skipSedRegex(s, i)
		return end, ok, ok
	}
	if allowRel && (s[i] == '+' || s[i] == '~') {
		end := skipSedDigits(s, i+1)
		return end, end > i+1, end > i+1
	}
	if s[i] >= '0' && s[i] <= '9' {
		end := skipSedDigits(s, i)
		if end < len(s) && s[end] == '~' {
			stepEnd := skipSedDigits(s, end+1)
			return stepEnd, stepEnd > end+1, stepEnd > end+1
		}
		return end, true, true
	}
	return i, false, true
}

func skipSedRegex(s string, i int) (int, bool) {
	inClass, classStart := false, false
	for i++; i < len(s); i++ {
		ch := s[i]
		if inClass {
			var ok bool
			if inClass, classStart, ok = stepSedRegexClass(ch, classStart); !ok {
				return 0, false
			}
			continue
		}
		switch ch {
		case '\\':
			if i+1 >= len(s) || s[i+1] == '\n' {
				return 0, false
			}
			i++
		case '[':
			inClass, classStart = true, true
		case '/':
			return skipSedRegexFlags(s, i+1), true
		case '\n':
			return 0, false
		}
	}
	return 0, false
}

func stepSedRegexClass(ch byte, classStart bool) (bool, bool, bool) {
	if ch == '/' || ch == '\n' || ch == '[' {
		return false, false, false
	}
	if ch == ']' && !classStart {
		return false, false, true
	}
	if classStart && ch == '^' {
		return true, true, true
	}
	return true, false, true
}

func skipSedRegexFlags(s string, i int) int {
	for i < len(s) && (s[i] == 'I' || s[i] == 'M') {
		i++
	}
	return i
}
