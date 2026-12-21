package symgraph

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/cochange"
	"github.com/kesokaj/fyr/internal/redact"
)

const (
	// DefaultImpactMaxHops bounds reverse/boundary BFS depth in FindImpact.
	DefaultImpactMaxHops = 4
	// DefaultImpactDecay multiplies confidence on each hop beyond hop 1.
	DefaultImpactDecay = 0.55
	// DefaultImpactMinConf drops candidates below this decayed confidence.
	DefaultImpactMinConf = 0.20
	// DefaultImpactMaxItems caps each output bucket before marking truncated.
	DefaultImpactMaxItems = 50
	// DefaultImpactGitMinProb is the default minimum directional P(B|A) for git_cochange.
	DefaultImpactGitMinProb = 0.60
)

// ImpactOptions configures weighted blast-radius impact analysis.
type ImpactOptions struct {
	Target      string
	Targets     []string
	DiffBase    string
	MaxHops     int
	Decay       float64
	MinConf     float64
	MaxItems    int
	MinGitProb  float64
	MinGitCo    int
	JSON        bool
	BrainRefs   func(target string) []LinkedRecord
	ExcludePath func(path string) bool
}

// ImpactItem is one impacted code, contract, doc/spec, or test node.
type ImpactItem struct {
	Path       string  `json:"path"`
	Symbol     string  `json:"symbol,omitempty"`
	Via        string  `json:"via"`
	Confidence float64 `json:"confidence"`
	Hops       int     `json:"hops"`
}

// GitCoChangeItem is one flat 1-hop historical git co-change neighbor.
type GitCoChangeItem struct {
	Path          string  `json:"path"`
	Prob          float64 `json:"prob"`
	CoCommits     int     `json:"co_commits"`
	CommitsTarget int     `json:"commits_target"`
}

// ImpactResult is the structured blast-radius result emitted by FindImpact.
type ImpactResult struct {
	Targets        []string          `json:"targets"`
	StaticContract []ImpactItem      `json:"static_contract"`
	DocsSpecs      []ImpactItem      `json:"docs_specs"`
	GitCoChange    []GitCoChangeItem `json:"git_cochange"`
	Tests          []ImpactItem      `json:"tests"`
	Truncated      bool              `json:"truncated"`
}

// FindImpact computes confidence-decayed multi-hop reverse + virtual-boundary
// impact plus flat 1-hop git_cochange neighbors and writes text or JSON to out.
func (sc *Scope) FindImpact(o ImpactOptions, out io.Writer) error {
	res, err := sc.ComputeImpact(o)
	if err != nil {
		return err
	}
	if o.JSON {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		return enc.Encode(res)
	}
	return renderImpactText(res, out)
}

// ComputeImpact computes the structured ImpactResult for o without writing output.
func (sc *Scope) ComputeImpact(o ImpactOptions) (ImpactResult, error) {
	cfg := normalizeImpactOptions(o)
	res := emptyImpactResult()
	targets, fromDiff, err := sc.resolveImpactInputTargets(cfg)
	if err != nil || (fromDiff && len(targets) == 0) {
		return res, err
	}
	g, err := sc.LoadSymGraphOpts(true)
	if err != nil {
		return res, err
	}
	seedSyms, targetPaths, matchedPaths, err := sc.resolveImpactSeeds(g, targets, fromDiff)
	if err != nil {
		return res, err
	}
	res.Targets = matchedPaths
	if len(targetPaths) == 0 && len(seedSyms) == 0 {
		return res, nil
	}
	staticItems, docItems, testItems := g.traverseImpact(seedSyms, targetPaths, cfg)
	docItems = sc.appendLinkedSpecImpacts(docItems, targetPaths, cfg.BrainRefs)
	gitItems, err := sc.queryFlatGitCoChange(targetPaths, cfg.MinGitCo, cfg.MinGitProb, cfg.ExcludePath)
	if err != nil {
		return res, err
	}
	testItems = appendColocatedTestImpacts(g, targetPaths, gitItems, testItems, cfg)

	var t1, t2, t3, t4 bool
	res.StaticContract, t1 = finalizeImpactItems(staticItems, cfg.MaxItems, false)
	res.DocsSpecs, t2 = finalizeImpactItems(docItems, cfg.MaxItems, true)
	res.Tests, t3 = finalizeImpactItems(testItems, cfg.MaxItems, true)
	res.GitCoChange, t4 = finalizeGitCoChangeItems(gitItems, cfg.MaxItems)
	res.Truncated = t1 || t2 || t3 || t4
	sanitizeImpactResult(&res)
	return res, nil
}

