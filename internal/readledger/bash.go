package readledger

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// BashFileRead describes a single-file read extracted from a shell command string.
// LossyPipe is true when the read must not stamp read_ledger (still eligible for
// [CLAMPED]/[UNCHANGED] enforcement), either because a pipeline stage discards, mutates,
// summarizes, or unmappably subsets line content (wc, grep, rg, cut, awk, jq, sort,
// uniq, tr, column, expand, fold, rev, or unnarrowed sed/head/tail) or because the read
// only parses under the CRLF-continuation dialect (not POSIX \<LF>-only bash).
// MeasureOnly is true when the pipeline passes through a pure count/measurement
// sink (wc) that must neither stamp read_ledger nor trigger [CLAMPED] or [UNCHANGED].
type BashFileRead struct {
	Tool, Path                    string
	StartLine, EndLine, TailLines int
	LossyPipe                     bool
	MeasureOnly                   bool
}

// SkipLineContinuation reports whether s[i:] begins with a POSIX \<LF> or \<CRLF>
// line continuation and returns the last index of that continuation sequence.
func SkipLineContinuation(s string, i int) (int, bool) {
	if i < 0 || i >= len(s) || s[i] != '\\' {
		return i, false
	}
	if i+1 < len(s) && s[i+1] == '\n' {
		return i + 1, true
	}
	if i+2 < len(s) && s[i+1] == '\r' && s[i+2] == '\n' {
		return i + 2, true
	}
	return i, false
}

// SkipLineContinuations advances past zero or more consecutive POSIX \<LF> or \<CRLF> continuations.
func SkipLineContinuations(s string, i int) int {
	return skipLineContsMode(s, i, true)
}

// SkipLineContinuationLF reports whether s[i:] begins with a POSIX \<LF> line
// continuation (never \<CRLF>) and returns the last index of that sequence.
func SkipLineContinuationLF(s string, i int) (int, bool) {
	return skipLineContMode(s, i, false)
}

// SkipLineContinuationsLF advances past zero or more consecutive POSIX \<LF>
// continuations (never \<CRLF>).
func SkipLineContinuationsLF(s string, i int) int {
	return skipLineContsMode(s, i, false)
}

func skipLineContMode(s string, i int, allowCRLF bool) (int, bool) {
	if allowCRLF {
		return SkipLineContinuation(s, i)
	}
	if i >= 0 && i+1 < len(s) && s[i] == '\\' && s[i+1] == '\n' {
		return i + 1, true
	}
	return i, false
}

func skipLineContsMode(s string, i int, allowCRLF bool) int {
	for i >= 0 && i < len(s) {
		next, ok := skipLineContMode(s, i, allowCRLF)
		if !ok {
			return i
		}
		i = next + 1
	}
	return i
}

func skipLineContsCheckedMode(s string, i int, allowCRLF bool) (int, bool) {
	allLF := true
	for i >= 0 && i < len(s) {
		next, ok := skipLineContMode(s, i, allowCRLF)
		if !ok {
			return i, allLF
		}
		if next-i != 1 {
			allLF = false
		}
		i = next + 1
	}
	return i, allLF
}

