package symgraph

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

func querySeedFileOIDsDBCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, active map[string]bool, terms []string, maxSeedFiles int, allowStopwordBypass bool) (map[string]bool, bool, error) {
	filteredTerms := filterBoundedQueryTermsOpts(terms, allowStopwordBypass)
	if len(active) == 0 && len(filteredTerms) == 0 {
		return map[string]bool{}, false, nil
	}
	matched, err := scanSeedFileCandidatesCtx(ctx, db, projects, includeDocs, active, filteredTerms)
	if err != nil {
		return nil, false, err
	}
	oids := map[string]bool{}
	for _, f := range matched {
		if active[f.Path] {
			oids[f.OID] = true
		}
	}
	hasExplicit := false
	for _, f := range matched {
		if fileMatchesBoundedTerms(f.Path, filteredTerms) {
			if fileMatchesExplicitPath(f.Path, filteredTerms) {
				hasExplicit = true
			}
			if len(oids) < maxSeedFiles {
				oids[f.OID] = true
			}
		}
	}
	return oids, hasExplicit, nil
}

func scanSeedFileCandidatesCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, active map[string]bool, terms []string) ([]FileMeta, error) {
	if len(projects) == 1 {
		return scanSingleProjectSeedFilesCtx(ctx, db, projects[0], includeDocs, active, terms)
	}
	return scanMultiProjectSeedFilesCtx(ctx, db, projects, includeDocs, active, terms)
}