func normalizeImpactOptions(o ImpactOptions) ImpactOptions {
	if o.MaxHops <= 0 {
		o.MaxHops = DefaultImpactMaxHops
	}
	if o.Decay <= 0 || o.Decay > 1 {
		o.Decay = DefaultImpactDecay
	}
	if o.MinConf <= 0 {
		o.MinConf = DefaultImpactMinConf
	}
	if o.MaxItems <= 0 {
		o.MaxItems = DefaultImpactMaxItems
	}
	if o.MinGitProb <= 0 {
		o.MinGitProb = DefaultImpactGitMinProb
	}
	if o.MinGitCo <= 0 {
		o.MinGitCo = cochange.MinCoCommits
	}
	return o
}

func emptyImpactResult() ImpactResult {
	return ImpactResult{
		Targets:        []string{},
		StaticContract: []ImpactItem{},
		DocsSpecs:      []ImpactItem{},
		GitCoChange:    []GitCoChangeItem{},
		Tests:          []ImpactItem{},
	}
}

func (sc *Scope) resolveImpactSeeds(g *Graph, targets []string, fromDiff bool) (map[int]bool, map[string]bool, []string, error) {
	seedSyms := map[int]bool{}
	targetPaths := map[string]bool{}
	allPaths := collectGraphAllPaths(g)
	for _, raw := range targets {
		if err := sc.resolveOneImpactTarget(g, allPaths, raw, fromDiff, seedSyms, targetPaths); err != nil {
			return nil, nil, nil, err
		}
	}
	return seedSyms, targetPaths, SortedMapKeys(targetPaths), nil
}

func (sc *Scope) resolveOneImpactTarget(g *Graph, allPaths map[string]bool, raw string, fromDiff bool, seedSyms map[int]bool, targetPaths map[string]bool) error {
	norm := sc.NormalizePath(raw)
	if matchGraphFilePaths(g, allPaths, norm, fromDiff, seedSyms, targetPaths) {
		return nil
	}
	if fromDiff {
		targetPaths[norm] = true
		return nil
	}
	if syms := g.matchSymbolNodes(raw); len(syms) > 0 {
		for _, idx := range syms {
			seedSyms[idx] = true
			targetPaths[g.Syms[idx].Path] = true
		}
		return nil
	}
	if sc.hasGitCoChangePath(norm) {
		targetPaths[norm] = true
		return nil
	}
	return fmt.Errorf("search: no indexed file or symbol matching %q", raw)
}

func collectGraphAllPaths(g *Graph) map[string]bool {
	out := map[string]bool{}
	for _, f := range g.Files {
		out[f.Path] = true
	}
	for p := range g.ByPath {
		out[p] = true
	}
	for _, e := range g.BoundaryEdges {
		out[e.FromPath] = true
		out[e.ToPath] = true
	}
	return out
}

func matchGraphFilePaths(g *Graph, allPaths map[string]bool, norm string, fromDiff bool, seedSyms map[int]bool, targetPaths map[string]bool) bool {
	if allPaths[norm] {
		addImpactSeedPath(g, norm, seedSyms, targetPaths)
		return true
	}
	if fromDiff {
		return false
	}
	matched := false
	for p := range allPaths {
		if strings.HasSuffix(p, "/"+norm) {
			matched = true
			addImpactSeedPath(g, p, seedSyms, targetPaths)
		}
	}
	return matched
}

func addImpactSeedPath(g *Graph, p string, seedSyms map[int]bool, targetPaths map[string]bool) {
	targetPaths[p] = true
	for _, idx := range g.ByPath[p] {
		seedSyms[idx] = true
	}
}

type impactStep struct {
	symIdx int
	path   string
	conf   float64
	hops   int
}

