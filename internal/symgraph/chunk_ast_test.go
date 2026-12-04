package symgraph

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertChunkInvariants(t *testing.T, label, text string, chunks []Chunk) {
	t.Helper()
	lines := SplitLines(text)
	covered := make([]int, len(lines))
	prevEnd := 0
	for i, c := range chunks {
		if c.Line < 1 || c.Line > len(lines) {
			t.Fatalf("%s: chunk[%d] out-of-range Line=%d (total %d)", label, i, c.Line, len(lines))
		}
		if c.Line <= prevEnd {
			t.Fatalf("%s: chunk[%d] Line=%d overlaps or is not ascending after prevEnd=%d", label, i, c.Line, prevEnd)
		}
		if strings.TrimSpace(c.Body) == "" {
			t.Fatalf("%s: chunk[%d] has blank-only body at Line=%d", label, i, c.Line)
		}
		bodyLines := strings.Split(c.Body, "\n")
		if len(bodyLines) > ChunkLines {
			t.Fatalf("%s: chunk[%d] has %d lines > ChunkLines (%d)", label, i, len(bodyLines), ChunkLines)
		}
		if len(bodyLines) > 1 && len(c.Body) > MaxCodeChunkChars {
			t.Fatalf("%s: multi-line chunk[%d] has %d bytes > MaxCodeChunkChars (%d)", label, i, len(c.Body), MaxCodeChunkChars)
		}
		for j, bl := range bodyLines {
			lnIdx := c.Line - 1 + j
			if lnIdx >= len(lines) {
				t.Fatalf("%s: chunk[%d] line %d exceeds file length %d", label, i, lnIdx+1, len(lines))
			}
			if bl != lines[lnIdx] {
				t.Fatalf("%s: chunk[%d] line %d mismatch: got %q, want %q", label, i, lnIdx+1, bl, lines[lnIdx])
			}
			covered[lnIdx]++
		}
		prevEnd = c.Line + len(bodyLines) - 1
	}
	for i, l := range lines {
		if strings.TrimSpace(l) != "" && covered[i] != 1 {
			t.Fatalf("%s: non-blank line %d (%q) covered %d times, want 1", label, i+1, l, covered[i])
		}
	}
}

func assertSymbolSpanBounds(t *testing.T, label, text string, syms []SymbolRow) {
	t.Helper()
	total := len(SplitLines(text))
	for _, s := range syms {
		if s.StartLine < 1 || s.EndLine < s.StartLine || s.EndLine > total {
			t.Fatalf("%s: symbol %s.%s has invalid span %d..%d (total=%d)", label, s.Recv, s.Name, s.StartLine, s.EndLine, total)
		}
	}
}

func findSymbolByQual(syms []SymbolRow, qual string) (SymbolRow, bool) {
	for _, s := range syms {
		q := s.Name
		if s.Recv != "" {
			q = s.Recv + "." + s.Name
		}
		if q == qual {
			return s, true
		}
	}
	return SymbolRow{}, false
}

