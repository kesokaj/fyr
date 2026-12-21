package symgraph

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kesokaj/fyr/internal/cochange"
)

const impactGitTimeout = 15 * time.Second

func (sc *Scope) resolveImpactInputTargets(o ImpactOptions) ([]string, bool, error) {
	if len(o.Targets) > 0 {
		var out []string
		for _, t := range o.Targets {
			if s := strings.TrimSpace(t); s != "" {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			return nil, false, fmt.Errorf("search: impact requires a target or --impact-diff base")
		}
		return out, false, nil
	}
	if strings.TrimSpace(o.DiffBase) != "" {
		files, err := sc.resolveGitDiffTargets(o.DiffBase, o.ExcludePath)
		return files, true, err
	}
	if t := strings.TrimSpace(o.Target); t != "" {
		return []string{t}, false, nil
	}
	return nil, false, fmt.Errorf("search: impact requires a target or --impact-diff base")
}

func (sc *Scope) resolveGitDiffTargets(base string, excludeFn func(string) bool) ([]string, error) {
	base = strings.TrimSpace(base)
	if !isValidImpactDiffBase(base) {
		return nil, fmt.Errorf("search: invalid --impact-diff ref %q", base)
	}
	if sc == nil || len(sc.Projects) == 0 || sc.Projects[0] == "" {
		return nil, fmt.Errorf("search: --impact-diff requires a git checkout")
	}
	raw, err := runGitDiffNameOnly(sc.Projects[0], base)
	if err != nil {
		return nil, err
	}
	return sc.parseNULDiffPaths(raw, excludeFn), nil
}

func isValidImpactDiffBase(base string) bool {
	if base == "" || strings.HasPrefix(base, "-") || strings.Contains(base, "..") {
		return false
	}
	for _, r := range base {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func runGitDiffNameOnly(root, base string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), impactGitTimeout)
	defer cancel()
	if base == "HEAD" {
		diffCmd, err := cochange.IsolatedGitCommand(ctx, root, "diff", "--name-only", "-z", "--no-ext-diff", "--no-textconv", "--end-of-options", "HEAD", "--")
		if err != nil {
			return nil, fmt.Errorf("search: git diff HEAD failed: %w", err)
		}
		raw, err := diffCmd.Output()
		if err != nil {
			return nil, fmt.Errorf("search: git diff HEAD failed: %w", err)
		}
		lsCmd, err := cochange.IsolatedGitCommand(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, fmt.Errorf("search: git ls-files failed: %w", err)
		}
		untracked, err := lsCmd.Output()
		if err != nil {
			return nil, fmt.Errorf("search: git ls-files failed: %w", err)
		}
		return append(raw, untracked...), nil
	}
	revCmd, err := cochange.IsolatedGitCommand(ctx, root, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("search: unknown --impact-diff ref %q", base)
	}
	if err := revCmd.Run(); err != nil {
		return nil, fmt.Errorf("search: unknown --impact-diff ref %q", base)
	}
	diffCmd, err := cochange.IsolatedGitCommand(ctx, root, "diff", "--name-only", "-z", "--no-ext-diff", "--no-textconv", "--end-of-options", base+"..HEAD", "--")
	if err != nil {
		return nil, fmt.Errorf("search: git diff %s..HEAD failed: %w", base, err)
	}
	raw, err := diffCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("search: git diff %s..HEAD failed: %w", base, err)
	}
	return raw, nil
}

