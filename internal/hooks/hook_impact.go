package hooks

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/cochange"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
	"github.com/kesokaj/fyr/internal/vet"
)

const (
	impactDedupSentinelLine   = -3
	hookImpactMaxBytes        = 400
	hookImpactProdBudget      = 20 * time.Millisecond
	hookImpactMinGitProb      = 0.60
	hookStopGapMinGitProb     = 0.75
	hookImpactMaxPerBucket    = 3
	hookImpactMaxStopEdited   = 24
	hookImpactMaxSymbolsQuery = 48
)

type impactEdges struct {
	docs, contracts, callers []string
	coChange                 []impactCoChange
}

type impactCoChange struct {
	path      string
	prob      float64
	coCommits int
}

type impactBoundaryRef struct{ pkg, name, kind string }
type impactSymDef struct {
	name, pkg string
	exported  bool
}

func (e impactEdges) empty() bool {
	return len(e.docs) == 0 && len(e.contracts) == 0 && len(e.callers) == 0 && len(e.coChange) == 0
}

func hookImpactBudgetFor(hookDeadline time.Duration) time.Duration {
	if hookDeadline > 200*time.Millisecond {
		return min(200*time.Millisecond, hookDeadline/10)
	}
	return hookImpactProdBudget
}

func hookImpactBudget() time.Duration { return hookImpactBudgetFor(DefaultHookDeadline) }

func finalizePreToolWriteDecision(ctx context.Context, d Deps, wdSt *Store, wdRoot, toolDir, convID, target string, dec readledger.ReadDecision, checkErr error, out io.Writer) error {
	if checkErr == nil && strings.TrimSpace(dec.Reason) != "" {
		return writeDecision(out, "allow", dec.Reason)
	}
	resolved := dec.ResolvedPath
	if checkErr != nil || resolved == "" {
		resolved = readledger.CanonicalizePath(toolDir, target)
	}
	return writeDecision(out, "allow", evaluatePreToolImpact(ctx, d, wdSt, wdRoot, toolDir, convID, resolved))
}

func evaluatePreToolImpact(ctx context.Context, d Deps, wdSt *Store, wdRoot, toolDir, rawConvID, resolvedPath string) string {
	if (ctx != nil && ctx.Err() != nil) || wdSt == nil || wdSt.SQLDB == nil || !impactSameRepo(wdRoot, toolDir) {
		return ""
	}
	rel := impactRelPath(d, wdRoot, resolvedPath)
	if rel == "" || impactIsExcludedPath(rel) {
		return ""
	}
	qctx, cancel := context.WithTimeout(stopCtx(ctx), hookImpactBudget())
	defer cancel()
	convID := readledger.NormalizeConvID(rawConvID)
	genID, turnNum, err := readledger.CurrentGenerationCtx(qctx, wdSt.SQLDB, convID)
	if err != nil || qctx.Err() != nil {
		return ""
	}
	sentKey := impactSentinelPath(resolvedPath, rel)
	if impactSentinelExistsCtx(qctx, wdSt.SQLDB, convID, genID, sentKey) {
		return ""
	}
	edges, ok := impactQueryFileCtx(qctx, wdSt.SQLDB, wdRoot, rel, hookImpactMinGitProb, false)
	if !ok || edges.empty() || qctx.Err() != nil {
		return ""
	}
	msg := impactFormatPreTool(d, rel, edges)
	if msg == "" || !impactMarkSentinelOnceCtx(qctx, d, wdSt.SQLDB, convID, genID, turnNum, sentKey) {
		return ""
	}
	return msg
}