// IsEnvAssignToken reports whether tok is a valid POSIX shell VAR=value prefix assignment.
func IsEnvAssignToken(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	for i := 0; eq > 0 && i < eq; i++ {
		if c := tok[i]; (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return eq > 0
}

// SkipLineComment advances i to the last byte before the next newline (or end of cmd).
func SkipLineComment(cmd string, i int) int {
	for i+1 < len(cmd) && cmd[i+1] != '\n' {
		i++
	}
	return i
}

// TokenizeShellSegment splits one shell command segment into unquoted word tokens.
func TokenizeShellSegment(seg string) []string {
	toks, _ := tokenizeShellSegmentMode(seg, true)
	return toks
}

// TokenizeShellSegmentChecked splits one shell command segment into unquoted word
// tokens and reports whether all quotes and ANSI-C escapes were well-formed.
func TokenizeShellSegmentChecked(seg string) ([]string, bool) {
	toks, ok := tokenizeShellSegmentMode(seg, true)
	if !ok {
		return nil, false
	}
	return toks, true
}

func tokenizeShellSegmentMode(seg string, allowCRLFCont bool) ([]string, bool) {
	var toks []string
	var cur strings.Builder
	inTok, allOK := false, strings.IndexByte(seg, 0) < 0
	var q byte
	for i := 0; i < len(seg); i++ {
		if q != 0 {
			var stepOK bool
			i, q, stepOK = stepShellSegmentQuoted(seg, i, q, allowCRLFCont, &cur)
			allOK = allOK && stepOK
			continue
		}
		var flush, stepOK bool
		i, q, inTok, flush, stepOK = stepShellSegmentUnquoted(seg, i, inTok, allowCRLFCont, &cur)
		allOK = allOK && stepOK
		if flush {
			toks, inTok = append(toks, cur.String()), false
			cur.Reset()
		}
	}
	if q != 0 {
		allOK = false
	}
	if inTok {
		toks = append(toks, cur.String())
	}
	return toks, allOK
}

func stepShellSegmentQuoted(seg string, i int, q byte, allowCRLFCont bool, cur *strings.Builder) (int, byte, bool) {
	ch := seg[i]
	if next, handled, braceOK := stepShellSegmentDQBrace(seg, i, q, allowCRLFCont, cur); handled {
		return next, q, braceOK
	}
	if ch == '\\' {
		if q == '"' {
			return stepShellSegmentDoubleQuoteBackslash(seg, i, allowCRLFCont, cur)
		}
		if q == '$' {
			next, ok := decodeAnsiCEscape(seg, i, cur, true)
			return next, '$', ok
		}
	}
	if (q == '$' && ch == '\'') || (q != '$' && ch == q) {
		return i, 0, true
	}
	cur.WriteByte(ch)
	return i, q, ch != 0
}

func stepShellSegmentDQBrace(seg string, i int, q byte, allowCRLFCont bool, cur *strings.Builder) (int, bool, bool) {
	if q != '"' || seg[i] != '$' {
		return i, false, true
	}
	j, contOK := skipLineContsCheckedMode(seg, i+1, allowCRLFCont)
	if j >= len(seg) || seg[j] != '{' {
		return i, false, true
	}
	end, _, ok := scanDoubleQuotedBraceParamMode(seg, j+1, allowCRLFCont)
	cur.WriteString(seg[i:end])
	return end - 1, true, contOK && ok && strings.IndexByte(seg[i:end], 0) < 0
}

func stepShellSegmentDoubleQuoteBackslash(seg string, i int, allowCRLFCont bool, cur *strings.Builder) (int, byte, bool) {
	if next, ok := skipLineContMode(seg, i, allowCRLFCont); ok {
		return next, '"', next-i == 1
	}
	if i+1 >= len(seg) {
		return i, '"', false
	}
	nxt := seg[i+1]
	if nxt == 0 {
		return i + 1, '"', false
	}
	if nxt == '"' || nxt == '\\' || nxt == '$' || nxt == '`' {
		cur.WriteByte(nxt)
	} else {
		cur.WriteString(seg[i : i+2])
	}
	return i + 1, '"', true
}

func stepShellSegmentUnquoted(seg string, i int, inTok, allowCRLFCont bool, cur *strings.Builder) (int, byte, bool, bool, bool) {
	switch ch := seg[i]; {
	case ch == '$':
		return stepShellSegmentDollar(seg, i, allowCRLFCont, cur)
	case ch == '\'' || ch == '"':
		return i, ch, true, false, true
	case ch == '\\':
		return stepShellSegmentUnquotedBackslash(seg, i, inTok, allowCRLFCont, cur)
	case ch == ' ' || ch == '\t' || ch == '\n' || (ch == '\r' && i+1 < len(seg) && seg[i+1] == '\n'):
		return i, 0, inTok, inTok, true
	default:
		cur.WriteByte(ch)
		return i, 0, true, false, ch != 0
	}
}

func stepShellSegmentUnquotedBackslash(seg string, i int, inTok, allowCRLFCont bool, cur *strings.Builder) (int, byte, bool, bool, bool) {
	if next, ok := skipLineContMode(seg, i, allowCRLFCont); ok {
		return next, 0, inTok, false, next-i == 1
	}
	if i+1 < len(seg) {
		if seg[i+1] == 0 {
			return i + 1, 0, true, false, false
		}
		cur.WriteByte(seg[i+1])
		return i + 1, 0, true, false, true
	}
	cur.WriteByte('\\')
	return i, 0, true, false, false
}

func stepShellSegmentDollar(seg string, i int, allowCRLFCont bool, cur *strings.Builder) (int, byte, bool, bool, bool) {
	if j, contOK := skipLineContsCheckedMode(seg, i+1, allowCRLFCont); j < len(seg) {
		if seg[j] == '\'' {
			return j, '$', true, false, contOK
		}
		if seg[j] == '{' {
			end, _, ok := scanUnquotedBraceParamMode(seg, j+1, allowCRLFCont)
			cur.WriteString(seg[i:end])
			return end - 1, 0, true, false, contOK && ok && strings.IndexByte(seg[i:end], 0) < 0
		}
	}
	cur.WriteByte('$')
	return i, 0, true, false, true
}

// ParseBashFileReads extracts file reads from &&, ;, and newline shell chains
// (including benign env prefixes and strictly read-only pipes), tracking cd prefixes.
func ParseBashFileReads(cmd string) []BashFileRead {
	return parseBashFileReadsExtended(cmd)
}

func splitBashStdinRedirToken(tokens []string) ([]string, string) {
	if n := len(tokens); n > 0 && strings.HasPrefix(tokens[n-1], bashStdinRedirPrefix) {
		return tokens[:n-1], strings.TrimPrefix(tokens[n-1], bashStdinRedirPrefix)
	}
	return tokens, ""
}

func parseBashReadTokensMulti(tokens []string) ([]BashFileRead, bool) {
	tokens, stdinPath := splitBashStdinRedirToken(tokens)
	if len(tokens) == 0 || (len(tokens) < 2 && stdinPath == "") {
		return nil, false
	}
	switch tool := filepath.Base(tokens[0]); tool {
	case "cat", "nl", "bat", "batcat":
		return parseBashSimpleOrBatMulti(tool, tokens[1:], stdinPath)
	case "head", "tail":
		return parseBashHeadOrTailMulti(tool, tokens[1:], stdinPath)
	case "sed":
		return parseBashSedWithStdin(tokens[1:], stdinPath)
	case "awk", "gawk", "mawk", "nawk":
		if stdinPath != "" {
			return nil, false
		}
		return parseBashAwkRead(tokens[1:])
	case "grep", "egrep", "fgrep", "rg":
		if stdinPath != "" {
			return nil, false
		}
		return parseBashMatchAllGrepRead(tool, tokens[1:])
	default:
		if stdinPath == "" && isPythonToolName(tool) {
			return parseBashPythonRead(tokens[1:])
		}
	}
	return nil, false
}

func parseBashSedWithStdin(args []string, stdinPath string) ([]BashFileRead, bool) {
	if stdinPath == "" {
		return parseBashSedMulti(args)
	}
	parsed, ok := parseSedArgs(args, 0)
	if !ok || !parsed.quiet || len(parsed.scripts) == 0 || len(parsed.pos) != 0 {
		return nil, false
	}
	ranges, _, ok := parseSedMultiRanges(parsed.scripts)
	if !ok {
		return nil, false
	}
	return buildSedFileReads([]string{stdinPath}, ranges)
}

func stepTrackedBashDir(cwd string, unknown bool, toks []string) (bool, string, bool) {
	trimmed := stripLeadingEnvAssigns(toks)
	hasEnv := len(trimmed) < len(toks)
	toks = unwrapBuiltinTokens(trimmed)
	if len(toks) == 0 {
		return false, cwd, unknown
	}
	switch toks[0] {
	case "pushd", "popd":
		return true, "", true
	case "cd":
		nextDir, nextUnknown := resolveTrackedCdTarget(cwd, unknown, hasEnv, toks)
		return true, nextDir, nextUnknown
	}
	return false, cwd, unknown
}

func unwrapBuiltinTokens(toks []string) []string {
	for len(toks) > 1 && (toks[0] == "builtin" || toks[0] == "command") {
		isCommand := toks[0] == "command"
		toks = toks[1:]
		for isCommand && len(toks) > 1 && isCommandDefaultPathFlag(toks[0]) {
			toks = toks[1:]
		}
		if len(toks) > 1 && toks[0] == "--" {
			toks = toks[1:]
		}
	}
	return toks
}

func isCommandDefaultPathFlag(tok string) bool {
	return len(tok) > 1 && tok[0] == '-' && strings.TrimLeft(tok[1:], "p") == ""
}

func resolveTrackedCdTarget(cwd string, unknown, hasEnv bool, toks []string) (string, bool) {
	if hasEnv || len(toks) != 2 || toks[1] == "" || strings.HasPrefix(toks[1], "-") || strings.HasPrefix(toks[1], "~") || strings.ContainsAny(toks[1], "$\x00") {
		return "", true
	}
	if filepath.IsAbs(toks[1]) {
		return filepath.ToSlash(filepath.Clean(toks[1])), false
	}
	if unknown {
		return "", true
	}
	return filepath.ToSlash(filepath.Clean(filepath.Join(cwd, toks[1]))), false
}

func parseBashSimpleOrBatMulti(tool string, args []string, stdinPath string) ([]BashFileRead, bool) {
	if tool == "batcat" {
		tool = "bat"
	}
	start, end := 1, 0
	var files []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			files, i = append(files, args[i+1:]...), len(args)
		case strings.HasPrefix(a, "-") && a != "-":
			var ok bool
			if i, start, end, ok = stepSimpleOrBatFlag(tool, args, i, start, end); !ok {
				return nil, false
			}
		default:
			files = append(files, a)
		}
	}
	if stdinPath != "" {
		if len(files) != 0 {
			return nil, false
		}
		files = []string{stdinPath}
	}
	return buildUniformBashReads(tool, files, start, end)
}

