package symgraph

import (
	"context"
	"path"
	"strings"
)

const (
	// MaxBoundedQueryTerms caps filtered query terms considered by bounded symbol lookup.
	MaxBoundedQueryTerms = 12
	// MaxBoundedSeedNames caps multi-hop CLI --slice seed symbol names.
	MaxBoundedSeedNames      = 80
	maxBoundedSeedFiles      = 12  // hook 1-hop seed cap (ADR-532)
	maxBoundedCLISeedFiles   = 40  // multi-hop CLI --slice seed cap
	maxBoundedHookSeedNames  = 24  // hook 1-hop symbol cap
	maxBoundedInboundRefs    = 100 // hook 1-hop inbound ref cap (ADR-532)
	maxBoundedCLIInboundRefs = 400 // multi-hop CLI --slice inbound ref cap
	maxBoundedTotalFiles     = 96
	maxBoundedHookFiles      = 16
	maxBoundedHop2Files      = 32
)

type boundedGraphLimits struct {
	seedFiles   int
	seedNames   int
	inboundRefs int
	totalFiles  int
}

func boundedGraphLimitsForHops(maxHops int) boundedGraphLimits {
	if maxHops <= 1 {
		return boundedGraphLimits{
			seedFiles:   maxBoundedSeedFiles,
			seedNames:   maxBoundedHookSeedNames,
			inboundRefs: maxBoundedInboundRefs,
			totalFiles:  maxBoundedHookFiles,
		}
	}
	return boundedGraphLimits{
		seedFiles:   maxBoundedCLISeedFiles,
		seedNames:   MaxBoundedSeedNames,
		inboundRefs: maxBoundedCLIInboundRefs,
		totalFiles:  maxBoundedTotalFiles,
	}
}

// LoadBoundedSymGraph loads only the query-matched seed symbols/files, optional
// FTS5 fallback files, and 1-2 hop neighbors instead of reading all symbols and
// sym_refs across a large repository.
func (sc *Scope) LoadBoundedSymGraph(prompt string, active map[string]bool, includeDocs bool, maxHops int) (*Graph, error) {
	return sc.LoadBoundedSymGraphCtx(context.Background(), prompt, active, includeDocs, maxHops)
}

// LoadBoundedSymGraphCtx is the context-aware bounded symbol graph loader.
func (sc *Scope) LoadBoundedSymGraphCtx(ctx context.Context, prompt string, active map[string]bool, includeDocs bool, maxHops int) (*Graph, error) {
	g, _, err := sc.loadBoundedSymGraphWithSeedsCtx(ctx, prompt, active, includeDocs, maxHops, false)
	return g, err
}

func (sc *Scope) loadBoundedSymGraphWithSeedsCtx(ctx context.Context, prompt string, active map[string]bool, includeDocs bool, maxHops int, allowStopwordBypass bool) (*Graph, map[int]float64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if sc == nil || sc.DB == nil || len(sc.Projects) == 0 {
		return NewGraphWithMeta(nil, nil, nil), nil, nil
	}
	if strings.TrimSpace(prompt) == "" && len(active) == 0 {
		g, err := sc.LoadSymGraphOpts(includeDocs)
		return g, nil, err
	}
	lim := boundedGraphLimitsForHops(maxHops)
	terms := ParseQueryTerms(prompt)
	seedOIDs, seedSyms, ftsChunks, err := sc.collectBoundedSeedsCtx(ctx, prompt, active, includeDocs, terms, lim, allowStopwordBypass)
	if err != nil {
		return nil, nil, err
	}
	if len(seedOIDs) == 0 && len(seedSyms) == 0 {
		return NewGraphWithMeta(nil, nil, nil), nil, nil
	}
	allOIDs, inRefs, err := sc.expandBoundedNeighborhoodCtx(ctx, includeDocs, maxHops, lim, seedOIDs, seedSyms, ftsChunks, terms, allowStopwordBypass)
	if err != nil {
		return nil, nil, err
	}
	g, err := sc.assembleBoundedSymGraphCtx(ctx, allOIDs, inRefs, includeDocs)
	if err != nil {
		return nil, nil, err
	}
	return g, mapFTSChunksToGraphSeeds(g, ftsChunks), nil
}

