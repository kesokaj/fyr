package symgraph

import (
	"strings"
	"testing"
)

func TestPySymbolSpans(t *testing.T) {
	t.Parallel()

	pySrc := strings.Join([]string{
		"def noop(): pass",                             // 1 (single-line)
		"class Marker(Exception): ...",                 // 2 (single-line)
		"def add(a: int, b: int) -> int: return a + b", // 3 (single-line with type colons)
		"",                                     // 4
		"def multi_sig(",                       // 5
		"    a: int,",                          // 6
		"    b: int,",                          // 7
		") -> int:",                            // 8
		"    # comment inside body",            // 9
		"    doc = \"\"\"",                     // 10
		"unindented line in triple quote",      // 11
		"def fake_inside_docstring():",         // 12 (must NOT extract)
		"    pass",                             // 13
		"\"\"\"",                               // 14
		"",                                     // 15
		"    return a + b + len(doc)",          // 16
		"",                                     // 17 (trailing blank must NOT inflate)
		"# trailing comment after block",       // 18 (trailing comment must NOT inflate)
		"",                                     // 19
		"class Engine:",                        // 20
		"    '''class docstring",               // 21
		"unindented docstring line",            // 22
		"    '''",                              // 23
		"",                                     // 24
		"    def run(self):",                   // 25
		"        val = 1",                      // 26
		"# col-0 comment inside method body",   // 27
		"        return val",                   // 28
		"",                                     // 29
		"    async def fetch(self, url: str):", // 30
		"        return url",                   // 31
		"        # trailing indented comment",  // 32 (trailing comment must NOT inflate)
		"",                                     // 33
		"async def top_async():",               // 34
		"    return 42",                        // 35
		"",                                     // 36
		"# trailing file comment",              // 37
	}, "\n") + "\n"

	syms, _ := ExtractSymbolsAndRefs("scripts/engine.py", pySrc)
	assertSymbolSpanBounds(t, "py", pySrc, syms)

	wantSpans := []struct {
		qual  string
		kind  string
		start int
		end   int
	}{
		{"noop", "func", 1, 1},
		{"Marker", "class", 2, 2},
		{"add", "func", 3, 3},
		{"multi_sig", "func", 5, 16},
		{"Engine", "class", 20, 31},
		{"Engine.run", "method", 25, 28},
		{"Engine.fetch", "method", 30, 31},
		{"top_async", "func", 34, 35},
	}
	for _, w := range wantSpans {
		got, ok := findSymbolByQual(syms, w.qual)
		if !ok {
			t.Errorf("missing Py symbol %q; got %+v", w.qual, syms)
			continue
		}
		if got.StartLine != w.start || got.EndLine != w.end || got.Kind != w.kind {
			t.Errorf("Py symbol %q = (kind=%s span=%d..%d), want (kind=%s span=%d..%d)",
				w.qual, got.Kind, got.StartLine, got.EndLine, w.kind, w.start, w.end)
		}
	}

	if got, ok := findSymbolByQual(syms, "fake_inside_docstring"); ok {
		t.Errorf("fake_inside_docstring inside triple-quoted string must NOT be extracted: %+v", got)
	}
}

