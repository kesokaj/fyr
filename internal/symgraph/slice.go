package symgraph

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

const (
	DefaultSliceHops   = 2
	DefaultSliceBudget = 2000
)

// Hop1Cand is one 1-hop neighbor candidate in a context slice.
type Hop1Cand struct {
	Idx        int
	CallLine   int
	CallPath   string
	Confidence string
}

// SliceTiers partitions selected symbol indices into 0/1/2-hop tiers.
type SliceTiers struct {
	Hop0 []int
	Hop1 []Hop1Cand
	Hop2 []int
}

// BuildContextSlice emits a tiered 0/1/2-hop context capsule within o.Budget tokens (chars / 4).
func (sc *Scope) BuildContextSlice(o SliceOptions, out io.Writer) error {
	if o.Hops <= 0 {
		o.Hops = DefaultSliceHops
	}
	if o.Budget <= 0 {
		o.Budget = DefaultSliceBudget
	}
	active := sc.activeFiles(o.Session, o.ActiveFiles)
	var (
		g        *Graph
		ftsSeeds map[int]float64
		err      error
	)
	allowBypass := o.Hook == ""
	if (strings.TrimSpace(o.Slice) != "" || len(active) > 0) && o.Hops <= 2 {
		g, ftsSeeds, err = sc.loadBoundedSymGraphWithSeedsCtx(context.Background(), o.Slice, active, o.IncludeDocs, o.Hops, allowBypass)
	} else {
		g, err = sc.LoadSymGraphOpts(o.IncludeDocs)
	}
	if err != nil {
		return err
	}
	if len(g.Syms) == 0 {
		return nil
	}
	ranked := g.rankWithFTSSeeds(o.Slice, active, ftsSeeds, allowBypass)
	tiers := g.selectSliceTiers(o.Slice, ranked, o.Hops, ftsSeeds, allowBypass, allowBypass)
	if o.Hook != "" && len(tiers.Hop0) == 0 {
		return nil
	}
	maxBytes := max(200, o.Budget*4)
	content := sc.renderSliceCapsule(o, g, tiers, maxBytes)
	_, err = io.WriteString(out, content)
	return err
}

// SelectSliceTiers selects hop-0, hop-1, and hop-2 symbol indices.
func (g *Graph) SelectSliceTiers(query string, ranked []RankedSymbol, maxHops int) SliceTiers {
	return g.selectSliceTiers(query, ranked, maxHops, nil, true, false)
}

func (g *Graph) selectSliceTiers(query string, ranked []RankedSymbol, maxHops int, ftsSeeds map[int]float64, allowFallback, allowStopwordBypass bool) SliceTiers {
	qualQueries, remTerms := splitQualifiedQueryTokens(query)
	hop := map[int]int{}
	var t SliceTiers
	appendHop0Indices(&t, hop, selectQualifiedHop0(ranked, qualQueries))
	if len(t.Hop0) < 5 && (len(qualQueries) == 0 || len(remTerms) > 0) {
		terms := remTerms
		if len(qualQueries) == 0 {
			terms = ParseQueryTerms(query)
		}
		appendHop0Indices(&t, hop, selectPromptHop0(ranked, hop, terms, ftsSeeds, allowStopwordBypass, 5-len(t.Hop0)))
	}
	if len(t.Hop0) == 0 && allowFallback && len(qualQueries) == 0 {
		for i := 0; i < min(3, len(ranked)); i++ {
			hop[ranked[i].Idx] = 0
			t.Hop0 = append(t.Hop0, ranked[i].Idx)
		}
	}
	if len(t.Hop0) == 0 {
		return t
	}
	if maxHops >= 1 {
		t.Hop1 = g.collectHop1(t.Hop0, hop)
	}
	if maxHops >= 2 {
		t.Hop2 = g.collectHop2(t.Hop1, hop)
	}
	return t
}

func appendHop0Indices(t *SliceTiers, hop map[int]int, idxs []int) {
	for _, idx := range idxs {
		if len(t.Hop0) >= 5 {
			return
		}
		hop[idx] = 0
		t.Hop0 = append(t.Hop0, idx)
	}
}

