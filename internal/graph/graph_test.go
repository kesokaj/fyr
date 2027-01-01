package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sampleMaliciousInput() Input {
	xssPkg := `pkg/</script><img src=x onerror=alert(1)>"q\s` + "\n" + `p`
	xssFile := xssPkg + `/a"b\c` + "\n" + `d.go`
	xssSym := `Run</script><!-- -->"quote\slash` + "\r\n\t"
	xssRec := `BUG-999-</script><svg onload=alert(2)>`

	return Input{
		RepoName: `repo-</script><img src=x onerror=alert(1)>"quote"`,
		Packages: []PackageInput{
			{Path: xssPkg, Layer: "customlayer", FileCount: 2, SymbolCount: 2, LineCount: 120, PageRank: 0.65, Community: 0, GodNode: true},
			{Path: "internal/core", Layer: "internal", FileCount: 1, SymbolCount: 1, LineCount: 80, PageRank: 0.35, Community: 1},
		},
		Files: []FileInput{
			{Path: xssFile, Pkg: xssPkg, PkgIdx: 0, Layer: "customlayer", SymbolCount: 1, LineCount: 70, PageRank: 0.45, Community: 0, ClampHits: 3, RepeatReads: 4, ChurnScore: 7},
			{Path: "internal/core/engine.go", Pkg: "internal/core", PkgIdx: 1, Layer: "internal", SymbolCount: 1, LineCount: 80, PageRank: 0.35, Community: 1, ClampHits: 1, RepeatReads: 0, ChurnScore: 1},
			{Path: xssPkg + "/peer.go", Pkg: xssPkg, PkgIdx: 0, Layer: "customlayer", SymbolCount: 1, LineCount: 50, PageRank: 0.20, Community: 0},
		},
		Symbols: []SymbolInput{
			{Name: xssSym, QualName: xssPkg + "." + xssSym, Kind: "func", Pkg: xssPkg, PkgIdx: 0, File: xssFile, FileIdx: 0, StartLine: 10, EndLine: 25, Sig: "func() // __GRAPH_JS__", Exported: true, PageRank: 0.55, Community: 0, GodNode: true},
			{Name: "Serve", QualName: "internal/core.Serve", Kind: "func", Pkg: "internal/core", PkgIdx: 1, File: "internal/core/engine.go", FileIdx: 1, StartLine: 5, EndLine: 30, Sig: "func Serve()", Exported: true, PageRank: 0.45, Community: 1},
		},
		PkgEdges:  []EdgeInput{{0, 1, 3, 1, KindCall | KindImport}, {1, 0, 2, 0, KindCall}},
		FileEdges: []EdgeInput{{0, 1, 3, 1, KindCall}},
		SymEdges:  []EdgeInput{{0, 1, 3, 0, KindCall}},
		PkgCycles: [][]int{{1, 0}},
		HiddenCoupling: []HiddenCouplingInput{
			{FileAIdx: 2, FileBIdx: 1, Count: 6, Kind: "co_modified"},
		},
		FileLinks: map[string]RecordLinks{
			xssFile: {
				Bugs:     1,
				ADRs:     1,
				Memories: 1,
				IDs:      []string{xssRec, "ADR-001", "MEMORY-note"},
			},
			xssPkg + "/peer.go": {
				Bugs: 1,
				IDs:  []string{xssRec, "ADR-002"},
			},
		},
	}
}

func TestGraphEscapingXSS(t *testing.T) {
	t.Parallel()
	payload := Build(sampleMaliciousInput())

	// Verify package brainLinks aggregation deduplicated shared BUG IDs and sorted all IDs.
	wantPkgLinks := RecordLinks{
		Bugs:     1,
		ADRs:     2,
		Memories: 1,
		IDs:      []string{"ADR-001", "ADR-002", "BUG-999-</script><svg onload=alert(2)>", "MEMORY-note"},
	}
	if !reflect.DeepEqual(payload.Packages[0].BrainLinks, wantPkgLinks) {
		t.Fatalf("pkg[0] BrainLinks = %+v, want %+v", payload.Packages[0].BrainLinks, wantPkgLinks)
	}
	// Verify dynamic FNV-1a layer color assignment for arbitrary top-level dir.
	if got := payload.Meta.LayerColors["customlayer"]; !strings.HasPrefix(got, "#") || len(got) != 7 {
		t.Fatalf("customlayer color = %q, want #RRGGBB from palette", got)
	}

	var htmlBuf bytes.Buffer
	if err := RenderHTML(&htmlBuf, payload); err != nil {
		t.Fatalf("RenderHTML: %v", err)
	}
	htmlStr := htmlBuf.String()

	// Must have exactly 2 </script> tags (closing #graphData and inline script), zero injected ones.
	if n := strings.Count(strings.ToLower(htmlStr), "</script"); n != 2 {
		t.Fatalf("HTML contains %d </script occurrences, want exactly 2", n)
	}
	if strings.Contains(htmlStr, "<img src=x onerror=alert(1)>") || strings.Contains(htmlStr, "<svg onload=alert(2)>") {
		t.Fatal("raw unescaped HTML tag survived in rendered HTML")
	}
	if !strings.Contains(htmlStr, DefaultHTMLCSP) {
		t.Fatal("rendered HTML missing DefaultHTMLCSP meta tag")
	}
	for _, wantARIA := range []string{
		`id="collapseLeftBtn" aria-label="Collapse architecture panel" title="Collapse architecture panel" aria-expanded="true"`,
		`id="closeRightBtn" aria-label="Close inspector panel" title="Close inspector panel"`,
		`id="physicsBtn" aria-label="Pause simulation">Pause</button>`,
		`id="themeBtn" aria-label="Light theme">Light</button>`,
		`id="searchInput" type="text" placeholder="Search packages, files, symbols..." aria-label="Search packages, files, symbols"`,
		`makeEl('button', 'list-item')`,
		`makeEl('button', 'sr-item')`,
	} {
		if !strings.Contains(htmlStr, wantARIA) {
			t.Errorf("rendered HTML missing accessibility control %q", wantARIA)
		}
	}
	if strings.Contains(htmlStr, `makeEl('div', 'list-item')`) {
		t.Error("rendered HTML still creates non-semantic div.list-item interactive rows")
	}
	for _, cdn := range []string{"http://", "https://"} {
		if strings.Contains(htmlStr, cdn) {
			t.Fatalf("rendered HTML contains external URL prefix %q", cdn)
		}
	}

	// Extract #graphData JSON from HTML and verify lossless round-trip.
	const openTag = `<script id="graphData" type="application/json">`
	_, after, ok := strings.Cut(htmlStr, openTag)
	if !ok {
		t.Fatal("missing #graphData script element")
	}
	embeddedJSON, _, ok := strings.Cut(after, "</script>")
	if !ok {
		t.Fatal("unterminated #graphData script element")
	}
	var roundTrip Payload
	if err := json.Unmarshal([]byte(embeddedJSON), &roundTrip); err != nil {
		t.Fatalf("embedded JSON failed Unmarshal: %v", err)
	}
	if roundTrip.Symbols[0].Sig != "func() // __GRAPH_JS__" {
		t.Fatalf("placeholder cross-injection corrupted sig: got %q", roundTrip.Symbols[0].Sig)
	}
	if len(roundTrip.HiddenCoupling) != 1 || roundTrip.HiddenCoupling[0] != (HiddenCouplingTuple{U: 1, V: 2, Count: 6, Kind: "co_modified"}) {
		t.Fatalf("hiddenCoupling round-trip = %+v", roundTrip.HiddenCoupling)
	}

	// Verify RenderJSON round-trip and compact [u, v, count, kind] wire format.
	var jsonBuf bytes.Buffer
	if err := RenderJSON(&jsonBuf, payload); err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	if !strings.Contains(jsonBuf.String(), `[1,2,6,"co_modified"]`) {
		t.Errorf("RenderJSON hiddenCoupling not encoded as 4-tuple: %s", jsonBuf.String())
	}

	// Strict zero-XSS and <= 400 LOC check across EVERY assets/*.js file.
	assetEntries, err := os.ReadDir("assets")
	if err != nil {
		t.Fatalf("read assets dir: %v", err)
	}
	jsCount := 0
	for _, ae := range assetEntries {
		if !strings.HasSuffix(ae.Name(), ".js") {
			continue
		}
		jsCount++
		p := filepath.Join("assets", ae.Name())
		jsBytes, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read %s: %v", p, rerr)
		}
		jsSrc := string(jsBytes)
		lines := strings.Count(strings.TrimSuffix(jsSrc, "\n"), "\n") + 1
		if lines > 400 {
			t.Errorf("%s is %d lines, want <= 400 LOC", p, lines)
		}
		for _, banned := range []string{
			"innerHTML",
			"outerHTML",
			"insertAdjacentHTML",
			"document.write",
			"eval(",
			"new Function",
		} {
			if strings.Contains(jsSrc, banned) {
				t.Errorf("%s contains forbidden DOM/XSS sink %q", p, banned)
			}
		}
	}
	if jsCount == 0 {
		t.Fatal("no assets/*.js files found")
	}
}