type impactTraversal struct {
	g           *Graph
	cfg         ImpactOptions
	seedSyms    map[int]bool
	targetPaths map[string]bool
	boundaryBy  map[string][]BoundaryEdge
	importInBy  map[string][]ResolvedImportEdge
	bestSym     map[int]float64
	bestFile    map[string]float64
	queue       []impactStep
	staticItems []ImpactItem
	docItems    []ImpactItem
	testItems   []ImpactItem
}

func (g *Graph) traverseImpact(seedSyms map[int]bool, targetPaths map[string]bool, cfg ImpactOptions) ([]ImpactItem, []ImpactItem, []ImpactItem) {
	tr := &impactTraversal{
		g: g, cfg: cfg, seedSyms: seedSyms, targetPaths: targetPaths,
		boundaryBy: indexBoundaryEdgesByPath(g.BoundaryEdges),
		importInBy: indexImportEdgesByTarget(g.ImportEdges),
		bestSym:    make(map[int]float64, len(seedSyms)*2),
		bestFile:   make(map[string]float64, len(targetPaths)*2),
	}
	for _, idx := range sortedIntMapKeys(seedSyms) {
		tr.bestSym[idx] = 1.0
		tr.queue = append(tr.queue, impactStep{symIdx: idx, path: g.Syms[idx].Path, conf: 1.0, hops: 0})
	}
	for _, p := range SortedMapKeys(targetPaths) {
		tr.bestFile[p] = 1.0
		tr.queue = append(tr.queue, impactStep{symIdx: -1, path: p, conf: 1.0, hops: 0})
	}
	for len(tr.queue) > 0 {
		cur := tr.queue[0]
		tr.queue = tr.queue[1:]
		if cur.hops >= cfg.MaxHops {
			continue
		}
		if cur.symIdx >= 0 {
			tr.expandSymbolIn(cur)
		} else {
			tr.expandFileNeighbors(cur)
		}
	}
	return tr.staticItems, tr.docItems, tr.testItems
}

func (tr *impactTraversal) expandSymbolIn(cur impactStep) {
	for _, e := range tr.g.In[cur.symIdx] {
		nextConf := nextImpactConfidence(cur.conf, cur.hops, impactEdgeWeight(e.Weight, e.Kind), tr.cfg.Decay)
		if nextConf < tr.cfg.MinConf {
			continue
		}
		tr.stepSymbolEdge(cur, e, nextConf, cur.hops+1)
	}
}

func (tr *impactTraversal) stepSymbolEdge(cur impactStep, e Edge, nextConf float64, nextHops int) {
	via := impactViaForEdge(e, tr.g.Syms[cur.symIdx].Path, tr.boundaryBy)
	if e.FromIdx < 0 {
		if e.FromPath != "" && !tr.targetPaths[e.FromPath] {
			tr.recordItem(e.FromPath, "", via, e.Kind == KindDocRef, nextConf, nextHops)
			tr.enqueueFile(e.FromPath, nextConf, nextHops)
		}
		return
	}
	if tr.seedSyms[e.FromIdx] {
		return
	}
	caller := tr.g.Syms[e.FromIdx]
	if isExcludedImpactPeer(caller.Path, tr.cfg.ExcludePath) {
		return
	}
	tr.recordItem(caller.Path, caller.QualName(), via, e.Kind == KindDocRef, nextConf, nextHops)
	if nextConf > tr.bestSym[e.FromIdx]+1e-9 && !isImpactDocPath(caller.Path) {
		tr.bestSym[e.FromIdx] = nextConf
		tr.queue = append(tr.queue, impactStep{symIdx: e.FromIdx, path: caller.Path, conf: nextConf, hops: nextHops})
	}
	tr.enqueueFile(caller.Path, nextConf, nextHops)
}

func (tr *impactTraversal) expandFileNeighbors(cur impactStep) {
	if cur.hops > 0 && isImpactDocPath(cur.path) {
		return
	}
	tr.expandFileBoundaries(cur)
	tr.expandFileImports(cur)
}

