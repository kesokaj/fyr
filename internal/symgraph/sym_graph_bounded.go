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
	quals, remTerms := splitQualifiedQueryTokens(prompt)
	terms := ParseQueryTerms(prompt)
	seedOIDs, seedSyms, ftsChunks, err := sc.collectBoundedSeedsCtx(ctx, prompt, active, includeDocs, terms, quals, remTerms, lim, allowStopwordBypass)
	if err != nil {
		return nil, nil, err
	}
	if len(seedOIDs) == 0 && len(seedSyms) == 0 {
		return NewGraphWithMeta(nil, nil, nil), nil, nil
	}
	expandTerms := appendQualifiedBareTerms(terms, quals)
	allOIDs, inRefs, err := sc.expandBoundedNeighborhoodCtx(ctx, includeDocs, maxHops, lim, seedOIDs, seedSyms, ftsChunks, expandTerms, allowStopwordBypass)
	if err != nil {
		return nil, nil, err
	}
	g, err := sc.assembleBoundedSymGraphCtx(ctx, allOIDs, inRefs, includeDocs)
	if err != nil {
		return nil, nil, err
	}
	return g, mapFTSChunksToGraphSeeds(g, ftsChunks), nil
}

func (sc *Scope) collectBoundedSeedsCtx(ctx context.Context, prompt string, active map[string]bool, includeDocs bool, terms []string, quals []qualifiedSymQuery, remTerms []string, lim boundedGraphLimits, allowStopwordBypass bool) (map[string]bool, []RankedSymbol, []FTSChunkHit, error) {
	seedTerms := terms
	if len(quals) > 0 {
		seedTerms = remTerms
	}
	seedOIDs, hasExplicitFileSeed, err := querySeedFileOIDsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, active, seedTerms, lim.seedFiles, allowStopwordBypass)
	if err != nil {
		return nil, nil, nil, err
	}
	seedSyms, err := sc.queryBoundedExactSeedSymbolsCtx(ctx, includeDocs, seedOIDs, quals, seedTerms, allowStopwordBypass)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(quals) > 0 && len(remTerms) == 0 {
		return seedOIDs, seedSyms, nil, nil
	}
	seedOIDs, seedSyms, ftsChunks, err := sc.mergeBoundedFTSSeedsOptsCtx(ctx, prompt, active, hasExplicitFileSeed, includeDocs, seedOIDs, seedSyms, seedTerms, lim.seedFiles, allowStopwordBypass)
	if err != nil {
		return nil, nil, nil, err
	}
	if needBoundedLikeFallbackOpts(seedSyms, ftsChunks, hasExplicitFileSeed, seedTerms, allowStopwordBypass) {
		seedSyms, err = queryLikeSeedSymbolsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, seedSyms, seedTerms, lim.seedNames, allowStopwordBypass)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(quals) > 0 {
			seedSyms = filterExactSeedSymbolsByQualifiedTerms(seedSyms, quals, remTerms)
		}
	}
	return seedOIDs, seedSyms, ftsChunks, nil
}

func (sc *Scope) queryBoundedExactSeedSymbolsCtx(ctx context.Context, includeDocs bool, seedOIDs map[string]bool, quals []qualifiedSymQuery, terms []string, allowStopwordBypass bool) ([]RankedSymbol, error) {
	syms, err := queryExactSeedSymbolsDBCtx(ctx, sc.DB, sc.Projects, includeDocs, seedOIDs, quals, terms)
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
	byName = filterExactSeedSymbolsByQualifiedTerms(byName, quals, terms)
	return mergeAndSortSeedSymbols(append(syms, byName...)), ctx.Err()
}

func appendQualifiedBareTerms(terms []string, quals []qualifiedSymQuery) []string {
	if len(quals) == 0 {
		return terms
	}
	out := append([]string(nil), terms...)
	seen := make(map[string]bool, len(out)+len(quals))
	for _, t := range out {
		seen[t] = true
	}
	for _, q := range quals {
		if q.bareName != "" && !seen[q.bareName] {
			seen[q.bareName] = true
			out = append(out, q.bareName)
		}
	}
	return out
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