func buildUniformBashReads(tool string, files []string, start, end int) ([]BashFileRead, bool) {
	if len(files) == 0 {
		return nil, false
	}
	out := make([]BashFileRead, 0, len(files))
	for _, f := range files {
		if f == "" || f == "-" {
			return nil, false
		}
		out = append(out, BashFileRead{Tool: tool, Path: f, StartLine: start, EndLine: end})
	}
	return out, true
}

func stepSimpleOrBatFlag(tool string, args []string, i, start, end int) (int, int, int, bool) {
	switch a := args[i]; {
	case tool == "cat":
		return i, start, end, strings.Contains("|--number|--number-nonblank|--squeeze-blank|--show-all|--show-ends|--show-tabs|--show-nonprinting|", "|"+a+"|") ||
			(!strings.HasPrefix(a, "--") && len(a) > 1 && strings.TrimLeft(a[1:], "nbsveEtTAu") == "")
	case tool == "nl":
		if strings.Contains("|-b|-n|-s|-w|-v|-i|-l|", "|"+a+"|") && i+1 < len(args) {
			i++
		}
	case a == "-r" || a == "--line-range":
		if i+1 >= len(args) {
			return i, 0, 0, false
		}
		s, e, ok := parseBatLineRange(args[i+1])
		return i + 1, s, e, ok
	case strings.HasPrefix(a, "--line-range="):
		s, e, ok := parseBatLineRange(strings.TrimPrefix(a, "--line-range="))
		return i, s, e, ok
	case strings.HasPrefix(a, "-r") && len(a) > 2:
		s, e, ok := parseBatLineRange(a[2:])
		return i, s, e, ok
	case strings.Contains("|--style|--color|--paging|--decorations|--wrap|--theme|-l|--language|", "|"+a+"|") && i+1 < len(args):
		i++
	}
	return i, start, end, true
}

