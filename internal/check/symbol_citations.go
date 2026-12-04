package check

import (
	"bytes"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kesokaj/fyr/internal/symgraph"
)

const symbolLineTolerance = 2

type symbolExtractFunc func(filePath, text string) ([]symgraph.SymbolRow, []symgraph.SymRefRow)

type cachedSymbols struct {
	syms []symgraph.SymbolRow
	ok   bool
}

var (
	symRecvMethodRe = regexp.MustCompile(`^\(\*?([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]]+\])?\)\.([A-Za-z_][A-Za-z0-9_]*)$`)
	symDotMethodRe  = regexp.MustCompile(`^([A-Za-z_$][A-Za-z0-9_$]*)(?:\[[^\]]+\])?\.([A-Za-z_$][A-Za-z0-9_$]*)$`)
	symBareIdentRe  = regexp.MustCompile(`^([A-Za-z_$][A-Za-z0-9_$]*)$`)

	proseParenWords = map[string]bool{
		"default": true, "defaults": true, "optional": true, "required": true,
		"recommended": true, "deprecated": true, "legacy": true, "example": true,
		"examples": true, "readonly": true, "experimental": true, "advisory": true,
		"draft": true, "todo": true, "TODO": true, "wip": true, "WIP": true,
		"tbd": true, "TBD": true, "fixme": true, "FIXME": true,
		"see": true, "etc": true, "none": true, "all": true, "any": true,
		"both": true, "only": true, "always": true, "never": true,
		"yes": true, "no": true, "true": true, "false": true,
		"nil": true, "null": true, "undefined": true, "nullable": true,
		"immutable": true, "mutable": true, "internal": true, "external": true,
		"public": true, "private": true, "static": true, "inline": true,
		"strict": true, "lenient": true, "pending": true, "planned": true,
		"deferred": true, "manual": true, "auto": true,
	}
)

// splitSymbolCitation splits an inline code span of the form
// "path:line (Symbol)" or "path:start-end (Symbol)" into its path:line token
// and raw symbol text. Non-symbol prose parentheticals (such as "(default)",
// "(optional)", "(see ADR-542)", or "(read-only)") keep the path:line token
// for path and line-bound checks while returning an empty symbol so symbol
// verification is skipped.
func splitSymbolCitation(tok string) (string, string) {
	idx := strings.IndexByte(tok, ' ')
	if idx <= 0 {
		return tok, ""
	}
	left := tok[:idx]
	right := strings.TrimSpace(tok[idx+1:])
	if !lineSuffixRe.MatchString(left) || !isSingleParenGroup(right) {
		return tok, ""
	}
	raw := strings.TrimSpace(right[1 : len(right)-1])
	if _, _, ok := parseCitationSymbol(raw); !ok {
		return left, ""
	}
	return left, raw
}

func isSingleParenGroup(s string) bool {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth < 0 || (depth == 0 && i < len(s)-1) {
			return false
		}
	}
	return depth == 0
}

// parseCitationSymbol parses Name, Recv.Name, (*Recv).Name, or (Recv).Name
// from a citation parenthetical, returning false for prose parentheticals.
func parseCitationSymbol(raw string) (recv, name string, ok bool) {
	if raw == "" {
		return "", "", false
	}
	if m := symRecvMethodRe.FindStringSubmatch(raw); m != nil {
		return m[1], m[2], true
	}
	if m := symDotMethodRe.FindStringSubmatch(raw); m != nil {
		return m[1], m[2], true
	}
	if m := symBareIdentRe.FindStringSubmatch(raw); m != nil && !proseParenWords[m[1]] {
		return "", m[1], true
	}
	return "", "", false
}

// checkSymbolCitation verifies a path:line (Symbol) or path:start-end (Symbol)
// citation against symgraph.ExtractSymbolsAndRefs within ±2 lines of the
// symbol's extracted [StartLine, EndLine] span.
func (k *checker) checkSymbolCitation(c candidate, preloaded []byte) (Finding, bool) {
	if !symgraph.IsCodePath(c.p) || !hasSymbolExtractor(c.p) || symgraph.IsExcludedASTPath(c.p) {
		return Finding{}, false
	}
	recv, name, ok := parseCitationSymbol(c.sym)
	if !ok {
		return Finding{}, false
	}
	syms, ok := k.citationSymbols(c.p, preloaded)
	if !ok {
		return Finding{}, false
	}
	citeStart, citeEnd := c.n, c.m
	if citeEnd == 0 {
		citeEnd = citeStart
	}
	matched, closest := matchCitationSymbol(syms, recv, name, citeStart, citeEnd)
	if matched {
		return Finding{}, false
	}
	if closest == nil {
		return Finding{c.where, c.line, "line", fmt.Sprintf("`%s`: symbol %s not found in %s", c.token, c.sym, c.p)}, true
	}
	return Finding{c.where, c.line, "line", fmt.Sprintf("`%s`: symbol %s in %s is at %s (outside ±%d lines)", c.token, c.sym, c.p, formatSymbolSpan(*closest), symbolLineTolerance)}, true
}

