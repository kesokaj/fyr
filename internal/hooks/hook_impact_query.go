package hooks

import (
	"context"
	"database/sql"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/cochange"
	"github.com/kesokaj/fyr/internal/symgraph"
)

func impactIsMissingTableErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

func impactProjectCandidates(root string) []string {
	clean := filepath.Clean(strings.TrimSpace(root))
	if clean == "" {
		return nil
	}
	if eval, err := filepath.EvalSymlinks(clean); err == nil {
		if eval = filepath.Clean(eval); eval != "" && eval != clean {
			return []string{clean, eval}
		}
	}
	return []string{clean}
}

func impactProjArgs(projs []string, extra ...any) []any {
	args := make([]any, len(projs), len(projs)+len(extra))
	for i, p := range projs {
		args[i] = p
	}
	return append(args, extra...)
}

func impactInPlaceholders(n int) string {
	if n <= 0 {
		return "''"
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func impactQueryFileCtx(ctx context.Context, db *sql.DB, root, rel string, minGitProb float64, docsOnly bool) (impactEdges, bool) {
	var out impactEdges
	projs := impactProjectCandidates(root)
	if len(projs) == 0 || ctx.Err() != nil {
		return out, false
	}
	oid, ok := impactQueryFileOID(ctx, db, projs, rel)
	if !ok {
		return out, false
	}
	if oid != "" && !impactQueryIndexedFileCtx(ctx, db, projs, root, oid, rel, docsOnly, &out) {
		return out, false
	}
	co, ok := impactQueryGitCoChange(ctx, db, projs, rel, minGitProb)
	if !ok {
		return out, false
	}
	out.coChange = co
	out.docs, out.contracts, out.callers = impactDedupSorted(out.docs), impactDedupSorted(out.contracts), impactDedupSorted(out.callers)
	return out, ctx.Err() == nil
}

func impactQueryIndexedFileCtx(ctx context.Context, db *sql.DB, projs []string, root, oid, rel string, docsOnly bool, out *impactEdges) bool {
	return impactQuerySpecsFromRefs(ctx, db, oid, out) &&
		impactQueryBoundaryPeers(ctx, db, projs, oid, rel, docsOnly, out) &&
		impactQuerySymbolCallers(ctx, db, projs, root, oid, rel, docsOnly, out)
}

func impactQueryFileOID(ctx context.Context, db *sql.DB, projs []string, rel string) (string, bool) {
	var oid string
	err := db.QueryRowContext(ctx, `SELECT oid FROM files WHERE project IN (`+impactInPlaceholders(len(projs))+`) AND path = ? LIMIT 1`, impactProjArgs(projs, rel)...).Scan(&oid)
	if err == sql.ErrNoRows || impactIsMissingTableErr(err) {
		return "", true
	}
	return oid, err == nil
}

func impactQuerySpecsFromRefs(ctx context.Context, db *sql.DB, oid string, out *impactEdges) bool {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT target FROM refs WHERE oid = ? AND target LIKE 'SPEC-%' ORDER BY target LIMIT 8`, oid)
	if err != nil {
		return impactIsMissingTableErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var target string
		if rows.Scan(&target) == nil {
			if t := strings.TrimSpace(target); strings.HasPrefix(strings.ToUpper(t), "SPEC-") {
				out.docs = append(out.docs, t)
			}
		}
	}
	return rows.Err() == nil
}

func impactQueryBoundaryPeers(ctx context.Context, db *sql.DB, projs []string, oid, rel string, docsOnly bool, out *impactEdges) bool {
	refs, ok := impactLoadFileBoundaryRefs(ctx, db, oid)
	if !ok || len(refs) == 0 {
		return ok
	}
	exactNames, routeAnyPaths := impactBoundaryLookupKeys(refs)
	rows, err := impactQueryBoundaryPeerRows(ctx, db, projs, rel, exactNames, routeAnyPaths, docsOnly)
	if err != nil {
		return err == sql.ErrNoRows || impactIsMissingTableErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var peerPath, toPkg, toName, kind string
		if rows.Scan(&peerPath, &toPkg, &toName, &kind) != nil || impactIsExcludedPath(peerPath) || !impactMatchesBoundaryRef(refs, toPkg, toName, kind) {
			continue
		}
		label := peerPath + " (" + toPkg + ":" + toName + ")"
		if kind == symgraph.KindDocRef || impactIsDocFile(peerPath) {
			out.docs = append(out.docs, label)
		} else if !docsOnly && !symgraph.IsTestPath(peerPath) {
			out.contracts = append(out.contracts, label)
		}
	}
	return rows.Err() == nil
}

func impactLoadFileBoundaryRefs(ctx context.Context, db *sql.DB, oid string) ([]impactBoundaryRef, bool) {
	rows, err := db.QueryContext(ctx,
		`SELECT DISTINCT to_pkg, to_name, kind FROM sym_refs WHERE oid = ? AND to_pkg IN ('route', 'env', 'table') AND kind IN ('boundary_def', 'boundary_ref', 'doc_ref') ORDER BY to_pkg, to_name, kind LIMIT 32`, oid)
	if err != nil {
		return nil, impactIsMissingTableErr(err)
	}
	defer rows.Close()
	var refs []impactBoundaryRef
	for rows.Next() {
		var r impactBoundaryRef
		if rows.Scan(&r.pkg, &r.name, &r.kind) == nil {
			refs = append(refs, r)
		}
	}
	return refs, rows.Err() == nil
}

func impactBoundaryLookupKeys(refs []impactBoundaryRef) ([]string, []string) {
	nameSet, anySet := map[string]bool{}, map[string]bool{}
	for _, r := range refs {
		nameSet[r.name] = true
		if r.pkg != "route" {
			continue
		}
		method, routePath, ok := strings.Cut(r.name, ":")
		if !ok || routePath == "" {
			continue
		}
		if method == "ANY" {
			anySet[routePath] = true
		} else {
			nameSet["ANY:"+routePath] = true
		}
	}
	return slices.Sorted(maps.Keys(nameSet)), slices.Sorted(maps.Keys(anySet))
}

func impactQueryBoundaryPeerRows(ctx context.Context, db *sql.DB, projs []string, rel string, exactNames, routeAnyPaths []string, docsOnly bool) (*sql.Rows, error) {
	args := impactProjArgs(projs, rel)
	var conds []string
	if len(exactNames) > 0 {
		conds = append(conds, `r.to_name IN (`+impactInPlaceholders(len(exactNames))+`)`)
		for _, n := range exactNames {
			args = append(args, n)
		}
	}
	for _, rp := range routeAnyPaths {
		conds = append(conds, `(r.to_pkg = 'route' AND INSTR(r.to_name, ':') > 0 AND SUBSTR(r.to_name, INSTR(r.to_name, ':') + 1) = ?)`)
		args = append(args, rp)
	}
	if len(conds) == 0 {
		return nil, sql.ErrNoRows
	}
	q := `SELECT DISTINCT f.path, r.to_pkg, r.to_name, r.kind FROM sym_refs r JOIN files f ON f.oid = r.oid WHERE f.project IN (` +
		impactInPlaceholders(len(projs)) + `) AND f.path != ? AND r.to_pkg IN ('route', 'env', 'table') AND r.kind IN ('boundary_def', 'boundary_ref', 'doc_ref') AND (` +
		strings.Join(conds, " OR ") + `)`
	if docsOnly {
		q += impactDocsOnlySQL
	}
	return db.QueryContext(ctx, q+` ORDER BY f.path, r.to_name LIMIT 32`, args...)
}

func impactMatchesBoundaryRef(targetRefs []impactBoundaryRef, peerPkg, peerName, peerKind string) bool {
	for _, tr := range targetRefs {
		if tr.pkg != peerPkg || !impactBoundaryKindsLink(tr.kind, peerKind) {
			continue
		}
		if tr.name == peerName || (tr.pkg == "route" && impactRouteNamesMatch(tr.name, peerName)) {
			return true
		}
	}
	return false
}

func impactBoundaryKindsLink(a, b string) bool {
	return (a == symgraph.KindBoundaryDef && (b == symgraph.KindBoundaryRef || b == symgraph.KindDocRef)) ||
		(b == symgraph.KindBoundaryDef && (a == symgraph.KindBoundaryRef || a == symgraph.KindDocRef))
}

func impactRouteNamesMatch(a, b string) bool {
	ma, pa, oka := strings.Cut(a, ":")
	mb, pb, okb := strings.Cut(b, ":")
	return oka && okb && pa == pb && (ma == mb || ma == "ANY" || mb == "ANY")
}

func impactQuerySymbolCallers(ctx context.Context, db *sql.DB, projs []string, root, oid, rel string, docsOnly bool, out *impactEdges) bool {
	defs, ok := impactLoadFileSymbols(ctx, db, oid)
	if !ok || len(defs) == 0 {
		return ok
	}
	names := slices.Sorted(maps.Keys(defs))
	args := impactProjArgs(projs, rel)
	for _, n := range names {
		args = append(args, n)
	}
	q := `SELECT DISTINCT f.path, r.to_pkg, r.to_name, r.kind FROM sym_refs r JOIN files f ON f.oid = r.oid WHERE f.project IN (` +
		impactInPlaceholders(len(projs)) + `) AND f.path != ? AND r.to_name IN (` +
		impactInPlaceholders(len(names)) + `) AND r.to_pkg NOT IN ('route', 'env', 'table') AND r.kind NOT IN ('import', 'boundary_def', 'boundary_ref')`
	if docsOnly {
		q += impactDocsOnlySQL
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY f.path LIMIT 48`, args...)
	if err != nil {
		return impactIsMissingTableErr(err)
	}
	defer rows.Close()
	relPkgDir := symgraph.CanonicalPkgDir(rel)
	var goMods map[string]string
	if !docsOnly && strings.HasSuffix(strings.ToLower(rel), ".go") {
		goMods = symgraph.LoadGoModulesForDir(root, relPkgDir)
	}
	return impactScanSymbolCallers(rows, defs, rel, relPkgDir, goMods, docsOnly, out)
}

func impactScanSymbolCallers(rows *sql.Rows, defs map[string]impactSymDef, rel, relPkgDir string, goMods map[string]string, docsOnly bool, out *impactEdges) bool {
	for rows.Next() {
		var peerPath, toPkg, toName, kind string
		if rows.Scan(&peerPath, &toPkg, &toName, &kind) != nil || impactIsExcludedPath(peerPath) || !impactSymRefMatchesDef(defs[toName], rel, relPkgDir, peerPath, toPkg, kind, goMods) {
			continue
		}
		if kind == symgraph.KindDocRef || impactIsDocFile(peerPath) {
			out.docs = append(out.docs, peerPath)
		} else if !docsOnly && !symgraph.IsTestPath(peerPath) {
			out.callers = append(out.callers, peerPath)
		}
	}
	return rows.Err() == nil
}

func impactLoadFileSymbols(ctx context.Context, db *sql.DB, oid string) (map[string]impactSymDef, bool) {
	rows, err := db.QueryContext(ctx, `SELECT name, pkg, exported FROM symbols WHERE oid = ? AND kind != 'heading' ORDER BY exported DESC, start_line LIMIT ?`, oid, hookImpactMaxSymbolsQuery)
	if err != nil {
		return nil, impactIsMissingTableErr(err)
	}
	defer rows.Close()
	defs := map[string]impactSymDef{}
	for rows.Next() {
		var name, pkg string
		var exp int
		if rows.Scan(&name, &pkg, &exp) != nil || len(name) < 3 {
			continue
		}
		if cur, ok := defs[name]; !ok || (exp != 0 && !cur.exported) {
			defs[name] = impactSymDef{name: name, pkg: pkg, exported: exp != 0}
		}
	}
	return defs, rows.Err() == nil
}

func impactSymRefMatchesDef(def impactSymDef, rel, relPkgDir, peerPath, toPkg, kind string, goMods map[string]string) bool {
	if def.name == "" {
		return false
	}
	if kind == symgraph.KindDocRef {
		return def.exported
	}
	if !def.exported && symgraph.CanonicalPkgDir(peerPath) != relPkgDir {
		return false
	}
	if kind == "implements" || kind == "iface_call" {
		return toPkg != "" && (def.pkg == toPkg || relPkgDir == toPkg)
	}
	return symgraph.MatchQualifiedPkgRef(rel, def.pkg, peerPath, toPkg, goMods)
}

func impactQueryGitCoChange(ctx context.Context, db *sql.DB, projs []string, rel string, minProb float64) ([]impactCoChange, bool) {
	q := `SELECT c.file_a, c.file_b, c.co_commits, f.commits FROM git_cochange c JOIN git_cochange_files f ON f.project = c.project AND f.file = ? WHERE c.project IN (` +
		impactInPlaceholders(len(projs)) + `) AND c.co_commits >= ? AND f.commits >= ? AND (c.file_a = ? OR c.file_b = ?) ORDER BY c.co_commits DESC, c.file_a, c.file_b LIMIT 16`
	args := append([]any{rel}, impactProjArgs(projs, cochange.MinCoCommits, cochange.MinCoCommits, rel, rel)...)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, impactIsMissingTableErr(err)
	}
	defer rows.Close()
	best, ok := impactScanGitCoChange(rows, rel, minProb)
	if !ok {
		return nil, false
	}
	return impactSortCoChange(best), true
}

