package symgraph

import (
	"bytes"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

const (
	// HookMinIdentLen is the minimum identifier length for hook symbol matching.
	HookMinIdentLen = 6
	// MaxFileBytes is the largest file read into the index or go.mod scanner.
	MaxFileBytes = 1 << 20
	// DefaultContractDigestBytes caps rendered spec_contracts blocks in slices.
	DefaultContractDigestBytes = 600
	// DefaultHiddenCouplingMinCount is the default minimum co-activity count for hidden coupling.
	DefaultHiddenCouplingMinCount = 3

	binarySniffBytes = 8192
	multInPrompt     = 10.0
	multLongIdent    = 10.0
	multUnexported   = 0.1
	multManyFiles    = 0.1
	multActiveFile   = 50.0
	pprIterations    = 20
	pprDamping       = 0.85
)

// LinkedRecord is a BUG-NNN or ADR-NNN record linked to a file or symbol.
type LinkedRecord struct {
	ID     string
	Status string
	Title  string
}

// StructuralSignals holds strictly numeric, shape-only structural and behavioral health metrics.
type StructuralSignals struct {
	HiddenCouplingPairs     int     `json:"hiddenCouplingPairs"`
	HiddenCouplingEditPairs int     `json:"hiddenCouplingEditPairs"`
	HiddenCouplingReadPairs int     `json:"hiddenCouplingReadPairs"`
	HiddenCouplingRate      float64 `json:"hiddenCouplingRate"`
	GodNodeClampHits        int     `json:"godNodeClampHits"`
	GodNodeRepeatReads      int     `json:"godNodeRepeatReads"`
	GodNodeChurnRate        float64 `json:"godNodeChurnRate"`
	ProdPkgCycles           int     `json:"prodPkgCycles"`
	HubConcentration        float64 `json:"hubConcentration"`
	LargeFilesOver350       int     `json:"largeFilesOver350"`
	TotalCodeFiles          int     `json:"totalCodeFiles"`
	TotalProdPkgs           int     `json:"totalProdPkgs"`
}

// HiddenCouplingHint is a project-local redacted co-activity pair lacking any AST edge.
type HiddenCouplingHint struct {
	FileA string `json:"fileA"`
	FileB string `json:"fileB"`
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// FileChurnStat tracks read clamp and repeat-read counts for one file.
type FileChurnStat struct {
	ClampHits   int
	RepeatReads int
}

// FTSChunkHit is one FTS5 fallback chunk result passed from internal/search.
type FTSChunkHit struct {
	Path    string
	Line    int
	Heading string
	Body    string
}

// SliceOptions carries query and callback options for slice and graph query helpers.
type SliceOptions struct {
	Slice            string
	Hops             int
	Budget           int
	Session          string
	Path             string
	To               string
	Affected         string
	IncludeDocs      bool
	Hook             string
	ActiveFiles      map[string]bool
	BrainRefs        func(target string) []LinkedRecord
	FormatSpecDigest func(paths []string, maxBytes int) string
}

// Scope holds the SQLite handle, workspace projects, and host callbacks from internal/search.
type Scope struct {
	DB                  *sql.DB
	Projects            []string
	ActiveFiles         func(sessionID string, extra map[string]bool) map[string]bool
	LinkedRecords       func(paths map[string]bool, brainRefs func(string) []LinkedRecord) []LinkedRecord
	CoChangeHints       func(paths map[string]bool) []string
	FTSFallbackChunks   func(words []string, lowPrompt string) []FTSChunkHit
	ExtractFTSWords     func(prompt string) []string
	LineText            func(oid string, line int) string
	ComputeSignals      func(db *sql.DB, root string, prodGraph *Graph) StructuralSignals
	QueryFileChurnStats func(db *sql.DB, root string) (map[string]FileChurnStat, int)
	QueryHiddenCoupling func(db *sql.DB, root string, minCount int, astLinked map[[2]string]bool) []HiddenCouplingHint
}

// FTSFallbackStopwords lists common prose words skipped by bounded symbol queries and FTS fallback.
var FTSFallbackStopwords = map[string]bool{
	"about": true, "added": true, "adding": true, "after": true, "again": true, "also": true, "always": true,
	"another": true, "based": true, "bash": true, "before": true, "being": true, "below": true, "better": true,
	"between": true, "both": true, "broken": true, "build": true, "call": true, "change": true, "changes": true,
	"check": true, "checks": true, "clean": true, "cleanup": true, "code": true, "could": true, "count": true,
	"create": true, "current": true, "data": true, "debug": true, "delete": true, "docs": true, "does": true,
	"doing": true, "done": true, "each": true, "else": true, "enough": true, "ensure": true, "error": true,
	"errors": true, "even": true, "every": true, "example": true, "existing": true, "explain": true,
	"failed": true, "failing": true, "fails": true, "file": true, "files": true, "find": true, "first": true,
	"flag": true, "from": true, "func": true, "further": true, "give": true, "good": true, "great": true,
	"hash": true, "have": true, "having": true, "help": true, "here": true, "hook": true, "however": true,
	"implement": true, "improve": true, "improved": true, "improving": true, "inspect": true, "into": true,
	"investigate": true, "issue": true, "item": true, "json": true, "just": true, "keep": true, "know": true,
	"like": true, "line": true, "lines": true, "list": true, "load": true, "loading": true, "lock": true,
	"look": true, "looking": true, "make": true, "making": true, "many": true, "mode": true, "modify": true,
	"more": true, "most": true, "much": true, "must": true, "name": true, "need": true, "never": true,
	"next": true, "note": true, "notes": true, "often": true, "only": true, "open": true, "other": true,
	"over": true, "part": true, "path": true, "plan": true, "please": true, "problem": true, "question": true,
	"read": true, "refactor": true, "remove": true, "rename": true, "return": true, "returns": true,
	"review": true, "rule": true, "same": true, "save": true, "section": true, "seed": true, "send": true,
	"several": true, "should": true, "show": true, "since": true, "size": true, "skill": true, "skills": true,
	"some": true, "something": true, "span": true, "spec": true, "still": true, "such": true, "sure": true,
	"sync": true, "take": true, "tell": true, "term": true, "test": true, "text": true, "than": true,
	"that": true, "their": true, "them": true, "then": true, "there": true, "these": true, "they": true,
	"thing": true, "think": true, "this": true, "those": true, "through": true, "time": true, "trace": true,
	"type": true, "under": true, "until": true, "update": true, "upon": true, "used": true, "user": true,
	"using": true, "value": true, "values": true, "verify": true, "very": true, "want": true, "wants": true,
	"well": true, "were": true, "what": true, "when": true, "where": true, "whether": true, "which": true,
	"while": true, "with": true, "without": true, "word": true, "work": true, "working": true, "works": true,
	"would": true, "write": true, "your": true,
}

func isQueryStopword(term string, termCount int, allowBypass bool) bool {
	if !FTSFallbackStopwords[strings.ToLower(term)] {
		return false
	}
	if !allowBypass {
		return true
	}
	if termCount == 1 && isSingleIdentTerm(term) {
		return false
	}
	return !hasUpperRune(term)
}

func isSingleIdentTerm(s string) bool {
	if len(s) < 2 {
		return false
	}
	for _, r := range s {
		if !isSymWordRune(r) && r != '.' {
			return false
		}
	}
	return true
}

func hasUpperRune(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// SortedMapKeys returns the true keys of m in sorted order.
func SortedMapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// RoundSignal4 rounds v to 4 decimal places.
func RoundSignal4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// TruncateBytesUTF8 trims s to at most maxB bytes on a valid UTF-8 rune boundary.
func TruncateBytesUTF8(s string, maxB int) string {
	if maxB <= 0 {
		return ""
	}
	s = strings.TrimSpace(s)
	if len(s) <= maxB {
		return s
	}
	i := maxB
	for i > 0 && (s[i]&0xc0) == 0x80 {
		i--
	}
	return strings.TrimSpace(s[:i])
}

// TableHasColumn reports whether table in db defines col.
func TableHasColumn(db *sql.DB, table, col string) (bool, error) {
	if !isStrictSQLIdent(table) {
		return false, fmt.Errorf("symgraph: invalid SQL table identifier %q", table)
	}
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, rows.Err()
}

func isStrictSQLIdent(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if (i == 0 && !isAlpha) || (!isAlpha && !isDigit) {
			return false
		}
	}
	return true
}

// ReadIndexable reads a bounded regular non-binary file from fsRoot.
func ReadIndexable(fsRoot *os.Root, rel string) (string, bool) {
	data, ok := readBoundedRegular(fsRoot, rel)
	if !ok {
		return "", false
	}
	sniff := data
	if len(sniff) > binarySniffBytes {
		sniff = sniff[:binarySniffBytes]
	}
	if bytes.IndexByte(sniff, 0) >= 0 {
		return "", false
	}
	return string(data), true
}

// Rank scores every symbol in g with Personalized PageRank biased toward query and activeFiles.
func (g *Graph) Rank(query string, activeFiles map[string]bool) []RankedSymbol {
	return g.rankWithFTSSeeds(query, activeFiles, nil, false)
}

func (g *Graph) rankWithFTSSeeds(query string, activeFiles map[string]bool, ftsSeeds map[int]float64, allowStopwordBypass bool) []RankedSymbol {
	if len(g.Syms) == 0 {
		return nil
	}
	quals, remTerms := splitQualifiedQueryTokens(query)
	terms := remTerms
	if len(quals) == 0 {
		terms = ParseQueryTerms(query)
	}
	mul, matched := g.computeMultipliers(quals, terms, activeFiles, ftsSeeds, allowStopwordBypass)
	pers := g.buildPersonalization(mul, matched, activeFiles)
	scores := g.runPowerMethod(mul, pers, len(quals) > 0 || len(terms) > 0 || len(activeFiles) > 0 || len(ftsSeeds) > 0)
	for i := range g.Syms {
		g.Syms[i].Score = scores[i]
	}
	out := make([]RankedSymbol, len(g.Syms))
	copy(out, g.Syms)
	sort.Slice(out, func(i, j int) bool {
		if math.Abs(out[i].Score-out[j].Score) > 1e-12 {
			return out[i].Score > out[j].Score
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].StartLine < out[j].StartLine
	})
	return out
}

func (g *Graph) computeMultipliers(quals []qualifiedSymQuery, terms []string, activeFiles map[string]bool, ftsSeeds map[int]float64, allowStopwordBypass bool) ([]float64, []bool) {
	mul, matched := make([]float64, len(g.Syms)), make([]bool, len(g.Syms))
	for i, s := range g.Syms {
		mul[i], matched[i] = g.symbolMultiplier(s, quals, terms, activeFiles, ftsSeeds[i], allowStopwordBypass)
	}
	return mul, matched
}

func (g *Graph) symbolMultiplier(s RankedSymbol, quals []qualifiedSymQuery, terms []string, activeFiles map[string]bool, ftsBoost float64, allowStopwordBypass bool) (float64, bool) {
	m := 1.0
	matched := matchesQualifiedQueries(s, quals) || matchesPromptTermsOpts(s, terms, allowStopwordBypass) || ftsBoost > 0
	if matched {
		m *= multInPrompt
	}
	if ftsBoost > 0 {
		m *= ftsBoost
	}
	if len(s.Name) >= 8 {
		m *= multLongIdent
	}
	if !s.Exported {
		m *= multUnexported
	}
	if g.defFile[s.Name] > 5 {
		m *= multManyFiles
	}
	if activeFiles[s.Path] {
		m *= multActiveFile
	}
	if !matched && strings.HasSuffix(s.Path, "_test.go") {
		m *= multUnexported
	}
	return m, matched
}

func matchesQualifiedQueries(s RankedSymbol, quals []qualifiedSymQuery) bool {
	for _, q := range quals {
		if s.MatchesQualified(q.pkgHint, q.recvHint, q.bareName) > 0 {
			return true
		}
	}
	return false
}

func (g *Graph) buildPersonalization(mul []float64, matched []bool, activeFiles map[string]bool) []float64 {
	pers, hasSeed, sum := make([]float64, len(g.Syms)), false, 0.0
	for i, s := range g.Syms {
		if matched[i] || activeFiles[s.Path] {
			hasSeed = true
			break
		}
	}
	for i, s := range g.Syms {
		w := mul[i] / math.Sqrt(float64(max(1, s.InRefs)))
		if hasSeed {
			if matched[i] || activeFiles[s.Path] {
				w = mul[i]
			} else {
				w *= 1e-3
			}
		}
		pers[i] = w
		sum += w
	}
	if sum > 0 {
		for i := range pers {
			pers[i] /= sum
		}
	}
	return pers
}

func (g *Graph) runPowerMethod(mul, pers []float64, personalized bool) []float64 {
	n := len(g.Syms)
	scores, next, nodeW := make([]float64, n), make([]float64, n), make([]float64, n)
	for i, s := range g.Syms {
		nodeW[i] = mul[i] / math.Sqrt(float64(max(1, s.InRefs)))
	}
	copy(scores, pers)
	revFactor := 0.0
	if personalized {
		revFactor = 0.35
	}
	for iter := 0; iter < pprIterations; iter++ {
		for i := range next {
			next[i] = (1.0 - pprDamping) * pers[i]
		}
		for u := 0; u < n; u++ {
			g.stepNodePower(u, mul[u], nodeW, scores[u], revFactor, next)
		}
		copy(scores, next)
	}
	return scores
}

func (g *Graph) stepNodePower(u int, selfW float64, nodeW []float64, scoreU, revFactor float64, next []float64) {
	denom := selfW
	for _, e := range g.Out[u] {
		denom += e.Weight * nodeW[e.ToIdx]
	}
	for _, e := range g.In[u] {
		if e.FromIdx >= 0 && revFactor > 0 {
			denom += revFactor * e.Weight * nodeW[e.FromIdx]
		}
	}
	if denom <= 0 {
		return
	}
	mass := pprDamping * scoreU / denom
	next[u] += mass * selfW
	for _, e := range g.Out[u] {
		next[e.ToIdx] += mass * e.Weight * nodeW[e.ToIdx]
	}
	for _, e := range g.In[u] {
		if e.FromIdx >= 0 && revFactor > 0 {
			next[e.FromIdx] += mass * revFactor * e.Weight * nodeW[e.FromIdx]
		}
	}
}

// ParseQueryTerms splits query into deduplicated symbol/path search terms.
func ParseQueryTerms(query string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(query, func(r rune) bool {
		return !isSymWordRune(r) && r != '.' && r != '/' && r != '-'
	}) {
		if f = strings.Trim(f, "./-"); f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

func isSymWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// MatchesPromptTerms reports whether symbol s matches any query term by path, name, qualname, or base stem.
func MatchesPromptTerms(s RankedSymbol, terms []string) bool {
	return matchesPromptTermsOpts(s, terms, false)
}

func matchesPromptTermsOpts(s RankedSymbol, terms []string, allowStopwordBypass bool) bool {
	if len(terms) == 0 {
		return false
	}
	nameLow, qualLow, pathLow := strings.ToLower(s.Name), strings.ToLower(s.QualName()), strings.ToLower(s.Path)
	baseLow := strings.ToLower(strings.TrimSuffix(filepath.Base(s.Path), filepath.Ext(s.Path)))
	shortShellSym := strings.HasSuffix(pathLow, ".sh") && len(nameLow) < HookMinIdentLen
	for _, t := range terms {
		if matchSinglePromptTerm(t, len(terms), allowStopwordBypass, nameLow, qualLow, pathLow, baseLow, shortShellSym) {
			return true
		}
	}
	return false
}

func matchSinglePromptTerm(term string, termCount int, allowStopwordBypass bool, nameLow, qualLow, pathLow, baseLow string, shortShellSym bool) bool {
	tl := strings.ToLower(term)
	if pathLow == tl || (strings.HasSuffix(tl, ".sh") && filepath.Base(pathLow) == filepath.Base(tl)) {
		return true
	}
	if shortShellSym || isQueryStopword(term, termCount, allowStopwordBypass) {
		return false
	}
	if nameLow == tl || qualLow == tl || baseLow == tl {
		return true
	}
	return len(tl) >= 4 && (strings.Contains(nameLow, tl) || strings.Contains(qualLow, tl))
}

// CollectUndirectedASTFilePairs returns undirected file pairs connected by symbol or import edges.
func (g *Graph) CollectUndirectedASTFilePairs() map[[2]string]bool {
	pairs := map[[2]string]bool{}
	for i, s := range g.Syms {
		for _, e := range g.Out[i] {
			addUndirectedFilePair(pairs, s.Path, g.Syms[e.ToIdx].Path)
		}
	}
	for _, ie := range g.ImportEdges {
		addImportEdgeFilePairs(pairs, g.Files, ie)
	}
	return pairs
}

func addUndirectedFilePair(pairs map[[2]string]bool, a, b string) {
	if a == "" || b == "" || a == b {
		return
	}
	if a > b {
		a, b = b, a
	}
	pairs[[2]string{a, b}] = true
}

func addImportEdgeFilePairs(pairs map[[2]string]bool, files []FileMeta, ie ResolvedImportEdge) {
	if ie.ToPath != "" {
		addUndirectedFilePair(pairs, ie.FromPath, ie.ToPath)
		return
	}
	for _, f := range files {
		if f.Pkg == ie.ToPkg {
			addUndirectedFilePair(pairs, ie.FromPath, f.Path)
		}
	}
}
