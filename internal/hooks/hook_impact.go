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
	"strings"
	"time"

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
	impactDocsOnlySQL         = ` AND (r.kind = 'doc_ref' OR LOWER(f.path) LIKE '%.md' OR LOWER(f.path) LIKE '%.mdx' OR LOWER(f.path) LIKE '%.yaml' OR LOWER(f.path) LIKE '%.yml' OR LOWER(f.path) LIKE '%.json')`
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
	if hookDeadline <= 0 {
		return hookImpactDefaultBudget
	}
	if hookDeadline > 200*time.Millisecond {
		return min(200*time.Millisecond, hookDeadline/10)
	}
	if scaled := hookDeadline / 10; scaled > 0 && scaled < hookImpactProdBudget {
		return max(5*time.Millisecond, scaled)
	}
	return hookImpactProdBudget
}

func finalizePreToolWriteDecision(ctx context.Context, d Deps, hookDeadline time.Duration, wdSt *Store, wdRoot, toolDir, convID, target string, dec readledger.ReadDecision, checkErr error, out io.Writer) error {
	if checkErr == nil && strings.TrimSpace(dec.Reason) != "" {
		return writeDecision(out, "allow", dec.Reason)
	}
	resolved := dec.ResolvedPath
	if checkErr != nil || resolved == "" {
		resolved = readledger.CanonicalizePath(toolDir, target)
	}
	return writeDecision(out, "allow", evaluatePreToolImpact(ctx, d, hookDeadline, wdSt, wdRoot, toolDir, convID, resolved))
}

func evaluatePreToolImpact(ctx context.Context, d Deps, hookDeadline time.Duration, wdSt *Store, wdRoot, toolDir, rawConvID, resolvedPath string) string {
	if (ctx != nil && ctx.Err() != nil) || wdSt == nil || wdSt.SQLDB == nil || !impactSameRepo(wdRoot, toolDir) {
		return ""
	}
	rel := impactRelPath(d, wdRoot, resolvedPath)
	if rel == "" || impactIsExcludedPath(rel) {
		return ""
	}
	qctx, cancel := context.WithTimeout(stopCtx(ctx), hookImpactBudgetFor(hookDeadline))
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
	qctx, cancel := context.WithTimeout(ctx, hookImpactBudgetFor(o.HookDeadline))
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
	if base == ".env.example" || base == ".env.sample" || base == ".env.template" {
		return false
	}
	return harness.SecretShaped(base)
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
