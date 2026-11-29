package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
)

var (
	brainTurnQueryBudget = search.DefaultHookBrainBudget()
	loadSpecRecordsHook  = loadCurrentSpecsFromStoreCtx
)

type cachedTurnData struct {
	recs []brain.Record
	fts  map[string]bool
}

// turnBrainCache memoizes brain.List(dir) once per CLI invocation so
// BrainTurnContext, BrainRefs, and BrainRefsForDir never trigger N+1 SQLite
// or subprocess lookups across candidate paths (ADR-521). Guarded by mu so
// concurrent PreInvocation AST slicing and BrainTurnContext stay race-free (ADR-532).
type turnBrainCache struct {
	mu          sync.Mutex
	home        string
	global      bool
	byDir       map[string][]brain.Record
	specsByDir  map[string][]brain.Record
	turnByQuery map[string]cachedTurnData
	ftsByQuery  map[string]map[string]bool
	loadCount   int
}

func newTurnBrainCache(home string, global bool) *turnBrainCache {
	return &turnBrainCache{
		home:        home,
		global:      global,
		byDir:       map[string][]brain.Record{},
		specsByDir:  map[string][]brain.Record{},
		turnByQuery: map[string]cachedTurnData{},
		ftsByQuery:  map[string]map[string]bool{},
	}
}

func boundedBrainQueryCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDL := ctx.Deadline(); hasDL {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, brainTurnQueryBudget)
}

func (tc *turnBrainCache) records(dir, homeOverride string) []brain.Record {
	return tc.recordsCtx(context.Background(), dir, homeOverride)
}

func (tc *turnBrainCache) recordsCtx(ctx context.Context, dir, homeOverride string) []brain.Record {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	return tc.recordsLockedCtx(ctx, dir, homeOverride)
}

func (tc *turnBrainCache) recordsLockedCtx(ctx context.Context, dir, homeOverride string) []brain.Record {
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	home := tc.resolveHome(homeOverride)
	key := canonicalCacheDir(dir) + "|" + home
	if recs, ok := tc.byDir[key]; ok {
		return recs
	}
	tc.loadCount++
	qctx, cancel := boundedBrainQueryCtx(ctx)
	defer cancel()
	recs := loadTurnRecordsCtx(qctx, dir, home, tc.global)
	if qctx.Err() != nil {
		return nil
	}
	tc.byDir[key] = recs
	return recs
}

func (tc *turnBrainCache) resolveHome(homeOverride string) string {
	if tc.home != "" {
		return tc.home
	}
	return homeOverride
}

func canonicalCacheDir(dir string) string {
	if canon := search.CanonicalizePath("", dir); canon != "" {
		return canon
	}
	return dir
}

func (tc *turnBrainCache) ftsMatchesLockedCtx(ctx context.Context, dir, homeOverride string, terms []string) map[string]bool {
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	home := tc.resolveHome(homeOverride)
	if home == "" || len(terms) == 0 {
		return nil
	}
	if _, err := os.Stat(brain.Path(home)); err != nil {
		return nil
	}
	key := canonicalCacheDir(dir) + "|" + home + "|" + strings.Join(terms, " ")
	if cached, ok := tc.ftsByQuery[key]; ok {
		return cached
	}
	qctx, cancel := boundedBrainQueryCtx(ctx)
	defer cancel()
	matched := queryBrainFTSRecordIDsCtx(qctx, brain.Options{Home: home, Dir: dir, Global: tc.global}, terms)
	if qctx.Err() != nil {
		return nil
	}
	tc.ftsByQuery[key] = matched
	return matched
}

