package gate

import (
	"bytes"
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
)

const (
	maxGateJudgeContractsBytes = 8 << 10
	maxJudgeContractTargets    = 6
	judgeContractsBrainTimeout = 1500 * time.Millisecond
	judgeContractsTruncFooter  = "\n... [contracts truncated at 8 KiB]"
)

var judgeContractsADRCiteRe = regexp.MustCompile(`\bADR-\d{3}[a-z]?\b`)

type judgeContractsBrain struct {
	specs       []brain.Record
	adrs        []brain.Record
	emittedSpec map[string]bool
	emittedADR  map[string]bool
	pendingSpec []string
	pendingADR  []string
}

func readGateJudgeContracts(ctx context.Context, home, repoDir, mainRoot, mergeBase, head, diffText string, diffTruncated bool) string {
	var extra []string
	if diffTruncated && mainRoot != "" && mergeBase != "" && head != "" {
		if out, err := gitBytes(ctx, mainRoot, "--no-optional-locks", "-c", "core.quotePath=false", "diff", "--name-only", "-z", mergeBase+".."+head); err == nil {
			for _, b := range bytes.Split(out, []byte{0}) {
				if p := judgeContractsCleanPath(string(b), false); p != "" {
					extra = append(extra, p)
				}
			}
		}
	}
	return buildGateContractsContext(ctx, home, repoDir, mainRoot, diffText, "", extra)
}

func buildGateContractsContext(ctx context.Context, home, repoDir, mainRoot, diffText, untrackedText string, extraPaths []string) string {
	if ctx != nil && ctx.Err() != nil {
		return ""
	}
	indexDir := judgeContractsIndexDir(repoDir, mainRoot)
	if indexDir == "" {
		return ""
	}
	changed := judgeContractsMergePaths(judgeContractsExtractPaths(diffText, untrackedText), extraPaths)
	targets := judgeContractsSelectTargets(changed)
	if len(targets) == 0 {
		return ""
	}
	snap, err := search.OpenContractsSnapshot(indexDir)
	if err != nil {
		return ""
	}
	defer snap.Close()
	bl := judgeContractsLoadBrain(ctx, home, indexDir)
	return capGateContractsContext(redact.Redact(judgeContractsBundleTargets(ctx, snap, indexDir, home, targets, bl)))
}

func judgeContractsBundleTargets(ctx context.Context, snap *search.ContractsSession, indexDir, home string, targets []string, bl *judgeContractsBrain) string {
	var out strings.Builder
	queried := make(map[string]bool, len(targets)*2)
	for i, target := range targets {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		remBytes := maxGateJudgeContractsBytes - out.Len()
		if remBytes < 256 {
			break
		}
		remTargets := len(targets) - i
		tokBudget := max(200, min(1500, remBytes/(4*remTargets)))
		chunk := judgeContractsQueryTargetWithFallback(snap, indexDir, home, target, tokBudget, bl, queried)
		if chunk == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(chunk)
	}
	return strings.TrimSpace(out.String())
}

func judgeContractsQueryTargetWithFallback(snap *search.ContractsSession, indexDir, home, target string, tokBudget int, bl *judgeContractsBrain, queried map[string]bool) string {
	if !queried[target] {
		queried[target] = true
		if chunk := judgeContractsQueryOne(snap, indexDir, home, target, tokBudget, bl); chunk != "" {
			return chunk
		}
	}
	dir := path.Dir(target)
	if dir != "." && dir != "/" && dir != target && !queried[dir] {
		queried[dir] = true
		return judgeContractsQueryOne(snap, indexDir, home, dir, tokBudget, bl)
	}
	return ""
}

