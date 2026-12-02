package guard

import (
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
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

func extractNestedShellCommandDetailed(cmd string, rest []string, prevSep string, hasStdinRedir bool) (string, bool, bool) {
	if cmd == "eval" {
		nested, ok := extractEvalNestedCommand(rest)
		return nested, ok, false
	}
	if !slices.Contains([]string{"sh", "bash", "zsh", "dash", "ksh"}, cmd) {
		return "", false, false
	}
	return extractPosixShellDashCWithStdinOpts(rest, prevSep, hasStdinRedir, false)
}

func extractEvalNestedCommand(rest []string) (string, bool) {
	if len(rest) == 0 {
		return "", false
	}
	if rest[0] == "--" {
		rest = rest[1:]
	}
	return strings.Join(rest, " "), len(rest) > 0
}

func extractPosixShellDashC(rest []string, prevSep string) (string, bool, bool) {
	return extractPosixShellDashCWithStdinOpts(rest, prevSep, false, true)
}

func extractPosixShellDashCWithStdinOpts(rest []string, prevSep string, hasStdinRedir, stripRedirs bool) (string, bool, bool) {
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
			return finishPosixShellPositional(rest[posIdx:], prevSep, seenC, sawS, hasStdinRedir, stripRedirs)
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

func finishPosixShellPositional(rem []string, prevSep string, seenC, sawS, hasStdinRedir, stripRedirs bool) (string, bool, bool) {
	clean := rem
	if stripRedirs {
		var unparsed bool
		if clean, hasStdinRedir, unparsed = stripPosixShellRedirects(rem, hasStdinRedir); unparsed {
			return "", false, true
		}
	}
	if seenC {
		if len(clean) > 0 {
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
	return i + skipArgs, hasC, hasS, i+skipArgs < len(rest)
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
			skipArgs++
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

func tokenizeEnvSplitString(raw string) ([]string, bool) {
	unparsed := envSplitHasUnparsed(raw)
	toks := TokenizeShellSegment(normalizeEnvSplitSpaces(raw))
	if unparsed || envSplitStartsWithRedir(raw, toks) {
		return toks, true
	}
	return toks, false
}

func envSplitHasUnparsed(raw string) bool {
	q, atWordStart := byte(0), true
	for i := 0; i < len(raw); i++ {
		if q != 0 {
			next, nextQ, bad := stepEnvSplitQuoted(raw, i, q)
			if bad {
				return true
			}
			i, q, atWordStart = next, nextQ, false
			continue
		}
		next, nextQ, nextWord, bad := stepEnvSplitUnquoted(raw, i, atWordStart)
		if bad {
			return true
		}
		i, q, atWordStart = next, nextQ, nextWord
	}
	return q != 0
}

func stepEnvSplitQuoted(raw string, i int, q byte) (int, byte, bool) {
	c := raw[i]
	if q == '\'' {
		if c == '\'' {
			return i, 0, false
		}
		return i, q, false
	}
	if c == '\\' {
		if i+1 >= len(raw) {
			return i, q, true
		}
		return i + 1, q, false
	}
	if c == '$' {
		return i, q, true
	}
	if c == '"' {
		return i, 0, false
	}
	return i, q, false
}

func stepEnvSplitUnquoted(raw string, i int, atWordStart bool) (int, byte, bool, bool) {
	switch c := raw[i]; c {
	case ' ', '\t', '\n', '\r':
		return i, 0, true, false
	case '\\':
		if i+1 >= len(raw) {
			return i, 0, false, true
		}
		nxt := raw[i+1]
		bad := nxt != ' ' && nxt != '\'' && nxt != '"' && nxt != '\\'
		return i + 1, 0, false, bad
	case '\'', '"':
		return i, c, false, false
	case '$':
		return i, 0, false, true
	case '#':
		return i, 0, false, atWordStart
	default:
		return i, 0, false, false
	}
}

func envSplitStartsWithRedir(raw string, toks []string) bool {
	trimmed := strings.TrimLeft(raw, " \t\n")
	if len(toks) == 0 || trimmed == "" || trimmed[0] == '\'' || trimmed[0] == '"' {
		return false
	}
	isRedir, _, _, _ := parseRedirectToken(toks[0])
	return isRedir
}

func normalizeEnvSplitSpaces(raw string) string {
	if !strings.Contains(raw, `\_`) {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	q := byte(0)
	for i := 0; i < len(raw); i++ {
		if q != 0 {
			next, nextQ := readledger.AdvanceShellQuote(raw, i, q)
			b.WriteString(raw[i : next+1])
			i, q = next, nextQ
			continue
		}
		if raw[i] == '\\' && i+1 < len(raw) && raw[i+1] == '_' {
			b.WriteByte(' ')
			i++
			continue
		}
		if raw[i] == '\\' && i+1 < len(raw) {
			b.WriteString(raw[i : i+2])
			i++
			continue
		}
		if raw[i] == '\'' || raw[i] == '"' {
			q = raw[i]
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

func isStdinRedirectToken(tok string) bool {
	i := 0
	for i < len(tok) && tok[i] >= '0' && tok[i] <= '9' {
		i++
	}
	return i < len(tok) && tok[i] == '<'
}

func unwrapXargsCommand(rest []string) []string {
	valLong := []string{"--replace", "--max-lines", "--max-args", "--max-procs", "--delimiter", "--eof", "--max-chars", "--arg-file"}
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
		if _, skipNext := scanGitShortCluster(a[1:], "", "ILnPdEsaR", "i"); skipNext {
			i++
		}
	}
	return nil
}