func parseBatLineRange(spec string) (int, int, bool) {
	sStr, eStr, ok := strings.Cut(spec, ":")
	if !ok {
		return 0, 0, false
	}
	start, ok1 := parseOptBatBound(sStr, 1, 1)
	end, ok2 := parseOptBatBound(eStr, start, 0)
	return start, end, ok1 && ok2
}

func parseOptBatBound(raw string, minVal, def int) (int, bool) {
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= minVal
}

func parseBashHeadOrTailMulti(tool string, args []string, stdinPath string) ([]BashFileRead, bool) {
	rawCount := "10"
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			files = append(files, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			var ok bool
			if i, rawCount, ok = stepHeadOrTailCountFlag(args, i, rawCount, tool == "tail"); !ok {
				return nil, false
			}
			continue
		}
		files = append(files, a)
	}
	if stdinPath != "" {
		if len(files) != 0 {
			return nil, false
		}
		files = []string{stdinPath}
	}
	return buildHeadOrTailReads(tool, files, rawCount)
}

func stepHeadOrTailCountFlag(args []string, i int, rawCount string, isTail bool) (int, string, bool) {
	a := args[i]
	switch {
	case a == "-n" || a == "--lines":
		if i+1 >= len(args) {
			return i, "", false
		}
		return i + 1, args[i+1], true
	case strings.HasPrefix(a, "-n"):
		return i, a[2:], true
	case strings.HasPrefix(a, "--lines="):
		return i, strings.TrimPrefix(a, "--lines="), true
	case isTail && (a == "-f" || a == "-F" || strings.HasPrefix(a, "--follow")):
		return i, "", false
	}
	if !strings.HasPrefix(a, "--") {
		if _, ok := parseStrictPosInt(a[1:]); ok {
			return i, a[1:], true
		}
	}
	if slices.Contains([]string{"-q", "-v", "--quiet", "--silent", "--verbose"}, a) {
		return i, rawCount, true
	}
	return i, "", false
}

func parseStrictPosInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}

func buildHeadOrTailReads(tool string, files []string, rawCount string) ([]BashFileRead, bool) {
	if len(files) == 0 {
		return nil, false
	}
	out := make([]BashFileRead, 0, len(files))
	for _, f := range files {
		if f == "" || f == "-" {
			return nil, false
		}
		r, ok := buildHeadOrTailRead(tool, f, rawCount)
		if !ok {
			return nil, false
		}
		out = append(out, r)
	}
	return out, true
}

func buildHeadOrTailRead(tool, filePath, rawCount string) (BashFileRead, bool) {
	if tool == "head" {
		n, ok := parseStrictPosInt(strings.TrimPrefix(rawCount, "+"))
		return BashFileRead{Tool: "head", Path: filePath, StartLine: 1, EndLine: n}, !strings.HasPrefix(rawCount, "-") && ok
	}
	if strings.HasPrefix(rawCount, "+") {
		n, ok := parseStrictPosInt(rawCount[1:])
		return BashFileRead{Tool: "tail", Path: filePath, StartLine: n}, ok
	}
	n, ok := parseStrictPosInt(strings.TrimPrefix(rawCount, "-"))
	return BashFileRead{Tool: "tail", Path: filePath, StartLine: -n, TailLines: n}, ok
}

func parseSedRangeScript(script string) (int, int, bool) {
	script = strings.TrimSpace(script)
	hasQuit, quitLine := false, 0
	if semi := strings.IndexByte(script, ';'); semi >= 0 {
		var ok bool
		quitLine, hasQuit, ok = parseSedQuitClause(strings.TrimSpace(script[semi+1:]))
		if !hasQuit || !ok {
			return 0, 0, false
		}
		script = strings.TrimSpace(script[:semi])
	}
	start, end, ok := parseSedPrintRange(script)
	if !ok || (hasQuit && (end == 0 || quitLine < end)) {
		return 0, 0, false
	}
	return start, end, true
}

func parseSedPrintRange(script string) (int, int, bool) {
	if !strings.HasSuffix(script, "p") {
		return 0, 0, false
	}
	startStr, endStr, hasRange := strings.Cut(strings.TrimSuffix(script, "p"), ",")
	start, ok := parseStrictPosInt(strings.TrimSpace(startStr))
	if !ok {
		return 0, 0, false
	}
	if !hasRange {
		return start, start, true
	}
	if strings.TrimSpace(endStr) == "$" {
		return start, 0, true
	}
	end, ok := parseStrictPosInt(strings.TrimSpace(endStr))
	return start, end, ok && end >= start
}