func TestChunkCodeWithSymbols(t *testing.T) {
	t.Parallel()

	t.Run("go_preamble_struct_methods_and_gaps", func(t *testing.T) {
		src := "package demo\n\nimport \"fmt\"\n\ntype Worker struct {\n\tName string\n}\n\n// helper gap comment\n\nfunc (w *Worker) Run() {\n\tfmt.Println(w.Name)\n}\n\nfunc TopHelper() int {\n\treturn 7\n}\n"
		syms, _ := ExtractSymbolsAndRefs("internal/demo/worker.go", src)
		chunks := ChunkCodeWithSymbols("internal/demo/worker.go", src, syms)
		assertChunkInvariants(t, "go", src, chunks)

		wantHeadings := []string{
			"internal/demo/worker.go",
			"internal/demo/worker.go :: Worker",
			"internal/demo/worker.go",
			"internal/demo/worker.go :: Worker.Run",
			"internal/demo/worker.go :: TopHelper",
		}
		if len(chunks) != len(wantHeadings) {
			t.Fatalf("got %d chunks %+v, want %d", len(chunks), chunks, len(wantHeadings))
		}
		for i, want := range wantHeadings {
			if chunks[i].Heading != want {
				t.Errorf("chunk[%d].Heading = %q, want %q (body=%q)", i, chunks[i].Heading, want, chunks[i].Body)
			}
		}
	})

	t.Run("ts_nested_class_methods_leaf_intervals", func(t *testing.T) {
		src := "import { api } from './api';\n\nexport class Panel {\n  private title = 'hi';\n\n  constructor(t: string) {\n    this.title = t;\n  }\n\n  // inter-method note\n  async load() {\n    return api.get(this.title);\n  }\n}\n\nexport const formatTitle = (s: string) => {\n  return s.trim();\n};\n"
		syms, _ := ExtractSymbolsAndRefs("web/panel.ts", src)
		chunks := ChunkCodeWithSymbols("web/panel.ts", src, syms)
		assertChunkInvariants(t, "ts", src, chunks)

		want := []struct {
			line    int
			heading string
		}{
			{1, "web/panel.ts"},
			{3, "web/panel.ts :: Panel"},
			{6, "web/panel.ts :: Panel.constructor"},
			{10, "web/panel.ts :: Panel"},
			{11, "web/panel.ts :: Panel.load"},
			{14, "web/panel.ts :: Panel"},
			{16, "web/panel.ts :: formatTitle"},
		}
		if len(chunks) != len(want) {
			t.Fatalf("got %d TS chunks %+v, want %d", len(chunks), chunks, len(want))
		}
		for i, w := range want {
			if chunks[i].Line != w.line || chunks[i].Heading != w.heading {
				t.Errorf("chunk[%d] = (line=%d, heading=%q), want (line=%d, heading=%q)",
					i, chunks[i].Line, chunks[i].Heading, w.line, w.heading)
			}
		}
	})

	t.Run("python_class_methods_and_top_level", func(t *testing.T) {
		src := "import os\n\nclass Runner:\n    mode = 'fast'\n\n    def start(self):\n        return self.mode\n\n    # inter-method comment\n    async def stop(self):\n        return None\n\ndef main():\n    return os.getcwd()\n"
		syms, _ := ExtractSymbolsAndRefs("scripts/runner.py", src)
		chunks := ChunkCodeWithSymbols("scripts/runner.py", src, syms)
		assertChunkInvariants(t, "py", src, chunks)

		headings := make([]string, len(chunks))
		for i, c := range chunks {
			headings[i] = c.Heading
		}
		wantHeadings := []string{
			"scripts/runner.py",
			"scripts/runner.py :: Runner",
			"scripts/runner.py :: Runner.start",
			"scripts/runner.py :: Runner",
			"scripts/runner.py :: Runner.stop",
			"scripts/runner.py :: main",
		}
		if strings.Join(headings, "|") != strings.Join(wantHeadings, "|") {
			t.Fatalf("py headings = %v, want %v", headings, wantHeadings)
		}
	})

	t.Run("shell_and_empty_syms_code_file", func(t *testing.T) {
		shSrc := "#!/bin/sh\nset -eu\n\nbuild_all() {\n  echo building\n}\n"
		shSyms, _ := ExtractSymbolsAndRefs("scripts/build.sh", shSrc)
		shChunks := ChunkCodeWithSymbols("scripts/build.sh", shSrc, shSyms)
		assertChunkInvariants(t, "sh", shSrc, shChunks)
		if len(shChunks) != 2 || shChunks[0].Heading != "scripts/build.sh" || shChunks[1].Heading != "scripts/build.sh :: build_all" {
			t.Fatalf("unexpected sh chunks: %+v", shChunks)
		}

		noSymSrc := "x := 1\ny := 2\n"
		noSymChunks := ChunkCodeWithSymbols("pkg/raw.go", noSymSrc, nil)
		assertChunkInvariants(t, "empty-syms", noSymSrc, noSymChunks)
		if len(noSymChunks) != 1 || noSymChunks[0].Heading != "pkg/raw.go" || noSymChunks[0].Line != 1 {
			t.Fatalf("unexpected empty-syms chunks: %+v", noSymChunks)
		}

		if got := ChunkCodeWithSymbols("pkg/blank.go", "  \n\t\n", nil); len(got) != 0 {
			t.Fatalf("expected 0 chunks for blank code file, got %+v", got)
		}
	})

	t.Run("line_and_byte_caps_with_overlong_single_line", func(t *testing.T) {
		// 1) >40 short lines in one symbol -> splits at <= ChunkLines (40).
		var shortLines []string
		shortLines = append(shortLines, "func ManyLines() {")
		for i := 1; i <= 85; i++ {
			shortLines = append(shortLines, fmt.Sprintf("\t_ = %d", i))
		}
		shortLines = append(shortLines, "}")
		shortSrc := strings.Join(shortLines, "\n") + "\n"
		shortSyms := []SymbolRow{{Name: "ManyLines", Kind: "func", StartLine: 1, EndLine: len(shortLines)}}
		shortChunks := ChunkCodeWithSymbols("pkg/many.go", shortSrc, shortSyms)
		assertChunkInvariants(t, "many-lines", shortSrc, shortChunks)
		if len(shortChunks) < 3 {
			t.Fatalf("expected >=3 chunks for %d lines, got %d", len(shortLines), len(shortChunks))
		}
		for i, c := range shortChunks {
			if c.Heading != "pkg/many.go :: ManyLines" {
				t.Errorf("shortChunks[%d].Heading = %q, want pkg/many.go :: ManyLines", i, c.Heading)
			}
		}

		// 2) <40 lines exceeding MaxCodeChunkChars (1500) + a single >1500-byte line kept intact.
		medLine := "\t// " + strings.Repeat("a", 196) // 200 bytes
		giantLine := "\tconst huge = \"" + strings.Repeat("Z", MaxCodeChunkChars+250) + "\""
		byteLines := []string{"func BigBytes() {"}
		for range 10 {
			byteLines = append(byteLines, medLine)
		}
		byteLines = append(byteLines, giantLine)
		for range 3 {
			byteLines = append(byteLines, medLine)
		}
		byteLines = append(byteLines, "}")
		byteSrc := strings.Join(byteLines, "\n") + "\n"
		byteSyms := []SymbolRow{{Name: "BigBytes", Kind: "func", StartLine: 1, EndLine: len(byteLines)}}
		byteChunks := ChunkCodeWithSymbols("pkg/big.go", byteSrc, byteSyms)
		assertChunkInvariants(t, "big-bytes", byteSrc, byteChunks)
		if len(byteChunks) < 4 {
			t.Fatalf("expected byte-capped splitting into >=4 chunks, got %d", len(byteChunks))
		}
		foundGiant := false
		for _, c := range byteChunks {
			if c.Body == giantLine {
				foundGiant = true
			}
		}
		if !foundGiant {
			t.Fatalf("expected >%d-byte single line to stay intact in its own chunk", MaxCodeChunkChars)
		}
	})

	t.Run("markdown_delegates_unchanged_to_ChunkText", func(t *testing.T) {
		md := "# Intro\nLine one.\n```md\n# InsideFence\n```\n## Second\nLine two.\n"
		mdSyms, _ := ExtractSymbolsAndRefs("docs/guide.md", md)
		want := ChunkText("docs/guide.md", md)
		got := ChunkCodeWithSymbols("docs/guide.md", md, mdSyms)
		if len(got) != len(want) {
			t.Fatalf("md chunk len = %d, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("md chunk[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})
}

func TestTSSymbolSpansAndArrows(t *testing.T) {
	t.Parallel()

	tsSrc := strings.Join([]string{
		"import { dep } from './dep';", // 1
		"",                             // 2
		"export type UserID = string;", // 3 (single-line)
		"export function noop() {}",    // 4 (single-line)
		"const hiddenScalar = 42;",     // 5 (must NOT extract)
		"const fakeArrowStr = \"x => { return 1; }\";", // 6 (must NOT extract)
		"let plainLet = 'hello';",                      // 7 (must NOT extract)
		"const objWithCb = { onClick: () => 1 };",      // 8 (must NOT extract)
		"", // 9
		"export function parseBlock(input: { raw: string }): { ok: bool } {", // 10
		"  // } ignored in line comment",                                     // 11
		"  /* } ignored in",                                                  // 12
		"     function fakeInComment() {",                                    // 13 (must NOT extract)
		"  } */",                                                             // 14
		"  const a = \"}\";",                                                 // 15
		"  const b = '}';",                                                   // 16
		"  const c = `template {",                                            // 17
		"    } ${dep({ k: `inner } ${1}` })} }",                              // 18
		"  `;",                                                               // 19
		"  return { ok: Boolean(input.raw + a + b + c) };",                   // 20
		"}", // 21
		"",  // 22
		"export const addInline = (a: number, b: number) => a + b;", // 23 (single-line arrow)
		"const localArrow = async (x: string) => {",                 // 24
		"  const inner = (v: string) => v;",                         // 25 (nested inside func, NOT top-level)
		"  return inner(x);",                                        // 26
		"};",                                                        // 27
		"let letFnExpr = function (n: number) {",                    // 28
		"  return n * 2;",                                           // 29
		"};",                                                        // 30
		"var varArrow: (s: string) => string = (",                   // 31
		"  s: string,",                                              // 32
		") => {",                                                    // 33
		"  return s.toUpperCase();",                                 // 34
		"};",                                                        // 35
		"",                                                          // 36
		"export class Widget {",                                     // 37
		"  private items = new Map();",                              // 38 (field, NOT method)
		"",                                                          // 39
		"  constructor(name: string) {",                             // 40
		"    if (name === '') {",                                    // 41
		"      return;",                                             // 42
		"    }",                                                     // 43
		"  }",                                                       // 44
		"",                                                          // 45
		"  render() {",                                              // 46
		"    for (const x of this.items) {",                         // 47
		"      while (false) {",                                     // 48
		"        switch (x) {",                                      // 49
		"          default: break;",                                 // 50
		"        }",                                                 // 51
		"      }",                                                   // 52
		"    }",                                                     // 53
		"    try {",                                                 // 54
		"      return (1);",                                         // 55
		"    } catch (err) {",                                       // 56
		"      return (0);",                                         // 57
		"    }",                                                     // 58
		"  }",                                                       // 59
		"",                                                          // 60
		"  async load(id: string) {",                                // 61
		"    return dep(id);",                                       // 62
		"  }",                                                       // 63
		"",                                                          // 64
		"  private helper(v: number) {",                             // 65
		"    return v + 1;",                                         // 66
		"  }",                                                       // 67
		"",                                                          // 68
		"  static make() {",                                         // 69
		"    return new Widget('m');",                               // 70
		"  }",                                                       // 71
		"",                                                          // 72
		"  get size() {",                                            // 73
		"    return this.items.size;",                               // 74
		"  }",                                                       // 75
		"",                                                          // 76
		"  set size(v: number) {",                                   // 77
		"    void v;",                                               // 78
		"  }",                                                       // 79
		"}",                                                         // 80
	}, "\n") + "\n"

	syms, _ := ExtractSymbolsAndRefs("web/src/widget.ts", tsSrc)
	assertSymbolSpanBounds(t, "ts", tsSrc, syms)

	wantSpans := []struct {
		qual     string
		kind     string
		start    int
		end      int
		exported int
	}{
		{"UserID", "type", 3, 3, 1},
		{"noop", "func", 4, 4, 1},
		{"parseBlock", "func", 10, 21, 1},
		{"addInline", "func", 23, 23, 1},
		{"localArrow", "func", 24, 27, 0},
		{"letFnExpr", "func", 28, 30, 0},
		{"varArrow", "func", 31, 35, 0},
		{"Widget", "class", 37, 80, 1},
		{"Widget.constructor", "method", 40, 44, 1},
		{"Widget.render", "method", 46, 59, 1},
		{"Widget.load", "method", 61, 63, 1},
		{"Widget.helper", "method", 65, 67, 0},
		{"Widget.make", "method", 69, 71, 1},
	}
	for _, w := range wantSpans {
		got, ok := findSymbolByQual(syms, w.qual)
		if !ok {
			t.Errorf("missing TS symbol %q; got %+v", w.qual, syms)
			continue
		}
		if got.StartLine != w.start || got.EndLine != w.end || got.Kind != w.kind || got.Exported != w.exported {
			t.Errorf("TS symbol %q = (kind=%s span=%d..%d exp=%d), want (kind=%s span=%d..%d exp=%d)",
				w.qual, got.Kind, got.StartLine, got.EndLine, got.Exported, w.kind, w.start, w.end, w.exported)
		}
	}

	// Both get size (73..75) and set size (77..79) must be extracted with Recv=Widget.
	sizeSpans := map[string]bool{}
	for _, s := range syms {
		if s.Recv == "Widget" && s.Name == "size" {
			sizeSpans[fmt.Sprintf("%d..%d", s.StartLine, s.EndLine)] = true
		}
	}
	for _, want := range []string{"73..75", "77..79"} {
		if !sizeSpans[want] {
			t.Errorf("missing Widget.size getter/setter span %s; got %v", want, sizeSpans)
		}
	}

	// Must-fail negative assertions: control-flow, scalars, fields, comments, and nested locals.
	forbidden := []string{
		"hiddenScalar", "fakeArrowStr", "plainLet", "objWithCb", "fakeInComment", "inner", "items",
		"if", "for", "while", "switch", "catch", "return", "try",
		"Widget.if", "Widget.for", "Widget.while", "Widget.switch", "Widget.catch", "Widget.return", "Widget.items",
	}
	for _, bad := range forbidden {
		if got, ok := findSymbolByQual(syms, bad); ok {
			t.Errorf("forbidden TS symbol %q unexpectedly extracted: %+v", bad, got)
		}
	}

	// Unclosed brace at EOF still respects 1 <= StartLine <= EndLine <= totalLines.
	unclosed := "export function broken() {\n  const x = 1;\n"
	uSyms, _ := ExtractSymbolsAndRefs("web/broken.ts", unclosed)
	assertSymbolSpanBounds(t, "ts-unclosed", unclosed, uSyms)
	if len(uSyms) != 1 || uSyms[0].StartLine != 1 || uSyms[0].EndLine != 2 {
		t.Fatalf("unexpected unclosed TS sym: %+v", uSyms)
	}

	// JS file: exported object const keeps Kind=const, class method named get(), and arrow field.
	jsSrc := "export const CONFIG = {\n  retries: 3,\n};\nclass Store {\n  get(k) {\n    return k;\n  }\n  onTick = (n) => {\n    return n + 1;\n  };\n}\n"
	jsSyms, _ := ExtractSymbolsAndRefs("web/store.js", jsSrc)
	assertSymbolSpanBounds(t, "js", jsSrc, jsSyms)
	wantJS := []struct {
		qual, kind string
		start, end int
	}{
		{"CONFIG", "const", 1, 3},
		{"Store", "class", 4, 11},
		{"Store.get", "method", 5, 7},
		{"Store.onTick", "method", 8, 10},
	}
	for _, w := range wantJS {
		got, ok := findSymbolByQual(jsSyms, w.qual)
		if !ok || got.Kind != w.kind || got.StartLine != w.start || got.EndLine != w.end {
			t.Errorf("JS symbol %q = %+v (ok=%v), want kind=%s %d..%d", w.qual, got, ok, w.kind, w.start, w.end)
		}
	}
}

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

func TestBuildSymbolBodySanitizesControlAndBidi(t *testing.T) {
	t.Parallel()
	srcLines := []string{
		"func Evil() string {",
		"\treturn \"\x1b[31mred\x1b[0m\r\x07\u202efake\u2028line\u2029para\u200bzw\ufe0f\"",
		"}",
	}
	sc := &Scope{
		LineText: func(oid string, line int) string {
			if line < 1 || line > len(srcLines) {
				return ""
			}
			return srcLines[line-1]
		},
	}
	selected := []RankedSymbol{{
		Path:      "pkg/evil\x1b[2J.go",
		OID:       "oid-evil",
		Name:      "Evil\u202eName",
		Kind:      "func",
		StartLine: 1,
		EndLine:   3,
		Exported:  true,
	}}
	for _, budget := range []int{2000, 50} {
		out := sc.renderSymbolBodyWithinBudget("pkg/evil\x1b[2J.go", []string{"Evil\rFilter"}, selected, budget)
		for _, bad := range []string{"\x1b", "\r", "\x07", "\u202e", "\u2028", "\u2029", "\u200b", "\ufe0f"} {
			if strings.Contains(out, bad) {
				t.Errorf("budget=%d: output leaked unsanitized control/bidi sequence %q:\n%q", budget, bad, out)
			}
		}
		if budget == 2000 && !strings.Contains(out, "  2: \treturn ") {
			t.Errorf("budget=%d: expected source tab indentation preserved, got:\n%q", budget, out)
		}
	}

	// Exercise public BuildSymbolBody missing-file error and unmatched-symbol error sanitization.
	var emptyOut bytes.Buffer
	if err := sc.BuildSymbolBody("pkg/missing\x1b[31m\u202e.go", nil, 2000, &emptyOut); err == nil {
		t.Fatalf("expected missing-symbols error on nil DB scope")
	} else {
		for _, bad := range []string{"\x1b", "\u202e"} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("BuildSymbolBody missing-file error leaked %q: %q", bad, err.Error())
			}
		}
	}
	if _, err := selectSymbolBodyTargets("pkg/evil\x1b[2J.go", selected, []string{"NoMatch\r\u202e"}); err == nil {
		t.Fatalf("expected unmatched-symbol error")
	} else {
		for _, bad := range []string{"\x1b", "\r", "\u202e"} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("selectSymbolBodyTargets error leaked %q: %q", bad, err.Error())
			}
		}
	}

	// Sibling slice renderers (FormatHop0Symbol and renderSliceCapsule) must also sanitize control/bidi bytes.
	g := NewGraphWithMeta(selected, nil, nil)
	sliceOut := sc.renderSliceCapsule(SliceOptions{Slice: "Evil\x1b[31m\u202e", Budget: 2000}, g, SliceTiers{Hop0: []int{0}}, 8000)
	for _, bad := range []string{"\x1b", "\r", "\x07", "\u202e", "\u2028", "\u2029", "\u200b", "\ufe0f"} {
		if strings.Contains(sliceOut, bad) {
			t.Errorf("renderSliceCapsule leaked %q:\n%q", bad, sliceOut)
		}
	}
}