func (tc *turnBrainCache) loadTurnDataCtx(ctx context.Context, dir, homeOverride string, terms []string) ([]brain.Record, map[string]bool) {
	if ctx != nil && ctx.Err() != nil {
		return nil, nil
	}
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return nil, nil
	}
	home := tc.resolveHome(homeOverride)
	recKey := canonicalCacheDir(dir) + "|" + home
	recs, hasRecs := tc.byDir[recKey]
	var fkey string
	var fts map[string]bool
	hasFTS := len(terms) == 0 || home == ""
	if !hasFTS {
		fkey = recKey + "|" + strings.Join(terms, " ")
		fts, hasFTS = tc.ftsByQuery[fkey]
	}
	if hasRecs && hasFTS {
		return recs, fts
	}
	if !hasRecs && fkey != "" {
		if cd, ok := tc.turnByQuery[fkey]; ok {
			return cd.recs, cd.fts
		}
	}
	if recs2, fts2, ok := tc.loadCombinedTurnDataCtx(ctx, dir, home, recKey, fkey, terms, hasRecs, hasFTS); ok {
		return recs2, fts2
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, nil
	}
	recs = tc.recordsLockedCtx(ctx, dir, homeOverride)
	if len(recs) == 0 || len(terms) == 0 || (ctx != nil && ctx.Err() != nil) {
		return recs, nil
	}
	return recs, tc.ftsMatchesLockedCtx(ctx, dir, homeOverride, terms)
}

func (tc *turnBrainCache) loadCombinedTurnDataCtx(ctx context.Context, dir, home, recKey, fkey string, terms []string, hasRecs, hasFTS bool) ([]brain.Record, map[string]bool, bool) {
	if hasRecs || hasFTS || home == "" || (ctx != nil && ctx.Err() != nil) {
		return nil, nil, false
	}
	if _, err := os.Stat(brain.Path(home)); err != nil {
		return nil, nil, false
	}
	qctx, cancel := boundedBrainQueryCtx(ctx)
	defer cancel()
	tc.loadCount++
	res, err := brain.LoadTurnDataCtx(qctx, brain.Options{Home: home, Dir: dir, Global: tc.global}, terms, 16)
	if qctx.Err() != nil {
		return nil, nil, true
	}
	if err != nil || len(res.Records) == 0 {
		return nil, nil, false
	}
	fts := filterFTSHitsByPrecision(res.Hits, terms)
	tc.ftsByQuery[fkey] = fts
	if res.Complete {
		tc.byDir[recKey] = res.Records
	} else {
		tc.turnByQuery[fkey] = cachedTurnData{recs: res.Records, fts: fts}
	}
	return res.Records, fts, true
}

func loadTurnRecordsCtx(ctx context.Context, dir, home string, global bool) []brain.Record {
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	if home != "" {
		recs, err := brain.ListTurnRecordsCtx(ctx, brain.Options{Home: home, Dir: dir, Global: global})
		if err == nil && len(recs) > 0 {
			return recs
		}
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
	}
	if trailRecs, ok, err := brain.ReadTrail(dir); err == nil && ok {
		return trailRecs
	}
	return nil
}

func makeBrainTurnContext(tc *turnBrainCache) func(dir, home, prompt string, files []string) search.TurnBrainContext {
	ctxFn := makeBrainTurnContextCtx(tc)
	return func(dir, home, prompt string, files []string) search.TurnBrainContext {
		return ctxFn(context.Background(), dir, home, prompt, files)
	}
}

func makeBrainTurnContextCtx(tc *turnBrainCache) func(ctx context.Context, dir, home, prompt string, files []string) search.TurnBrainContext {
	return func(ctx context.Context, dir, home, prompt string, files []string) search.TurnBrainContext {
		if ctx != nil && ctx.Err() != nil {
			return search.TurnBrainContext{}
		}
		terms := extractTurnQueryTerms(prompt)
		recs, ftsIDs := tc.loadTurnDataCtx(ctx, dir, home, terms)
		if len(recs) == 0 || (ctx != nil && ctx.Err() != nil) {
			return search.TurnBrainContext{}
		}
		var out search.TurnBrainContext
		for _, r := range recs {
			classifyTurnRecordWithFTS(&out, dir, prompt, files, terms, ftsIDs, r)
		}
		return out
	}
}

