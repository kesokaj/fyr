package check

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
)

type trackedDocRoute struct {
	file  string
	line  int
	route string
}

// boundaryDriftFindings checks tracked OpenAPI/Markdown route references and
// same-origin client HTTP route calls against tracked production HTTP route
// handlers purely in memory via symgraph (never opening search.db). Both checks
// are presence-gated on tracked code defining >= 1 route boundary_def.
func (k *checker) boundaryDriftFindings() []Finding {
	skip := k.vendoredSkips()
	isMarked := k.noIndexed()
	defByPath, prefixes, clientRefs := k.collectTrackedCodeRoutes(skip, isMarked)
	if len(defByPath) == 0 {
		return nil
	}
	var out []Finding
	out = append(out, k.docRouteDriftFindings(defByPath, prefixes, skip, isMarked)...)
	out = append(out, k.clientRouteDriftFindings(defByPath, prefixes, clientRefs)...)
	return out
}

func (k *checker) docRouteDriftFindings(defByPath, prefixes map[string]map[string]bool, skip []vendoredSkip, isMarked func(string) bool) []Finding {
	docRefs := k.collectTrackedDocRouteRefs(skip, isMarked)
	if len(docRefs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []Finding
	for _, dr := range docRefs {
		if routeMatchesCodeDef(dr.route, defByPath) || routeMatchesPrefixMount(dr.route, prefixes) {
			continue
		}
		dk := fmt.Sprintf("%s\x00%d\x00%s", dr.file, dr.line, dr.route)
		if seen[dk] {
			continue
		}
		seen[dk] = true
		out = append(out, Finding{
			Where: dr.file,
			Line:  dr.line,
			Rule:  "route-drift",
			Text:  fmt.Sprintf("documented route %s has no matching code handler", sanitizeRouteDriftText(dr.route)),
		})
	}
	return out
}

func (k *checker) clientRouteDriftFindings(defByPath, prefixes map[string]map[string]bool, clientRefs []trackedDocRoute) []Finding {
	if len(clientRefs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []Finding
	for _, cr := range clientRefs {
		if routeMatchesCodeDef(cr.route, defByPath) || routeMatchesPrefixMount(cr.route, prefixes) {
			continue
		}
		ck := fmt.Sprintf("%s\x00%d\x00%s", cr.file, cr.line, cr.route)
		if seen[ck] {
			continue
		}
		seen[ck] = true
		out = append(out, Finding{
			Where: cr.file,
			Line:  cr.line,
			Rule:  "client-route-drift",
			Text:  fmt.Sprintf("client route %s has no matching code handler", sanitizeRouteDriftText(cr.route)),
		})
	}
	return out
}

func sanitizeRouteDriftText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r) {
			return '?'
		}
		return r
	}, redact.Redact(s))
}

func (k *checker) collectTrackedCodeRoutes(skip []vendoredSkip, isMarked func(string) bool) (map[string]map[string]bool, map[string]map[string]bool, []trackedDocRoute) {
	defByPath := map[string]map[string]bool{}
	prefixes := map[string]map[string]bool{}
	var clientRefs []trackedDocRoute
	for _, p := range k.tracked {
		if !isRouteDefCodeExt(p) || symgraph.IsTestPath(p) || shouldSkipBoundaryCheckPath(p, skip, isMarked) {
			continue
		}
		data, err := k.readFileBounded(filepath.FromSlash(p), symgraph.MaxFileBytes)
		if err != nil {
			continue
		}
		text := string(data)
		addCodeFileRouteDefsText(defByPath, p, text)
		addCodeFilePrefixMounts(prefixes, p, text)
		clientRefs = appendClientFileRouteRefsText(clientRefs, p, text)
	}
	return defByPath, prefixes, clientRefs
}

func addCodeFilePrefixMounts(prefixes map[string]map[string]bool, p, text string) {
	for _, spec := range symgraph.ExtractRoutePrefixMounts(p, text) {
		method, prefix, ok := strings.Cut(spec, ":")
		if !ok {
			continue
		}
		if prefixes[prefix] == nil {
			prefixes[prefix] = map[string]bool{}
		}
		prefixes[prefix][method] = true
	}
}

func routeMatchesPrefixMount(route string, prefixes map[string]map[string]bool) bool {
	if len(prefixes) == 0 {
		return false
	}
	method, routePath, ok := strings.Cut(route, ":")
	if !ok {
		return false
	}
	for prefix, methods := range prefixes {
		if routePathMatchesPrefix(routePath, prefix) && routeMethodMatches(method, methods) {
			return true
		}
	}
	return false
}

