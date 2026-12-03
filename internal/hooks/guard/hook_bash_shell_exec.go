package guard

import (
	"slices"
	"strings"
)

var posixShellBoolLongFlags = []string{
	"--debugger", "--dump-po-strings", "--dump-strings", "--help", "--login",
	"--noediting", "--noprofile", "--norc", "--posix", "--pretty-print",
	"--protected", "--restricted", "--verbose", "--version", "--wordexp",
}

func extractNestedShellCommandsDetailed(cmd string, rest []string, restExp []tokenExpandInfo, prevSep string, hasStdinRedir, stripRedirs bool) ([]string, bool, bool) {
	if cmd == "eval" {
		nested, ok, u := extractEvalNestedCommand(rest, restExp)
		if !ok {
			return nil, false, u
		}
		return []string{nested}, true, u
	}
	if !slices.Contains([]string{"sh", "bash", "zsh", "dash", "ksh"}, cmd) {
		return nil, false, false
	}
	return extractPosixShellDashCWithStdinOpts(rest, restExp, prevSep, hasStdinRedir, stripRedirs)
}

func extractEvalNestedCommand(rest []string, restExp []tokenExpandInfo) (string, bool, bool) {
	if len(rest) == 0 {
		return "", false, false
	}
	start := 0
	if rest[0] == "--" {
		if IsRelaySession() && expandAt(restExp, 0).hasAny() {
			return "", false, true
		}
		start = 1
	}
	payload := rest[start:]
	if len(payload) == 0 {
		return "", false, false
	}
	if IsRelaySession() && hasAnyExpand(tailExpand(restExp, len(rest), len(payload))) {
		return "", false, true
	}
	return strings.Join(payload, " "), true, false
}

func extractPosixShellDashCWithStdinOpts(rest []string, restExp []tokenExpandInfo, prevSep string, hasStdinRedir, stripRedirs bool) ([]string, bool, bool) {
	c1, ok1, sawClusterO, u1 := extractPosixShellOneDialect(rest, restExp, prevSep, hasStdinRedir, stripRedirs, false)
	if !sawClusterO {
		if !ok1 {
			return nil, false, u1
		}
		return []string{c1}, true, u1
	}
	c2, ok2, _, u2 := extractPosixShellOneDialect(rest, restExp, prevSep, hasStdinRedir, stripRedirs, true)
	var cmds []string
	if ok1 {
		cmds = append(cmds, c1)
	}
	if ok2 && (!ok1 || c2 != c1) {
		cmds = append(cmds, c2)
	}
	return cmds, len(cmds) > 0, u1 || u2
}

func extractPosixShellOneDialect(rest []string, restExp []tokenExpandInfo, prevSep string, hasStdinRedir, stripRedirs, attachedO bool) (string, bool, bool, bool) {
	seenC, sawS, sawClusterO := false, false, false
	for i := 0; i < len(rest); i++ {
		nextIdx, skipped, unparsed := trySkipPosixShellRedirect(rest, i, &hasStdinRedir, stripRedirs)
		if unparsed {
			return "", false, sawClusterO, true
		}
		if skipped {
			i = nextIdx
			continue
		}
		if posIdx, isPos := posixShellPositionalStart(rest[i], i); isPos {
			cmd, ok, u := finishPosixShellAt(rest, restExp, i, posIdx, prevSep, seenC, sawS, hasStdinRedir, stripRedirs)
			return cmd, ok, sawClusterO, u
		}
		next, hasC, hasS, clusterO, ok := stepPosixShellOption(rest, restExp, i, attachedO)
		sawClusterO = sawClusterO || clusterO
		if !ok {
			return "", false, sawClusterO, true
		}
		seenC, sawS, i = seenC || hasC, sawS || hasS, next
	}
	return "", false, sawClusterO, !seenC && hasStdinShellSource(nil, prevSep, sawS, hasStdinRedir, stripRedirs)
}

func finishPosixShellAt(rest []string, restExp []tokenExpandInfo, i, posIdx int, prevSep string, seenC, sawS, hasStdinRedir, stripRedirs bool) (string, bool, bool) {
	if (rest[i] == "--" || rest[i] == "-") && relayHasAnyExp(expandAt(restExp, i)) {
		return "", false, true
	}
	rem := rest[posIdx:]
	remExp := tailExpand(restExp, len(rest), len(rem))
	return finishPosixShellPositional(rem, remExp, prevSep, seenC, sawS, hasStdinRedir, stripRedirs)
}