func (sc *Scope) collectBoundedSeedsCtx(ctx context.Context, prompt string, active map[string]bool, includeDocs bool, terms []string, lim boundedGraphLimits, allowStopwordBypass bool) (map[string]bool, []RankedSymbol, []FTSChunkHit, error) {
	seedOIDs, hasExplicitFileSeed, err := sc.queryBoundedSeedFileOIDsCtx(ctx, includeDocs, active, terms, lim.seedFiles, allowStopwordBypass)
	if err != nil {
		return nil, nil, nil, err
	}
	seedSyms, err := sc.queryBoundedExactSeedSymbolsCtx(ctx, includeDocs, seedOIDs, terms, allowStopwordBypass)
	if err != nil {
		return nil, nil, nil, err
	}
	seedOIDs, seedSyms, ftsChunks, err := sc.mergeBoundedFTSSeedsOptsCtx(ctx, prompt, active, hasExplicitFileSeed, includeDocs, seedOIDs, seedSyms, terms, lim.seedFiles, allowStopwordBypass)
	if err != nil {
		return nil, nil, nil, err
	}
	if needBoundedLikeFallbackOpts(seedSyms, ftsChunks, hasExplicitFileSeed, terms, allowStopwordBypass) {
		seedSyms, err = sc.queryBoundedLikeSeedSymbolsCtx(ctx, includeDocs, seedSyms, terms, lim.seedNames, allowStopwordBypass)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return seedOIDs, seedSyms, ftsChunks, nil
}

func (sc *Scope) queryBoundedSeedFileOIDsCtx(ctx context.Context, includeDocs bool, active map[string]bool, terms []string, maxSeedFiles int, allowStopwordBypass bool) (map[string]bool, bool, error) {
	if !allowStopwordBypass {
		return querySeedFileOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, active, terms, maxSeedFiles)
	}
	filtered := filterBoundedQueryTermsOpts(terms, true)
	if len(active) == 0 && len(filtered) == 0 {
		return map[string]bool{}, false, nil
	}
	matched, err := scanSeedFileCandidatesCtx(ctx, sc.DB, sc.Projects, includeDocs, active, filtered)
	if err != nil {
		return nil, false, err
	}
	return collectBoundedSeedFileOIDs(matched, active, filtered, maxSeedFiles)
}

func collectBoundedSeedFileOIDs(matched []FileMeta, active map[string]bool, terms []string, maxSeedFiles int) (map[string]bool, bool, error) {
	oids := map[string]bool{}
	for _, f := range matched {
		if active[f.Path] {
			oids[f.OID] = true
		}
	}
	hasExplicit := false
	for _, f := range matched {
		if !fileMatchesBoundedTerms(f.Path, terms) {
			continue
		}
		if fileMatchesExplicitPath(f.Path, terms) {
			hasExplicit = true
		}
		if len(oids) < maxSeedFiles {
			oids[f.OID] = true
		}
	}
	return oids, hasExplicit, nil
}

func (sc *Scope) queryBoundedExactSeedSymbolsCtx(ctx context.Context, includeDocs bool, seedOIDs map[string]bool, terms []string, allowStopwordBypass bool) ([]RankedSymbol, error) {
	syms, err := queryExactSeedSymbolsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, seedOIDs, terms)
	if err != nil || !allowStopwordBypass {
		return syms, err
	}
	extra := collectBypassedExactNames(terms)
	if len(extra) == 0 {
		return syms, nil
	}
	byName, err := queryExactSymbolsByNameDBCtx(ctx, sc.DB, sc.Projects, includeDocs, extra)
	if err != nil {
		return nil, err
	}
	return mergeAndSortSeedSymbols(append(syms, byName...)), ctx.Err()
}

func collectBypassedExactNames(terms []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range terms {
		tl := strings.ToLower(t)
		if len(t) < 2 || strings.ContainsAny(t, "/.") || !FTSFallbackStopwords[tl] || isQueryStopword(t, len(terms), true) || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) >= maxBoundedSymbolTerms {
			break
		}
	}
	return out
}

func (sc *Scope) queryBoundedLikeSeedSymbolsCtx(ctx context.Context, includeDocs bool, merged []RankedSymbol, terms []string, maxNames int, allowStopwordBypass bool) ([]RankedSymbol, error) {
	if !allowStopwordBypass {
		return queryLikeSeedSymbolsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, merged, terms, maxNames)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	minLikeLen := 4
	if maxNames <= maxBoundedHookSeedNames {
		minLikeLen = HookMinIdentLen
	}
	likeSyms, err := querySeedSymbolsLikeMinLenOptsCtx(ctx, sc.DB, sc.Projects, includeDocs, terms, maxNames, minLikeLen, true)
	if err != nil {
		return nil, err
	}
	return mergeAndSortSeedSymbols(append(merged, likeSyms...)), nil
}