func (sc *Scope) parseNULDiffPaths(raw []byte, excludeFn func(string) bool) []string {
	seen := map[string]bool{}
	var files []string
	for _, part := range bytes.Split(raw, []byte{0}) {
		if len(part) == 0 {
			continue
		}
		p := sc.NormalizePath(string(part))
		if p != "" && !isExcludedImpactPeer(p, excludeFn) && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	sort.Strings(files)
	return files
}

func (sc *Scope) hasGitCoChangePath(rel string) bool {
	if sc == nil || sc.DB == nil || len(sc.Projects) == 0 || rel == "" {
		return false
	}
	inSQL, args := projectsInClause(sc.Projects)
	args = append(args, rel)
	var n int
	err := sc.DB.QueryRow(`SELECT 1 FROM git_cochange_files WHERE project IN `+inSQL+` AND file = ? LIMIT 1`, args...).Scan(&n)
	return err == nil && n == 1
}

func (sc *Scope) appendLinkedSpecImpacts(docs []ImpactItem, targetPaths map[string]bool, brainRefs func(string) []LinkedRecord) []ImpactItem {
	for _, r := range sc.linkedRecords(targetPaths, brainRefs) {
		if !strings.HasPrefix(strings.ToUpper(r.ID), "SPEC-") {
			continue
		}
		docs = append(docs, ImpactItem{
			Path:       r.ID,
			Symbol:     r.Title,
			Via:        "brain_ref",
			Confidence: WeightBoundaryDocEdge,
			Hops:       1,
		})
	}
	return docs
}

type flatCoChangePair struct {
	project, target, peer string
	coCommits             int
}

func (sc *Scope) queryFlatGitCoChange(targetPaths map[string]bool, minCoCommits int, minProb float64, excludeFn func(string) bool) ([]GitCoChangeItem, error) {
	if sc == nil || sc.DB == nil || len(sc.Projects) == 0 || len(targetPaths) == 0 {
		return nil, nil
	}
	pairs, neededTargets, err := sc.queryGitCoChangePairs(targetPaths, minCoCommits, excludeFn)
	if err != nil || len(pairs) == 0 {
		return nil, err
	}
	commits, err := queryGitCoChangeTargetCommits(sc.DB, neededTargets)
	if err != nil {
		return nil, err
	}
	return scoreFlatGitCoChangePairs(pairs, commits, minProb), nil
}

func (sc *Scope) queryGitCoChangePairs(targetPaths map[string]bool, minCoCommits int, excludeFn func(string) bool) ([]flatCoChangePair, map[string]map[string]bool, error) {
	paths := SortedMapKeys(targetPaths)
	if len(paths) > 200 {
		paths = paths[:200]
	}
	inProj, args := projectsInClause(sc.Projects)
	ph := impactPlaceholders(len(paths))
	q := `SELECT project, file_a, file_b, co_commits FROM git_cochange` +
		` WHERE project IN ` + inProj + ` AND co_commits >= ?` +
		` AND (file_a IN (` + ph + `) OR file_b IN (` + ph + `))`
	args = append(args, minCoCommits)
	args = appendStringArgs(args, paths)
	args = appendStringArgs(args, paths)
	rows, err := sc.DB.Query(q, args...)
	if err != nil {
		if isMissingCoChangeTableErr(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	defer rows.Close()
	return scanFlatCoChangePairs(rows, targetPaths, excludeFn)
}

func scanFlatCoChangePairs(rows *sql.Rows, targetPaths map[string]bool, excludeFn func(string) bool) ([]flatCoChangePair, map[string]map[string]bool, error) {
	var pairs []flatCoChangePair
	needed := map[string]map[string]bool{}
	for rows.Next() {
		var proj, a, b string
		var co int
		if err := rows.Scan(&proj, &a, &b, &co); err != nil {
			return nil, nil, err
		}
		src, peer, ok := pickTargetPeer(targetPaths, a, b)
		if !ok || isExcludedImpactPeer(peer, excludeFn) {
			continue
		}
		pairs = append(pairs, flatCoChangePair{project: proj, target: src, peer: peer, coCommits: co})
		if needed[proj] == nil {
			needed[proj] = map[string]bool{}
		}
		needed[proj][src] = true
	}
	return pairs, needed, rows.Err()
}

func isExcludedImpactPeer(peer string, excludeFn func(string) bool) bool {
	if IsExcludedASTPath(peer) || isSecretEnvFile(peer) {
		return true
	}
	return excludeFn != nil && excludeFn(peer)
}

func isMissingCoChangeTableErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

func pickTargetPeer(targetPaths map[string]bool, a, b string) (string, string, bool) {
	switch {
	case targetPaths[a] && !targetPaths[b]:
		return a, b, true
	case targetPaths[b] && !targetPaths[a]:
		return b, a, true
	default:
		return "", "", false
	}
}

func scoreFlatGitCoChangePairs(pairs []flatCoChangePair, commits map[string]int, minProb float64) []GitCoChangeItem {
	best := map[string]GitCoChangeItem{}
	for _, pr := range pairs {
		ct := commits[pr.project+"\x00"+pr.target]
		prob := cochange.DirectionalProb(pr.coCommits, ct)
		if prob < minProb {
			continue
		}
		cand := GitCoChangeItem{
			Path:          pr.peer,
			Prob:          RoundSignal4(prob),
			CoCommits:     pr.coCommits,
			CommitsTarget: ct,
		}
		if cur, ok := best[pr.peer]; !ok || gitCoChangeItemBetter(cand, cur) {
			best[pr.peer] = cand
		}
	}
	out := make([]GitCoChangeItem, 0, len(best))
	for _, item := range best {
		out = append(out, item)
	}
	return out
}

func queryGitCoChangeTargetCommits(db *sql.DB, needed map[string]map[string]bool) (map[string]int, error) {
	projects := make([]string, 0, len(needed))
	for p := range needed {
		projects = append(projects, p)
	}
	sort.Strings(projects)
	var clauses []string
	var args []any
	for _, proj := range projects {
		files := SortedMapKeys(needed[proj])
		clauses = append(clauses, `(project = ? AND file IN (`+impactPlaceholders(len(files))+`))`)
		args = append(args, proj)
		args = appendStringArgs(args, files)
	}
	rows, err := db.Query(`SELECT project, file, commits FROM git_cochange_files WHERE `+strings.Join(clauses, " OR "), args...)
	if err != nil {
		if isMissingCoChangeTableErr(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var proj, f string
		var c int
		if err := rows.Scan(&proj, &f, &c); err != nil {
			return nil, err
		}
		out[proj+"\x00"+f] = c
	}
	return out, rows.Err()
}

func appendStringArgs(dst []any, vals []string) []any {
	for _, v := range vals {
		dst = append(dst, v)
	}
	return dst
}

func impactPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func gitCoChangeItemBetter(a, b GitCoChangeItem) bool {
	if a.Prob != b.Prob {
		return a.Prob > b.Prob
	}
	if a.CoCommits != b.CoCommits {
		return a.CoCommits > b.CoCommits
	}
	return a.Path < b.Path
}

func finalizeGitCoChangeItems(items []GitCoChangeItem, maxItems int) ([]GitCoChangeItem, bool) {
	if len(items) == 0 {
		return []GitCoChangeItem{}, false
	}
	sort.Slice(items, func(i, j int) bool { return gitCoChangeItemBetter(items[i], items[j]) })
	if maxItems > 0 && len(items) > maxItems {
		return items[:maxItems], true
	}
	return items, false
}

func renderImpactText(res ImpactResult, out io.Writer) error {
	var b bytes.Buffer
	targets := "(none)"
	if len(res.Targets) > 0 {
		clean := make([]string, len(res.Targets))
		for i, t := range res.Targets {
			clean[i] = sanitizeSymbolText(t, false)
		}
		targets = strings.Join(clean, ", ")
	}
	fmt.Fprintf(&b, "# impact: %s\n", targets)
	writeImpactSection(&b, "static_contract:", res.StaticContract)
	writeImpactSection(&b, "docs_specs:", res.DocsSpecs)
	b.WriteString("git_cochange:\n")
	if len(res.GitCoChange) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, gc := range res.GitCoChange {
		fmt.Fprintf(&b, "  %s  prob=%.2f co_commits=%d/%d\n",
			sanitizeSymbolText(gc.Path, false), gc.Prob, gc.CoCommits, gc.CommitsTarget)
	}
	writeImpactSection(&b, "tests:", res.Tests)
	if res.Truncated {
		b.WriteString("truncated: true\n")
	}
	_, err := out.Write(b.Bytes())
	return err
}

func writeImpactSection(b *bytes.Buffer, header string, items []ImpactItem) {
	b.WriteString(header + "\n")
	if len(items) == 0 {
		b.WriteString("  (none)\n")
		return
	}
	for _, it := range items {
		label := sanitizeSymbolText(it.Path, false)
		if it.Symbol != "" {
			label += " (" + sanitizeSymbolText(it.Symbol, false) + ")"
		}
		fmt.Fprintf(b, "  %s  via=%s conf=%.2f hops=%d\n",
			label, sanitizeSymbolText(it.Via, false), it.Confidence, it.Hops)
	}
}

// LoadBoundaryEdgesDB loads all virtual boundary contract edges (route, env, table)
// directly from sym_refs for projects without loading full symbol graphs.
func LoadBoundaryEdgesDB(db *sql.DB, projects []string) ([]BoundaryEdge, error) {
	if db == nil || len(projects) == 0 {
		return nil, nil
	}
	inSQL, args := projectsInClause(projects)
	q := `SELECT f.path, r.oid, r.from_sym, r.to_pkg, r.to_name, r.kind, r.confidence, r.weight, r.line` +
		` FROM sym_refs r JOIN files f ON f.oid = r.oid` +
		` WHERE f.project IN ` + inSQL +
		` AND r.to_pkg IN ('route', 'env', 'table')` +
		` AND r.kind IN ('boundary_def', 'boundary_ref', 'doc_ref')` +
		` ORDER BY f.path, r.line, r.from_sym, r.to_name`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []RawSymRef
	for rows.Next() {
		var r RawSymRef
		if err := rows.Scan(&r.Path, &r.OID, &r.FromSym, &r.ToPkg, &r.ToName, &r.Kind, &r.Confidence, &r.Weight, &r.Line); err != nil {
			return nil, err
		}
		if !IsExcludedASTPath(r.Path) && !isSecretEnvFile(r.Path) {
			refs = append(refs, r)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	g := NewGraphWithMeta(nil, nil, nil)
	g.linkVirtualBoundaryRefs(refs)
	return g.BoundaryEdges, nil
}

func matchBoundaryEdgeVia(edges []BoundaryEdge, e Edge, toPath string) string {
	var fallback string
	for _, be := range edges {
		if be.ToPath != toPath || be.FromPath != e.FromPath || be.EdgeKind != e.Kind {
			continue
		}
		label := be.NodeKind + ":" + be.NodeName
		if be.FromLine == e.Line {
			return label
		}
		if fallback == "" {
			fallback = label
		}
	}
	return fallback
}

// appendColocatedTestImpacts enriches testItems with co-located same-package
// tests (e.g. foo.go -> foo_test.go) and git_cochange test peers when static
// cross-file call edges did not already surface them.
func appendColocatedTestImpacts(g *Graph, targetPaths map[string]bool, gitItems []GitCoChangeItem, testItems []ImpactItem, cfg ImpactOptions) []ImpactItem {
	seen := make(map[string]bool, len(testItems)+len(targetPaths))
	for _, it := range testItems {
		seen[it.Path] = true
	}
	for p := range targetPaths {
		seen[p] = true
	}
	testItems = appendSiblingTestFiles(collectGraphAllPaths(g), targetPaths, seen, testItems, cfg)
	return appendGitCoChangeTests(gitItems, seen, testItems, cfg)
}

const defaultColocatedTestConf = 0.65

func appendSiblingTestFiles(allPaths, targetPaths, seen map[string]bool, testItems []ImpactItem, cfg ImpactOptions) []ImpactItem {
	if defaultColocatedTestConf < cfg.MinConf {
		return testItems
	}
	for _, p := range SortedMapKeys(targetPaths) {
		if IsTestPath(p) {
			continue
		}
		for _, cand := range colocatedTestCandidates(p) {
			if !allPaths[cand] || seen[cand] || isExcludedImpactPeer(cand, cfg.ExcludePath) {
				continue
			}
			seen[cand] = true
			testItems = append(testItems, ImpactItem{Path: cand, Via: "colocated_test", Confidence: defaultColocatedTestConf, Hops: 1})
		}
	}
	return testItems
}

func appendGitCoChangeTests(gitItems []GitCoChangeItem, seen map[string]bool, testItems []ImpactItem, cfg ImpactOptions) []ImpactItem {
	for _, gi := range gitItems {
		if !IsTestPath(gi.Path) || seen[gi.Path] || isExcludedImpactPeer(gi.Path, cfg.ExcludePath) {
			continue
		}
		conf := RoundSignal4(gi.Prob * 0.70)
		if conf < cfg.MinConf {
			continue
		}
		seen[gi.Path] = true
		testItems = append(testItems, ImpactItem{Path: gi.Path, Via: "git_cochange", Confidence: conf, Hops: 1})
	}
	return testItems
}

func colocatedTestCandidates(p string) []string {
	dir, base := path.Dir(p), path.Base(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	join := func(name string) string {
		if dir == "." || dir == "" {
			return name
		}
		return dir + "/" + name
	}
	switch strings.ToLower(ext) {
	case ".go":
		return []string{join(stem + "_test.go")}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return []string{
			join(stem + ".test" + ext),
			join(stem + ".spec" + ext),
		}
	case ".py":
		return []string{
			join("test_" + stem + ".py"),
			join(stem + "_test.py"),
		}
	default:
		return nil
	}
}