func scanSingleProjectSeedFilesCtx(ctx context.Context, db *sql.DB, project string, includeDocs bool, active map[string]bool, terms []string) ([]FileMeta, error) {
	rows, err := db.QueryContext(ctx, `SELECT path, oid FROM files WHERE project = ?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileMeta
	for rows.Next() {
		var fp, oid string
		if err := rows.Scan(&fp, &oid); err != nil {
			return nil, err
		}
		if keepSeedCandidate(fp, includeDocs, active, terms) {
			out = append(out, FileMeta{Project: project, Path: fp, OID: oid, Pkg: CanonicalPkgDir(fp)})
		}
	}
	return out, rows.Err()
}

func scanMultiProjectSeedFilesCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, active map[string]bool, terms []string) ([]FileMeta, error) {
	pSQL, pArgs := projectsInClause(projects)
	rows, err := db.QueryContext(ctx, `SELECT project, path, oid FROM files WHERE project IN `+pSQL+` ORDER BY path`, pArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileMeta
	for rows.Next() {
		var m FileMeta
		if err := rows.Scan(&m.Project, &m.Path, &m.OID); err != nil {
			return nil, err
		}
		if keepSeedCandidate(m.Path, includeDocs, active, terms) {
			m.Pkg = CanonicalPkgDir(m.Path)
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func keepSeedCandidate(fp string, includeDocs bool, active map[string]bool, terms []string) bool {
	return (active[fp] || fileMatchesBoundedTerms(fp, terms)) && keepScannedFile(fp, includeDocs, false)
}

func queryExactSeedSymbolsDBCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, seedOIDs map[string]bool, quals []qualifiedSymQuery, terms []string) ([]RankedSymbol, error) {
	var merged []RankedSymbol
	if len(seedOIDs) > 0 {
		byOID, err := querySymbolsByOIDsDBCtx(ctx, db, projects, includeDocs, SortedMapKeys(seedOIDs))
		if err != nil {
			return nil, err
		}
		merged = append(merged, byOID...)
	}
	if exactNames := collectQualifiedExactSymbolCandidates(quals, terms); len(exactNames) > 0 {
		byName, err := queryExactSymbolsByNameDBCtx(ctx, db, projects, includeDocs, exactNames)
		if err != nil {
			return nil, err
		}
		byName = filterExactSeedSymbolsByQualifiedTerms(byName, quals, terms)
		foldSyms, err := queryUnmatchedQualifiedFoldSymbolsCtx(ctx, db, projects, includeDocs, quals, byName)
		if err != nil {
			return nil, err
		}
		merged = append(merged, append(byName, foldSyms...)...)
	}
	return mergeAndSortSeedSymbols(merged), ctx.Err()
}

func queryUnmatchedQualifiedFoldSymbolsCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, quals []qualifiedSymQuery, matched []RankedSymbol) ([]RankedSymbol, error) {
	var out []RankedSymbol
	for _, q := range quals {
		if slices.ContainsFunc(matched, func(s RankedSymbol) bool {
			return s.MatchesQualified(q.pkgHint, q.recvHint, q.bareName) > 0
		}) {
			continue
		}
		cands, err := queryFoldSymbolsByNameDBCtx(ctx, db, projects, includeDocs, q.bareName)
		if err != nil {
			return nil, err
		}
		for _, s := range cands {
			if s.MatchesQualified(q.pkgHint, q.recvHint, q.bareName) > 0 {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

func queryLikeSeedSymbolsDBCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, merged []RankedSymbol, terms []string, maxNames int, allowStopwordBypass bool) ([]RankedSymbol, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	minLikeLen := 4
	if maxNames <= maxBoundedHookSeedNames {
		minLikeLen = HookMinIdentLen
	}
	likeSyms, err := querySeedSymbolsLikeMinLenOptsCtx(ctx, db, projects, includeDocs, terms, maxNames, minLikeLen, allowStopwordBypass)
	if err != nil {
		return nil, err
	}
	return mergeAndSortSeedSymbols(append(merged, likeSyms...)), nil
}

type qualifiedSymQuery struct {
	pkgHint  string
	recvHint string
	bareName string
}

// parseQualifiedSymbolQuery parses Go-style qualified symbol queries:
//   - pkg.Symbol / internal/pkg.Symbol         -> (pkgHint, "", Symbol)
//   - (*Type).Method / Type.Method             -> ("", Type, Method)
//   - pkg.(*Type).Method / pkg.Type.Method     -> (pkgHint, Type, Method)
//   - Symbol                                   -> ("", "", Symbol)
//
// File paths with known extensions (e.g. search.go) and malformed expressions return ("", "", "").
func parseQualifiedSymbolQuery(raw string) (pkgHint, recvHint, bareName string) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", "", ""
	}
	if !strings.Contains(s, "(*") && boundedFileExts[path.Ext(s)] {
		return "", "", ""
	}
	if strings.Contains(s, "(*") || strings.Contains(s, ").") {
		return parsePointerRecvQualified(s)
	}
	if strings.ContainsAny(s, "()*") {
		return "", "", ""
	}
	if !strings.Contains(s, ".") {
		if isGoIdent(s) {
			return "", "", s
		}
		return "", "", ""
	}
	return parseDotQualified(s)
}

func parsePointerRecvQualified(s string) (string, string, string) {
	if strings.HasPrefix(s, "(*") {
		closeIdx := strings.Index(s, ").")
		if closeIdx <= 2 {
			return "", "", ""
		}
		recv := stripGenericArgs(strings.TrimSpace(s[2:closeIdx]))
		bare := strings.TrimSpace(s[closeIdx+2:])
		if isGoIdent(recv) && isGoIdent(bare) {
			return "", recv, bare
		}
		return "", "", ""
	}
	openIdx := strings.Index(s, ".(*")
	if openIdx <= 0 {
		return "", "", ""
	}
	rest := s[openIdx+3:]
	closeIdx := strings.Index(rest, ").")
	if closeIdx <= 0 {
		return "", "", ""
	}
	pkg := strings.Trim(s[:openIdx], "/")
	recv := stripGenericArgs(strings.TrimSpace(rest[:closeIdx]))
	bare := strings.TrimSpace(rest[closeIdx+2:])
	if isPkgHint(pkg) && isGoIdent(recv) && isGoIdent(bare) {
		return pkg, recv, bare
	}
	return "", "", ""
}

func parseDotQualified(s string) (string, string, string) {
	slash := strings.LastIndexByte(s, '/')
	prefix, tail := "", s
	if slash >= 0 {
		prefix = strings.Trim(s[:slash], "/")
		tail = s[slash+1:]
	}
	parts := strings.Split(tail, ".")
	switch len(parts) {
	case 2:
		return parseTwoPartQualified(prefix, slash >= 0, parts[0], parts[1])
	case 3:
		return parseThreePartQualified(prefix, parts[0], parts[1], parts[2])
	}
	return "", "", ""
}

func parseTwoPartQualified(prefix string, hasSlash bool, rawLeft, right string) (string, string, string) {
	if !isGoIdent(right) {
		return "", "", ""
	}
	if hasSlash {
		pkg := joinPkgPrefix(prefix, rawLeft)
		if isPkgHint(pkg) {
			return pkg, "", right
		}
		return "", "", ""
	}
	left := stripGenericArgs(rawLeft)
	if !isGoIdent(left) {
		return "", "", ""
	}
	if isUpperASCIIStart(left) {
		return "", left, right
	}
	return left, "", right
}

func parseThreePartQualified(prefix, p0, rawRecv, bare string) (string, string, string) {
	pkg := joinPkgPrefix(prefix, p0)
	recv := stripGenericArgs(rawRecv)
	if isPkgHint(pkg) && isGoIdent(recv) && isGoIdent(bare) {
		return pkg, recv, bare
	}
	return "", "", ""
}

func joinPkgPrefix(prefix, base string) string {
	if prefix == "" {
		return base
	}
	return prefix + "/" + base
}

func stripGenericArgs(s string) string {
	if idx := strings.IndexByte(s, '['); idx > 0 && strings.HasSuffix(s, "]") {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

func isGoIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 && !(unicode.IsLetter(r) || r == '_') {
			return false
		}
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
			return false
		}
	}
	return true
}

func isPkgHint(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for _, r := range seg {
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.') {
				return false
			}
		}
	}
	return true
}

func isUpperASCIIStart(s string) bool {
	return len(s) > 0 && s[0] >= 'A' && s[0] <= 'Z'
}

func splitQualifiedQueryTokens(query string) ([]qualifiedSymQuery, []string) {
	var quals []qualifiedSymQuery
	var rem []string
	seenQual := map[qualifiedSymQuery]bool{}
	seenRem := map[string]bool{}
	for _, field := range strings.Fields(query) {
		tok := strings.Trim(field, "`\"',:;!?")
		if pkg, recv, bare := parseQualifiedSymbolQuery(tok); bare != "" && (pkg != "" || recv != "") {
			q := qualifiedSymQuery{pkgHint: pkg, recvHint: recv, bareName: bare}
			if !seenQual[q] {
				seenQual[q] = true
				quals = append(quals, q)
			}
			continue
		}
		for _, t := range ParseQueryTerms(field) {
			if !seenRem[t] {
				seenRem[t] = true
				rem = append(rem, t)
			}
		}
	}
	return quals, rem
}