func needBoundedLikeFallback(seedSyms []RankedSymbol, ftsChunks []FTSChunkHit, hasExplicitFileSeed bool, terms []string) bool {
	return needBoundedLikeFallbackOpts(seedSyms, ftsChunks, hasExplicitFileSeed, terms, false)
}

func needBoundedLikeFallbackOpts(seedSyms []RankedSymbol, ftsChunks []FTSChunkHit, hasExplicitFileSeed bool, terms []string, allowStopwordBypass bool) bool {
	if (len(ftsChunks) > 0 && len(seedSyms) > 0) || hasExactIdentMatchOpts(seedSyms, terms, allowStopwordBypass) {
		return false
	}
	return !(hasExplicitFileSeed && len(seedSyms) > 0)
}

func fileMatchesBoundedTerms(filePath string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	pLow := strings.ToLower(filePath)
	baseLow := strings.ToLower(path.Base(filePath))
	stemLow := strings.TrimSuffix(baseLow, strings.ToLower(path.Ext(baseLow)))
	for _, t := range terms {
		tl := strings.ToLower(t)
		if pLow == tl || baseLow == tl || (len(tl) >= 4 && stemLow == tl) {
			return true
		}
	}
	return false
}

func fileMatchesExplicitPath(filePath string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	pLow := strings.ToLower(filePath)
	baseLow := strings.ToLower(path.Base(filePath))
	for _, t := range terms {
		tl := strings.ToLower(t)
		if pLow == tl || baseLow == tl {
			return true
		}
	}
	return false
}

func (sc *Scope) mergeBoundedFTSSeedsCtx(ctx context.Context, prompt string, active map[string]bool, hasExplicitFileSeed, includeDocs bool, seedOIDs map[string]bool, seedSyms []RankedSymbol, terms []string, maxSeedFiles int) (map[string]bool, []RankedSymbol, []FTSChunkHit, error) {
	return sc.mergeBoundedFTSSeedsOptsCtx(ctx, prompt, active, hasExplicitFileSeed, includeDocs, seedOIDs, seedSyms, terms, maxSeedFiles, false)
}

func (sc *Scope) mergeBoundedFTSSeedsOptsCtx(ctx context.Context, prompt string, active map[string]bool, hasExplicitFileSeed, includeDocs bool, seedOIDs map[string]bool, seedSyms []RankedSymbol, terms []string, maxSeedFiles int, allowStopwordBypass bool) (map[string]bool, []RankedSymbol, []FTSChunkHit, error) {
	if len(active) > 0 || hasExplicitFileSeed || hasExactIdentMatchOpts(seedSyms, terms, allowStopwordBypass) {
		return seedOIDs, seedSyms, nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	if sc.ExtractFTSWords == nil || sc.FTSFallbackChunks == nil {
		return seedOIDs, seedSyms, nil, nil
	}
	words := sc.ExtractFTSWords(prompt)
	if len(words) == 0 {
		return seedOIDs, seedSyms, nil, nil
	}
	chunks := sc.FTSFallbackChunks(words, strings.ToLower(prompt))
	if len(chunks) == 0 {
		return seedOIDs, seedSyms, nil, nil
	}
	matchedFiles, err := queryFilesByPathsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, collectUniqueChunkPaths(chunks))
	if err != nil {
		return nil, nil, nil, err
	}
	if seedOIDs == nil {
		seedOIDs = map[string]bool{}
	}
	extraOIDs, keptChunks := addFTSChunkOIDs(chunks, matchedFiles, seedOIDs, maxSeedFiles)
	if len(extraOIDs) == 0 {
		return seedOIDs, seedSyms, keptChunks, nil
	}
	extraSyms, err := querySymbolsByOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, extraOIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	return seedOIDs, append(seedSyms, extraSyms...), keptChunks, nil
}

func collectUniqueChunkPaths(chunks []FTSChunkHit) []string {
	var paths []string
	seen := map[string]bool{}
	for _, h := range chunks {
		if h.Path != "" && !seen[h.Path] {
			seen[h.Path] = true
			paths = append(paths, h.Path)
		}
	}
	return paths
}

