package check

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

var (
	verbAliasRe = regexp.MustCompile(`\b([a-z][a-z-]*) is an alias of ([a-z][a-z-]*)\b`)
	wordSpanRe  = regexp.MustCompile(`\S+`)
)

func extractHelpFileFlags(data []byte, wholeFile bool, vocab Vocabulary, idx *docFlagIndex) {
	file, err := parser.ParseFile(token.NewFileSet(), "", data, 0)
	if err != nil {
		return
	}
	if wholeFile {
		extractHelpTextAST(file, vocab, idx)
		return
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil && strings.HasSuffix(fn.Name.Name, "Help") && returnsSingleString(fn.Type) {
			for _, s := range collectStringLits(fn.Body) {
				recordScopedText(s, vocab, idx)
			}
		}
	}
}

func extractHelpTextAST(file *ast.File, vocab Vocabulary, idx *docFlagIndex) {
	ast.Inspect(file, func(n ast.Node) bool {
		if verb, comp, ok := matchVerbPageKV(n, vocab); ok {
			recordVerbPageLit(verb, comp, vocab, idx)
			return false
		}
		if unq, ok := stringLitValue(n); ok {
			recordScopedText(unq, vocab, idx)
		}
		return true
	})
}

func matchVerbPageKV(n ast.Node, vocab Vocabulary) (string, *ast.CompositeLit, bool) {
	kv, ok := n.(*ast.KeyValueExpr)
	if !ok {
		return "", nil, false
	}
	verb, ok := stringLitValue(kv.Key)
	if !ok || verb == "help" {
		return "", nil, false
	}
	if _, known := vocab[verb]; !known {
		return "", nil, false
	}
	comp, ok := kv.Value.(*ast.CompositeLit)
	return verb, comp, ok
}

func recordVerbPageLit(verb string, comp *ast.CompositeLit, vocab Vocabulary, idx *docFlagIndex) {
	for _, elt := range comp.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		field, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		text := strings.Join(collectStringLits(kv.Value), "\n")
		switch field.Name {
		case "synopsis":
			recordScopedText(text, vocab, idx)
		case "about":
			recordVerbAbout(verb, text, vocab, idx)
		}
	}
}

func recordVerbAbout(verb, text string, vocab Vocabulary, idx *docFlagIndex) {
	for _, m := range verbAliasRe.FindAllStringSubmatch(text, -1) {
		if _, ok := vocab[m[1]]; ok && m[2] == verb {
			idx.aliases[m[1]] = verb
		}
	}
	if len(vocab[verb].Subverbs) == 0 {
		flags := map[string]bool{}
		collectFlagTokens(text, flags)
		idx.addScope(verb, flags)
		return
	}
	recordScopedText(text, vocab, idx)
}

func collectStringLits(root ast.Node) []string {
	var out []string
	ast.Inspect(root, func(n ast.Node) bool {
		if s, ok := stringLitValue(n); ok {
			out = append(out, s)
		}
		return true
	})
	return out
}

func stringLitValue(n ast.Node) (string, bool) {
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	unq, err := strconv.Unquote(lit.Value)
	return unq, err == nil
}

type fyrCmdSpan struct {
	start     int
	verb, sub string
}

type scopeLineState struct {
	activeVerb, activeSub, headVerb, headSub string
	contSlash, contUsage                     bool
}

func (st *scopeLineState) resetActive() {
	st.activeVerb, st.activeSub, st.contSlash, st.contUsage = "", "", false, false
}

func recordScopedText(text string, vocab Vocabulary, idx *docFlagIndex) {
	var st scopeLineState
	for _, line := range strings.Split(text, "\n") {
		st.processLine(line, vocab, idx)
	}
}