func filterExactSeedSymbolsByQualifiedTerms(syms []RankedSymbol, quals []qualifiedSymQuery, remTerms []string) []RankedSymbol {
	if len(syms) == 0 {
		return syms
	}
	allQuals := append([]qualifiedSymQuery(nil), quals...)
	qualBares := make(map[string]bool, len(quals))
	for _, q := range quals {
		qualBares[strings.ToLower(q.bareName)] = true
	}
	bareTerms := map[string]bool{}
	for _, t := range remTerms {
		pkg, recv, bare := parseQualifiedSymbolQuery(t)
		if bare == "" {
			continue
		}
		if pkg != "" || recv != "" {
			allQuals = append(allQuals, qualifiedSymQuery{pkgHint: pkg, recvHint: recv, bareName: bare})
			qualBares[strings.ToLower(bare)] = true
		} else {
			bareTerms[strings.ToLower(bare)] = true
		}
	}
	if len(allQuals) == 0 {
		return syms
	}
	out := make([]RankedSymbol, 0, len(syms))
	for _, s := range syms {
		lowName := strings.ToLower(s.Name)
		if !qualBares[lowName] || bareTerms[lowName] || matchesQualifiedQueries(s, allQuals) {
			out = append(out, s)
		}
	}
	return out
}

func collectQualifiedExactSymbolCandidates(quals []qualifiedSymQuery, terms []string) []string {
	out := collectExactSymbolCandidates(terms)
	if len(quals) == 0 {
		return out
	}
	seen := make(map[string]bool, len(out)+len(quals))
	for _, n := range out {
		seen[n] = true
	}
	for _, q := range quals {
		if len(q.bareName) >= 1 && !seen[q.bareName] && len(out) < maxBoundedSymbolTerms {
			seen[q.bareName] = true
			out = append(out, q.bareName)
		}
	}
	return out
}

func collectExactSymbolCandidates(terms []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string, minLen int) {
		if len(s) >= minLen && !seen[s] && len(out) < maxBoundedSymbolTerms {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, t := range filterBoundedQueryTerms(terms) {
		addQualifiedExactCandidate(t, add)
		addBareExactCandidate(t, add)
	}
	return out
}

func addQualifiedExactCandidate(term string, add func(string, int)) {
	pkg, recv, bare := parseQualifiedSymbolQuery(term)
	if bare == "" {
		return
	}
	if pkg != "" || recv != "" {
		add(bare, 1)
		return
	}
	add(bare, 2)
}

func addBareExactCandidate(term string, add func(string, int)) {
	if strings.Contains(term, "/") || boundedFileExts[path.Ext(term)] {
		return
	}
	add(term, 2)
	if dot := strings.LastIndexByte(term, '.'); dot >= 0 && dot+1 < len(term) {
		add(term[dot+1:], 2)
	}
}

func mergeAndSortSeedSymbols(in []RankedSymbol) []RankedSymbol {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]RankedSymbol, 0, len(in))
	for _, s := range in {
		if k := s.OID + "\x00" + s.Name + "\x00" + s.Recv + "\x00" + strconv.Itoa(s.StartLine); !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b RankedSymbol) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.StartLine, b.StartLine),
			cmp.Compare(a.EndLine, b.EndLine), cmp.Compare(a.Recv, b.Recv), cmp.Compare(a.Name, b.Name))
	})
	for i := range out {
		out[i].Idx = i
	}
	return out
}