func judgeContractsQueryOne(snap *search.ContractsSession, indexDir, home, target string, tokBudget int, bl *judgeContractsBrain) string {
	bl.resetPending()
	var buf bytes.Buffer
	err := snap.Project(search.Options{
		Dir:             indexDir,
		Home:            home,
		Contracts:       target,
		Budget:          tokBudget,
		BrainSpecBodies: func(_, _ string, paths []string) []search.SpecContractSource { return bl.specBodies(paths) },
		BrainRefs:       func(ref string) []search.LinkedRecord { return bl.refs(ref) },
	}, &buf)
	if err != nil {
		bl.resetPending()
		return ""
	}
	text := strings.TrimSpace(buf.String())
	if text == "" {
		bl.resetPending()
		return ""
	}
	bl.commitPending()
	return text
}

func judgeContractsIndexDir(repoDir, mainRoot string) string {
	for _, cand := range []string{strings.TrimSpace(repoDir), strings.TrimSpace(mainRoot)} {
		if cand == "" {
			continue
		}
		dbPath := filepath.Join(cand, ".agents", "scratch", "search.db")
		if st, err := os.Lstat(dbPath); err == nil && st.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func judgeContractsExtractPaths(diffText, untrackedText string) []string {
	seen := make(map[string]bool)
	add := func(raw string, stripAB bool) {
		if p := judgeContractsCleanPath(raw, stripAB); p != "" {
			seen[p] = true
		}
	}
	for _, line := range strings.Split(diffText, "\n") {
		for _, p := range judgeContractsParseDiffLine(line) {
			add(p, true)
		}
	}
	for _, line := range strings.Split(untrackedText, "\n") {
		if rest, ok := strings.CutPrefix(line, "+++ untracked: "); ok {
			if idx := strings.LastIndex(rest, " ("); idx > 0 {
				rest = rest[:idx]
			}
			add(rest, false)
		}
	}
	return judgeContractsSortedKeys(seen)
}

func judgeContractsParseDiffLine(line string) []string {
	switch {
	case strings.HasPrefix(line, "+++ b/"), strings.HasPrefix(line, `+++ "b/`):
		return []string{strings.TrimPrefix(line, "+++ ")}
	case strings.HasPrefix(line, "--- a/"), strings.HasPrefix(line, `--- "a/`):
		return []string{strings.TrimPrefix(line, "--- ")}
	case strings.HasPrefix(line, "diff --git "):
		return judgeContractsParseGitHeader(strings.TrimPrefix(line, "diff --git "))
	default:
		return nil
	}
}

func judgeContractsParseGitHeader(rest string) []string {
	if idx := strings.Index(rest, " b/"); idx > 0 {
		return []string{rest[:idx], rest[idx+1:]}
	}
	if idx := strings.Index(rest, ` "b/`); idx > 0 {
		return []string{rest[:idx], rest[idx+1:]}
	}
	return nil
}

func judgeContractsUnquotePath(raw string) string {
	s := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
	if tab := strings.IndexByte(s, '\t'); tab >= 0 {
		s = strings.TrimSpace(s[:tab])
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if uq, err := strconv.Unquote(s); err == nil {
			s = uq
		}
	}
	return s
}

func judgeContractsCleanPath(raw string, stripAB bool) string {
	s := judgeContractsUnquotePath(raw)
	if s == "" || s == "/dev/null" {
		return ""
	}
	if stripAB {
		if strings.HasPrefix(s, "a/") {
			s = strings.TrimPrefix(s, "a/")
		} else if strings.HasPrefix(s, "b/") {
			s = strings.TrimPrefix(s, "b/")
		}
	}
	s = filepath.ToSlash(s)
	if s == "" || strings.HasPrefix(s, "/") {
		return ""
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return ""
		}
	}
	s = path.Clean(s)
	if s == "." || s == "dev/null" || s == ".agents/scratch" || strings.HasPrefix(s, ".agents/scratch/") {
		return ""
	}
	return s
}

func judgeContractsMergePaths(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	for _, p := range a {
		if p != "" {
			seen[p] = true
		}
	}
	for _, p := range b {
		if p != "" {
			seen[p] = true
		}
	}
	return judgeContractsSortedKeys(seen)
}

func judgeContractsSortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func judgeContractsSelectTargets(changed []string) []string {
	files, dirs, fileDirs := judgeContractsPartitionTargets(changed)
	out := judgeContractsAppendUpTo(nil, files, nil, maxJudgeContractTargets)
	return judgeContractsAppendUpTo(out, dirs, fileDirs, maxJudgeContractTargets)
}

func judgeContractsPartitionTargets(changed []string) (files, dirs []string, fileDirs map[string]bool) {
	seen := make(map[string]bool, len(changed))
	fileDirs = make(map[string]bool)
	for _, p := range changed {
		if judgeContractsIsCodePath(p) && !judgeContractsIsTestPath(p) {
			if !seen[p] {
				seen[p] = true
				files = append(files, p)
				fileDirs[path.Dir(p)] = true
			}
			continue
		}
		if d := path.Dir(p); d != "." && d != "/" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	return files, dirs, fileDirs
}

func judgeContractsAppendUpTo(dst, items []string, skip map[string]bool, limit int) []string {
	for _, item := range items {
		if len(dst) >= limit {
			return dst
		}
		if skip[item] {
			continue
		}
		dst = append(dst, item)
	}
	return dst
}

func judgeContractsIsCodePath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs":
		return true
	}
	return false
}