func selectPromptHop0(ranked []RankedSymbol, hop map[int]int, terms []string, ftsSeeds map[int]float64, allowStopwordBypass bool, limit int) []int {
	var out []int
	for _, s := range ranked {
		if len(out) >= limit {
			break
		}
		if _, seen := hop[s.Idx]; seen {
			continue
		}
		if matchesPromptTermsOpts(s, terms, allowStopwordBypass) || ftsSeeds[s.Idx] > 0 {
			out = append(out, s.Idx)
		}
	}
	return out
}

func (g *Graph) collectHop1(hop0 []int, hop map[int]int) []Hop1Cand {
	var out []Hop1Cand
	for _, u := range hop0 {
		for _, e := range g.Out[u] {
			if _, seen := hop[e.ToIdx]; !seen {
				hop[e.ToIdx] = 1
				out = append(out, Hop1Cand{Idx: e.ToIdx, CallLine: e.Line, CallPath: e.FromPath, Confidence: e.Confidence})
			}
		}
		for _, e := range g.In[u] {
			if e.FromIdx >= 0 {
				if _, seen := hop[e.FromIdx]; !seen {
					hop[e.FromIdx] = 1
					out = append(out, Hop1Cand{Idx: e.FromIdx, CallLine: e.Line, CallPath: e.FromPath, Confidence: e.Confidence})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return g.Syms[out[i].Idx].Score > g.Syms[out[j].Idx].Score
	})
	return out
}

func (g *Graph) collectHop2(hop1 []Hop1Cand, hop map[int]int) []int {
	var out []int
	for _, c := range hop1 {
		for _, e := range g.Out[c.Idx] {
			if _, seen := hop[e.ToIdx]; !seen {
				hop[e.ToIdx] = 2
				out = append(out, e.ToIdx)
			}
		}
		for _, e := range g.In[c.Idx] {
			if e.FromIdx >= 0 {
				if _, seen := hop[e.FromIdx]; !seen {
					hop[e.FromIdx] = 2
					out = append(out, e.FromIdx)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return g.Syms[out[i]].Score > g.Syms[out[j]].Score
	})
	return out
}

// BuildFileSkeleton writes the symbol line-range skeleton for targetPath.
func (sc *Scope) BuildFileSkeleton(targetPath string, out io.Writer) error {
	rel := sc.NormalizePath(targetPath)
	inSQL, projArgs := projectsInClause(sc.Projects)
	q := `SELECT f.path, sy.start_line, sy.end_line, sy.sig
		FROM symbols sy JOIN files f ON f.oid = sy.oid
		WHERE f.project IN ` + inSQL + ` AND (f.path = ? OR f.path LIKE ? ESCAPE '\')
		ORDER BY CASE WHEN f.path = ? THEN 0 ELSE 1 END, f.path, sy.start_line, sy.end_line`
	args := append(projArgs, rel, "%/"+escapeSQLLike(rel), rel)
	rows, err := sc.DB.Query(q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	chosenPath := ""
	count := 0
	for rows.Next() {
		var p, sig string
		var start, end int
		if err := rows.Scan(&p, &start, &end, &sig); err != nil {
			return err
		}
		if chosenPath == "" {
			chosenPath = p
			fmt.Fprintf(out, "# %s\n", sanitizeSymbolText(p, false))
		}
		if p != chosenPath {
			break
		}
		fmt.Fprintf(out, "%d-%d  %s\n", start, end, sanitizeSymbolText(sig, false))
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("search: no indexed symbols for %s", sanitizeSymbolText(targetPath, false))
	}
	return nil
}

const symbolBodyTruncNotice = "... (truncated at budget)\n"

// BuildSymbolBody writes 1-based numbered lines for symbols in targetPath matching
// any entry in nameFilters (empty = exported/top-level declarations) within budget tokens (chars/4).
func (sc *Scope) BuildSymbolBody(targetPath string, nameFilters []string, budget int, out io.Writer) error {
	if budget <= 0 {
		budget = DefaultSliceBudget
	}
	filters := cleanSymbolFilters(nameFilters)
	chosenPath, syms, err := sc.queryFileSymbols(targetPath)
	if err != nil {
		return err
	}
	if len(syms) == 0 {
		selected, handled, qerr := sc.queryQualifiedSymbolTargets(targetPath, filters)
		if qerr != nil {
			return qerr
		}
		if !handled {
			return fmt.Errorf("search: no indexed symbols for %s", sanitizeSymbolText(targetPath, false))
		}
		label := append([]string{strings.TrimSpace(targetPath)}, filters...)
		content := sc.renderSymbolBodyWithinBudget(selected[0].Path, label, selected, budget)
		_, err = io.WriteString(out, content)
		return err
	}
	selected, err := selectSymbolBodyTargets(chosenPath, syms, filters)
	if err != nil {
		return err
	}
	content := sc.renderSymbolBodyWithinBudget(chosenPath, filters, selected, budget)
	_, err = io.WriteString(out, content)
	return err
}

func (sc *Scope) queryFileSymbols(targetPath string) (string, []RankedSymbol, error) {
	if sc == nil || sc.DB == nil || len(sc.Projects) == 0 {
		return "", nil, nil
	}
	rel := sc.NormalizePath(targetPath)
	inSQL, projArgs := projectsInClause(sc.Projects)
	q := `SELECT f.path, sy.oid, sy.name, sy.recv, sy.kind, sy.start_line, sy.end_line, sy.sig, sy.exported
		FROM symbols sy JOIN files f ON f.oid = sy.oid
		WHERE f.project IN ` + inSQL + ` AND (f.path = ? OR f.path LIKE ? ESCAPE '\')
		ORDER BY CASE WHEN f.path = ? THEN 0 ELSE 1 END, f.path, sy.start_line, sy.end_line`
	args := append(projArgs, rel, "%/"+escapeSQLLike(rel), rel)
	rows, err := sc.DB.Query(q, args...)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	return scanSingleFileSymbols(rows)
}

func scanSingleFileSymbols(rows *sql.Rows) (string, []RankedSymbol, error) {
	chosenPath := ""
	var out []RankedSymbol
	for rows.Next() {
		var s RankedSymbol
		var exp int
		if err := rows.Scan(&s.Path, &s.OID, &s.Name, &s.Recv, &s.Kind, &s.StartLine, &s.EndLine, &s.Sig, &exp); err != nil {
			return "", nil, err
		}
		if chosenPath == "" {
			chosenPath = s.Path
		}
		if s.Path != chosenPath {
			break
		}
		s.Pkg = CanonicalPkgDir(s.Path)
		s.Exported = exp != 0
		out = append(out, s)
	}
	return chosenPath, out, rows.Err()
}

func cleanSymbolFilters(raw []string) []string {
	var out []string
	for _, f := range raw {
		if trimmed := strings.TrimSpace(f); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func selectSymbolBodyTargets(chosenPath string, syms []RankedSymbol, filters []string) ([]RankedSymbol, error) {
	if len(filters) == 0 {
		return selectDefaultFileSymbols(syms), nil
	}
	var out []RankedSymbol
	seen := make([]bool, len(syms))
	for _, want := range filters {
		matched := matchSymbolFilterIndices(syms, want)
		if len(matched) == 0 {
			safePath := sanitizeSymbolText(chosenPath, false)
			return nil, fmt.Errorf("search: no symbol matching %s in %s; run fyr ast --skeleton %s", sanitizeSymbolText(want, false), safePath, safePath)
		}
		for _, idx := range matched {
			if !seen[idx] {
				seen[idx] = true
				out = append(out, syms[idx])
			}
		}
	}
	return out, nil
}

func selectDefaultFileSymbols(syms []RankedSymbol) []RankedSymbol {
	var exported, topLevel []RankedSymbol
	for _, s := range syms {
		if s.Exported && !isNestedSymbolSpan(s, exported) {
			exported = append(exported, s)
		}
		if s.Recv == "" {
			topLevel = append(topLevel, s)
		}
	}
	if len(exported) > 0 {
		return exported
	}
	if len(topLevel) > 0 {
		return topLevel
	}
	return syms
}

func isNestedSymbolSpan(s RankedSymbol, selected []RankedSymbol) bool {
	for _, sel := range selected {
		if sel.StartLine > 0 && s.StartLine >= sel.StartLine && s.EndLine <= sel.EndLine {
			return true
		}
	}
	return false
}

func matchSymbolFilterIndices(syms []RankedSymbol, want string) []int {
	var exact, fold []int
	for i, s := range syms {
		qual := s.QualName()
		if s.Name == want || qual == want {
			exact = append(exact, i)
		} else if strings.EqualFold(s.Name, want) || strings.EqualFold(qual, want) {
			fold = append(fold, i)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	if qualIdx := matchQualifiedFilterIndices(syms, want); len(qualIdx) > 0 {
		return qualIdx
	}
	return fold
}

func matchQualifiedFilterIndices(syms []RankedSymbol, want string) []int {
	pkgHint, recvHint, bareName := parseQualifiedSymbolQuery(want)
	if bareName == "" || (pkgHint == "" && recvHint == "") {
		return nil
	}
	best := 0
	var out []int
	for i, s := range syms {
		sc := s.MatchesQualified(pkgHint, recvHint, bareName)
		if sc > best {
			best = sc
			out = []int{i}
		} else if sc > 0 && sc == best {
			out = append(out, i)
		}
	}
	return out
}

func (sc *Scope) renderSymbolBodyWithinBudget(chosenPath string, filters []string, selected []RankedSymbol, budget int) string {
	maxBytes := max(200, budget*4)
	label := "exported"
	if len(filters) > 0 {
		label = strings.Join(filters, ", ")
	}
	var buf bytes.Buffer
	hdr := fmt.Sprintf("# symbol: %s (%s, budget: %d tokens)\n", sanitizeSymbolText(chosenPath, false), sanitizeSymbolText(label, false), budget)
	if len(hdr) <= maxBytes {
		buf.WriteString(hdr)
	}
	cache := SliceLineCache{}
	clipped := false
	for _, s := range selected {
		lines := sc.readLinesRangeCached(cache, s.OID, s.Path, s.StartLine, s.EndLine)
		if len(lines) == 0 {
			lines = []string{s.Sig}
		}
		lines = sanitizeSymbolLines(lines)
		safePath := sanitizeSymbolText(s.Path, false)
		safeQual := sanitizeSymbolText(s.QualName(), false)
		safeKind := sanitizeSymbolText(s.Kind, false)
		makeHdr := func(end int) string {
			return fmt.Sprintf("[Symbol] %s:%d-%d (%s)  %s\n", safePath, s.StartLine, end, safeQual, safeKind)
		}
		full := renderAllSymbolLines(makeHdr, lines, s.StartLine)
		if buf.Len()+len(full) <= maxBytes {
			buf.WriteString(full)
			continue
		}
		clipped = true
		if avail := maxBytes - buf.Len() - len(symbolBodyTruncNotice); avail > 0 {
			if partial := fitLinesToBudget(makeHdr, lines, s.StartLine, avail); partial != "" {
				buf.WriteString(partial)
			}
		}
		break
	}
	if clipped {
		appendTruncNoticeWithinBudget(&buf, maxBytes)
	}
	return buf.String()
}

func sanitizeSymbolLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = sanitizeSymbolText(line, true)
	}
	return out
}

func sanitizeSymbolText(s string, keepTab bool) string {
	return strings.Map(func(r rune) rune {
		if keepTab && r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return '?'
		}
		if unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || unicode.Is(unicode.Cf, r) {
			return '?'
		}
		if unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) {
			return '?'
		}
		return r
	}, s)
}

func renderAllSymbolLines(makeHdr func(int) string, lines []string, startLine int) string {
	var b strings.Builder
	b.WriteString(makeHdr(startLine + len(lines) - 1))
	for i, line := range lines {
		fmt.Fprintf(&b, "  %d: %s\n", startLine+i, line)
	}
	return b.String()
}

func appendTruncNoticeWithinBudget(buf *bytes.Buffer, maxBytes int) {
	if buf.Len()+len(symbolBodyTruncNotice) <= maxBytes {
		buf.WriteString(symbolBodyTruncNotice)
		return
	}
	s := buf.String()
	limit := max(0, maxBytes-len(symbolBodyTruncNotice))
	if len(s) > limit {
		s = s[:limit]
		if nl := strings.LastIndexByte(s, '\n'); nl >= 0 {
			s = s[:nl+1]
		} else {
			s = ""
		}
	}
	buf.Reset()
	buf.WriteString(s)
	if buf.Len()+len(symbolBodyTruncNotice) <= maxBytes {
		buf.WriteString(symbolBodyTruncNotice)
	}
}

// NormalizePath normalizes p relative to sc.Projects.
func (sc *Scope) NormalizePath(p string) string {
	p = strings.TrimSpace(p)
	for _, root := range sc.Projects {
		if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return strings.TrimPrefix(filepath.ToSlash(p), "./")
}

func (sc *Scope) activeFiles(sessionID string, extra map[string]bool) map[string]bool {
	if sc != nil && sc.ActiveFiles != nil {
		return sc.ActiveFiles(sessionID, extra)
	}
	return extra
}
