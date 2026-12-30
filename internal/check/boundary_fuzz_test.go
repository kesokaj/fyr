package check

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/kesokaj/fyr/internal/symgraph"
)

type routePatternFuzzSeed struct {
	method   string
	wantPath string
	pattern  string
	yamlSpec string
}

func routePatternFuzzSeeds() []routePatternFuzzSeed {
	const basicYAML = "openapi: 3.0.3\npaths:\n  /:\n    get:\n      summary: Root\n  /api/v1/users/{id}:\n    get:\n      summary: Get\n    delete:\n      summary: Delete\n"
	const blockYAML = "openapi: 3.0.3\npaths:\n  /api/v1/orders/{id}:cancel:\n    post:\n      description: |\n        get:\n          summary: fake\n        /fake/block:\n          put:\n            summary: fake\n"
	const extYAML = "openapi: 3.0.3\npaths:\n  x-internal:\n    /fake/nested:\n      get:\n        summary: skip\n  '/v2/items/{item_id}':\n    patch:\n      summary: Patch\n"
	const listBlockYAML = "swagger: '2.0'\npaths:\n  /v1/notes:\n    get:\n      parameters:\n        - description: >-\n            post:\n              summary: fake\n    post:\n      summary: Create\n"
	const noHeaderYAML = "paths:\n  /api/v1/ignored:\n    get:\n      summary: No header\n"

	return []routePatternFuzzSeed{
		// Empty root "/" vs "/{param}" and empty strings.
		{"GET", "/", "/{param}", basicYAML},
		{"GET", "", "/{param}", ""},
		{"GET", "///", "/{param}", basicYAML},
		{"GET", "/", "/", basicYAML},
		{"GET", "/42", "/{param}", basicYAML},
		// Parameterized mounts and sub-router prefixes.
		{"GET", "/orgs/acme/projects", "/orgs/{param}", basicYAML},
		{"GET", "/orgs/acme", "/orgs/{param}", blockYAML},
		{"GET", "/orgs", "/orgs/{param}", extYAML},
		{"POST", "/teams/core/members", "/teams/{param}", listBlockYAML},
		{"ANY", "/v1/acme/invoices", "/v1/{param}", basicYAML},
		{"GET", "/v2/tenant/notes/", "/v2/{param}/", extYAML},
		// Colon, brace, angle, template, and inline params.
		{"GET", "/api/v1/users/:userId", "/api/v1/users/{id}", basicYAML},
		{"DELETE", "/items/<int:item_id>/tags/<tag>", "/items/{id}/tags/{tag}", blockYAML},
		{"PUT", "/users/${user.id}/profile/", "/users/{param}/profile", extYAML},
		{"POST", "/v1/orders/{id}:cancel", "/v1/orders/{param}:cancel", blockYAML},
		{"PATCH", "https://api.example.com/v1/items/%s?dry=1#top", "/v1/items/{param}", listBlockYAML},
		// Trailing slashes, double slashes, methods, and invalid inputs.
		{"", "GET /api/v1/users/{id}/", "/api/v1/users/{param}/", basicYAML},
		{"all", "/health/", "/health", noHeaderYAML},
		{"GET", "/a//b", "/a/{param}/b", ""},
		{"GET", "/has spaces/bad", "/{param}", "openapi: 3.0.3\npaths:\n  \"/bad path\":\n    get:\n      summary: bad\n"},
		{"INVALID", "/v1/users", "/v1/{param}", "openapi: 3.0.3\npaths:\n  /v1/ok:\n    options:\n      summary: opts\n    head:\n      summary: hd\n"},
		{"GET", "/v1/ctrl\x00\x07\u202e/path", "/v1/{param}/path", "openapi: 3.0.3\npaths:\n  /v1/a:\n    get:\n      responses:\n        '200':\n          properties:\n            delete:\n              type: string\n"},
		{"HEAD", "/v1/a/b/c", "/v1/{param}/c", "openapi: 3.0.3\npaths:\n  /:\n    put:\n      summary: Root put\ncomponents:\n  schemas:\n    /not/a/path:\n      get:\n        summary: outside paths\n"},
	}
}

