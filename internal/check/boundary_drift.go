package check

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
)

type trackedDocRoute struct {
	file  string
	line  int
	route string
}

// boundaryDriftFindings checks tracked OpenAPI and Markdown route references
// against tracked production HTTP route handlers purely in memory via symgraph
// (never opening search.db). It is presence-gated: it emits zero findings
// unless tracked code defines >= 1 route boundary_def AND tracked docs/OpenAPI
// declare >= 1 route doc_ref.
func (k *checker) boundaryDriftFindings() []Finding {
	skip := k.vendoredSkips()
	isMarked := k.noIndexed()
	defByPath := k.collectTrackedCodeRouteDefs(skip, isMarked)
	if len(defByPath) == 0 {
		return nil
	}
	docRefs := k.collectTrackedDocRouteRefs(skip, isMarked)
	if len(docRefs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []Finding
	for _, dr := range docRefs {
		if routeMatchesCodeDef(dr.route, defByPath) {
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

func sanitizeRouteDriftText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r) {
			return '?'
		}
		return r
	}, redact.Redact(s))
}

func (k *checker) collectTrackedCodeRouteDefs(skip []vendoredSkip, isMarked func(string) bool) map[string]map[string]bool {
	defByPath := map[string]map[string]bool{}
	for _, p := range k.tracked {
		if !isRouteDefCodeExt(p) || symgraph.IsTestPath(p) || shouldSkipBoundaryCheckPath(p, skip, isMarked) {
			continue
		}
		k.addCodeFileRouteDefs(defByPath, p)
	}
	return defByPath
}

func (k *checker) addCodeFileRouteDefs(defByPath map[string]map[string]bool, p string) {
	data, err := k.readFileBounded(filepath.FromSlash(p), symgraph.MaxFileBytes)
	if err != nil {
		return
	}
	for _, r := range symgraph.ExtractRouteRefs(p, string(data)) {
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
	if symgraph.IsExcludedASTPath(p) || isMarked(path.Dir(p)) {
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
	methods := defByPath[routePath]
	if len(methods) == 0 {
		return false
	}
	return methods[method] || methods["ANY"] || method == "ANY"
}
