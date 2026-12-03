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

func unwrapSudoCommand(args []string) []string {
	valLong := []string{"--user", "--group", "--host", "--prompt", "--chdir", "--chroot", "--role", "--type"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return args[i+1:]
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return args[i:]
		}
		if strings.HasPrefix(a, "--") {
			if slices.Contains(valLong, a) {
				i++
			}
			continue
		}
		if _, skipNext := scanGitShortCluster(a[1:], "", "ughpCTDrtURac", ""); skipNext {
			i++
		}
	}
	return nil
}

func extractNestedShellCommandDetailed(cmd string, rest []string, restExp []int, prevSep string, hasStdinRedir bool) (string, bool, bool) {
	if cmd == "eval" {
		return extractEvalNestedCommand(rest, restExp)
	}
	if !slices.Contains([]string{"sh", "bash", "zsh", "dash", "ksh"}, cmd) {
		return "", false, false
	}
	return extractPosixShellDashCWithStdinOpts(rest, restExp, prevSep, hasStdinRedir, false)
}

func extractEvalNestedCommand(rest []string, restExp []int) (string, bool, bool) {
	if len(rest) == 0 {
		return "", false, false
	}
	start := 0
	if rest[0] == "--" {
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

func extractPosixShellDashC(rest []string, prevSep string) (string, bool, bool) {
	return extractPosixShellDashCWithStdinOpts(rest, nil, prevSep, false, true)
}

func extractPosixShellDashCWithStdinOpts(rest []string, restExp []int, prevSep string, hasStdinRedir, stripRedirs bool) (string, bool, bool) {
	seenC, sawS := false, false
	for i := 0; i < len(rest); i++ {
		nextIdx, skipped, unparsed := trySkipPosixShellRedirect(rest, i, &hasStdinRedir, stripRedirs)
		if unparsed {
			return "", false, true
		}
		if skipped {
			i = nextIdx
			continue
		}
		if posIdx, isPos := posixShellPositionalStart(rest[i], i); isPos {
			rem := rest[posIdx:]
			remExp := tailExpand(restExp, len(rest), len(rem))
			return finishPosixShellPositional(rem, remExp, prevSep, seenC, sawS, hasStdinRedir, stripRedirs)
		}
		if IsRelaySession() && expandAt(restExp, i) >= 0 {
			return "", false, true
		}
		next, hasC, hasS, ok := stepPosixShellOption(rest, i)
		if !ok {
			return "", false, true
		}
		seenC, sawS, i = seenC || hasC, sawS || hasS, next
	}
	return "", false, !seenC && hasStdinShellSource(nil, prevSep, sawS, hasStdinRedir, stripRedirs)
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

func finishPosixShellPositional(rem []string, remExp []int, prevSep string, seenC, sawS, hasStdinRedir, stripRedirs bool) (string, bool, bool) {
	clean := rem
	if stripRedirs {
		var unparsed bool
		if clean, hasStdinRedir, unparsed = stripPosixShellRedirects(rem, hasStdinRedir); unparsed {
			return "", false, true
		}
	}
	if seenC {
		if len(clean) > 0 {
			if IsRelaySession() && !stripRedirs && expandAt(remExp, 0) >= 0 {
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

func stepPosixShellOption(rest []string, i int) (int, bool, bool, bool) {
	a := rest[i]
	if a == "--rcfile" || a == "--init-file" {
		return i + 1, false, false, i+1 < len(rest)
	}
	if strings.HasPrefix(a, "--rcfile=") || strings.HasPrefix(a, "--init-file=") {
		return i, false, false, true
	}
	if strings.HasPrefix(a, "--") {
		return i, false, false, slices.Contains(posixShellBoolLongFlags, a)
	}
	hasC, hasS, skipArgs := scanPosixShellFlagCluster(a)
	return i + skipArgs, hasC, hasS, skipArgs <= 1 && i+skipArgs < len(rest)
}

func scanPosixShellFlagCluster(a string) (bool, bool, int) {
	hasC, hasS, skipArgs := false, false, 0
	isDash := a[0] == '-'
	for j := 1; j < len(a); j++ {
		switch a[j] {
		case 'c':
			if isDash {
				hasC = true
			}
		case 's':
			if isDash {
				hasS = true
			}
		case 'o', 'O':
			if j+1 == len(a) {
				skipArgs++
			} else if strings.TrimLeft(a[j+1:], "oO") == "" {
				skipArgs += len(a) - j
			}
			return hasC, hasS, skipArgs
		}
	}
	return hasC, hasS, skipArgs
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

func unwrapXargsCommand(rest []string) []string {
	valLong := []string{"--max-args", "--max-procs", "--delimiter", "--max-chars", "--arg-file"}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			return rest[i+1:]
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return rest[i:]
		}
		if strings.HasPrefix(a, "--") {
			if slices.Contains(valLong, a) {
				i++
			}
			continue
		}
		if _, skipNext := scanGitShortCluster(a[1:], "", "ILnPdEsaR", "iel"); skipNext {
			i++
		}
	}
	return nil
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
