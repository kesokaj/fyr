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

var knownAttachedShellOpts = []string{
	"allexport", "braceexpand", "dotglob", "emacs", "errexit", "errtrace",
	"extglob", "failglob", "functrace", "globstar", "hashall", "histexpand",
	"history", "ignoreeof", "interactive-comments", "keyword", "monitor",
	"nocaseglob", "noclobber", "noexec", "noglob", "nolog", "notify",
	"nounset", "nullglob", "onecmd", "physical", "pipefail", "posix",
	"privileged", "verbose", "vi", "xtrace",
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
	return extractPosixShellDashCForShell(cmd, rest, restExp, prevSep, hasStdinRedir, stripRedirs)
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

type posixShellDialectResult struct {
	cmd         string
	ok          bool
	sawClusterO bool
	unparsed    bool
	hardFail    bool
}

type posixOptStep struct {
	next     int
	hasC     bool
	hasS     bool
	clusterO bool
	ok       bool
	hardFail bool
}

func extractPosixShellDashCWithStdinOpts(rest []string, restExp []tokenExpandInfo, prevSep string, hasStdinRedir, stripRedirs bool) ([]string, bool, bool) {
	return extractPosixShellDashCForShell("sh", rest, restExp, prevSep, hasStdinRedir, stripRedirs)
}

func extractPosixShellDashCForShell(shell string, rest []string, restExp []tokenExpandInfo, prevSep string, hasStdinRedir, stripRedirs bool) ([]string, bool, bool) {
	r1 := extractPosixShellOneDialect(rest, restExp, prevSep, hasStdinRedir, stripRedirs, false)
	if !r1.sawClusterO {
		if !r1.ok {
			return nil, false, r1.unparsed
		}
		return []string{r1.cmd}, true, r1.unparsed
	}
	r2 := extractPosixShellOneDialect(rest, restExp, prevSep, hasStdinRedir, stripRedirs, true)
	var cmds []string
	if r1.ok {
		cmds = append(cmds, r1.cmd)
	}
	if r2.ok && (!r1.ok || r2.cmd != r1.cmd) {
		cmds = append(cmds, r2.cmd)
	}
	unparsed := r1.unparsed || r2.unparsed
	if r1.unparsed && !r1.hardFail && !r2.unparsed && r2.ok && canTrustAttachedShellO(shell, rest, stripRedirs) {
		unparsed = false
	}
	return cmds, len(cmds) > 0, unparsed
}

func canTrustAttachedShellO(shell string, rest []string, stripRedirs bool) bool {
	if shell != "bash" {
		return true
	}
	return allAttachedKnownShellOpts(rest, stripRedirs)
}

func allAttachedKnownShellOpts(rest []string, stripRedirs bool) bool {
	for i := 0; i < len(rest); i++ {
		next, done, ok := stepAttachedKnownShellOpt(rest[i], i, stripRedirs)
		if !ok {
			return false
		}
		if done {
			return true
		}
		i = next
	}
	return true
}

func stepAttachedKnownShellOpt(a string, i int, stripRedirs bool) (int, bool, bool) {
	if stripRedirs {
		if isRedir, _, needNext, _ := parseRedirectToken(a); isRedir {
			if needNext {
				return i + 1, false, true
			}
			return i, false, true
		}
	}
	if _, isPos := posixShellPositionalStart(a, i); isPos {
		return i, true, true
	}
	if strings.HasPrefix(a, "--") {
		if a == "--rcfile" || a == "--init-file" {
			return i + 1, false, true
		}
		return i, false, true
	}
	skip, ok := checkAttachedShellOptToken(a)
	return i + skip, false, ok
}

func checkAttachedShellOptToken(a string) (int, bool) {
	for j := 1; j < len(a); j++ {
		if a[j] != 'o' && a[j] != 'O' {
			continue
		}
		tail := a[j+1:]
		if tail == "" {
			return 1, true
		}
		if strings.TrimLeft(tail, "oO") == "" {
			return 1 + len(tail), true
		}
		return 0, slices.Contains(knownAttachedShellOpts, tail)
	}
	return 0, true
}

func extractPosixShellOneDialect(rest []string, restExp []tokenExpandInfo, prevSep string, hasStdinRedir, stripRedirs, attachedO bool) posixShellDialectResult {
	seenC, sawS, sawClusterO := false, false, false
	for i := 0; i < len(rest); i++ {
		nextIdx, skipped, unparsed := trySkipPosixShellRedirect(rest, i, &hasStdinRedir, stripRedirs)
		if unparsed {
			return posixShellDialectResult{sawClusterO: sawClusterO, unparsed: true, hardFail: true}
		}
		if skipped {
			i = nextIdx
			continue
		}
		if posIdx, isPos := posixShellPositionalStart(rest[i], i); isPos {
			cmd, ok, u, hard := finishPosixShellAt(rest, restExp, i, posIdx, prevSep, seenC, sawS, hasStdinRedir, stripRedirs, sawClusterO)
			return posixShellDialectResult{cmd: cmd, ok: ok, sawClusterO: sawClusterO, unparsed: u, hardFail: hard}
		}
		st := stepPosixShellOption(rest, restExp, i, attachedO)
		sawClusterO = sawClusterO || st.clusterO
		if !st.ok {
			return posixShellDialectResult{sawClusterO: sawClusterO, unparsed: true, hardFail: st.hardFail}
		}
		seenC, sawS, i = seenC || st.hasC, sawS || st.hasS, st.next
	}
	stdinU := !seenC && hasStdinShellSource(nil, prevSep, sawS, hasStdinRedir, stripRedirs)
	return posixShellDialectResult{sawClusterO: sawClusterO, unparsed: stdinU, hardFail: stdinU && !sawClusterO}
}

func finishPosixShellAt(rest []string, restExp []tokenExpandInfo, i, posIdx int, prevSep string, seenC, sawS, hasStdinRedir, stripRedirs, sawClusterO bool) (string, bool, bool, bool) {
	if (rest[i] == "--" || rest[i] == "-") && relayHasAnyExp(expandAt(restExp, i)) {
		return "", false, true, true
	}
	rem := rest[posIdx:]
	remExp := tailExpand(restExp, len(rest), len(rem))
	return finishPosixShellPositional(rem, remExp, prevSep, seenC, sawS, hasStdinRedir, stripRedirs, sawClusterO)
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

func finishPosixShellPositional(rem []string, remExp []tokenExpandInfo, prevSep string, seenC, sawS, hasStdinRedir, stripRedirs, sawClusterO bool) (string, bool, bool, bool) {
	clean := rem
	if stripRedirs {
		var unparsed bool
		if clean, hasStdinRedir, unparsed = stripPosixShellRedirects(rem, hasStdinRedir); unparsed {
			return "", false, true, true
		}
	}
	if seenC {
		if len(clean) > 0 {
			if IsRelaySession() && !stripRedirs && expandAt(remExp, 0).hasAny() {
				return "", false, true, true
			}
			return clean[0], clean[0] != "", false, false
		}
		return "", false, false, false
	}
	stdinU := hasStdinShellSource(clean, prevSep, sawS, hasStdinRedir, stripRedirs)
	return "", false, stdinU, stdinU && !sawClusterO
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

func stepPosixShellOption(rest []string, restExp []tokenExpandInfo, i int, attachedO bool) posixOptStep {
	a, aExp := rest[i], expandAt(restExp, i)
	if strings.HasPrefix(a, "--") {
		next, ok := stepPosixShellLongOption(rest, restExp, i, a, aExp)
		return posixOptStep{next: next, ok: ok, hardFail: !ok}
	}
	if relayHasAnyExp(aExp) {
		return posixOptStep{next: i, hardFail: true}
	}
	hasC, hasS, skipArgs, clusterO := scanPosixShellFlagCluster(a, attachedO)
	end := min(i+skipArgs, len(rest)-1)
	if hasUnquotedArgInRange(restExp, i+1, end) {
		return posixOptStep{next: i, hasC: hasC, hasS: hasS, clusterO: clusterO, hardFail: true}
	}
	if i+skipArgs >= len(rest) {
		return posixOptStep{next: i, hasC: hasC, hasS: hasS, clusterO: clusterO, hardFail: !clusterO}
	}
	return posixOptStep{next: i + skipArgs, hasC: hasC, hasS: hasS, clusterO: clusterO, ok: true}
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