func TestGraphDOTAndMarkdown(t *testing.T) {
	t.Parallel()
	p := Build(sampleMaliciousInput())

	var dot1, dot2 bytes.Buffer
	if err := RenderDOT(&dot1, p); err != nil {
		t.Fatalf("RenderDOT 1: %v", err)
	}
	if err := RenderDOT(&dot2, p); err != nil {
		t.Fatalf("RenderDOT 2: %v", err)
	}
	if dot1.String() != dot2.String() {
		t.Fatal("RenderDOT is not deterministic")
	}
	dotStr := dot1.String()
	if !strings.HasPrefix(dotStr, "digraph ") || !strings.HasSuffix(dotStr, "}\n") {
		t.Fatalf("invalid DOT framing:\n%s", dotStr)
	}
	if !strings.Contains(dotStr, `a\"b\\c\nd.go`) && !strings.Contains(dotStr, `\"quote\"`) {
		t.Errorf("DOT output did not escape quotes/backslashes/newlines:\n%s", dotStr)
	}
	// Every line inside subgraph / node declarations must have balanced unescaped quotes.
	for i, line := range strings.Split(strings.TrimSpace(dotStr), "\n") {
		unescaped := 0
		for j := 0; j < len(line); j++ {
			if line[j] == '\\' {
				j++
				continue
			}
			if line[j] == '"' {
				unescaped++
			}
		}
		if unescaped%2 != 0 {
			t.Errorf("DOT line %d has unbalanced unescaped quotes (%d): %s", i+1, unescaped, line)
		}
	}

	var md1, md2 bytes.Buffer
	if err := RenderMarkdown(&md1, p); err != nil {
		t.Fatalf("RenderMarkdown 1: %v", err)
	}
	if err := RenderMarkdown(&md2, p); err != nil {
		t.Fatalf("RenderMarkdown 2: %v", err)
	}
	if md1.String() != md2.String() {
		t.Fatal("RenderMarkdown is not deterministic")
	}
	for _, want := range []string{
		"# Architecture Graph",
		"## Summary",
		"## Top 10 God Packages",
		"## Top 10 God Symbols",
		"## Package Cycles",
		"## Hidden Co-Activity Coupling",
		"## Contract Boundaries",
		"## Historical Co-Change",
		"| Hidden Co-Edit Pairs | 1 | 1 |",
		"| Hidden Co-Read Pairs | 0 | 0 |",
		"## High-Churn Files",
		"## Brain-Linked Hotspots",
		"co_modified",
		"ADR-001",
	} {
		if !strings.Contains(md1.String(), want) {
			t.Errorf("Markdown summary missing %q:\n%s", want, md1.String())
		}
	}
}