func evaluateStopImpactGap(ctx context.Context, d Deps, o Options, dir string, in HookInput) (bool, string) {
	ctx = stopCtx(ctx)
	root, ctxRole, ok := stopImpactPreCheck(ctx, o, dir, in)
	if !ok {
		return false, ""
	}
	db, closeDB := stopIntentOpenLedgerDB(d, root)
	defer closeDB()
	if db == nil {
		return false, ""
	}
	qctx, cancel := context.WithTimeout(ctx, hookImpactBudget())
	defer cancel()
	ledgerConvID := readledger.NormalizeConvID(in.ConversationID)
	if ctxRole == "" && isReadOnlyStopRole(stopSessionRoleFromDB(qctx, db, ledgerConvID)) {
		return false, ""
	}
	edited, visited, ok := stopImpactEditedAndVisited(qctx, d, root, ledgerConvID, db)
	if !ok || len(edited) == 0 || qctx.Err() != nil {
		return false, ""
	}
	gaps, ok := stopImpactCollectGaps(qctx, db, root, edited, visited, o.BrainRefsForDir)
	if !ok || qctx.Err() != nil {
		return false, ""
	}
	msg := stopImpactFormatGap(d, edited, gaps)
	if msg == "" {
		return false, ""
	}
	stampConvID := strings.TrimSpace(in.ConversationID)
	if stampConvID == "" {
		stampConvID = "_default"
	}
	if !markStopNudgeInFile(qctx, d, root, stampConvID, "impact-gap:"+stopImpactTreeHash(root, edited)) {
		return false, ""
	}
	return true, msg
}

func impactSameRepo(wdRoot, toolDir string) bool {
	if strings.TrimSpace(wdRoot) == "" || strings.TrimSpace(toolDir) == "" {
		return false
	}
	if sameCleanPath(wdRoot, toolDir) {
		return true
	}
	root, _, ok := guard.FindGitRootFast(toolDir)
	return ok && sameCleanPath(wdRoot, root)
}

func impactRelPath(d Deps, root, resolved string) string {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(resolved) == "" {
		return ""
	}
	rel := filepath.ToSlash(filepath.Clean(stopRelPath(d, root, resolved)))
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return ""
	}
	return rel
}

func impactIsExcludedPath(rel string) bool {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rel)))
	if clean == "" || clean == "." || symgraph.IsExcludedASTPath(clean) || impactIsSecretPath(clean) {
		return true
	}
	return clean == ".agents/scratch" || strings.HasPrefix(clean, ".agents/scratch/") || clean == ".git" || strings.HasPrefix(clean, ".git/") || slices.Contains(strings.Split(clean, "/"), "node_modules")
}

func impactIsSecretPath(rel string) bool {
	base := strings.ToLower(path.Base(filepath.ToSlash(rel)))
	return harness.SecretShaped(rel) || base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example" && base != ".env.sample" && base != ".env.template")
}

func impactSentinelPath(resolvedPath, rel string) string {
	p := strings.TrimSpace(resolvedPath)
	if p == "" {
		p = rel
	}
	if p == PreInvocationSentinel {
		return "impact:" + p
	}
	return p
}