func assertRawRoutePatternInvariants(t *testing.T, wantPath, pattern string) {
	t.Helper()
	mPat := routePathMatchesPattern(wantPath, pattern)
	if mPat2 := routePathMatchesPattern(wantPath, pattern); mPat2 != mPat {
		t.Fatalf("non-deterministic routePathMatchesPattern(%q, %q)", wantPath, pattern)
	}
	mPfx := routePathMatchesPrefix(wantPath, pattern)
	if mPfx2 := routePathMatchesPrefix(wantPath, pattern); mPfx2 != mPfx {
		t.Fatalf("non-deterministic routePathMatchesPrefix(%q, %q)", wantPath, pattern)
	}
	// Root and empty paths must never match parameterized patterns or prefixes.
	if strings.Trim(wantPath, "/") == "" && (mPat || mPfx) {
		t.Fatalf("empty/root wantPath %q matched pattern %q (pat=%v pfx=%v)", wantPath, pattern, mPat, mPfx)
	}
	if strings.Trim(pattern, "/") == "" && mPfx {
		t.Fatalf("empty/root pattern %q matched wantPath %q as prefix", pattern, wantPath)
	}
	if routePathMatchesPattern("/", "/{param}") || routePathMatchesPattern("", "/{param}") {
		t.Fatal("root/empty path matched /{param}")
	}
	if routePathMatchesPrefix("/", pattern) || routePathMatchesPrefix(wantPath, "/") {
		t.Fatalf("root '/' participated in prefix match (want=%q pat=%q)", wantPath, pattern)
	}
	// Exact pattern match must imply prefix match.
	if mPat && !mPfx {
		t.Fatalf("pattern match did not imply prefix match: want=%q pat=%q", wantPath, pattern)
	}
	// Trailing-slash invariance.
	if routePathMatchesPattern(wantPath+"/", pattern) != mPat || routePathMatchesPattern(wantPath, pattern+"/") != mPat {
		t.Fatalf("routePathMatchesPattern trailing-slash drift: want=%q pat=%q", wantPath, pattern)
	}
	if routePathMatchesPrefix(wantPath+"/", pattern) != mPfx || routePathMatchesPrefix(wantPath, pattern+"/") != mPfx {
		t.Fatalf("routePathMatchesPrefix trailing-slash drift: want=%q pat=%q", wantPath, pattern)
	}
	// Prefix monotonicity and exact-depth pattern property.
	extended := strings.TrimRight(wantPath, "/") + "/child"
	if mPfx && !routePathMatchesPrefix(extended, pattern) {
		t.Fatalf("prefix match lost monotonicity on %q vs %q", extended, pattern)
	}
	if mPat && routePathMatchesPattern(extended, pattern) {
		t.Fatalf("pattern match accepted extra segment %q vs %q", extended, pattern)
	}
}

func assertNormalizedRouteInvariants(t *testing.T, method, rawPath string) (string, bool) {
	t.Helper()
	norm, ok := symgraph.NormalizeRouteSpec(method, rawPath)
	norm2, ok2 := symgraph.NormalizeRouteSpec(method, rawPath)
	if ok != ok2 || norm != norm2 {
		t.Fatalf("non-deterministic NormalizeRouteSpec(%q, %q)", method, rawPath)
	}
	if !ok {
		return "", false
	}
	m, p, cutOK := strings.Cut(norm, ":")
	if !cutOK || !strings.HasPrefix(p, "/") {
		t.Fatalf("malformed normalized route %q from (%q, %q)", norm, method, rawPath)
	}
	if renorm, rok := symgraph.NormalizeRouteSpec(m, p); !rok || renorm != norm {
		t.Fatalf("NormalizeRouteSpec not idempotent on %q: got (%q, %v)", norm, renorm, rok)
	}
	// Reflexivity and method-matching consistency.
	exactDef := map[string]map[string]bool{p: {m: true}}
	anyDef := map[string]map[string]bool{p: {"ANY": true}}
	if !routeMatchesCodeDef(norm, exactDef) || !routeMatchesCodeDef(norm, anyDef) {
		t.Fatalf("routeMatchesCodeDef failed reflexivity for %q", norm)
	}
	if !routeMatchesCodeDef("ANY:"+p, exactDef) || routeMatchesCodeDef(norm, nil) {
		t.Fatalf("routeMatchesCodeDef ANY/nil invariant violated for %q", norm)
	}
	if p == "/" {
		if routeMatchesCodeDef(norm, map[string]map[string]bool{"/{param}": {m: true}}) {
			t.Fatalf("root route %q matched /{param} code def", norm)
		}
		if routeMatchesPrefixMount(norm, map[string]map[string]bool{"/{param}": {"ANY": true}}) {
			t.Fatalf("root route %q matched /{param} prefix mount", norm)
		}
	} else {
		if strings.Contains(p, "{param}") && !routePathMatchesPattern(p, p) {
			t.Fatalf("routePathMatchesPattern failed reflexivity for %q", p)
		}
		if !routePathMatchesPrefix(p, p) || !routeMatchesPrefixMount(norm, exactDef) || !routeMatchesPrefixMount(norm, anyDef) {
			t.Fatalf("prefix mount reflexivity failed for %q", norm)
		}
	}
	if m != "ANY" {
		assertMethodMismatchRejected(t, m, p, norm, exactDef)
	}
	return norm, true
}