func addFTSChunkOIDs(chunks []FTSChunkHit, matchedFiles []FileMeta, seedOIDs map[string]bool, maxSeedFiles int) ([]string, []FTSChunkHit) {
	oidByPath := make(map[string]string, len(matchedFiles))
	for _, f := range matchedFiles {
		oidByPath[f.Path] = f.OID
	}
	var extraOIDs []string
	var kept []FTSChunkHit
	for _, h := range chunks {
		oid := oidByPath[h.Path]
		if oid == "" {
			continue
		}
		if !seedOIDs[oid] {
			if len(seedOIDs) >= maxSeedFiles {
				continue
			}
			seedOIDs[oid] = true
			extraOIDs = append(extraOIDs, oid)
		}
		kept = append(kept, h)
	}
	return extraOIDs, kept
}

func hasExactIdentMatch(seedSyms []RankedSymbol, terms []string) bool {
	return hasExactIdentMatchOpts(seedSyms, terms, false)
}

func hasExactIdentMatchOpts(seedSyms []RankedSymbol, terms []string, allowStopwordBypass bool) bool {
	if len(seedSyms) == 0 {
		return false
	}
	for _, t := range terms {
		tl := strings.ToLower(t)
		if len(tl) < 2 || isQueryStopword(t, len(terms), allowStopwordBypass) {
			continue
		}
		for _, s := range seedSyms {
			if strings.ToLower(s.Name) == tl || strings.ToLower(s.QualName()) == tl {
				return true
			}
		}
	}
	return false
}

const ftsNearestSymWindow = 10

func mapFTSChunksToGraphSeeds(g *Graph, chunks []FTSChunkHit) map[int]float64 {
	if g == nil || len(chunks) == 0 {
		return nil
	}
	seeds := map[int]float64{}
	for rankIdx, h := range chunks {
		idx, ok := matchFTSChunkToSymbol(g.Syms, g.ByPath[h.Path], h)
		if !ok {
			continue
		}
		boost := 2.0 + 10.0/float64(rankIdx+1)
		if boost > seeds[idx] {
			seeds[idx] = boost
		}
	}
	if len(seeds) == 0 {
		return nil
	}
	return seeds
}

func matchFTSChunkToSymbol(syms []RankedSymbol, idxs []int, h FTSChunkHit) (int, bool) {
	if len(idxs) == 0 {
		return 0, false
	}
	if idx, ok := findEnclosingSymbolIdx(syms, idxs, h); ok {
		return idx, true
	}
	return findNearestSymbolIdx(syms, idxs, h, ftsNearestSymWindow)
}

func findEnclosingSymbolIdx(syms []RankedSymbol, idxs []int, h FTSChunkHit) (int, bool) {
	bestIdx := -1
	bestSpan := 0
	bestExactHeading := false
	for _, idx := range idxs {
		s := syms[idx]
		if h.Line < s.StartLine || h.Line > s.EndLine {
			continue
		}
		span := s.EndLine - s.StartLine
		exactHeading := h.Heading != "" && h.Heading == h.Path+" :: "+s.QualName()
		if bestIdx < 0 || span < bestSpan || (span == bestSpan && exactHeading && !bestExactHeading) {
			bestIdx = idx
			bestSpan = span
			bestExactHeading = exactHeading
		}
	}
	return bestIdx, bestIdx >= 0
}

func findNearestSymbolIdx(syms []RankedSymbol, idxs []int, h FTSChunkHit, maxDist int) (int, bool) {
	cStart := h.Line
	cEnd := h.Line + strings.Count(h.Body, "\n")
	bestIdx := -1
	bestDist := maxDist + 1
	bestFollowing := false
	for _, idx := range idxs {
		s := syms[idx]
		dist, following := chunkSymbolDistance(cStart, cEnd, s.StartLine, s.EndLine)
		if dist > maxDist {
			continue
		}
		if bestIdx < 0 || dist < bestDist || (dist == bestDist && following && !bestFollowing) {
			bestIdx = idx
			bestDist = dist
			bestFollowing = following
		}
	}
	return bestIdx, bestIdx >= 0
}