func TestGraphMarkdownBoundaryAndCoChange(t *testing.T) {
	t.Parallel()
	p := Build(Input{
		RepoName: "boundary-demo",
		Packages: []PackageInput{{Path: "api", FileCount: 1}},
		Files:    []FileInput{{Path: "api/users.go", Pkg: "api", PkgIdx: 0}},
		Boundaries: []BoundaryInput{
			{Kind: "route", Name: "GET:/api/v1/users/{param}", FromPath: "web/client.ts", ToPath: "api/users.go", EdgeKind: "boundary_ref", Weight: 0.90},
			{Kind: "route", Name: "GET:/api/v1/users/{param}", FromPath: "web/client.ts", ToPath: "api/users.go", EdgeKind: "boundary_ref", Weight: 0.80}, // lower duplicate dropped
			{Kind: "route", Name: "GET:/api/v1/users/{param}", FromPath: "api/openapi.yaml", ToPath: "api/users.go", EdgeKind: "doc_ref", Weight: 0.85},
			{Kind: "env", Name: "DATABASE_URL", FromPath: "api/users.go", ToPath: ".env.example", EdgeKind: "boundary_ref", Weight: 0.90},
		},
		GitCoChange: []GitCoChangeInput{
			{FileA: "docs/auth.md", FileB: "auth.go", CoCommits: 4, CommitsA: 4, CommitsB: 5, Prob: 0.80},
			{FileA: "auth.go", FileB: "docs/auth.md", CoCommits: 3, CommitsA: 5, CommitsB: 4, Prob: 0.60}, // duplicate dropped
		},
	})
	if len(p.Boundaries) != 3 {
		t.Fatalf("len(Boundaries) = %d, want 3: %+v", len(p.Boundaries), p.Boundaries)
	}
	if len(p.GitCoChange) != 1 || p.GitCoChange[0].FileA != "auth.go" || p.GitCoChange[0].FileB != "docs/auth.md" || p.GitCoChange[0].CoCommits != 4 {
		t.Fatalf("GitCoChange = %+v, want canonical auth.go <-> docs/auth.md (4)", p.GitCoChange)
	}
	var md bytes.Buffer
	if err := RenderMarkdown(&md, p); err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	for _, want := range []string{
		"## Contract Boundaries",
		"| route | `GET:/api/v1/users/{param}` | `api/users.go` | `web/client.ts` | boundary_ref | 0.90 |",
		"| route | `GET:/api/v1/users/{param}` | `api/users.go` | `api/openapi.yaml` | doc_ref | 0.85 |",
		"| env | `DATABASE_URL` | `.env.example` | `api/users.go` | boundary_ref | 0.90 |",
		"## Historical Co-Change",
		"| `auth.go` | `docs/auth.md` | 4 | 0.80 |",
	} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("RenderMarkdown missing %q:\n%s", want, md.String())
		}
	}
	var js bytes.Buffer
	if err := RenderJSON(&js, p); err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	var rt Payload
	if err := json.Unmarshal(js.Bytes(), &rt); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(rt.Boundaries) != 3 || len(rt.GitCoChange) != 1 {
		t.Fatalf("JSON round-trip lost boundaries/gitCoChange: %+v / %+v", rt.Boundaries, rt.GitCoChange)
	}
}

func TestGraphHiddenCouplingMetaCounts(t *testing.T) {
	t.Parallel()
	p := Build(Input{
		RepoName: "split-hc",
		Files: []FileInput{
			{Path: "a.go", Pkg: "a", PkgIdx: 0},
			{Path: "b.go", Pkg: "b", PkgIdx: 0},
			{Path: "c.go", Pkg: "c", PkgIdx: 0},
		},
		Packages: []PackageInput{{Path: "a", FileCount: 3}},
		HiddenCoupling: []HiddenCouplingInput{
			{FileAIdx: 0, FileBIdx: 1, Count: 4, Kind: "co_modified"},
			{FileAIdx: 0, FileBIdx: 1, Count: 7, Kind: "co_read"},
			{FileAIdx: 1, FileBIdx: 2, Count: 5, Kind: "co_read"},
		},
	})
	if p.Meta.HiddenCouplingEditPairs != 1 || p.Meta.HiddenCouplingReadPairs != 2 {
		t.Fatalf("Meta coupling counts = edit:%d read:%d, want 1 and 2", p.Meta.HiddenCouplingEditPairs, p.Meta.HiddenCouplingReadPairs)
	}
	var mdBuf, htmlBuf bytes.Buffer
	if err := RenderMarkdown(&mdBuf, p); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| Hidden Co-Activity Pairs | 3 | 3 |", "| Hidden Co-Edit Pairs | 1 | 1 |", "| Hidden Co-Read Pairs | 2 | 2 |"} {
		if !strings.Contains(mdBuf.String(), want) {
			t.Fatalf("Markdown missing %q:\n%s", want, mdBuf.String())
		}
	}
	if err := RenderHTML(&htmlBuf, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(htmlBuf.String(), `"hiddenCouplingEditPairs":1,"hiddenCouplingReadPairs":2`) {
		t.Fatalf("HTML payload missing split hidden coupling metadata")
	}
}

func TestGraphWriteFile0600(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outPath := filepath.Join(dir, "sub", "graph.html")

	if err := WriteFile(outPath, []byte("first"), false); err != nil {
		t.Fatalf("initial WriteFile: %v", err)
	}
	fi, err := os.Lstat(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %04o, want 0600", perm)
	}

	// Refuse overwrite without --force.
	err = WriteFile(outPath, []byte("second"), false)
	if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("overwrite without force: got %v, want refusing to overwrite (... --force)", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil || string(got) != "first" {
		t.Fatalf("content after refused overwrite = %q, want %q", got, "first")
	}

	// Loosen mode to 0644, then overwrite with --force and verify content + 0600 restored.
	if err := os.Chmod(outPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(outPath, []byte("forced-second"), true); err != nil {
		t.Fatalf("WriteFile with force: %v", err)
	}
	got, err = os.ReadFile(outPath)
	if err != nil || string(got) != "forced-second" {
		t.Fatalf("content after forced overwrite = %q, want %q", got, "forced-second")
	}
	fi, err = os.Lstat(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode after forced overwrite = %04o, want 0600", perm)
	}

	// Overwrite with shorter content via --force; verifies Truncate(0) after SameFile leaves zero trailing bytes.
	if err := WriteFile(outPath, []byte("tiny"), true); err != nil {
		t.Fatalf("WriteFile shorter forced overwrite: %v", err)
	}
	got, err = os.ReadFile(outPath)
	if err != nil || string(got) != "tiny" {
		t.Fatalf("content after shorter forced overwrite = %q, want %q", got, "tiny")
	}

	// Refuse symlink target both without and with --force.
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "sym.html")
	if err := os.Symlink(victim, linkPath); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		if err := WriteFile(linkPath, []byte("clobber"), force); err == nil {
			t.Fatalf("WriteFile on symlink (force=%v) succeeded, want error", force)
		}
	}
	victimBytes, err := os.ReadFile(victim)
	if err != nil || string(victimBytes) != "keep-me" {
		t.Fatalf("symlink victim modified: %q", victimBytes)
	}

	// Refuse symlinked intermediate parent directory when creating new nested target.
	symDir := filepath.Join(dir, "symdir")
	if err := os.Symlink(t.TempDir(), symDir); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(filepath.Join(symDir, "nested", "out.html"), []byte("x"), true); err == nil {
		t.Fatal("WriteFile through symlinked intermediate parent succeeded, want error")
	}

	// Fresh write with force=true succeeds via O_EXCL.
	freshForce := filepath.Join(dir, "sub", "fresh-force.html")
	if err := WriteFile(freshForce, []byte("fresh"), true); err != nil {
		t.Fatalf("WriteFile fresh with force=true: %v", err)
	}
}