func judgeContractsIsTestPath(p string) bool {
	base := strings.ToLower(path.Base(p))
	for _, suf := range []string{
		"_test.go",
		".test.ts", ".test.tsx", ".spec.ts", ".spec.tsx",
		".test.js", ".test.jsx", ".test.mjs", ".spec.js", ".spec.jsx", ".spec.mjs",
	} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return false
}

func judgeContractsLoadBrain(ctx context.Context, home, dir string) *judgeContractsBrain {
	bl := &judgeContractsBrain{
		emittedSpec: make(map[string]bool),
		emittedADR:  make(map[string]bool),
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, judgeContractsBrainTimeout)
	defer cancel()
	storeSpecs := judgeContractsLoadFromStore(qctx, home, dir, bl)
	judgeContractsLoadFromTrail(dir, storeSpecs, bl)
	return bl
}

func judgeContractsLoadFromStore(ctx context.Context, home, dir string, bl *judgeContractsBrain) bool {
	if home == "" {
		return false
	}
	opts := brain.Options{Home: home, Dir: dir}
	storeSpecs := false
	if recs, present, err := brain.ListCurrentSpecsCtx(ctx, opts); err == nil && present {
		bl.specs = recs
		storeSpecs = true
	}
	if recs, err := brain.ListTurnRecordsCtx(ctx, opts); err == nil {
		bl.adrs = judgeContractsFilterADRs(recs)
	}
	return storeSpecs
}

func judgeContractsLoadFromTrail(dir string, storeSpecs bool, bl *judgeContractsBrain) {
	if storeSpecs && len(bl.adrs) > 0 {
		return
	}
	trailRecs, ok, err := brain.ReadTrail(dir)
	if err != nil || !ok {
		return
	}
	if !storeSpecs {
		bl.specs = judgeContractsFilterSpecs(trailRecs)
	}
	if len(bl.adrs) == 0 {
		bl.adrs = judgeContractsFilterADRs(trailRecs)
	}
}

func judgeContractsFilterSpecs(recs []brain.Record) []brain.Record {
	var out []brain.Record
	for _, r := range recs {
		if r.Kind == "spec" && r.Status == "current" {
			out = append(out, r)
		}
	}
	return out
}

func judgeContractsFilterADRs(recs []brain.Record) []brain.Record {
	var out []brain.Record
	for _, r := range recs {
		if r.Kind == "adr" && r.Status == "accepted" {
			out = append(out, r)
		}
	}
	return out
}

func (b *judgeContractsBrain) resetPending() {
	b.pendingSpec = nil
	b.pendingADR = nil
}