func impactScanGitCoChange(rows *sql.Rows, rel string, minProb float64) (map[string]impactCoChange, bool) {
	best := map[string]impactCoChange{}
	for rows.Next() {
		var a, b string
		var co, commits int
		if rows.Scan(&a, &b, &co, &commits) != nil {
			continue
		}
		peer := a
		if a == rel {
			peer = b
		}
		if peer == "" || peer == rel || impactIsExcludedPath(peer) {
			continue
		}
		if prob := cochange.DirectionalProb(co, commits); prob >= minProb {
			impactPutBestCoChange(best, impactCoChange{path: peer, prob: prob, coCommits: co})
		}
	}
	return best, rows.Err() == nil
}

func impactPutBestCoChange(best map[string]impactCoChange, cand impactCoChange) {
	if cur, ok := best[cand.path]; !ok || cand.prob > cur.prob || (cand.prob == cur.prob && cand.coCommits > cur.coCommits) {
		best[cand.path] = cand
	}
}

func impactSortCoChange(m map[string]impactCoChange) []impactCoChange {
	out := slices.Collect(maps.Values(m))
	sort.Slice(out, func(i, j int) bool {
		if out[i].prob != out[j].prob {
			return out[i].prob > out[j].prob
		}
		if out[i].coCommits != out[j].coCommits {
			return out[i].coCommits > out[j].coCommits
		}
		return out[i].path < out[j].path
	})
	return out
}