func TestTSDeclLineNoSpuriousSelfCalls(t *testing.T) {
	t.Parallel()
	src := strings.Join([]string{
		"import { MyType, Config, Res, helperFn, draw, boot, check, tick, makeVal } from './deps';", // 1
		"",                              // 2
		"export const VAL = makeVal();", // 3
		"export function runTask(x: MyType) { return helperFn(x); }",                               // 4
		"export function parseBlock(input: { raw: MyType }): { ok: Res } { return check(input); }", // 5
		"export const add = (x: MyType): Res => helperFn(x);",                                      // 6
		"export const typed: (x: MyType) => Res = (x) => helperFn(x);",                             // 7
		"let fnExpr = function named(x: MyType) { return helperFn(x); };",                          // 8
		"",                             // 9
		"export class Widget {",        // 10
		"  constructor(cfg: Config) {", // 11
		"    boot(cfg);",               // 12
		"  }",                          // 13
		"  async load(id: MyType): Promise<Res> {",         // 14
		"    return helperFn(id);",                         // 15
		"  }",                                              // 16
		"  render() { return draw(); }",                    // 17
		"  onTick = (n: MyType) => tick(n);",               // 18
		"  oneLineCtor(cfg: Config) { return boot(cfg); }", // 19
		"}", // 20
	}, "\n") + "\n"

	_, refs := ExtractSymbolsAndRefs("web/src/widget.ts", src)

	// Must-fail: declaration names must never emit spurious self-call refs on their decl lines.
	spurious := map[string]int{
		"runTask": 4, "parseBlock": 5, "add": 6, "typed": 7, "named": 8,
		"constructor": 11, "load": 14, "render": 17, "onTick": 18, "oneLineCtor": 19,
	}
	for _, r := range refs {
		if r.Kind != "call" {
			continue
		}
		if declLine, ok := spurious[r.ToName]; ok && r.Line == declLine {
			t.Errorf("spurious self-call emitted on declaration line %d: %+v", declLine, r)
		}
	}

	// Positive cases: header type refs and post-delimiter body calls are still extracted.
	wantRefs := []struct {
		from, kind, to string
		line           int
	}{
		{"VAL", "call", "makeVal", 3},
		{"runTask", "type_ref", "MyType", 4},
		{"runTask", "call", "helperFn", 4},
		{"parseBlock", "type_ref", "MyType", 5},
		{"parseBlock", "type_ref", "Res", 5},
		{"parseBlock", "call", "check", 5},
		{"add", "type_ref", "MyType", 6},
		{"add", "type_ref", "Res", 6},
		{"add", "call", "helperFn", 6},
		{"typed", "type_ref", "MyType", 7},
		{"typed", "call", "helperFn", 7},
		{"fnExpr", "type_ref", "MyType", 8},
		{"fnExpr", "call", "helperFn", 8},
		{"Widget.constructor", "type_ref", "Config", 11},
		{"Widget.constructor", "call", "boot", 12},
		{"Widget.load", "type_ref", "MyType", 14},
		{"Widget.load", "type_ref", "Res", 14},
		{"Widget.load", "call", "helperFn", 15},
		{"Widget.render", "call", "draw", 17},
		{"Widget.onTick", "type_ref", "MyType", 18},
		{"Widget.onTick", "call", "tick", 18},
		{"Widget.oneLineCtor", "type_ref", "Config", 19},
		{"Widget.oneLineCtor", "call", "boot", 19},
	}
	for _, w := range wantRefs {
		found := false
		for _, r := range refs {
			if r.FromSym == w.from && r.Kind == w.kind && r.ToName == w.to && r.Line == w.line {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected TS ref %+v in %+v", w, refs)
		}
	}
}

func TestTSUnbracedMultilineArrowSpans(t *testing.T) {
	t.Parallel()
	src := strings.Join([]string{
		"import { helperFn } from './dep';",     // 1
		"export const compute = (a: number) =>", // 2
		"  helperFn(a);",                        // 3
		"",                                      // 4
		"export const sum = (",                  // 5
		"  a: number,",                          // 6
		"  b: number,",                          // 7
		") =>",                                  // 8
		"  helperFn(a + b);",                    // 9
		"",                                      // 10
		"export class Calc {",                   // 11
		"  run = (x: number) =>",                // 12
		"    helperFn(x);",                      // 13
		"}",                                     // 14
		"",                                      // 15
		"export const tail = (x: number) =>",    // 16
		"  helperFn(x)",                         // 17 (EOF without semicolon)
	}, "\n") + "\n"

	syms, refs := ExtractSymbolsAndRefs("web/src/arrows.ts", src)
	assertSymbolSpanBounds(t, "ts-arrows", src, syms)
	lines := SplitLines(src)

	want := []struct {
		qual       string
		start, end int
		callLine   int
	}{
		{"compute", 2, 3, 3},
		{"sum", 5, 9, 9},
		{"Calc.run", 12, 13, 13},
		{"tail", 16, 17, 17},
	}
	for _, w := range want {
		got, ok := findSymbolByQual(syms, w.qual)
		if !ok {
			t.Fatalf("missing symbol %q in %+v", w.qual, syms)
		}
		if got.StartLine != w.start || got.EndLine != w.end {
			t.Errorf("%s span = %d..%d, want %d..%d", w.qual, got.StartLine, got.EndLine, w.start, w.end)
		}
		wantHash := HashString(strings.Join(lines[w.start-1:w.end], "\n"))
		if got.BodyHash != wantHash {
			t.Errorf("%s BodyHash = %q, want hash of lines %d..%d (%q)", w.qual, got.BodyHash, w.start, w.end, wantHash)
		}
		foundCall := false
		for _, r := range refs {
			if r.Kind == "call" && r.ToName == "helperFn" && r.Line == w.callLine && r.FromSym == w.qual {
				foundCall = true
				break
			}
		}
		if !foundCall {
			t.Errorf("%s missing attributed call helperFn at line %d; refs=%+v", w.qual, w.callLine, refs)
		}
	}
}

func TestSliceRenderAndCompactSanitizeAllFields(t *testing.T) {
	t.Parallel()
	dirty := "\x1b[31m\r\x07\u202e\u2028\u2029\u200b\ufe0f"
	badTokens := []string{"\x1b", "\r", "\x07", "\u202e", "\u2028", "\u2029", "\u200b", "\ufe0f"}

	// CompactSig must collapse normal whitespace AND strip ANSI/CR/bidi/control escapes.
	if got := CompactSig("func A(\n\tx int\n)", 40); got != "func A( x int )" {
		t.Errorf("CompactSig normal whitespace = %q, want %q", got, "func A( x int )")
	}
	sigClean := CompactSig("func Evil() "+dirty, 80)
	for _, bad := range badTokens {
		if strings.Contains(sigClean, bad) {
			t.Errorf("CompactSig leaked %q in %q", bad, sigClean)
		}
	}

	// Build a graph with Hop 0 (>18 lines so compact falls back to snippet line), Hop 1, caller, callee, and test caller.
	syms := []RankedSymbol{
		{Idx: 0, Path: "pkg/a" + dirty + ".go", OID: "o0", Name: "Alpha" + dirty, Kind: "func", StartLine: 1, EndLine: 30, Sig: "func Alpha() " + dirty, Exported: true},
		{Idx: 1, Path: "pkg/b" + dirty + ".go", OID: "o1", Name: "Beta" + dirty, Kind: "func", StartLine: 1, EndLine: 10, Sig: "func Beta() " + dirty, Exported: true},
		{Idx: 2, Path: "pkg/c" + dirty + "_test.go", OID: "o2", Name: "TestC" + dirty, Kind: "func", StartLine: 1, EndLine: 10, Sig: "func TestC() " + dirty, Exported: true},
	}
	g := NewGraphWithMeta(syms, nil, nil)
	g.Out[0] = []Edge{{FromIdx: 0, ToIdx: 1, Kind: "call", Confidence: "EXT" + dirty, FromPath: syms[0].Path}}
	g.In[0] = []Edge{{FromIdx: 2, ToIdx: 0, Kind: "call", Confidence: "EXT" + dirty, FromPath: syms[2].Path}}

	sc := &Scope{
		LinkedRecords: func(map[string]bool, func(string) []LinkedRecord) []LinkedRecord {
			return []LinkedRecord{{
				ID:     "ADR-999" + dirty,
				Status: "open" + dirty,
				Title:  "Title " + dirty,
			}}
		},
		CoChangeHints: func(map[string]bool) []string {
			return []string{"pkg/co" + dirty + ".go (3 co-edits)"}
		},
		LineText: func(oid string, line int) string { return "line " + dirty },
	}
	tiers := SliceTiers{
		Hop0: []int{0},
		Hop1: []Hop1Cand{{Idx: 1, Confidence: "CONF" + dirty}},
	}
	specFn := func([]string, int) string {
		return "SPEC-1: must not leak " + dirty + "\nline two " + dirty
	}

	for _, hook := range []string{"", "pre-invocation"} {
		out := sc.renderSliceCapsule(SliceOptions{
			Slice:            "Alpha" + dirty,
			Budget:           2000,
			Hook:             hook,
			FormatSpecDigest: specFn,
		}, g, tiers, 8000)
		for _, want := range []string{"linked_records:", "co_change_hint:", "spec_contracts:"} {
			if !strings.Contains(out, want) {
				t.Errorf("hook=%q renderSliceCapsule missing section %q:\n%s", hook, want, out)
			}
		}
		for _, bad := range badTokens {
			if strings.Contains(out, bad) {
				t.Errorf("hook=%q renderSliceCapsule leaked %q:\n%q", hook, bad, out)
			}
		}
	}

	compact := sc.RenderCompactHookCapsule(SliceOptions{Slice: "Alpha", Hook: "pre-invocation"}, g, tiers, CompactHookMaxBytes)
	for _, want := range []string{"[Hop 0]", "[Hop 1]", "graph:", "affected_tests:", "linked_records:"} {
		if !strings.Contains(compact, want) {
			t.Errorf("RenderCompactHookCapsule missing %q:\n%s", want, compact)
		}
	}
	for _, bad := range badTokens {
		if strings.Contains(compact, bad) {
			t.Errorf("RenderCompactHookCapsule leaked %q:\n%q", bad, compact)
		}
	}
}

func TestLoadFileLinesConfinedAndBounded(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "ok.go"), []byte("package sub\nfunc Ok() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape_link.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sub", "ok.go"), filepath.Join(root, "in_link.go")); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, MaxFileBytes+64)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(filepath.Join(root, "huge.go"), big, 0o600); err != nil {
		t.Fatal(err)
	}

	sc := &Scope{Projects: []string{root}}

	// Positive case: regular in-root file within MaxFileBytes.
	lines, ok := sc.loadFileLines("sub/ok.go")
	if !ok || len(lines) != 2 || lines[1] != "func Ok() {}" {
		t.Fatalf("loadFileLines(sub/ok.go) = (%v, %v), want 2 lines", lines, ok)
	}

	// Must-fail: traversal, symlinks (escaping or internal), oversized file, directory.
	for _, bad := range []string{"../secret.txt", "escape_link.go", "in_link.go", "huge.go", "sub", outside} {
		if got, ok := sc.loadFileLines(bad); ok {
			t.Errorf("loadFileLines(%q) unexpectedly succeeded (%d lines)", bad, len(got))
		}
	}
}