func (tr *impactTraversal) expandFileBoundaries(cur impactStep) {
	for _, be := range tr.boundaryBy[cur.path] {
		peer := boundaryPeerPath(be, cur.path)
		if peer == "" || tr.targetPaths[peer] {
			continue
		}
		nextConf := nextImpactConfidence(cur.conf, cur.hops, impactEdgeWeight(be.Weight, be.EdgeKind), tr.cfg.Decay)
		if nextConf < tr.cfg.MinConf {
			continue
		}
		sym := boundaryPeerSym(be, cur.path)
		isDoc := be.EdgeKind == KindDocRef && peer == be.FromPath
		tr.recordItem(peer, sym, be.NodeKind+":"+be.NodeName, isDoc, nextConf, cur.hops+1)
		tr.enqueueFile(peer, nextConf, cur.hops+1)
		if !isImpactDocPath(peer) {
			tr.enqueueFileSyms(peer, sym, nextConf, cur.hops+1)
		}
	}
}

func (tr *impactTraversal) expandFileImports(cur impactStep) {
	for _, ie := range tr.importInBy[cur.path] {
		if ie.FromPath == "" || tr.targetPaths[ie.FromPath] {
			continue
		}
		nextConf := nextImpactConfidence(cur.conf, cur.hops, 1.0, tr.cfg.Decay)
		if nextConf < tr.cfg.MinConf {
			continue
		}
		tr.recordItem(ie.FromPath, "", "import", false, nextConf, cur.hops+1)
		tr.enqueueFile(ie.FromPath, nextConf, cur.hops+1)
	}
}

func (tr *impactTraversal) enqueueFile(p string, conf float64, hops int) {
	if p == "" || isImpactDocPath(p) || isExcludedImpactPeer(p, tr.cfg.ExcludePath) || conf <= tr.bestFile[p]+1e-9 {
		return
	}
	tr.bestFile[p] = conf
	tr.queue = append(tr.queue, impactStep{symIdx: -1, path: p, conf: conf, hops: hops})
}

func (tr *impactTraversal) enqueueFileSyms(filePath, preferredSym string, conf float64, hops int) {
	if isExcludedImpactPeer(filePath, tr.cfg.ExcludePath) {
		return
	}
	for _, idx := range tr.g.ByPath[filePath] {
		if tr.seedSyms[idx] || conf <= tr.bestSym[idx]+1e-9 {
			continue
		}
		if !impactSymMatchesPreferred(tr.g.Syms[idx], preferredSym) {
			continue
		}
		tr.bestSym[idx] = conf
		tr.queue = append(tr.queue, impactStep{symIdx: idx, path: filePath, conf: conf, hops: hops})
	}
}

func impactSymMatchesPreferred(s RankedSymbol, preferred string) bool {
	if preferred == "" || strings.HasPrefix(preferred, "<") {
		return true
	}
	return s.Name == preferred || s.QualName() == preferred
}

func (tr *impactTraversal) recordItem(filePath, sym, via string, isDocEdge bool, conf float64, hops int) {
	if isExcludedImpactPeer(filePath, tr.cfg.ExcludePath) {
		return
	}
	item := ImpactItem{
		Path:       filePath,
		Symbol:     cleanImpactSymbol(sym),
		Via:        via,
		Confidence: RoundSignal4(conf),
		Hops:       hops,
	}
	switch {
	case IsTestPath(filePath):
		tr.testItems = append(tr.testItems, item)
	case isDocEdge || isImpactDocPath(filePath):
		tr.docItems = append(tr.docItems, item)
	default:
		tr.staticItems = append(tr.staticItems, item)
	}
}

func cleanImpactSymbol(sym string) string {
	if strings.HasPrefix(sym, "<") && strings.HasSuffix(sym, ">") {
		return ""
	}
	return sym
}

func nextImpactConfidence(prevConf float64, prevHops int, edgeWeight, decay float64) float64 {
	if prevHops == 0 {
		return edgeWeight
	}
	return prevConf * edgeWeight * decay
}

func impactEdgeWeight(w float64, kind string) float64 {
	if w > 0 && w <= 1.0 {
		return w
	}
	switch kind {
	case KindBoundaryRef:
		return WeightBoundaryEdge
	case KindDocRef:
		return WeightBoundaryDocEdge
	case "iface_call", "implements":
		return WeightInferred
	default:
		return WeightExtracted
	}
}