func impactSentinelExistsCtx(ctx context.Context, db *sql.DB, convID string, genID int, sentKey string) bool {
	var hit int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM read_ledger WHERE conversation_id = ? AND generation_id = ? AND resolved_path = ? AND start_line = ? AND end_line = ? LIMIT 1`,
		convID, genID, sentKey, impactDedupSentinelLine, impactDedupSentinelLine).Scan(&hit)
	return err == nil && hit == 1
}

func impactMarkSentinelOnceCtx(ctx context.Context, d Deps, db *sql.DB, convID string, genID, turnNum int, sentKey string) bool {
	if ctx.Err() != nil {
		return false
	}
	res, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES (?, ?, ?, ?, ?, '', ?, 1, ?)`,
		convID, genID, sentKey, impactDedupSentinelLine, impactDedupSentinelLine, max(1, turnNum), d.now().Unix())
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0
}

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
	if oid != "" && !impactQueryIndexedFileCtx(ctx, db, projs, oid, rel, docsOnly, &out) {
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

func impactQueryIndexedFileCtx(ctx context.Context, db *sql.DB, projs []string, oid, rel string, docsOnly bool, out *impactEdges) bool {
	return impactQuerySpecsFromRefs(ctx, db, oid, out) &&
		impactQueryBoundaryPeers(ctx, db, projs, oid, rel, docsOnly, out) &&
		impactQuerySymbolCallers(ctx, db, projs, oid, rel, docsOnly, out)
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
	rows, err := impactQueryBoundaryPeerRows(ctx, db, projs, rel, exactNames, routeAnyPaths)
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

func impactQueryBoundaryPeerRows(ctx context.Context, db *sql.DB, projs []string, rel string, exactNames, routeAnyPaths []string) (*sql.Rows, error) {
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
		strings.Join(conds, " OR ") + `) ORDER BY f.path, r.to_name LIMIT 32`
	return db.QueryContext(ctx, q, args...)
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

func impactQuerySymbolCallers(ctx context.Context, db *sql.DB, projs []string, oid, rel string, docsOnly bool, out *impactEdges) bool {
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
		q += ` AND (r.kind = 'doc_ref' OR LOWER(f.path) LIKE '%.md' OR LOWER(f.path) LIKE '%.mdx' OR LOWER(f.path) LIKE '%.yaml' OR LOWER(f.path) LIKE '%.yml' OR LOWER(f.path) LIKE '%.json')`
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY f.path LIMIT 48`, args...)
	if err != nil {
		return impactIsMissingTableErr(err)
	}
	defer rows.Close()
	return impactScanSymbolCallers(rows, defs, symgraph.CanonicalPkgDir(rel), docsOnly, out)
}

func impactScanSymbolCallers(rows *sql.Rows, defs map[string]impactSymDef, relPkgDir string, docsOnly bool, out *impactEdges) bool {
	for rows.Next() {
		var peerPath, toPkg, toName, kind string
		if rows.Scan(&peerPath, &toPkg, &toName, &kind) != nil || impactIsExcludedPath(peerPath) || !impactSymRefMatchesDef(defs[toName], relPkgDir, peerPath, toPkg, kind) {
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

func impactSymRefMatchesDef(def impactSymDef, relPkgDir, peerPath, toPkg, kind string) bool {
	if def.name == "" {
		return false
	}
	if kind == symgraph.KindDocRef {
		return def.exported
	}
	if !def.exported && symgraph.CanonicalPkgDir(peerPath) != relPkgDir {
		return false
	}
	return toPkg == "" || def.pkg == toPkg || strings.HasSuffix(def.pkg, "/"+toPkg) || path.Base(relPkgDir) == toPkg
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

func impactSanitize(d Deps, s string) string {
	return vet.CollapseOneLine(d.printable(redact.Redact(s)), 0)
}

func impactFormatPreTool(d Deps, rel string, edges impactEdges) string {
	parts := impactNonEmptySegments(
		impactFormatBucket(d, "docs", edges.docs), impactFormatBucket(d, "contracts", edges.contracts),
		impactFormatBucket(d, "callers", edges.callers), impactFormatCoChangeBucket(d, edges.coChange),
	)
	if len(parts) == 0 {
		return ""
	}
	return telemetry.TruncateBytesUTF8(impactSanitize(d, fmt.Sprintf("[IMPACT] %s -> %s", impactSanitize(d, rel), strings.Join(parts, "; "))), hookImpactMaxBytes)
}

func impactNonEmptySegments(segs ...string) []string {
	return slices.DeleteFunc(segs, func(s string) bool { return s == "" })
}

func impactFormatBucket(d Deps, label string, items []string) string {
	n := min(len(items), hookImpactMaxPerBucket)
	var clean []string
	for _, it := range items[:n] {
		if s := impactSanitize(d, it); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	if len(items) > n {
		return fmt.Sprintf("%s: %s (+%d)", label, strings.Join(clean, ", "), len(items)-n)
	}
	return label + ": " + strings.Join(clean, ", ")
}

func impactFormatCoChangeBucket(d Deps, items []impactCoChange) string {
	var clean []string
	for _, it := range items[:min(len(items), hookImpactMaxPerBucket)] {
		if p := impactSanitize(d, it.path); p != "" {
			clean = append(clean, fmt.Sprintf("%s (%.0f%%)", p, it.prob*100))
		}
	}
	if len(clean) == 0 {
		return ""
	}
	return "co-change: " + strings.Join(clean, ", ")
}

func impactIsDocFile(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	return symgraph.IsDocPath(p) || ext == ".yaml" || ext == ".yml" || ext == ".json"
}

func impactDedupSorted(items []string) []string {
	set := make(map[string]bool, len(items))
	for _, it := range items {
		if it != "" {
			set[it] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}