func trySkipPosixShellRedirect(toks []string, i int, hasStdinRedir *bool, stripRedirs bool) (int, bool, bool) {
	if !stripRedirs {
		return i, false, false
	}
	return skipLeadingRedirectWithStdin(toks, i, hasStdinRedir)
}

func skipLeadingRedirectWithStdin(toks []string, i int, hasStdinRedir *bool) (int, bool, bool) {
	next, skipped, isStdin, unparsed := skipLeadingRedirectToken(toks[i:])
	*hasStdinRedir = *hasStdinRedir || isStdin
	if unparsed {
		return i, false, true
	}
	if !skipped {
		return i, false, false
	}
	return i + len(toks[i:]) - len(next) - 1, true, false
}

func posixShellPositionalStart(a string, i int) (int, bool) {
	if a == "--" || a == "-" {
		return i + 1, true
	}
	if a == "" || a == "+" || (a[0] != '-' && a[0] != '+') {
		return i, true
	}
	return i, false
}

func finishPosixShellPositional(rem []string, remExp []tokenExpandInfo, prevSep string, seenC, sawS, hasStdinRedir, stripRedirs bool) (string, bool, bool) {
	clean := rem
	if stripRedirs {
		var unparsed bool
		if clean, hasStdinRedir, unparsed = stripPosixShellRedirects(rem, hasStdinRedir); unparsed {
			return "", false, true
		}
	}
	if seenC {
		if len(clean) > 0 {
			if IsRelaySession() && !stripRedirs && expandAt(remExp, 0).hasAny() {
				return "", false, true
			}
			return clean[0], clean[0] != "", false
		}
		return "", false, false
	}
	return "", false, hasStdinShellSource(clean, prevSep, sawS, hasStdinRedir, stripRedirs)
}

func stripPosixShellRedirects(rem []string, hasStdinRedir bool) ([]string, bool, bool) {
	var clean []string
	for len(rem) > 0 {
		if next, skipped, isStdin, unparsed := skipLeadingRedirectToken(rem); skipped || unparsed {
			hasStdinRedir = hasStdinRedir || isStdin
			if unparsed {
				return nil, hasStdinRedir, true
			}
			rem = next
			continue
		}
		clean, rem = append(clean, rem[0]), rem[1:]
	}
	return clean, hasStdinRedir, false
}

func stepPosixShellOption(rest []string, restExp []tokenExpandInfo, i int, attachedO bool) (int, bool, bool, bool, bool) {
	a, aExp := rest[i], expandAt(restExp, i)
	if strings.HasPrefix(a, "--") {
		next, ok := stepPosixShellLongOption(rest, restExp, i, a, aExp)
		return next, false, false, false, ok
	}
	if relayHasAnyExp(aExp) {
		return i, false, false, false, false
	}
	hasC, hasS, skipArgs, clusterO := scanPosixShellFlagCluster(a, attachedO)
	if i+skipArgs >= len(rest) || hasUnquotedArgInRange(restExp, i+1, i+skipArgs) {
		return i, hasC, hasS, clusterO, false
	}
	return i + skipArgs, hasC, hasS, clusterO, true
}

func stepPosixShellLongOption(rest []string, restExp []tokenExpandInfo, i int, a string, aExp tokenExpandInfo) (int, bool) {
	if a == "--rcfile" || a == "--init-file" {
		if i+1 >= len(rest) || relayHasValFlagExp(aExp, expandAt(restExp, i+1)) {
			return i, false
		}
		return i + 1, true
	}
	if strings.HasPrefix(a, "--rcfile=") || strings.HasPrefix(a, "--init-file=") {
		return i, !relayHasEqFlagExp(a, aExp)
	}
	return i, slices.Contains(posixShellBoolLongFlags, a) && !relayHasAnyExp(aExp)
}

func hasUnquotedArgInRange(restExp []tokenExpandInfo, start, end int) bool {
	if !IsRelaySession() {
		return false
	}
	for k := start; k <= end; k++ {
		if expandAt(restExp, k).hasUnquoted {
			return true
		}
	}
	return false
}

func scanPosixShellFlagCluster(a string, attachedO bool) (bool, bool, int, bool) {
	if attachedO {
		return scanPosixShellAttached(a)
	}
	return scanPosixShellClustered(a)
}