func impactViaForEdge(e Edge, toPath string, boundaryBy map[string][]BoundaryEdge) string {
	if e.Kind == KindBoundaryRef || e.Kind == KindDocRef {
		if via := matchBoundaryEdgeVia(boundaryBy[toPath], e, toPath); via != "" {
			return via
		}
	}
	if e.Kind == "" {
		return "call"
	}
	return e.Kind
}

func boundaryPeerSym(e BoundaryEdge, self string) string {
	if e.FromPath == self {
		return cleanImpactSymbol(e.ToSym)
	}
	return cleanImpactSymbol(e.FromSym)
}

func isImpactDocPath(p string) bool {
	if IsDocPath(p) {
		return true
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".yaml", ".yml", ".json":
		return true
	}
	return false
}

func indexBoundaryEdgesByPath(edges []BoundaryEdge) map[string][]BoundaryEdge {
	out := make(map[string][]BoundaryEdge, len(edges)*2)
	for _, e := range edges {
		out[e.FromPath] = append(out[e.FromPath], e)
		out[e.ToPath] = append(out[e.ToPath], e)
	}
	return out
}

func indexImportEdgesByTarget(edges []ResolvedImportEdge) map[string][]ResolvedImportEdge {
	out := map[string][]ResolvedImportEdge{}
	for _, e := range edges {
		if e.ToPath != "" {
			out[e.ToPath] = append(out[e.ToPath], e)
		}
	}
	return out
}

func sortedIntMapKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

func finalizeImpactItems(items []ImpactItem, maxItems int, dedupByPath bool) ([]ImpactItem, bool) {
	if len(items) == 0 {
		return []ImpactItem{}, false
	}
	best := dedupImpactItems(items, dedupByPath)
	if !dedupByPath {
		dropRedundantSymlessImpactItems(best)
	}
	out := make([]ImpactItem, 0, len(best))
	for _, it := range best {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return impactItemBetter(out[i], out[j]) })
	if maxItems > 0 && len(out) > maxItems {
		return out[:maxItems], true
	}
	return out, false
}

func dedupImpactItems(items []ImpactItem, dedupByPath bool) map[string]ImpactItem {
	best := make(map[string]ImpactItem, len(items))
	for _, it := range items {
		k := it.Path
		if !dedupByPath {
			k = it.Path + "\x00" + it.Symbol
		}
		if cur, ok := best[k]; !ok || impactItemBetter(it, cur) {
			best[k] = it
		}
	}
	return best
}

func dropRedundantSymlessImpactItems(best map[string]ImpactItem) {
	bestNamed := map[string]float64{}
	for _, it := range best {
		if it.Symbol != "" && it.Confidence > bestNamed[it.Path] {
			bestNamed[it.Path] = it.Confidence
		}
	}
	for k, it := range best {
		if it.Symbol == "" && bestNamed[it.Path] > 0 && bestNamed[it.Path] >= it.Confidence-1e-9 {
			delete(best, k)
		}
	}
}

func impactItemBetter(a, b ImpactItem) bool {
	if a.Confidence != b.Confidence {
		return a.Confidence > b.Confidence
	}
	if a.Hops != b.Hops {
		return a.Hops < b.Hops
	}
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	if a.Symbol != b.Symbol {
		return a.Symbol < b.Symbol
	}
	return a.Via < b.Via
}

func sanitizeImpactText(s string) string {
	return sanitizeSymbolText(redact.Redact(s), false)
}

func sanitizeImpactResult(res *ImpactResult) {
	for i := range res.Targets {
		res.Targets[i] = sanitizeImpactText(res.Targets[i])
	}
	sanitizeImpactItems(res.StaticContract)
	sanitizeImpactItems(res.DocsSpecs)
	sanitizeImpactItems(res.Tests)
	for i := range res.GitCoChange {
		res.GitCoChange[i].Path = sanitizeImpactText(res.GitCoChange[i].Path)
	}
}

func sanitizeImpactItems(items []ImpactItem) {
	for i := range items {
		items[i].Path = sanitizeImpactText(items[i].Path)
		items[i].Symbol = sanitizeImpactText(items[i].Symbol)
		items[i].Via = sanitizeImpactText(items[i].Via)
	}
}