func (b *judgeContractsBrain) commitPending() {
	for _, id := range b.pendingSpec {
		b.emittedSpec[id] = true
	}
	for _, id := range b.pendingADR {
		b.emittedADR[id] = true
	}
	b.resetPending()
}

func (b *judgeContractsBrain) specBodies(paths []string) []search.SpecContractSource {
	tokens := judgeContractsExpandTokens(paths)
	if len(tokens) == 0 {
		return nil
	}
	cited := map[string]bool{}
	var out []search.SpecContractSource
	for _, sp := range b.specs {
		if b.emittedSpec[sp.ID] || !judgeContractsMatchesToken(sp, tokens) {
			continue
		}
		for _, id := range judgeContractsADRCiteRe.FindAllString(sp.Body, -1) {
			cited[strings.ToUpper(id)] = true
		}
		b.pendingSpec = append(b.pendingSpec, sp.ID)
		out = append(out, search.SpecContractSource{ID: sp.ID, Kind: "spec", Status: sp.Status, Title: sp.Title, Body: sp.Body})
	}
	for _, r := range b.adrs {
		if b.emittedADR[r.ID] || (!cited[strings.ToUpper(r.ID)] && !judgeContractsMatchesToken(r, tokens)) {
			continue
		}
		b.pendingADR = append(b.pendingADR, r.ID)
		out = append(out, search.SpecContractSource{ID: r.ID, Kind: "adr", Status: r.Status, Title: r.Title})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (b *judgeContractsBrain) refs(target string) []search.LinkedRecord {
	tokens := judgeContractsExpandTokens([]string{target})
	if len(tokens) == 0 {
		return nil
	}
	var out []search.LinkedRecord
	for _, r := range b.adrs {
		if b.emittedADR[r.ID] || !judgeContractsMatchesToken(r, tokens) {
			continue
		}
		b.pendingADR = append(b.pendingADR, r.ID)
		out = append(out, search.LinkedRecord{ID: r.ID, Status: r.Status, Title: r.Title})
	}
	return out
}

func judgeContractsExpandTokens(paths []string) []string {
	seen := make(map[string]bool)
	add := func(t string) {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			seen[t] = true
		}
	}
	for _, raw := range paths {
		n := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
		if n == "" || n == "." {
			continue
		}
		trimmed := strings.TrimSuffix(n, "/")
		add(n)
		add(trimmed)
		if strings.HasSuffix(n, "/") || path.Ext(trimmed) == "" {
			if strings.Contains(trimmed, "/") {
				add(trimmed + "/")
			}
			continue
		}
		if dir := path.Dir(trimmed); dir != "." && dir != "/" {
			add(dir + "/")
		}
	}
	return judgeContractsSortedKeys(seen)
}

func judgeContractsMatchesToken(r brain.Record, tokens []string) bool {
	hay := strings.ToLower(r.ID + "\n" + r.Title + "\n" + r.Body)
	for _, tok := range tokens {
		if judgeContractsContainsBoundary(hay, tok) {
			return true
		}
	}
	return false
}

func judgeContractsContainsBoundary(hay, tok string) bool {
	for start := 0; tok != ""; {
		idx := strings.Index(hay[start:], tok)
		if idx < 0 {
			return false
		}
		pos, end := start+idx, start+idx+len(tok)
		prevOK := pos == 0 || !judgeContractsPathWordByte(hay[pos-1])
		nextOK := strings.HasSuffix(tok, "/") || end == len(hay) || !judgeContractsPathWordByte(hay[end])
		if prevOK && nextOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func judgeContractsPathWordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

func capGateContractsContext(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) <= maxGateJudgeContractsBytes {
		return s
	}
	avail := maxGateJudgeContractsBytes - len(judgeContractsTruncFooter)
	body := bytes.TrimRight(truncateUTF8Newline([]byte(s), max(avail, 0)), "\n")
	return string(body) + judgeContractsTruncFooter
}