func scanPosixShellClustered(a string) (bool, bool, int, bool) {
	hasC, hasS, skipArgs, clusterO := false, false, 0, false
	isDash := a[0] == '-'
	for j := 1; j < len(a); j++ {
		switch a[j] {
		case 'c':
			hasC = hasC || isDash
		case 's':
			hasS = hasS || isDash
		case 'o', 'O':
			skipArgs++
			if j+1 < len(a) && strings.TrimLeft(a[j+1:], "oO") != "" {
				clusterO = true
			}
		}
	}
	return hasC, hasS, skipArgs, clusterO
}

func scanPosixShellAttached(a string) (bool, bool, int, bool) {
	hasC, hasS, skipArgs := false, false, 0
	isDash := a[0] == '-'
	for j := 1; j < len(a); j++ {
		switch a[j] {
		case 'c':
			hasC = hasC || isDash
		case 's':
			hasS = hasS || isDash
		case 'o', 'O':
			add, clusterO := countAttachedOArgs(a[j+1:])
			return hasC, hasS, skipArgs + add, clusterO
		}
	}
	return hasC, hasS, skipArgs, false
}

func countAttachedOArgs(tail string) (int, bool) {
	if tail == "" {
		return 1, false
	}
	if strings.TrimLeft(tail, "oO") == "" {
		return 1 + len(tail), false
	}
	return 0, true
}

func hasStdinShellSource(rem []string, prevSep string, sawS, hasStdinRedir, stripRedirs bool) bool {
	if sawS || hasStdinRedir || prevSep == "|" || prevSep == "|&" {
		return true
	}
	for _, a := range rem {
		if isDynamicShellScriptArg(a) || (stripRedirs && isStdinRedirectToken(a)) {
			return true
		}
	}
	return false
}

func isDynamicShellScriptArg(a string) bool {
	return strings.HasPrefix(a, "<(") || strings.HasPrefix(a, "/dev/fd/") || strings.HasPrefix(a, "/proc/self/fd/") || a == "/dev/stdin"
}

func isStdinRedirectToken(tok string) bool {
	i := 0
	for i < len(tok) && tok[i] >= '0' && tok[i] <= '9' {
		i++
	}
	return i < len(tok) && tok[i] == '<'
}

func parseRedirectToken(tok string) (isRedir, isStdin, needNext, malformed bool) {
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") || tok[0] == '\'' || tok[0] == '"' {
		return false, false, false, false
	}
	pos, ok := redirectOpStartPos(tok)
	if !ok {
		return false, false, false, false
	}
	opEnd, stdin, ok := matchRedirectOpAt(tok, pos)
	if !ok {
		return false, false, false, false
	}
	if opEnd < len(tok) {
		return true, stdin, false, tok[opEnd] == '<' || tok[opEnd] == '>'
	}
	return true, stdin, true, false
}

func redirectOpStartPos(tok string) (int, bool) {
	if tok[0] == '{' {
		c := strings.IndexByte(tok, '}')
		if c > 1 && isValidShellIdent(tok[1:c]) && c+1 < len(tok) && (tok[c+1] == '<' || tok[c+1] == '>') {
			return c + 1, true
		}
		return 0, false
	}
	pos := 0
	for pos < len(tok) && tok[pos] >= '0' && tok[pos] <= '9' {
		pos++
	}
	if pos > 0 && (pos >= len(tok) || (tok[pos] != '<' && tok[pos] != '>')) {
		return 0, false
	}
	return pos, true
}

func skipLeadingRedirectToken(toks []string) ([]string, bool, bool, bool) {
	if len(toks) == 0 {
		return toks, false, false, false
	}
	isRedir, isStdin, needNext, malformed := parseRedirectToken(toks[0])
	if !isRedir || malformed {
		return toks, false, isStdin, isRedir && malformed
	}
	if !needNext {
		return toks[1:], true, isStdin, false
	}
	if len(toks) < 2 || toks[1] == "" {
		return toks, false, isStdin, true
	}
	if r2, _, need2, mal2 := parseRedirectToken(toks[1]); mal2 || (r2 && (need2 || toks[1][0] == '<' || toks[1][0] == '>' || strings.HasPrefix(toks[1], "&>"))) {
		return toks, false, isStdin, true
	}
	return toks[2:], true, isStdin, false
}