func chunkSymbolDistance(cStart, cEnd, symStart, symEnd int) (int, bool) {
	if cEnd < symStart {
		return symStart - cEnd, true
	}
	if cStart > symEnd {
		return cStart - symEnd, false
	}
	return 0, true
}

func selectFTSPriorityNames(seedSyms []RankedSymbol, chunks []FTSChunkHit, limit int) []string {
	if len(chunks) == 0 || len(seedSyms) == 0 {
		return nil
	}
	byPath := make(map[string][]int, len(seedSyms))
	for i, s := range seedSyms {
		byPath[s.Path] = append(byPath[s.Path], i)
	}
	var out []string
	seen := map[string]bool{}
	for _, h := range chunks {
		idx, ok := matchFTSChunkToSymbol(seedSyms, byPath[h.Path], h)
		if !ok {
			continue
		}
		name := seedSyms[idx].Name
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func (sc *Scope) expandBoundedNeighborhoodCtx(ctx context.Context, includeDocs bool, maxHops int, lim boundedGraphLimits, seedOIDs map[string]bool, seedSyms []RankedSymbol, ftsChunks []FTSChunkHit, terms []string, allowStopwordBypass bool) (map[string]bool, []RawSymRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	allOIDs := cloneBoolMap(seedOIDs)
	priorityNames, otherNames := partitionBoundedPriorityNames(seedSyms, terms, lim.seedNames, allowStopwordBypass)
	if ftsNames := selectFTSPriorityNames(seedSyms, ftsChunks, lim.seedNames); len(ftsNames) > 0 {
		priorityNames = ftsNames
	}
	for _, s := range seedSyms {
		addBoundedOID(allOIDs, s.OID, lim.totalFiles)
	}
	if maxHops <= 0 {
		return allOIDs, nil, nil
	}
	frontierOIDs := SortedMapKeys(allOIDs)
	hop1New, inRefs, err := sc.expandSingleHopCtx(ctx, includeDocs, frontierOIDs, priorityNames, otherNames, allOIDs, lim)
	if err != nil {
		return nil, nil, err
	}
	if maxHops < 2 || len(hop1New) == 0 || len(allOIDs) >= lim.totalFiles {
		return allOIDs, inRefs, nil
	}
	extraIn, err := sc.expandSecondHopCtx(ctx, includeDocs, hop1New, terms, allOIDs, lim, allowStopwordBypass)
	if err != nil {
		return nil, nil, err
	}
	return allOIDs, append(inRefs, extraIn...), nil
}

func (sc *Scope) expandSecondHopCtx(ctx context.Context, includeDocs bool, hop1New, terms []string, allOIDs map[string]bool, lim boundedGraphLimits, allowStopwordBypass bool) ([]RawSymRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(hop1New) > maxBoundedHop2Files {
		hop1New = hop1New[:maxBoundedHop2Files]
	}
	hop1Syms, err := querySymbolsByOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, hop1New)
	if err != nil {
		return nil, err
	}
	pNames, oNames := partitionBoundedPriorityNames(hop1Syms, terms, 24, allowStopwordBypass)
	_, extraIn, err := sc.expandSingleHopCtx(ctx, includeDocs, hop1New, pNames, oNames, allOIDs, lim)
	return extraIn, err
}

func partitionBoundedPriorityNames(syms []RankedSymbol, terms []string, limit int, allowStopwordBypass bool) ([]string, []string) {
	if !allowStopwordBypass {
		return partitionPrioritySymNames(syms, terms, limit)
	}
	seen := map[string]bool{}
	matchers := []func(RankedSymbol, []string) bool{
		func(s RankedSymbol, ts []string) bool { return matchesPromptSymbolNameOpts(s, ts, true) },
		func(s RankedSymbol, ts []string) bool { return matchesPromptTermsOpts(s, ts, true) },
	}
	var priority []string
	for _, fn := range matchers {
		priority = collectMatchingSymNames(syms, terms, limit, seen, fn)
		if len(priority) > 0 {
			break
		}
	}
	if limit > 0 && len(priority) >= limit {
		return priority, nil
	}
	rem := 0
	if limit > 0 {
		rem = limit - len(priority)
	}
	return priority, collectMatchingSymNames(syms, terms, rem, seen, nil)
}

func matchesPromptSymbolNameOpts(s RankedSymbol, terms []string, allowStopwordBypass bool) bool {
	nameLow := strings.ToLower(s.Name)
	if len(terms) == 0 || (len(nameLow) < HookMinIdentLen && strings.HasSuffix(strings.ToLower(s.Path), ".sh")) {
		return false
	}
	qualLow := strings.ToLower(s.QualName())
	for _, t := range terms {
		tl := strings.ToLower(t)
		if tl == "" || strings.Contains(tl, "/") || isQueryStopword(t, len(terms), allowStopwordBypass) {
			continue
		}
		if nameLow == tl || qualLow == tl || (len(tl) >= 4 && (strings.Contains(nameLow, tl) || strings.Contains(qualLow, tl))) {
			return true
		}
	}
	return false
}

func (sc *Scope) expandSingleHopCtx(ctx context.Context, includeDocs bool, fromOIDs, priorityNames, otherNames []string, allOIDs map[string]bool, lim boundedGraphLimits) ([]string, []RawSymRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	outRefs, err := querySymRefsByOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, fromOIDs)
	if err != nil {
		return nil, nil, err
	}
	inOtherNames := otherNames
	if len(priorityNames) > 0 {
		inOtherNames = nil
		outRefs = filterPriorityOutRefs(outRefs, priorityNames)
	}
	inRefs, err := sc.queryPrioritizedInboundRefsCtx(ctx, includeDocs, priorityNames, inOtherNames, lim.inboundRefs)
	if err != nil {
		return nil, nil, err
	}
	outTargets := collectDistinctOutTargetNames(outRefs, lim.seedNames)
	outOIDs, err := queryOIDsBySymbolNamesDBCtx(ctx, sc.DB, sc.Projects, includeDocs, outTargets)
	if err != nil {
		return nil, nil, err
	}
	var added []string
	for _, oid := range outOIDs {
		if !allOIDs[oid] && addBoundedOID(allOIDs, oid, lim.totalFiles) {
			added = append(added, oid)
		}
	}
	for _, r := range inRefs {
		if !allOIDs[r.OID] && addBoundedOID(allOIDs, r.OID, lim.totalFiles) {
			added = append(added, r.OID)
		}
	}
	return added, inRefs, nil
}