func TestShSymbolSpans(t *testing.T) {
	t.Parallel()

	shSrc := strings.Join([]string{
		"#!/bin/sh",                             // 1
		"ping_ok() { echo \"ok }\"; }",          // 2 (single-line with brace in double quotes)
		"",                                      // 3
		"run_deploy() {",                        // 4
		"  # } ignored in shell comment",        // 5
		"  msg='} ignored in single quotes'",    // 6
		"  alt=\"\\\"}\" # double-quoted brace", // 7
		"  n=${#msg}",                           // 8 (param expansion with #)
		"  v=${ALT:-default}",                   // 9 (param expansion)
		"  {",                                   // 10 (nested brace group)
		"    echo \"$n $v $alt\"",               // 11
		"  }",                                   // 12
		"}",                                     // 13
		"",                                      // 14
		"function cleanup",                      // 15 (next-line opening brace)
		"{",                                     // 16
		"  echo done",                           // 17
		"}",                                     // 18
		"",                                      // 19
		"function single_kw() { echo hi; }",     // 20 (single-line function keyword)
	}, "\n") + "\n"

	syms, _ := ExtractSymbolsAndRefs("scripts/deploy.sh", shSrc)
	assertSymbolSpanBounds(t, "sh", shSrc, syms)

	want := []struct {
		name  string
		start int
		end   int
	}{
		{"ping_ok", 2, 2},
		{"run_deploy", 4, 13},
		{"cleanup", 15, 18},
		{"single_kw", 20, 20},
	}
	if len(syms) != len(want) {
		t.Fatalf("got %d sh syms %+v, want %d", len(syms), syms, len(want))
	}
	for i, w := range want {
		if syms[i].Name != w.name || syms[i].StartLine != w.start || syms[i].EndLine != w.end {
			t.Errorf("sh sym[%d] = (%s %d..%d), want (%s %d..%d)",
				i, syms[i].Name, syms[i].StartLine, syms[i].EndLine, w.name, w.start, w.end)
		}
	}

	// Unclosed shell function stays clamped to totalLines.
	unclosedSh := "broken_fn() {\n  echo oops\n"
	uShSyms, _ := ExtractSymbolsAndRefs("scripts/broken.sh", unclosedSh)
	assertSymbolSpanBounds(t, "sh-unclosed", unclosedSh, uShSyms)
	if len(uShSyms) != 1 || uShSyms[0].StartLine != 1 || uShSyms[0].EndLine != 2 {
		t.Fatalf("unexpected unclosed sh sym: %+v", uShSyms)
	}

	// parseGoFallback: valid multi-line func/struct in a broken Go file get true spans,
	// and broken decls stay bounded without swallowing the next decl.
	brokenGo := strings.Join([]string{
		"package demo",                 // 1
		"func BrokenSig(",              // 2
		"type GoodStruct struct {",     // 3
		"\tVal string // }",            // 4
		"}",                            // 5
		"func GoodMulti() {",           // 6
		"\t_ = \"}\"",                  // 7
		"\treturn",                     // 8
		"}",                            // 9
		"func SingleLine() { return }", // 10
	}, "\n") + "\n"
	fbSyms, _ := parseGoFallback(brokenGo, "internal/demo")
	assertSymbolSpanBounds(t, "go-fallback", brokenGo, fbSyms)

	wantFB := []struct {
		name  string
		start int
		end   int
	}{
		{"BrokenSig", 2, 2},
		{"GoodStruct", 3, 5},
		{"GoodMulti", 6, 9},
		{"SingleLine", 10, 10},
	}
	for _, w := range wantFB {
		got, ok := findSymbolByQual(fbSyms, w.name)
		if !ok {
			t.Errorf("parseGoFallback missing %q; got %+v", w.name, fbSyms)
			continue
		}
		if got.StartLine != w.start || got.EndLine != w.end {
			t.Errorf("parseGoFallback %q = %d..%d, want %d..%d", w.name, got.StartLine, got.EndLine, w.start, w.end)
		}
	}
}