func routePathMatchesPrefix(wantPath, prefix string) bool {
	pTrim, wTrim := strings.Trim(prefix, "/"), strings.Trim(wantPath, "/")
	if pTrim == "" || wTrim == "" {
		return false
	}
	pSegs, wSegs := strings.Split(pTrim, "/"), strings.Split(wTrim, "/")
	return len(wSegs) >= len(pSegs) && routeSegmentsMatch(wSegs, pSegs)
}

func routeSegmentsMatch(wantSegs, patSegs []string) bool {
	for i := range patSegs {
		if patSegs[i] == "{param}" {
			if wantSegs[i] == "" {
				return false
			}
			continue
		}
		if wantSegs[i] != patSegs[i] {
			return false
		}
	}
	return true
}

func addCodeFileRouteDefsText(defByPath map[string]map[string]bool, p, text string) {
	for _, r := range symgraph.ExtractRouteRefs(p, text) {
		if r.Kind != symgraph.KindBoundaryDef || r.ToPkg != "route" {
			continue
		}
		method, routePath, ok := strings.Cut(r.ToName, ":")
		if !ok {
			continue
		}
		if defByPath[routePath] == nil {
			defByPath[routePath] = map[string]bool{}
		}
		defByPath[routePath][method] = true
	}
}

func appendClientFileRouteRefsText(out []trackedDocRoute, p, text string) []trackedDocRoute {
	for _, r := range symgraph.ExtractRootRelativeClientRouteRefs(p, text) {
		if r.Kind != symgraph.KindBoundaryRef || r.ToPkg != "route" {
			continue
		}
		_, routePath, ok := strings.Cut(r.ToName, ":")
		if !ok || routePath == "/" {
			continue
		}
		out = append(out, trackedDocRoute{file: p, line: r.Line, route: r.ToName})
	}
	return out
}

func (k *checker) collectTrackedDocRouteRefs(skip []vendoredSkip, isMarked func(string) bool) []trackedDocRoute {
	var out []trackedDocRoute
	for _, p := range k.tracked {
		if !isRouteDocExt(p) || notInRuleA[p] || shouldSkipBoundaryCheckPath(p, skip, isMarked) {
			continue
		}
		data, err := k.readFileBounded(filepath.FromSlash(p), symgraph.MaxFileBytes)
		if err != nil {
			continue
		}
		for _, r := range symgraph.ExtractRouteRefs(p, string(data)) {
			if r.Kind != symgraph.KindDocRef || r.ToPkg != "route" {
				continue
			}
			out = append(out, trackedDocRoute{file: p, line: r.Line, route: r.ToName})
		}
	}
	return out
}

func shouldSkipBoundaryCheckPath(p string, skip []vendoredSkip, isMarked func(string) bool) bool {
	if symgraph.IsExcludedASTPath(p) || harness.SecretShaped(path.Base(p)) || isMarked(path.Dir(p)) {
		return true
	}
	for _, s := range skip {
		if strings.HasPrefix(p, s.prefix) && (!s.fork || p != s.prefix+"SKILL.md") {
			return true
		}
	}
	return false
}

func isRouteDefCodeExt(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".py":
		return true
	}
	return false
}

func isRouteDocExt(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".yaml", ".yml", ".json", ".md", ".mdx":
		return true
	}
	return false
}

func routeMatchesCodeDef(route string, defByPath map[string]map[string]bool) bool {
	method, routePath, ok := strings.Cut(route, ":")
	if !ok {
		return false
	}
	if routeMethodMatches(method, defByPath[routePath]) {
		return true
	}
	for defPath, methods := range defByPath {
		if routePathMatchesPattern(routePath, defPath) && routeMethodMatches(method, methods) {
			return true
		}
	}
	return false
}

func routeMethodMatches(method string, methods map[string]bool) bool {
	if len(methods) == 0 {
		return false
	}
	return methods[method] || methods["ANY"] || method == "ANY"
}

func routePathMatchesPattern(wantPath, defPath string) bool {
	if !strings.Contains(defPath, "{param}") {
		return false
	}
	wTrim := strings.Trim(wantPath, "/")
	if wTrim == "" {
		return false
	}
	wSegs, dSegs := strings.Split(wTrim, "/"), strings.Split(strings.Trim(defPath, "/"), "/")
	return len(wSegs) == len(dSegs) && routeSegmentsMatch(wSegs, dSegs)
}