func makeBrainReprime() func(dir, home string) string {
	return func(dir, home string) string {
		if home == "" {
			return ""
		}
		if _, err := os.Stat(brain.Path(home)); err != nil {
			return ""
		}
		bo := brain.Options{Home: home, Dir: dir}
		var parts []string
		if mem, err := brain.MemoryShow(bo); err == nil && strings.TrimSpace(mem) != "" {
			parts = append(parts, "# Re-primed Project Memory\n"+redact.Redact(strings.TrimSpace(mem)))
		}
		if plansSec := reprimeOpenPlansSection(bo); plansSec != "" {
			parts = append(parts, plansSec)
		}
		return strings.Join(parts, "\n\n")
	}
}

func reprimeOpenPlansSection(bo brain.Options) string {
	plans, err := brain.List(bo, brain.ListFilter{Kind: "plan", Open: true})
	if err != nil || len(plans) == 0 {
		return ""
	}
	lines := make([]string, 0, len(plans))
	for _, p := range plans {
		title := redact.Redact(strings.TrimSpace(p.Title))
		ready := redact.Redact(summarizePlanReadyPhases(p.Body))
		line := fmt.Sprintf("- %s: %s (%s)", p.ID, title, ready)
		if active := summarizeActivePhaseAndNextBox(p.Body); active != "" {
			line += " — " + active
		}
		lines = append(lines, line)
	}
	return "# Active Open Plans\n" + strings.Join(lines, "\n")
}

type reprimePhaseItem struct {
	id, heading, firstBox string
	deps                  []string
	openCount             int
}

type reprimePhaseScan struct {
	phases             []reprimePhaseItem
	curHeading, fbHead string
	fbBox              string
	inFence            bool
}

func summarizeActivePhaseAndNextBox(body string) string {
	phase, box := reprimeExtractPhaseAndBox(body)
	phase = reprimeTruncateUTF8(strings.Join(strings.Fields(redact.Redact(phase)), " "), 80)
	box = reprimeTruncateUTF8(strings.Join(strings.Fields(redact.Redact(box)), " "), 120)
	switch {
	case phase != "" && box != "":
		return "phase: " + phase + "; next: " + box
	case phase != "":
		return "phase: " + phase
	case box != "":
		return "next: " + box
	default:
		return ""
	}
}

func reprimeExtractPhaseAndBox(body string) (string, string) {
	var st reprimePhaseScan
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		reprimeScanLine(&st, raw)
	}
	if p, b, ok := reprimePickReadyPhase(st.phases); ok {
		return p, b
	}
	return st.fbHead, st.fbBox
}

func reprimeScanLine(st *reprimePhaseScan, raw string) {
	t := strings.TrimSpace(raw)
	if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
		st.inFence = !st.inFence
		return
	}
	if st.inFence {
		return
	}
	if h, ok := reprimeParseHeading(t); ok {
		st.curHeading = h
		if len(h) >= 6 && strings.EqualFold(h[:6], "phase ") {
			st.phases = append(st.phases, reprimeNewPhase(h, st.phases))
		}
		return
	}
	if strings.HasPrefix(t, "- [ ] ") || strings.HasPrefix(t, "* [ ] ") {
		reprimeRecordBox(st, strings.TrimSpace(t[6:]))
	}
}

func reprimeRecordBox(st *reprimePhaseScan, box string) {
	if st.fbBox == "" {
		st.fbHead, st.fbBox = st.curHeading, box
	}
	if n := len(st.phases); n > 0 {
		p := &st.phases[n-1]
		p.openCount++
		if p.firstBox == "" {
			p.firstBox = box
		}
	}
}

func reprimeParseHeading(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "### ") {
		return strings.TrimSpace(trimmed[4:]), true
	}
	if strings.HasPrefix(trimmed, "## ") {
		return strings.TrimSpace(trimmed[3:]), true
	}
	return "", false
}

