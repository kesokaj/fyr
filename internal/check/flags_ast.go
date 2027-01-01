package check

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
)

type flagSite struct {
	file string
	line int
}

type cmdFyrScan struct {
	flags         map[string]flagSite
	hasFlagImport bool
	hasHelpText   bool
}

func (s cmdFyrScan) hasASTFlags() bool {
	return len(s.flags) > 0 || s.hasFlagImport
}

var (
	astFlagNameRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
	globalCheckFlags = map[string]bool{"home": true, "repo": true, "dir": true, "C": true, "help": true, "h": true}
)

// scanCMDFyrFlags AST-scans tracked non-test cmd/fyr/*.go files for FlagSet
// flag declarations (drift-M4, drift-M5b).
func (k *checker) scanCMDFyrFlags() cmdFyrScan {
	sc := cmdFyrScan{flags: map[string]flagSite{}}
	fset := token.NewFileSet()
	for _, p := range k.tracked {
		if path.Dir(p) != "cmd/fyr" || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			continue
		}
		if strings.HasPrefix(path.Base(p), "help_text") {
			sc.hasHelpText = true
		}
		data, err := k.readFile(filepath.FromSlash(p))
		if err != nil {
			continue
		}
		file, err := parser.ParseFile(fset, p, data, 0)
		if err != nil {
			continue
		}
		if extractASTFlags(fset, file, p, sc.flags) {
			sc.hasFlagImport = true
		}
	}
	return sc
}

func extractASTFlags(fset *token.FileSet, file *ast.File, rel string, out map[string]flagSite) bool {
	hasFlag := false
	for _, imp := range file.Imports {
		if unq, err := strconv.Unquote(imp.Path.Value); err == nil && unq == "flag" {
			hasFlag = true
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, ok := flagCallName(call); ok {
			if _, exists := out[name]; !exists {
				out[name] = flagSite{file: rel, line: fset.Position(call.Pos()).Line}
			}
		}
		return true
	})
	return hasFlag
}

func flagCallName(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	argIdx := -1
	switch sel.Sel.Name {
	case "BoolVar", "StringVar", "IntVar", "Int64Var", "UintVar", "Uint64Var", "Float64Var", "DurationVar":
		if len(call.Args) == 4 {
			argIdx = 1
		}
	case "Var":
		if len(call.Args) == 3 {
			argIdx = 1
		}
	case "Bool", "String", "Int", "Int64", "Uint", "Uint64", "Float64", "Duration":
		if len(call.Args) == 3 {
			argIdx = 0
		}
	}
	if argIdx < 0 {
		return "", false
	}
	name, ok := stringLitValue(call.Args[argIdx])
	if !ok || !astFlagNameRe.MatchString(name) {
		return "", false
	}
	return name, true
}

// effectiveVocabulary intersects v with the AST-scanned flags in cmd/fyr/*.go
// when cmd/fyr declares flags (drift-M5b), so a flag deleted in the tree fails
// docsRule even under an unrebuilt installed binary.
func (k *checker) effectiveVocabulary(v Vocabulary, sc cmdFyrScan) Vocabulary {
	if !sc.hasASTFlags() {
		return v
	}
	out := make(Vocabulary, len(v))
	for verb, spec := range v {
		ns := VerbSpec{Flags: filterFlagMap(spec.Flags, sc.flags)}
		if spec.Subverbs != nil {
			ns.Subverbs = make(map[string]map[string]bool, len(spec.Subverbs))
			for sub, flags := range spec.Subverbs {
				ns.Subverbs[sub] = filterFlagMap(flags, sc.flags)
			}
		}
		out[verb] = ns
	}
	return out
}

func filterFlagMap(src map[string]bool, keep map[string]flagSite) map[string]bool {
	out := make(map[string]bool, len(src))
	for f := range src {
		if globalCheckFlags[f] {
			out[f] = true
			continue
		}
		if _, ok := keep[f]; ok {
			out[f] = true
		}
	}
	return out
}

type scopedFlagCandidate struct {
	verb, subverb, flag string
	site                flagSite
}

func (c scopedFlagCandidate) scopeKey() string {
	if c.subverb != "" {
		return c.verb + " " + c.subverb
	}
	return c.verb
}

type docFlagIndex struct {
	scoped     map[string]map[string]bool // "verb" or "verb sub" -> flag set
	any        map[string]bool
	unattached map[string]bool
	aliases    map[string]string
}

func (d *docFlagIndex) addScope(scope string, flags map[string]bool) {
	if len(flags) == 0 || scope == "" {
		return
	}
	dst := d.scoped[scope]
	if dst == nil {
		dst = map[string]bool{}
		d.scoped[scope] = dst
	}
	for f := range flags {
		dst[f] = true
		d.any[f] = true
	}
}