func selectQualifiedHop0(ranked []RankedSymbol, qualQueries []qualifiedSymQuery) []int {
	if len(qualQueries) == 0 || len(ranked) == 0 {
		return nil
	}
	type scoredIdx struct {
		idx, score, pos int
	}
	var hits []scoredIdx
	for pos, s := range ranked {
		best := 0
		for _, q := range qualQueries {
			if sc := s.MatchesQualified(q.pkgHint, q.recvHint, q.bareName); sc > best {
				best = sc
			}
		}
		if best > 0 {
			hits = append(hits, scoredIdx{idx: s.Idx, score: best, pos: pos})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].pos < hits[j].pos
	})
	out := make([]int, 0, min(5, len(hits)))
	for _, h := range hits {
		out = append(out, h.idx)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func (sc *Scope) queryQualifiedSymbolTargets(target string, extraFilters []string) ([]RankedSymbol, bool, error) {
	if sc == nil || sc.DB == nil || len(sc.Projects) == 0 {
		return nil, false, nil
	}
	pkg, recv, bare := parseQualifiedSymbolQuery(target)
	if bare == "" || (pkg == "" && recv == "") {
		return nil, false, nil
	}
	queries := append([]string{strings.TrimSpace(target)}, extraFilters...)
	var out []RankedSymbol
	seen := map[string]bool{}
	for _, raw := range queries {
		matched, err := sc.resolveOneQualifiedSymbol(raw)
		if err != nil {
			return nil, true, err
		}
		for _, s := range matched {
			k := fmt.Sprintf("%s\x00%s\x00%s\x00%d", s.OID, s.Name, s.Recv, s.StartLine)
			if !seen[k] {
				seen[k] = true
				out = append(out, s)
			}
		}
	}
	return out, true, nil
}

func (sc *Scope) resolveOneQualifiedSymbol(raw string) ([]RankedSymbol, error) {
	pkg, recv, bare := parseQualifiedSymbolQuery(raw)
	if bare == "" {
		return nil, fmt.Errorf("search: no indexed symbols for %s", sanitizeSymbolText(raw, false))
	}
	cands, err := queryExactSymbolsByNameDBCtx(context.Background(), sc.DB, sc.Projects, false, []string{bare})
	if err != nil {
		return nil, err
	}
	if len(cands) > 0 {
		if hits, rankErr := rankQualifiedSymbolCandidates(raw, pkg, recv, bare, cands); rankErr == nil {
			return hits, nil
		}
	}
	if cands, err = queryFoldSymbolsByNameDBCtx(context.Background(), sc.DB, sc.Projects, false, bare); err != nil {
		return nil, err
	}
	return rankQualifiedSymbolCandidates(raw, pkg, recv, bare, cands)
}

func queryFoldSymbolsByNameDBCtx(ctx context.Context, db *sql.DB, projects []string, includeDocs bool, name string) ([]RankedSymbol, error) {
	pSQL, pArgs := projectsInClause(projects)
	q := `SELECT f.project, f.path, sy.oid, sy.name, sy.recv, sy.kind, sy.pkg, sy.start_line, sy.end_line, sy.sig, sy.exported, sy.body_hash
		FROM symbols sy CROSS JOIN files f ON f.oid = sy.oid
		WHERE f.project IN ` + pSQL + ` AND lower(sy.name) = lower(?)
		ORDER BY f.path, sy.start_line, sy.end_line, sy.recv, sy.name`
	return scanSymbolNodeRowsCtx(ctx, db, q, append(pArgs, name), includeDocs)
}

func rankQualifiedSymbolCandidates(raw, pkg, recv, bare string, cands []RankedSymbol) ([]RankedSymbol, error) {
	type scoredSym struct {
		sym   RankedSymbol
		score int
	}
	var hits []scoredSym
	best := 0
	for _, s := range cands {
		if scVal := s.MatchesQualified(pkg, recv, bare); scVal > 0 {
			hits = append(hits, scoredSym{sym: s, score: scVal})
			best = max(best, scVal)
		}
	}
	if len(hits) == 0 {
		return nil, fmt.Errorf("search: no indexed symbols for %s", sanitizeSymbolText(raw, false))
	}
	slices.SortFunc(hits, func(a, b scoredSym) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(boolRank(IsTestPath(a.sym.Path)), boolRank(IsTestPath(b.sym.Path))),
			cmp.Compare(a.sym.Path, b.sym.Path),
			cmp.Compare(a.sym.StartLine, b.sym.StartLine),
		)
	})
	var out []RankedSymbol
	for _, h := range hits {
		if h.score == best {
			out = append(out, h.sym)
		}
	}
	return out, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}