func TestGraphPackageDeps(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			first, _, _ := strings.Cut(p, "/")
			if p == "database/sql" || p == "modernc.org/sqlite" || strings.Contains(first, ".") {
				t.Errorf("%s imports forbidden package %q", name, p)
			}
		}
	}

	cmd := exec.Command("go", "list", "-deps", ".")
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if pkg == "github.com/kesokaj/fyr/internal/graph" {
			continue
		}
		first, _, _ := strings.Cut(pkg, "/")
		if pkg == "database/sql" || pkg == "modernc.org/sqlite" || strings.Contains(first, ".") {
			t.Errorf("internal/graph transitively depends on forbidden package %q", pkg)
		}
	}
}

func TestMarkdownEscapeBackslashPipe(t *testing.T) {
	t.Parallel()
	inlineCases := []struct{ in, want string }{
		{`a|b`, `a\|b`},
		{`a\|b`, `a\\\|b`},
		{`a\\|b`, `a\\\\\|b`},
		{"a\\\n|b", `a\\ \|b`},
	}
	for _, tc := range inlineCases {
		if got := escapeMDInline(tc.in); got != tc.want {
			t.Errorf("escapeMDInline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	codeCases := []struct{ in, want string }{
		{`a\|b`, `a\\\|b`},
		{"a`\\|b", `a'\\\|b`},
		{`dir\file|name`, `dir\\file\|name`},
	}
	for _, tc := range codeCases {
		if got := escapeMDCode(tc.in); got != tc.want {
			t.Errorf("escapeMDCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	p := Build(Input{
		RepoName: `repo\|name`,
		Packages: []PackageInput{{Path: "api", FileCount: 1}},
		Files:    []FileInput{{Path: `api\users|v1.go`, Pkg: "api", PkgIdx: 0}},
		Boundaries: []BoundaryInput{{
			Kind: `route\|k`, Name: `GET:/a\|b`, FromPath: `web\c|d.ts`,
			ToPath: `api\users|v1.go`, EdgeKind: `ref\|edge`, Weight: 0.9,
		}},
		GitCoChange: []GitCoChangeInput{{
			FileA: `api\users|v1.go`, FileB: `docs\a|b.md`, CoCommits: 3, Prob: 0.75,
		}},
	})
	var md bytes.Buffer
	if err := RenderMarkdown(&md, p); err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	out := md.String()
	for _, want := range []string{
		`| route\\\|k | ` + "`GET:/a\\\\\\|b`" + ` | ` + "`api\\\\users\\|v1.go`" + ` | ` + "`web\\\\c\\|d.ts`" + ` | ref\\\|edge | 0.90 |`,
		`| ` + "`api\\\\users\\|v1.go`" + ` | ` + "`docs\\\\a\\|b.md`" + ` | 3 | 0.75 |`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderMarkdown missing escaped table row %q:\n%s", want, out)
		}
	}
}

func TestGraphBuildNaNSafeSort(t *testing.T) {
	t.Parallel()
	nan := math.NaN()

	// Direct comparator checks: finite always ranks before NaN, and NaN == NaN falls through to tie-breakers.
	bFin := BoundaryInput{Kind: "route", Name: "/x", FromPath: "c.go", ToPath: "b.go", EdgeKind: "ref", Weight: 0.0}
	bNaN1 := BoundaryInput{Kind: "route", Name: "/x", FromPath: "c.go", ToPath: "a.go", EdgeKind: "ref", Weight: nan}
	bNaN2 := BoundaryInput{Kind: "route", Name: "/x", FromPath: "c.go", ToPath: "b.go", EdgeKind: "ref", Weight: nan}
	if !graphBoundaryBefore(bFin, bNaN1) || graphBoundaryBefore(bNaN1, bFin) {
		t.Fatalf("graphBoundaryBefore finite vs NaN broke antisymmetry")
	}
	if !graphBoundaryBefore(bNaN1, bNaN2) || graphBoundaryBefore(bNaN2, bNaN1) {
		t.Fatalf("graphBoundaryBefore NaN vs NaN failed ToPath tie-breaker")
	}

	gFin := GitCoChangeInput{FileA: "a.go", FileB: "z.go", CoCommits: 1, Prob: 0.0}
	gNaN1 := GitCoChangeInput{FileA: "a.go", FileB: "b.go", CoCommits: 5, Prob: nan}
	gNaN2 := GitCoChangeInput{FileA: "a.go", FileB: "b.go", CoCommits: 2, Prob: nan}
	if !graphGitCoChangeBefore(gFin, gNaN1) || graphGitCoChangeBefore(gNaN1, gFin) {
		t.Fatalf("graphGitCoChangeBefore finite vs NaN broke antisymmetry")
	}
	if !graphGitCoChangeBefore(gNaN1, gNaN2) || graphGitCoChangeBefore(gNaN2, gNaN1) {
		t.Fatalf("graphGitCoChangeBefore NaN vs NaN failed CoCommits tie-breaker")
	}

	// Build dedupe and sort must be deterministic regardless of whether NaN arrives first or last.
	p1 := Build(Input{
		Boundaries: []BoundaryInput{
			{Kind: "route", Name: "/a", FromPath: "f1", ToPath: "t1", EdgeKind: "ref", Weight: nan},
			{Kind: "route", Name: "/a", FromPath: "f1", ToPath: "t1", EdgeKind: "ref", Weight: 0.8},
			{Kind: "route", Name: "/a", FromPath: "f2", ToPath: "t2", EdgeKind: "ref", Weight: nan},
		},
		GitCoChange: []GitCoChangeInput{
			{FileA: "a.go", FileB: "b.go", CoCommits: 2, Prob: nan},
			{FileA: "b.go", FileB: "a.go", CoCommits: 1, Prob: 0.7},
			{FileA: "c.go", FileB: "d.go", CoCommits: 3, Prob: nan},
		},
	})
	p2 := Build(Input{
		Boundaries: []BoundaryInput{
			{Kind: "route", Name: "/a", FromPath: "f2", ToPath: "t2", EdgeKind: "ref", Weight: nan},
			{Kind: "route", Name: "/a", FromPath: "f1", ToPath: "t1", EdgeKind: "ref", Weight: 0.8},
			{Kind: "route", Name: "/a", FromPath: "f1", ToPath: "t1", EdgeKind: "ref", Weight: nan},
		},
		GitCoChange: []GitCoChangeInput{
			{FileA: "c.go", FileB: "d.go", CoCommits: 3, Prob: nan},
			{FileA: "b.go", FileB: "a.go", CoCommits: 1, Prob: 0.7},
			{FileA: "a.go", FileB: "b.go", CoCommits: 2, Prob: nan},
		},
	})
	if !reflect.DeepEqual(p1.Boundaries, p2.Boundaries) || len(p1.Boundaries) != 2 || p1.Boundaries[0].Weight != 0.8 {
		t.Fatalf("Boundaries order/dedupe mismatch:\np1=%+v\np2=%+v", p1.Boundaries, p2.Boundaries)
	}
	if !reflect.DeepEqual(p1.GitCoChange, p2.GitCoChange) || len(p1.GitCoChange) != 2 || p1.GitCoChange[0].Prob != 0.7 {
		t.Fatalf("GitCoChange order/dedupe mismatch:\np1=%+v\np2=%+v", p1.GitCoChange, p2.GitCoChange)
	}
	var js bytes.Buffer
	if err := RenderJSON(&js, p1); err != nil {
		t.Fatalf("RenderJSON after NaN sanitization failed: %v", err)
	}
}

func TestGraphA11yToggleAndEmptyState(t *testing.T) {
	t.Parallel()
	var htmlBuf bytes.Buffer
	if err := RenderHTML(&htmlBuf, Build(sampleMaliciousInput())); err != nil {
		t.Fatalf("RenderHTML: %v", err)
	}
	htmlStr := htmlBuf.String()

	jsBytes, err := os.ReadFile(filepath.Join("assets", "graph.js"))
	if err != nil {
		t.Fatalf("read assets/graph.js: %v", err)
	}
	jsSrc := string(jsBytes)

	cssBytes, err := os.ReadFile(filepath.Join("assets", "graph.css"))
	if err != nil {
		t.Fatalf("read assets/graph.css: %v", err)
	}
	cssSrc := string(cssBytes)

	// (a) WCAG 2.5.3 Label in Name + WAI-ARIA APG action-swapping button contract:
	// physicsBtn and themeBtn swap visible action labels dynamically, so they must
	// keep aria-label containing the visible label and omit aria-pressed (which
	// would announce inverted state like "Dark theme, pressed" when Light is active).
	for _, tc := range []struct {
		name string
		want string
	}{
		{"physics initial markup", `id="physicsBtn" aria-label="Pause simulation">Pause</button>`},
		{"theme initial markup", `id="themeBtn" aria-label="Light theme">Light</button>`},
		{"physics dynamic text", `btn.textContent = state.physics ? 'Pause' : 'Resume';`},
		{"physics dynamic aria-label", `btn.setAttribute('aria-label', state.physics ? 'Pause simulation' : 'Resume simulation');`},
		{"theme dynamic text", `btn.textContent = state.light ? 'Dark' : 'Light';`},
		{"theme dynamic aria-label", `btn.setAttribute('aria-label', state.light ? 'Dark theme' : 'Light theme');`},
	} {
		if !strings.Contains(htmlStr, tc.want) {
			t.Errorf("%s: rendered HTML missing %q", tc.name, tc.want)
		}
	}
	if strings.Contains(jsSrc, `aria-pressed`) {
		t.Error("assets/graph.js action-swapping handlers must not set aria-pressed")
	}

	// Verify rendered initial button markup satisfies WCAG 2.5.3 (aria-label contains visible text)
	// and omits aria-pressed on action-swapping buttons.
	for _, btnID := range []string{"physicsBtn", "themeBtn"} {
		_, afterID, ok := strings.Cut(htmlStr, `id="`+btnID+`" `)
		if !ok {
			t.Fatalf("rendered HTML missing button %s", btnID)
		}
		tag, afterTag, ok := strings.Cut(afterID, ">")
		if !ok {
			t.Fatalf("unterminated tag for %s", btnID)
		}
		if strings.Contains(tag, "aria-pressed") {
			t.Errorf("%s action-swapping button must not set aria-pressed: %q", btnID, tag)
		}
		labelText, _, _ := strings.Cut(afterTag, "</button>")
		_, afterAria, ok := strings.Cut(tag, `aria-label="`)
		if !ok {
			t.Fatalf("%s missing aria-label", btnID)
		}
		ariaName, _, _ := strings.Cut(afterAria, `"`)
		if !strings.Contains(strings.ToLower(ariaName), strings.ToLower(strings.TrimSpace(labelText))) {
			t.Errorf("%s WCAG 2.5.3 violation: aria-label %q does not contain visible label %q", btnID, ariaName, labelText)
		}
	}

	// (b) "No matches" empty row must use dedicated non-interactive .sr-empty class, not .sr-item.
	if !strings.Contains(jsSrc, `makeEl('div', 'sr-empty')`) {
		t.Error(`assets/graph.js missing non-interactive makeEl('div', 'sr-empty') for "No matches"`)
	}
	if strings.Contains(jsSrc, `makeEl('div', 'sr-item')`) {
		t.Error(`assets/graph.js still uses interactive makeEl('div', 'sr-item') for empty state`)
	}
	if strings.Contains(htmlStr, `makeEl('div', 'sr-item')`) {
		t.Error(`rendered HTML still contains makeEl('div', 'sr-item')`)
	}

	// .sr-empty must be defined in graph.css without interactive hover/focus/cursor styles.
	_, afterEmpty, ok := strings.Cut(cssSrc, ".sr-empty {")
	if !ok {
		t.Fatal("assets/graph.css missing .sr-empty rule")
	}
	emptyRule, _, ok := strings.Cut(afterEmpty, "}")
	if !ok {
		t.Fatal("assets/graph.css has unterminated .sr-empty rule")
	}
	if strings.Contains(emptyRule, "cursor: pointer") || strings.Contains(emptyRule, "cursor:pointer") {
		t.Errorf("assets/graph.css .sr-empty rule must not set cursor: pointer: %q", emptyRule)
	}
	for _, forbidden := range []string{".sr-empty:hover", ".sr-empty:focus"} {
		if strings.Contains(cssSrc, forbidden) {
			t.Errorf("assets/graph.css must not define interactive pseudo-class %q", forbidden)
		}
	}
}

func sampleJSBehavioralInput() Input {
	return Input{
		RepoName: "demo-\"q\"\\repo\nline",
		Packages: []PackageInput{
			{Path: "cmd/app", Layer: "cmd", FileCount: 1, SymbolCount: 1, LineCount: 40, PageRank: 0.40, Community: 0, GodNode: true},
			{Path: "internal/core", Layer: "internal", FileCount: 2, SymbolCount: 2, LineCount: 120, PageRank: 0.35, Community: 0},
			{Path: "web/ui", Layer: "web", FileCount: 1, SymbolCount: 1, LineCount: 60, PageRank: 0.15, Community: 1},
			{Path: "internal/onlytest", Layer: "internal", FileCount: 1, SymbolCount: 1, LineCount: 30, PageRank: 0.10, Community: 2},
		},
		Files: []FileInput{
			{Path: "cmd/app/main.go", Pkg: "cmd/app", PkgIdx: 0, Layer: "cmd", SymbolCount: 1, LineCount: 40, PageRank: 0.35, Community: 0, ClampHits: 1, RepeatReads: 1, ChurnScore: 2},
			{Path: "internal/core/engine.go", Pkg: "internal/core", PkgIdx: 1, Layer: "internal", SymbolCount: 1, LineCount: 80, PageRank: 0.30, Community: 0, ClampHits: 3, RepeatReads: 4, ChurnScore: 7},
			{Path: "internal/core/engine_test.go", Pkg: "internal/core", PkgIdx: 1, Layer: "internal", IsTest: true, SymbolCount: 1, LineCount: 40, PageRank: 0.10, Community: 0},
			{Path: "web/ui/view.ts", Pkg: "web/ui", PkgIdx: 2, Layer: "web", SymbolCount: 1, LineCount: 60, PageRank: 0.15, Community: 1},
			{Path: "internal/onlytest/helper_test.go", Pkg: "internal/onlytest", PkgIdx: 3, Layer: "internal", IsTest: true, SymbolCount: 1, LineCount: 30, PageRank: 0.10, Community: 2},
		},
		Symbols: []SymbolInput{
			{Name: "main", QualName: "cmd/app.main", Kind: "func", Pkg: "cmd/app", PkgIdx: 0, File: "cmd/app/main.go", FileIdx: 0, StartLine: 5, EndLine: 20, Sig: "func main()", PageRank: 0.40, Community: 0},
			{Name: "Run", QualName: "internal/core.Run", Kind: "func", Pkg: "internal/core", PkgIdx: 1, File: "internal/core/engine.go", FileIdx: 1, StartLine: 10, EndLine: 45, Sig: "func Run() error", Exported: true, PageRank: 0.35, Community: 0},
			{Name: "TestRun", QualName: "internal/core.TestRun", Kind: "func", Pkg: "internal/core", PkgIdx: 1, File: "internal/core/engine_test.go", FileIdx: 2, StartLine: 5, EndLine: 20, IsTest: true, PageRank: 0.10, Community: 0},
			{Name: "render", QualName: "web/ui.render", Kind: "func", Pkg: "web/ui", PkgIdx: 2, File: "web/ui/view.ts", FileIdx: 3, StartLine: 1, EndLine: 30, Exported: true, PageRank: 0.15, Community: 1},
		},
		PkgEdges:       []EdgeInput{{0, 1, 3, 1, KindCall | KindImport}, {1, 0, 2, 0, KindCall}, {1, 2, 1, 0, KindImport}, {3, 1, 0, 2, KindCall}},
		FileEdges:      []EdgeInput{{0, 1, 3, 0, KindCall}, {1, 3, 1, 0, KindImport}, {2, 1, 0, 4, KindCall}},
		SymEdges:       []EdgeInput{{0, 1, 2, 0, KindCall}, {2, 1, 0, 3, KindCall}},
		PkgCycles:      [][]int{{0, 1}},
		HiddenCoupling: []HiddenCouplingInput{{FileAIdx: 0, FileBIdx: 3, Count: 5, Kind: "co_modified"}},
		FileLinks:      map[string]RecordLinks{"internal/core/engine.go": {Bugs: 1, ADRs: 1, IDs: []string{"ADR-202", "BUG-101"}}},
	}
}

func writeGraphJSFixtureFiles(t *testing.T, dir string) (string, string, string) {
	t.Helper()
	bundle := strings.Join([]string{
		graphJSState, graphJSLayout, graphJSRender, graphJSUI, graphJSBoot,
		`globalThis.__g = { state, DATA, searchPool, cycleSet, cyclePairs, PACKAGES, FILES, SYMBOLS };`,
	}, "\n")
	var popBuf, empBuf bytes.Buffer
	if err := RenderJSON(&popBuf, Build(sampleJSBehavioralInput())); err != nil {
		t.Fatalf("RenderJSON populated: %v", err)
	}
	if err := RenderJSON(&empBuf, Build(Input{})); err != nil {
		t.Fatalf("RenderJSON empty: %v", err)
	}
	files := [3]struct {
		name string
		data []byte
	}{{"bundle.js", []byte(bundle)}, {"payload.json", popBuf.Bytes()}, {"empty.json", empBuf.Bytes()}}
	var paths [3]string
	for i, f := range files {
		paths[i] = filepath.Join(dir, f.name)
		if err := os.WriteFile(paths[i], f.data, 0o600); err != nil {
			t.Fatalf("write %s: %v", f.name, err)
		}
	}
	return paths[0], paths[1], paths[2]
}

// TestGraphJSRuntimeBehavior executes embedded internal/graph/assets/*.js in
// Node against real RenderJSON payloads to verify layout, filtering, search,
// neighborhood focus, escaping, and empty/edge invariants.
func TestGraphJSRuntimeBehavior(t *testing.T) {
	t.Parallel()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; skipping JS behavioral tests")
	}
	dir := t.TempDir()
	bundlePath, payloadPath, emptyPath := writeGraphJSFixtureFiles(t, dir)
	harnessPath := filepath.Join(dir, "harness.js")
	if err := os.WriteFile(harnessPath, []byte(graphJSBehavioralHarness), 0o600); err != nil {
		t.Fatalf("write harness.js: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, nodeBin, harnessPath, bundlePath, payloadPath, emptyPath).CombinedOutput()
	if err != nil {
		t.Fatalf("node graph JS behavioral harness failed: %v\n%s", err, out)
	}
}

const graphJSBehavioralHarness = `'use strict';
const assert = require('node:assert');
const fs = require('node:fs');
const vm = require('node:vm');
const [bundlePath, payloadPath, emptyPath] = process.argv.slice(2);
const bundleSrc = fs.readFileSync(bundlePath, 'utf8');
const eqJSON = (a, b, msg) => assert.strictEqual(JSON.stringify(a), JSON.stringify(b), msg);

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    contains: (x) => s.has(x),
    toggle: (x, f) => { const on = f === undefined ? !s.has(x) : !!f; on ? s.add(x) : s.delete(x); return on; },
  };
}
function makeEl(tag) {
  const listeners = new Map(), attrs = new Map(), noop = () => {};
  const el = {
    tagName: String(tag || 'div').toUpperCase(), className: '', textContent: '', value: '',
    checked: false, type: '', title: '', href: '', download: '', style: {}, dataset: {},
    children: [], classList: makeClassList(), clientWidth: 1280, clientHeight: 840, width: 0, height: 0,
    get firstChild() { return el.children[0] || null; },
    appendChild(c) { el.children.push(c); return c; },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
    setAttribute(k, v) { attrs.set(k, String(v)); }, getAttribute(k) { return attrs.get(k); },
    addEventListener(ev, fn) { if (!listeners.has(ev)) listeners.set(ev, []); listeners.get(ev).push(fn); },
    dispatch(ev, evt) { for (const fn of (listeners.get(ev) || [])) fn(evt || { target: el, preventDefault: noop }); },
    click() { el.dispatch('click'); }, focus: noop,
    getBoundingClientRect() { return { left: 0, top: 0, width: 1280, height: 840 }; },
    toDataURL() { return 'data:image/png;base64,'; },
    getContext: () => ({
      save: noop, restore: noop, scale: noop, translate: noop, fillRect: noop, beginPath: noop,
      moveTo: noop, lineTo: noop, quadraticCurveTo: noop, closePath: noop, fill: noop, stroke: noop,
      arc: noop, setLineDash: noop, fillText: noop, measureText: (s) => ({ width: String(s).length * 7 }),
    }),
  };
  return el;
}
function bootGraph(jsonText) {
  const byId = new Map(), blobs = [], revoked = [];
  const dataEl = makeEl('script'); dataEl.textContent = jsonText; byId.set('graphData', dataEl);
  const lvlBtns = ['pkg', 'file', 'sym'].map((l) => { const b = makeEl('button'); b.dataset.level = l; return b; });
  const doc = {
    documentElement: makeEl('html'), activeElement: null,
    getElementById(id) { if (!byId.has(id)) byId.set(id, makeEl('div')); return byId.get(id); },
    querySelectorAll: (sel) => (sel === '#levelSeg button' ? lvlBtns : []),
    createElement: (tag) => makeEl(tag), createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
  };
  const win = { innerWidth: 1280, innerHeight: 840, devicePixelRatio: 1, addEventListener() {} };
  const ctx = vm.createContext({
    document: doc, window: win, Math, Map, Set, Array, Object, String, Number, JSON, Infinity, isNaN,
    requestAnimationFrame: () => 1, setTimeout: (fn) => { fn(); return 1; },
    Blob: class { constructor(parts) { blobs.push(parts.join('')); } },
    URL: { createObjectURL: () => 'blob:test', revokeObjectURL: (u) => revoked.push(u) },
  });
  vm.runInContext(bundleSrc, ctx);
  return { ctx, byId, blobs, revoked };
}

// 1. Populated RenderJSON: layout, coordinates, physics, hull, hitTest
const { ctx, byId, blobs, revoked } = bootGraph(fs.readFileSync(payloadPath, 'utf8'));
const g = ctx.__g, st = g.state;
assert.strictEqual(st.nodes.length, 3, 'prod pkg view excludes test-only pkg');
assert.strictEqual(st.edges.length, 3, 'prod pkg view has 3 prod edges');
assert.strictEqual(byId.get('statNodes').textContent, '3');
assert.strictEqual(byId.get('statCycles').textContent, '1');
assert.ok(g.cycleSet.has(0) && g.cycleSet.has(1) && g.cyclePairs.has('0:1') && g.cyclePairs.has('1:0'));
assert.strictEqual(st.couplingArcs.length, 1, 'pkg hidden coupling aggregated from file pair');
for (const n of st.nodes) assert.ok(Number.isFinite(n.x) && Number.isFinite(n.y) && n.r > 0);
assert.ok(st.camZ >= 0.18 && st.camZ <= 2.2, 'fitCamera clamps camZ to [0.18, 2.2]');

const sp = [{ comm: 0, pr: 0.9, hasPos: false, x: 0, y: 0 }, { comm: 0, pr: 0.2, hasPos: false, x: 0, y: 0 }, { comm: 1, pr: 0.5, hasPos: true, x: 42, y: -17 }];
ctx.computeSpiralFallback(sp, 300);
assert.ok(sp[2].x === 42 && sp[2].y === -17 && (sp[0].x !== sp[1].x || sp[0].y !== sp[1].y));
ctx.computeSpiralFallback([], 300);
assert.strictEqual(ctx.convexHull([[0, 0], [10, 0], [10, 10], [0, 10], [5, 5]]).length, 4);
eqJSON(ctx.convexHull([[1, 2], [3, 4]]), [[1, 2], [3, 4]], 'hull < 3 returns input');

st.physics = true; st.alpha = 0.5;
assert.strictEqual(ctx.stepPhysics(), true);
assert.ok(st.alpha < 0.5, 'stepPhysics decays alpha');
const n0 = st.nodes[0], sx0 = n0.x, sy0 = n0.y;
n0.vx = 1e6; n0.vy = -1e6;
ctx.applySpringsAndGravity(st.nodes, 0.5);
assert.ok(Math.abs(n0.x - sx0) <= 24.0001 && Math.abs(n0.y - sy0) <= 24.0001, 'velocity clamped to +-24');
st.physics = false; assert.strictEqual(ctx.stepPhysics(), false);
st.physics = true; st.alpha = 0.001; assert.strictEqual(ctx.stepPhysics(), false);

const { w, h } = ctx.viewportSize();
assert.strictEqual(ctx.hitTest((n0.x - st.camX) * st.camZ + w / 2, (n0.y - st.camY) * st.camZ + h / 2).origIdx, n0.origIdx);
assert.strictEqual(ctx.hitTest(-99999, -99999), null);

// 2. Filter transitions (positive + non-matching negative cases)
st.includeTests = true; ctx.rebuildGraph();
assert.strictEqual(st.nodes.length, 4); assert.strictEqual(st.edges.length, 4);
st.lang = 'ts'; ctx.rebuildGraph();
assert.strictEqual(st.nodes.length, 1); assert.strictEqual(st.nodes[0].lang, 'ts');
st.lang = 'rust'; ctx.rebuildGraph();
assert.ok(st.nodes.length === 0 && st.edges.length === 0 && st.camX === 0 && st.camY === 0 && st.camZ === 1);
assert.strictEqual(ctx.stepPhysics(), false, 'empty filtered graph stops physics');
st.lang = 'all'; st.includeTests = false; st.filterComm = 1; ctx.rebuildGraph();
assert.strictEqual(st.nodes.length, 1); assert.strictEqual(st.nodes[0].comm, 1);
st.filterComm = 999; ctx.rebuildGraph(); assert.strictEqual(st.nodes.length, 0);
st.filterComm = null; st.edgeMask = 8; ctx.rebuildGraph(); assert.strictEqual(st.edges.length, 2);
st.edgeMask = 0; ctx.rebuildGraph();

// 3. Focus neighborhood (1-hop, 2-hop, missing/OOB safety), level drill, symCap, recolor
ctx.focusNode(0, 1);
assert.ok(st.focus && st.focus.hops === 1 && byId.get('focusBanner').classList.contains('show'));
eqJSON(st.nodes.map((n) => n.origIdx).sort((a, b) => a - b), [0, 1], '1-hop from pkg 0');
ctx.focusNode(0, 2);
eqJSON(st.nodes.map((n) => n.origIdx).sort((a, b) => a - b), [0, 1, 2], '2-hop reaches pkg 2');
const prevFocus = st.focus;
ctx.focusNode(9999, 1); ctx.focusNode(-1, 1);
assert.strictEqual(st.focus, prevFocus, 'missing origIdx focusNode no-ops');
st.focus = { level: 'pkg', rootIndices: new Set([-1, 9999]), hops: 1, label: 'bad' };
eqJSON(ctx.collectFocusedOrigins(g.PACKAGES, g.DATA.pkgEdges), [], 'OOB focus roots return []');

ctx.setLevel('sym', true);
assert.strictEqual(st.nodes.length, 3, 'prod sym view excludes TestRun');
st.symCap = 1; ctx.rebuildGraph();
assert.strictEqual(st.nodes.length, 1); assert.strictEqual(st.nodes[0].label, 'main');
st.symCap = 400; ctx.rebuildGraph();
assert.strictEqual(ctx.resolveNodeLinks('sym', g.SYMBOLS[1]).bugs, 1);
assert.strictEqual(ctx.resolveNodeChurn('sym', g.SYMBOLS[1]).score, 7);
assert.strictEqual(ctx.resolveNodeLinks('sym', { fileIdx: 9999 }).bugs, 0);
assert.strictEqual(ctx.resolveNodeChurn('sym', { fileIdx: 9999 }).score, 0);
for (const mode of ['comm', 'layer', 'churn', 'deg']) {
  st.colorBy = mode; ctx.recolorNodes();
  for (const n of st.nodes) assert.ok(n.color.startsWith('#'));
}
ctx.selectNode(9999); ctx.draw();

// 4. Search (match + click focus, non-matching .sr-empty, blank clear), DOT escaping & zoom bounds
const sIn = byId.get('searchInput'), sRes = byId.get('searchResults');
sIn.value = 'engine'; sIn.dispatch('input');
assert.ok(sRes.style.display === 'block' && sRes.children.length >= 1 && sRes.children[0].className === 'sr-item');
sRes.children[0].click();
assert.ok(sRes.style.display === 'none' && st.focus !== null);
sIn.value = 'zzz_no_such_symbol_zzz'; sIn.dispatch('input');
assert.ok(sRes.children.length === 1 && sRes.children[0].className === 'sr-empty' && sRes.children[0].children[0].textContent === 'No matches');
sIn.value = '   '; sIn.dispatch('input'); assert.strictEqual(sRes.style.display, 'none');

assert.strictEqual(ctx.escapeDotClient('a\\"b\nc\rd\te'), 'a\\\\\\"b\\nc\\rd\\te');
ctx.exportVisibleDOT();
assert.ok(blobs.length === 1 && blobs[0].includes('digraph "demo-\\"q\\"\\\\repo\\nline"'));
eqJSON(revoked, ['blob:test']);
const canvasEl = byId.get('canvas');
for (let i = 0; i < 60; i++) canvasEl.dispatch('wheel', { deltaY: -100, clientX: 640, clientY: 420, preventDefault() {} });
assert.ok(st.camZ <= 6.0 && st.camZ > 5.0, 'wheel zoom-in clamps at 6.0');
for (let i = 0; i < 120; i++) canvasEl.dispatch('wheel', { deltaY: 100, clientX: 640, clientY: 420, preventDefault() {} });
assert.ok(st.camZ >= 0.08 && st.camZ < 0.1, 'wheel zoom-out clamps at 0.08');

// 5. Empty RenderJSON payload boot & safe draw
const emptyRun = bootGraph(fs.readFileSync(emptyPath, 'utf8'));
assert.ok(emptyRun.ctx.__g.state.nodes.length === 0 && emptyRun.ctx.__g.state.edges.length === 0 && emptyRun.ctx.__g.state.camZ === 1);
emptyRun.ctx.draw();
`