func filterPriorityOutRefs(outRefs []RawSymRef, priorityNames []string) []RawSymRef {
	if len(priorityNames) == 0 {
		return outRefs
	}
	pSet := make(map[string]bool, len(priorityNames))
	for _, n := range priorityNames {
		pSet[n] = true
	}
	out := make([]RawSymRef, 0, len(outRefs))
	for _, r := range outRefs {
		if pSet[r.FromSym] {
			out = append(out, r)
			continue
		}
		if dot := strings.LastIndexByte(r.FromSym, '.'); dot >= 0 && pSet[r.FromSym[dot+1:]] {
			out = append(out, r)
		}
	}
	return out
}

func (sc *Scope) queryPrioritizedInboundRefsCtx(ctx context.Context, includeDocs bool, priorityNames, otherNames []string, maxInbound int) ([]RawSymRef, error) {
	var inRefs []RawSymRef
	if len(priorityNames) > 0 {
		refs, err := queryInboundSymRefsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, priorityNames, maxInbound)
		if err != nil {
			return nil, err
		}
		inRefs = append(inRefs, refs...)
	}
	rem := maxInbound - len(inRefs)
	if rem > 0 && len(otherNames) > 0 {
		refs, err := queryInboundSymRefsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, otherNames, rem)
		if err != nil {
			return nil, err
		}
		inRefs = append(inRefs, refs...)
	}
	return inRefs, nil
}

func (sc *Scope) assembleBoundedSymGraphCtx(ctx context.Context, allOIDs map[string]bool, inRefs []RawSymRef, includeDocs bool) (*Graph, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	oidList := SortedMapKeys(allOIDs)
	if len(oidList) == 0 {
		return NewGraphWithMeta(nil, nil, nil), nil
	}
	boundedFiles, err := queryFilesByOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, oidList)
	if err != nil {
		return nil, err
	}
	syms, err := querySymbolsByOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, oidList)
	if err != nil {
		return nil, err
	}
	outRefs, err := querySymRefsByOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, oidList)
	if err != nil {
		return nil, err
	}
	rawRefs := mergeUniqueRawRefs(outRefs, inRefs)
	g := NewGraphWithMeta(syms, boundedFiles, LoadGoModules(sc))
	populateSymGraphRefs(g, rawRefs)
	return g, nil
}