func reprimeNewPhase(h string, prev []reprimePhaseItem) reprimePhaseItem {
	clean := strings.TrimSpace(h)
	var deps []string
	hasAfter := false
	if idx := strings.LastIndex(clean, "("); idx > 0 && strings.HasSuffix(clean, ")") {
		inner := strings.TrimSpace(clean[idx+1 : len(clean)-1])
		if len(inner) >= 6 && strings.EqualFold(inner[:6], "after:") {
			clean = strings.TrimSpace(clean[:idx])
			hasAfter = true
			for _, part := range strings.Split(inner[6:], ",") {
				if d := reprimeNormPhaseID(part); d != "" {
					deps = append(deps, d)
				}
			}
		}
	}
	if !hasAfter && len(prev) > 0 {
		deps = []string{prev[len(prev)-1].id}
	}
	return reprimePhaseItem{id: reprimeNormPhaseID(clean), heading: clean, deps: deps}
}

func reprimeNormPhaseID(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	if low == "" || low == "none" || low == "-" {
		return ""
	}
	fields := strings.Fields(s)
	if len(fields) >= 2 && strings.EqualFold(fields[0], "phase") {
		return "Phase " + strings.TrimRight(fields[1], ":—-")
	}
	if len(fields) == 1 {
		return "Phase " + fields[0]
	}
	return s
}

func reprimePickReadyPhase(phases []reprimePhaseItem) (string, string, bool) {
	done := map[string]bool{}
	for _, p := range phases {
		done[p.id] = p.openCount == 0
	}
	for _, p := range phases {
		if p.openCount == 0 || !reprimePhaseDepsDone(p.deps, done) {
			continue
		}
		return p.heading, p.firstBox, true
	}
	return "", "", false
}

func reprimePhaseDepsDone(deps []string, done map[string]bool) bool {
	for _, d := range deps {
		if !done[d] {
			return false
		}
	}
	return true
}

func reprimeTruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for cut < len(s) {
		_, sz := utf8.DecodeRuneInString(s[cut:])
		if cut+sz > maxBytes {
			break
		}
		cut += sz
	}
	return strings.TrimRight(s[:cut], " ")
}

func makeBrainSpecBodies(tc *turnBrainCache) func(dir, home string, paths []string) []search.SpecContractSource {
	return func(dir, home string, paths []string) []search.SpecContractSource {
		if dir == "" || len(paths) == 0 {
			return nil
		}
		qctx, cancel := boundedBrainQueryCtx(context.Background())
		defer cancel()
		specs, ok := tc.currentSpecsCtx(qctx, dir, home)
		if !ok {
			return nil
		}
		return buildSpecContractSources(specs, tc.recordsCtx(qctx, dir, home), paths)
	}
}

func (tc *turnBrainCache) currentSpecsCtx(ctx context.Context, dir, homeOverride string) ([]brain.Record, bool) {
	home := tc.resolveHome(homeOverride)
	key := canonicalCacheDir(dir) + "|" + home
	tc.mu.Lock()
	if cached, ok := tc.specsByDir[key]; ok {
		tc.mu.Unlock()
		return cached, true
	}
	tc.mu.Unlock()
	qctx, cancel := boundedBrainQueryCtx(ctx)
	defer cancel()
	recs, err := loadSpecRecordsHook(qctx, dir, home)
	if qctx.Err() != nil || err != nil {
		return nil, false
	}
	tc.mu.Lock()
	tc.specsByDir[key] = recs
	tc.mu.Unlock()
	return recs, true
}

func loadCurrentSpecsFromStoreCtx(ctx context.Context, dir, home string) ([]brain.Record, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if home != "" {
		recs, storePresent, err := brain.ListCurrentSpecsCtx(ctx, brain.Options{Home: home, Dir: dir})
		if err != nil {
			return nil, err
		}
		if storePresent {
			return recs, nil
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if trailRecs, ok, err := brain.ReadTrail(dir); err == nil && ok {
		return filterCurrentSpecs(trailRecs), nil
	}
	return nil, nil
}
