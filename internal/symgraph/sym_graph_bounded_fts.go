package symgraph

import (
	"context"
	"strings"
)

const ftsNearestSymWindow = 10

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