func TestExtractAndResolvePythonImportsAndASTPairs(t *testing.T) {
	t.Parallel()

	pySrc := `import os, json, sibling_mod as sm
from . import rel_mod
from ..shared import helper_fn
# importlib.util.spec_from_file_location("commented_out", lib_path)

class Runner:
    def run(self):
        spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
        bad = importlib.util.spec_from_file_location("../escape", lib_path)
        return spec, bad

def _load_workflow_lib():
    return sm.call_me()
`
	syms, refs := ExtractSymbolsAndRefs("workflows/phase_loop.py", pySrc)
	symKinds := map[string]string{}
	for _, s := range syms {
		symKinds[s.Name] = s.Kind
	}
	if symKinds["Runner"] != "class" || symKinds["run"] != "method" || symKinds["_load_workflow_lib"] != "func" {
		t.Fatalf("unexpected Python symbols: %+v", syms)
	}
	impPkgs := map[string]bool{}
	for _, r := range refs {
		if r.Kind == "import" {
			impPkgs[r.ToPkg] = true
		}
	}
	for _, want := range []string{"sibling_mod", ".rel_mod", "..shared", "fyr_workflow_lib"} {
		if !impPkgs[want] {
			t.Errorf("missing Python import ref ToPkg=%q in %+v", want, refs)
		}
	}
	for _, forbid := range []string{"commented_out", "../escape"} {
		if impPkgs[forbid] {
			t.Errorf("forbidden Python import ref ToPkg=%q emitted in %+v", forbid, refs)
		}
	}

	pkgSet := map[string]bool{"workflows": true, "pkg": true, "pkg/sub": true, "pkg/pkg2": true}
	fileByStem := map[string]string{
		"workflows/fyr_workflow_lib.py": "workflows/fyr_workflow_lib.py",
		"workflows/stem_only":           "workflows/stem_only.py",
		"pkg/shared.py":                 "pkg/shared.py",
		"pkg/pkg2/util.py":              "pkg/pkg2/util.py",
		"pkg/sub/__init__.py":           "pkg/sub/__init__.py",
	}
	passCases := []struct {
		from, toPkg, wantPkg, wantFile string
	}{
		{"workflows/phase_loop.py", "fyr_workflow_lib", "workflows", "workflows/fyr_workflow_lib.py"},
		{"workflows/phase_loop.py", ".fyr_workflow_lib", "workflows", "workflows/fyr_workflow_lib.py"},
		{"workflows/phase_loop.py", "stem_only", "workflows", "workflows/stem_only.py"},
		{"pkg/sub/a.py", "..shared", "pkg", "pkg/shared.py"},
		{"pkg/sub/a.py", "..pkg2.util", "pkg/pkg2", "pkg/pkg2/util.py"},
		{"pkg/sub/a.py", "workflows.fyr_workflow_lib", "workflows", "workflows/fyr_workflow_lib.py"},
		{"pkg/sub/a.py", ".", "pkg/sub", "pkg/sub/__init__.py"},
	}
	for _, tc := range passCases {
		pkg, f, ok := ResolveImportTarget(tc.from, tc.toPkg, nil, pkgSet, fileByStem)
		if !ok || pkg != tc.wantPkg || f != tc.wantFile {
			t.Errorf("ResolveImportTarget(%q, %q) = (%q, %q, %v), want (%q, %q, true)", tc.from, tc.toPkg, pkg, f, ok, tc.wantPkg, tc.wantFile)
		}
	}
	failCases := []struct{ from, toPkg string }{
		{"workflows/phase_loop.py", "os"},
		{"workflows/phase_loop.py", "importlib.util"},
		{"workflows/phase_loop.py", "nonexistent"},
		{"workflows/phase_loop.py", ".missing"},
		{"workflows/phase_loop.py", "../escape"},
		{"workflows/phase_loop.py", "../../etc/passwd"},
		{"workflows/phase_loop.py", "/etc/passwd"},
		{"workflows/phase_loop.py", "./../secret"},
		{"workflows/phase_loop.py", "...escape"},
		{"app.py", "..escape"},
		{"workflows/phase_loop.py", "a..b"},
		{"workflows/phase_loop.py", `foo\bar`},
		{"workflows/fyr_workflow_lib.py", "fyr_workflow_lib"},
	}
	for _, tc := range failCases {
		if pkg, f, ok := ResolveImportTarget(tc.from, tc.toPkg, nil, pkgSet, fileByStem); ok {
			t.Errorf("ResolveImportTarget(%q, %q) unexpectedly resolved to (%q, %q)", tc.from, tc.toPkg, pkg, f)
		}
	}

	// Verify CollectUndirectedASTFilePairs links workflow callers to fyr_workflow_lib.py.
	pyFiles := map[string]string{
		"workflows/fyr_workflow_lib.py": "def helper():\n    return 1\n",
		"workflows/phase_loop.py":       "import importlib.util\nspec = importlib.util.spec_from_file_location(\"fyr_workflow_lib\", lib_path)\n",
		"workflows/review_parallel.py":  "from . import fyr_workflow_lib\n",
		"workflows/sibling.py":          "import fyr_workflow_lib\n",
		"workflows/isolated.py":         "import os, json\nbad = importlib.util.spec_from_file_location(\"../escape\", lib_path)\n",
	}
	var files []FileMeta
	var gSyms []RankedSymbol
	var rawRefs []RawSymRef
	for p, src := range pyFiles {
		oid := "oid-" + p
		files = append(files, FileMeta{Path: p, OID: oid, Pkg: CanonicalPkgDir(p), LineCount: 10})
		sRows, rRows := ExtractSymbolsAndRefs(p, src)
		for _, sr := range sRows {
			gSyms = append(gSyms, RankedSymbol{
				Idx: len(gSyms), Path: p, OID: oid, Name: sr.Name, Recv: sr.Recv,
				Kind: sr.Kind, Pkg: sr.Pkg, StartLine: sr.StartLine, EndLine: sr.EndLine,
				Sig: sr.Sig, Exported: sr.Exported != 0,
			})
		}
		for _, rr := range rRows {
			rawRefs = append(rawRefs, RawSymRef{
				Path: p, OID: oid, FromSym: rr.FromSym, ToPkg: rr.ToPkg, ToName: rr.ToName,
				Kind: rr.Kind, Confidence: rr.Confidence, Weight: rr.Weight, Line: rr.Line,
			})
		}
	}
	g := NewGraphWithMeta(gSyms, files, nil)
	populateSymGraphRefs(g, rawRefs)
	pairs := g.CollectUndirectedASTFilePairs()
	for _, caller := range []string{"workflows/phase_loop.py", "workflows/review_parallel.py", "workflows/sibling.py"} {
		pair := [2]string{"workflows/fyr_workflow_lib.py", caller}
		if !pairs[pair] {
			t.Errorf("CollectUndirectedASTFilePairs missing %v; got %+v", pair, pairs)
		}
	}
	for pair := range pairs {
		if pair[0] == "workflows/isolated.py" || pair[1] == "workflows/isolated.py" {
			t.Errorf("isolated.py unexpectedly linked in %v", pair)
		}
	}
}