func (st *scopeLineState) processLine(line string, vocab Vocabulary, idx *docFlagIndex) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "#") {
		st.headVerb, st.headSub = "", ""
		if sp := findFyrCommands(trimmed, vocab); len(sp) == 1 {
			st.headVerb, st.headSub = sp[0].verb, sp[0].sub
		}
		st.resetActive()
		return
	}
	if spans := findFyrCommands(line, vocab); len(spans) > 0 {
		recordLineSpans(line, spans, idx)
		last := spans[len(spans)-1]
		st.activeVerb, st.activeSub = last.verb, last.sub
		st.contSlash = strings.HasSuffix(trimmed, `\`)
		st.contUsage = strings.HasPrefix(trimmed, "usage:") || (isIndentedLine(line) && strings.HasPrefix(trimmed, "fyr "))
		return
	}
	st.recordContinuationOrProse(line, trimmed, idx)
}

func (st *scopeLineState) recordContinuationOrProse(line, trimmed string, idx *docFlagIndex) {
	inCont := st.activeVerb != "" && trimmed != "" && (st.contSlash || (st.contUsage && isIndentedLine(line)))
	flags := map[string]bool{}
	collectFlagTokens(line, flags)
	switch {
	case inCont:
		idx.add(st.activeVerb, st.activeSub, flags)
		st.contSlash = strings.HasSuffix(trimmed, `\`)
	case st.headVerb != "":
		st.resetActive()
		idx.add(st.headVerb, st.headSub, flags)
	default:
		st.resetActive()
		for f := range flags {
			idx.any[f], idx.unattached[f] = true, true
		}
	}
}

func recordLineSpans(line string, spans []fyrCmdSpan, idx *docFlagIndex) {
	for i, sp := range spans {
		end := len(line)
		if i+1 < len(spans) {
			end = spans[i+1].start
		}
		flags := map[string]bool{}
		collectFlagTokens(line[sp.start:end], flags)
		idx.add(sp.verb, sp.sub, flags)
	}
}

func isIndentedLine(line string) bool { return len(line) > 0 && (line[0] == ' ' || line[0] == '\t') }

func findFyrCommands(line string, vocab Vocabulary) []fyrCmdSpan {
	idx := wordSpanRe.FindAllStringIndex(line, -1)
	var out []fyrCmdSpan
	for i := 0; i < len(idx); i++ {
		next, ok := matchFyrProg(line, idx, i)
		if !ok {
			continue
		}
		next = skipGlobalFlagWords(line, idx, next)
		if next >= len(idx) {
			continue
		}
		verb := strings.Trim(line[idx[next][0]:idx[next][1]], "`\"'()[]{}.,;:|")
		spec, known := vocab[verb]
		if !known || verb == "help" {
			continue
		}
		out = append(out, fyrCmdSpan{start: idx[i][0], verb: verb, sub: matchSubverbToken(line, idx[next+1:], spec)})
		i = next
	}
	return out
}

func matchFyrProg(line string, idx [][]int, i int) (int, bool) {
	w := strings.TrimLeft(line[idx[i][0]:idx[i][1]], "`\"'([")
	if w == "fyr" || w == "./fyr" || strings.HasSuffix(w, "/bin/fyr") {
		return i + 1, true
	}
	if w == "go" && i+2 < len(idx) && line[idx[i+1][0]:idx[i+1][1]] == "run" &&
		strings.TrimRight(line[idx[i+2][0]:idx[i+2][1]], "`\"'") == "./cmd/fyr" {
		return i + 3, true
	}
	return 0, false
}

func skipGlobalFlagWords(line string, idx [][]int, i int) int {
	for i < len(idx) {
		k, _, hasEq := strings.Cut(strings.Trim(line[idx[i][0]:idx[i][1]], "`\"'[]()"), "=")
		if k != "--home" && k != "--repo" && k != "--dir" && k != "-C" {
			break
		}
		if hasEq {
			i++
		} else {
			i += 2
		}
	}
	return i
}

func matchSubverbToken(line string, rest [][]int, spec VerbSpec) string {
	if len(spec.Subverbs) == 0 {
		return ""
	}
	for _, sp := range rest {
		tok := line[sp[0]:sp[1]]
		if strings.HasPrefix(strings.TrimLeft(tok, "`\"'(["), "-") {
			continue
		}
		if w := strings.Trim(tok, "`\"'()[]{}.,;:|"); spec.Subverbs[w] != nil {
			return w
		}
		return ""
	}
	return ""
}

func returnsSingleString(ft *ast.FuncType) bool {
	if ft == nil || ft.Results == nil || len(ft.Results.List) != 1 {
		return false
	}
	id, ok := ft.Results.List[0].Type.(*ast.Ident)
	return ok && id.Name == "string"
}

func collectFlagTokens(text string, out map[string]bool) {
	for i := 0; i+1 < len(text); i++ {
		if text[i] != '-' || !isFlagBoundaryBefore(text, i) {
			continue
		}
		dashes := 1
		if text[i+1] == '-' {
			dashes = 2
		}
		start := i + dashes
		if start >= len(text) || !isASCIIAlpha(text[start]) {
			continue
		}
		j := start + 1
		for j < len(text) && isFlagTokenChar(text[j]) {
			j++
		}
		name := strings.TrimRight(text[start:j], "-")
		if name != "" && astFlagNameRe.MatchString(name) {
			out[name] = true
		}
		i = j - 1
	}
}

func isFlagBoundaryBefore(text string, i int) bool {
	if i == 0 {
		return true
	}
	switch text[i-1] {
	case ' ', '\t', '\n', '\r', '[', '(', '{', ',', '|', '/', ':', ';':
		return true
	case '*':
		j := i - 1
		for j > 0 && text[j-1] == '*' {
			j--
		}
		return j == 0 || !isFlagTokenChar(text[j-1])
	case '`', '"', '\'':
		return i < 2 || !isFlagTokenChar(text[i-2])
	default:
		return false
	}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isFlagTokenChar(b byte) bool {
	return isASCIIAlpha(b) || (b >= '0' && b <= '9') || b == '-'
}