func (d *docFlagIndex) add(verb, sub string, flags map[string]bool) {
	d.addScope(verb, flags)
	if sub != "" {
		d.addScope(verb+" "+sub, flags)
	}
}

func (d *docFlagIndex) applyAliases() {
	for alias, target := range d.aliases {
		d.addScope(alias, d.scoped[target])
		for k, flags := range d.scoped {
			if rest, ok := strings.CutPrefix(k, target+" "); ok {
				d.addScope(alias+" "+rest, flags)
			}
		}
	}
}

func (d *docFlagIndex) isDocumented(c scopedFlagCandidate, owners int) bool {
	if c.verb == "" {
		return d.any[c.flag]
	}
	return d.scoped[c.scopeKey()][c.flag] || (owners == 1 && (d.scoped[c.verb][c.flag] || d.unattached[c.flag]))
}

// undocumentedFlagsRule reports non-global CLI flags in cmd/fyr (from AST scan
// and Vocabulary) that are absent from tracked docs, living records, and CLI
// help text for the verb/subverb that accepts them (drift-M4, F6).
func (k *checker) undocumentedFlagsRule(docsFiles []string, living []brain.Record, effVocab, rawVocab Vocabulary, sc cmdFyrScan) []Finding {
	if !sc.hasASTFlags() && !sc.hasHelpText {
		return nil
	}
	vocab := effVocab
	if !sc.hasASTFlags() {
		vocab = rawVocab
	}
	cands, owners := collectScopedCandidates(vocab, sc)
	if len(cands) == 0 {
		return nil
	}
	idx := k.documentedScopedFlags(docsFiles, living, vocab)
	var out []Finding
	for _, c := range cands {
		if idx.isDocumented(c, owners[c.flag]) {
			continue
		}
		msg := fmt.Sprintf("`--%s`: CLI flag in cmd/fyr is not documented in docs, specs or help_text", c.flag)
		if key := c.scopeKey(); key != "" {
			msg = fmt.Sprintf("`--%s` on `fyr %s`: CLI flag in cmd/fyr is not documented in docs, specs or help_text", c.flag, key)
		}
		out = append(out, Finding{Where: c.site.file, Line: c.site.line, Rule: "flag-undoc", Text: msg})
	}
	return out
}

func collectScopedCandidates(vocab Vocabulary, sc cmdFyrScan) ([]scopedFlagCandidate, map[string]int) {
	var cands []scopedFlagCandidate
	owners := map[string]int{}
	add := func(verb, sub, name string) {
		if globalCheckFlags[name] {
			return
		}
		site, ok := sc.flags[name]
		if !ok {
			site = flagSite{file: "cmd/fyr"}
		}
		cands = append(cands, scopedFlagCandidate{verb: verb, subverb: sub, flag: name, site: site})
		owners[name]++
	}
	for verb, spec := range vocab {
		if verb != "help" {
			addVerbCandidates(verb, spec, add)
		}
	}
	for name, s := range sc.flags {
		if !globalCheckFlags[name] && owners[name] == 0 {
			cands = append(cands, scopedFlagCandidate{flag: name, site: s})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.scopeKey() != b.scopeKey() {
			return a.scopeKey() < b.scopeKey()
		}
		return a.flag < b.flag
	})
	return cands, owners
}

func addVerbCandidates(verb string, spec VerbSpec, add func(verb, sub, name string)) {
	if len(spec.Subverbs) == 0 {
		for f := range spec.Flags {
			add(verb, "", f)
		}
		return
	}
	covered := map[string]bool{}
	for sub, flags := range spec.Subverbs {
		for f := range flags {
			covered[f] = true
			add(verb, sub, f)
		}
	}
	for f := range spec.Flags {
		if !covered[f] {
			add(verb, "", f)
		}
	}
}

func (k *checker) documentedScopedFlags(docsFiles []string, living []brain.Record, vocab Vocabulary) *docFlagIndex {
	idx := &docFlagIndex{scoped: map[string]map[string]bool{}, any: map[string]bool{}, unattached: map[string]bool{}, aliases: map[string]string{}}
	for _, p := range docsFiles {
		if !notInRuleA[p] {
			if data, err := k.readFile(filepath.FromSlash(p)); err == nil {
				recordScopedText(string(data), vocab, idx)
			}
		}
	}
	for _, r := range living {
		recordScopedText(r.Body, vocab, idx)
	}
	for _, p := range k.tracked {
		if path.Dir(p) == "cmd/fyr" && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			if data, err := k.readFile(filepath.FromSlash(p)); err == nil {
				extractHelpFileFlags(data, strings.HasPrefix(path.Base(p), "help_text"), vocab, idx)
			}
		}
	}
	idx.applyAliases()
	return idx
}
