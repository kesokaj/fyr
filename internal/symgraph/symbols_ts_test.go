package symgraph

import (
	"fmt"
	"strings"
	"testing"
)

func TestTSGenericDefaultTypeParamInlineBodyRefs(t *testing.T) {
	t.Parallel()
	src := `import { decode, parseItem, Formatter } from './codec';

export function parse<T = string>(x: T) { return decode(x); }
export function formatValue<T = { a: number }>(x: T): { ok: boolean } { return parseItem(x); }
export function arrowRet<T = string>(x: T): () => { ok: Formatter } { return decode(x); }
export class Codec {
	parse<T = string>(x: T) { return decode(x); }
	run = <T = string>(x: T) => decode(x);
}
export const arrowParse = <T = string>(x: T) => decode(x);
export const exprParse = function<T = string>(x: T) { return decode(x); };
`
	syms, refs := ExtractSymbolsAndRefs("src/codec_use.ts", src)
	wantSyms := map[string]string{
		"parse": "func", "formatValue": "func", "arrowRet": "func",
		"Codec": "class", "Codec.parse": "method", "Codec.run": "method",
		"arrowParse": "func", "exprParse": "func",
	}
	for qual, wantKind := range wantSyms {
		if sy, ok := findSymbolByQual(syms, qual); !ok || sy.Kind != wantKind {
			t.Errorf("symbol %q = (%+v, %v), want kind %q", qual, sy, ok, wantKind)
		}
	}
	hasRef := func(kind, from, to string) bool {
		for _, r := range refs {
			if r.Kind == kind && r.FromSym == from && r.ToName == to {
				return true
			}
		}
		return false
	}
	for _, want := range [][2]string{
		{"parse", "decode"}, {"formatValue", "parseItem"}, {"arrowRet", "decode"},
		{"Codec.parse", "decode"}, {"Codec.run", "decode"},
		{"arrowParse", "decode"}, {"exprParse", "decode"},
	} {
		if !hasRef("call", want[0], want[1]) {
			t.Errorf("missing expected call ref %s -> %s (refs=%+v)", want[0], want[1], refs)
		}
	}
	if !hasRef("type_ref", "arrowRet", "Formatter") {
		t.Errorf("missing expected type_ref arrowRet -> Formatter (refs=%+v)", refs)
	}
	for _, sym := range []string{"parse", "formatValue", "arrowRet", "Codec.parse", "Codec.run", "arrowParse", "exprParse"} {
		if hasRef("call", sym, sym) || (sym == "Codec.parse" && hasRef("call", sym, "parse")) {
			t.Errorf("unexpected spurious self-call ref on %s", sym)
		}
	}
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