func assertMethodMismatchRejected(t *testing.T, method, normPath, norm string, exactDef map[string]map[string]bool) {
	t.Helper()
	other := "POST"
	if method == "POST" {
		other = "GET"
	}
	if routeMethodMatches(other, map[string]bool{method: true}) {
		t.Fatalf("routeMethodMatches(%q, {%q}) = true", other, method)
	}
	if routeMatchesCodeDef(other+":"+normPath, exactDef) || routeMatchesPrefixMount(other+":"+normPath, exactDef) {
		t.Fatalf("mismatched method %q matched %q", other, norm)
	}
}

func assertNormalizedPairConsistency(t *testing.T, normWant, normPat string) {
	t.Helper()
	wM, wP, _ := strings.Cut(normWant, ":")
	pM, pP, _ := strings.Cut(normPat, ":")
	def := map[string]map[string]bool{pP: {pM: true}}
	got := routeMatchesCodeDef(normWant, def)
	want := routeMethodMatches(wM, map[string]bool{pM: true}) && (wP == pP || routePathMatchesPattern(wP, pP))
	if got != want {
		t.Fatalf("routeMatchesCodeDef(%q, %q) = %v, want %v", normWant, normPat, got, want)
	}
	gotPfx := routeMatchesPrefixMount(normWant, def)
	wantPfx := routeMethodMatches(wM, map[string]bool{pM: true}) && routePathMatchesPrefix(wP, pP)
	if gotPfx != wantPfx {
		t.Fatalf("routeMatchesPrefixMount(%q, %q) = %v, want %v", normWant, normPat, gotPfx, wantPfx)
	}
}

func assertOpenAPIYAMLInvariants(t *testing.T, yamlSpec string) {
	t.Helper()
	refs1 := symgraph.ExtractRouteRefs("api/openapi.yaml", yamlSpec)
	refs2 := symgraph.ExtractRouteRefs("api/openapi.yaml", yamlSpec)
	if !slices.Equal(refs1, refs2) {
		t.Fatalf("non-deterministic OpenAPI YAML extraction: %+v != %+v", refs1, refs2)
	}
	maxLine := len(symgraph.SplitLines(yamlSpec))
	if maxLine == 0 && len(refs1) != 0 {
		t.Fatalf("empty OpenAPI YAML emitted refs: %+v", refs1)
	}
	type refKey struct {
		from, pkg, name, kind string
		line                  int
	}
	seen := make(map[refKey]bool, len(refs1))
	for _, r := range refs1 {
		if r.Kind != symgraph.KindDocRef || r.ToPkg != "route" {
			t.Fatalf("unexpected OpenAPI ref metadata: %+v", r)
		}
		if r.Line < 1 || r.Line > maxLine {
			t.Fatalf("OpenAPI ref line %d out of [1..%d]: %+v", r.Line, maxLine, r)
		}
		k := refKey{r.FromSym, r.ToPkg, r.ToName, r.Kind, r.Line}
		if seen[k] {
			t.Fatalf("duplicate OpenAPI ref %+v", r)
		}
		seen[k] = true
		m, p, ok := strings.Cut(r.ToName, ":")
		if !ok || !strings.HasPrefix(p, "/") {
			t.Fatalf("malformed OpenAPI route %q", r.ToName)
		}
		if renorm, rok := symgraph.NormalizeRouteSpec(m, p); !rok || renorm != r.ToName {
			t.Fatalf("non-canonical OpenAPI route %q (got %q, %v)", r.ToName, renorm, rok)
		}
		if !routeMatchesCodeDef(r.ToName, map[string]map[string]bool{p: {m: true}}) {
			t.Fatalf("OpenAPI route %q failed self-match in routeMatchesCodeDef", r.ToName)
		}
	}
}

func assertSanitizeRouteTextClean(t *testing.T, s string) {
	t.Helper()
	out := sanitizeRouteDriftText(s)
	if out2 := sanitizeRouteDriftText(s); out2 != out {
		t.Fatalf("non-deterministic sanitizeRouteDriftText(%q)", s)
	}
	for _, r := range out {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r) {
			t.Fatalf("sanitizeRouteDriftText(%q) retained control/format rune %U in %q", s, r, out)
		}
	}
}

func FuzzRoutePatternMatching(f *testing.F) {
	for _, s := range routePatternFuzzSeeds() {
		f.Add(s.method, s.wantPath, s.pattern, s.yamlSpec)
	}
	f.Fuzz(func(t *testing.T, method, wantPath, pattern, yamlSpec string) {
		assertRawRoutePatternInvariants(t, wantPath, pattern)
		nWant, okWant := assertNormalizedRouteInvariants(t, method, wantPath)
		nPat, okPat := assertNormalizedRouteInvariants(t, method, pattern)
		if okWant && okPat {
			assertNormalizedPairConsistency(t, nWant, nPat)
		}
		assertOpenAPIYAMLInvariants(t, yamlSpec)
		assertSanitizeRouteTextClean(t, wantPath)
		assertSanitizeRouteTextClean(t, pattern)
	})
}