func (k *checker) citationSymbols(relPath string, preloaded []byte) ([]symgraph.SymbolRow, bool) {
	key := path.Clean(relPath)
	if entry, ok := k.symbols[key]; ok {
		return entry.syms, entry.ok
	}
	if k.symbols == nil {
		k.symbols = map[string]cachedSymbols{}
	}
	data, ok := k.loadCitationBytes(key, preloaded)
	if !ok {
		k.symbols[key] = cachedSymbols{ok: false}
		return nil, false
	}
	text := string(data)
	extract := k.extractSymbols
	if extract == nil {
		extract = symgraph.ExtractSymbolsAndRefs
	}
	syms, _ := extract(key, text)
	if len(syms) == 0 && isGeneratedGoHeader(key, text) {
		k.symbols[key] = cachedSymbols{ok: false}
		return nil, false
	}
	k.symbols[key] = cachedSymbols{syms: syms, ok: true}
	return syms, true
}

func (k *checker) loadCitationBytes(key string, preloaded []byte) ([]byte, bool) {
	data := preloaded
	if data == nil {
		var err error
		data, err = k.readFileBounded(filepath.FromSlash(key), symgraph.MaxFileBytes)
		if err != nil {
			return nil, false
		}
	}
	if int64(len(data)) > symgraph.MaxFileBytes || bytes.Contains(data[:min(len(data), 8<<10)], []byte{0}) {
		return nil, false
	}
	return data, true
}

func (k *checker) readFileBounded(name string, limit int64) ([]byte, error) {
	fi, err := k.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, fmt.Errorf("%s: not a regular file of at most %d bytes", name, limit)
	}
	f, err := k.openRegular(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fstat.Mode().IsRegular() || fstat.Size() > limit {
		return nil, fmt.Errorf("%s: not a regular file of at most %d bytes", name, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: exceeds %d bytes", name, limit)
	}
	return data, nil
}

func hasSymbolExtractor(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".py", ".sh":
		return true
	}
	return false
}

func isGeneratedGoHeader(p, text string) bool {
	if !strings.EqualFold(path.Ext(p), ".go") {
		return false
	}
	for i, line := range symgraph.SplitLines(text) {
		if i > 40 {
			return false
		}
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "package ") {
			return false
		}
		if strings.HasPrefix(trim, "// Code generated ") && strings.HasSuffix(trim, " DO NOT EDIT.") {
			return true
		}
	}
	return false
}

func matchCitationSymbol(syms []symgraph.SymbolRow, recv, name string, citeStart, citeEnd int) (bool, *symgraph.SymbolRow) {
	var closest *symgraph.SymbolRow
	bestDist := -1
	for i := range syms {
		sy := syms[i]
		if !citationSymbolMatches(sy, recv, name) {
			continue
		}
		if citationSpanWithinTolerance(citeStart, citeEnd, sy) {
			return true, nil
		}
		dist := citationSpanDistance(citeStart, citeEnd, sy)
		if bestDist < 0 || dist < bestDist {
			bestDist = dist
			copySy := sy
			closest = &copySy
		}
	}
	return false, closest
}

func citationSymbolMatches(sy symgraph.SymbolRow, recv, name string) bool {
	if sy.Name != name {
		return false
	}
	if recv != "" {
		return sy.Recv == recv
	}
	return true
}

func citationSpanWithinTolerance(citeStart, citeEnd int, sy symgraph.SymbolRow) bool {
	if sy.StartLine < 1 {
		return false
	}
	end := max(sy.EndLine, sy.StartLine)
	return citeStart >= sy.StartLine-symbolLineTolerance && citeEnd <= end+symbolLineTolerance
}

func citationSpanDistance(citeStart, citeEnd int, sy symgraph.SymbolRow) int {
	end := max(sy.EndLine, sy.StartLine)
	d := 0
	if citeStart < sy.StartLine {
		d += sy.StartLine - citeStart
	}
	if citeEnd > end {
		d += citeEnd - end
	}
	return d
}

func formatSymbolSpan(sy symgraph.SymbolRow) string {
	end := max(sy.EndLine, sy.StartLine)
	if end == sy.StartLine {
		return fmt.Sprintf("line %d", sy.StartLine)
	}
	return fmt.Sprintf("lines %d-%d", sy.StartLine, end)
}
