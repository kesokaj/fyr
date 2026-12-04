package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
)

func symbolCitationFixtures() map[string]string {
	goSrc := strings.Join([]string{
		"package app",                      // 1
		"",                                 // 2
		"// padding before const",          // 3
		"// padding before const 2",        // 4
		"const DefaultLimit = 42",          // 5
		"",                                 // 6
		"// padding before Compute",        // 7
		"// padding before Compute 2",      // 8
		"// padding before Compute 3",      // 9
		"func Compute(x int) int {",        // 10
		"	y := x + DefaultLimit",           // 11
		"	y = y * 2",                       // 12
		"	return y",                        // 13
		"}",                                // 14
		"",                                 // 15
		"type Worker struct {",             // 16
		"	label string",                    // 17
		"}",                                // 18
		"",                                 // 19
		"func (w *Worker) Run() string {",  // 20
		"	if w == nil {",                   // 21
		"		return \"\"",                    // 22
		"	}",                               // 23
		"	return w.label",                  // 24
		"}",                                // 25
		"",                                 // 26
		"func (w Worker) Label() string {", // 27
		"	return w.label",                  // 28
		"}",                                // 29
		"",                                 // 30
		"type Box[T any] struct{ v T }",    // 31
		"func (b *Box[T]) Get() T {",       // 32
		"	return b.v",                      // 33
		"}",                                // 34
		"// trailing 35",                   // 35
		"// trailing 36",                   // 36
		"// trailing 37",                   // 37
		"// trailing 38",                   // 38
	}, "\n") + "\n"

	tsSrc := strings.Join([]string{
		"// ts header 1",                        // 1
		"// ts header 2",                        // 2
		"// ts header 3",                        // 3
		"// ts header 4",                        // 4
		"export class AuthService {",            // 5
		"  private prefix = 'ok';",              // 6
		"",                                      // 7
		"  // method comment",                   // 8
		"  async login(user: string) {",         // 9
		"    const clean = user.trim();",        // 10
		"    return this.prefix + ':' + clean;", // 11
		"  }",                                   // 12
		"}",                                     // 13
		"",                                      // 14
		"// arrow helper",                       // 15
		"export const formatUser = (u: string) => {", // 16
		"  return u.toLowerCase();",                  // 17
		"};",                                         // 18
		"",                                           // 19
		"export function createAuth() {",             // 20
		"  return new AuthService();",                // 21
		"}",                                          // 22
		"// trailing 23",                             // 23
		"// trailing 24",                             // 24
		"// trailing 25",                             // 25
		"// trailing 26",                             // 26
	}, "\n") + "\n"

	pySrc := strings.Join([]string{
		"# py header 1",                   // 1
		"# py header 2",                   // 2
		"# py header 3",                   // 3
		"# py header 4",                   // 4
		"class Validator:",                // 5
		"    mode = 'strict'",             // 6
		"",                                // 7
		"    # method comment",            // 8
		"    def check_item(self, item):", // 9
		"        if not item:",            // 10
		"            return False",        // 11
		"        return True",             // 12
		"",                                // 13
		"# top-level function",            // 14
		"def run_all(items):",             // 15
		"    v = Validator()",             // 16
		"    return [v.check_item(x) for x in items]", // 17
		"# trailing 18", // 18
		"# trailing 19", // 19
		"# trailing 20", // 20
		"# trailing 21", // 21
	}, "\n") + "\n"

	shSrc := strings.Join([]string{
		"#!/bin/sh",             // 1
		"set -eu",               // 2
		"# header 3",            // 3
		"# header 4",            // 4
		"# header 5",            // 5
		"setup_env() {",         // 6
		"  export APP_ENV=dev",  // 7
		"  echo ready",          // 8
		"}",                     // 9
		"",                      // 10
		"# deploy comment",      // 11
		"function run_deploy {", // 12
		"  setup_env",           // 13
		"  echo deployed",       // 14
		"}",                     // 15
		"# trailing 16",         // 16
		"# trailing 17",         // 17
		"# trailing 18",         // 18
		"# trailing 19",         // 19
	}, "\n") + "\n"

	return map[string]string{
		"internal/app.go":      goSrc,
		"web/auth.ts":          tsSrc,
		"scripts/validator.py": pySrc,
		"scripts/deploy.sh":    shSrc,
	}
}

func TestSymbolCitationVerification(t *testing.T) {
	t.Parallel()

	t.Run("valid_go_citations_within_tolerance", func(t *testing.T) {
		t.Parallel()
		files := symbolCitationFixtures()
		files["README.md"] = strings.Join([]string{
			"# Valid Go citations",
			"Exact range: `internal/app.go:10-14 (Compute)` and single line `internal/app.go:10 (Compute)` and body `internal/app.go:12 (Compute)`.",
			"Tolerance -2/+2: `internal/app.go:8-12 (Compute)`, `internal/app.go:12-16 (Compute)`, `internal/app.go:8 (Compute)`, `internal/app.go:16 (Compute)`.",
			"Sub-range: `internal/app.go:11-13 (Compute)`.",
			"Const exact/-2/+2: `internal/app.go:5 (DefaultLimit)`, `internal/app.go:3 (DefaultLimit)`, `internal/app.go:7 (DefaultLimit)`.",
			"Struct: `internal/app.go:16-18 (Worker)`.",
			"Methods: `internal/app.go:20-25 (Run)`, `internal/app.go:20-25 (Worker.Run)`, `internal/app.go:22 (Worker.Run)`, `internal/app.go:20-25 ((*Worker).Run)`, `internal/app.go:27-29 ((Worker).Label)`.",
			"Generic receiver: `internal/app.go:32-34 ((*Box[T]).Get)` and `internal/app.go:32 (Box.Get)`.",
			"Leading dot-slash: `./internal/app.go:10-14 (Compute)`.",
		}, "\n") + "\n"

		rep := run(t, repo(t, files))
		same(t, rep.Findings)
	})

	t.Run("valid_ts_py_sh_citations_within_tolerance", func(t *testing.T) {
		t.Parallel()
		files := symbolCitationFixtures()
		files["README.md"] = strings.Join([]string{
			"# Valid non-Go citations",
			"TS class/method/arrow/func: `web/auth.ts:5-13 (AuthService)`, `web/auth.ts:9-12 (AuthService.login)`, `web/auth.ts:7-10 (AuthService.login)`, `web/auth.ts:11-14 (AuthService.login)`, `web/auth.ts:10 (login)`, `web/auth.ts:16-18 (formatUser)`, `web/auth.ts:20-22 (createAuth)`.",
			"Py class/method/func: `scripts/validator.py:5-12 (Validator)`, `scripts/validator.py:9-12 (Validator.check_item)`, `scripts/validator.py:7-10 (Validator.check_item)`, `scripts/validator.py:11-14 (Validator.check_item)`, `scripts/validator.py:10 (check_item)`, `scripts/validator.py:15-17 (run_all)`.",
			"Sh funcs: `scripts/deploy.sh:6-9 (setup_env)`, `scripts/deploy.sh:4-7 (setup_env)`, `scripts/deploy.sh:8-11 (setup_env)`, `scripts/deploy.sh:7 (setup_env)`, `scripts/deploy.sh:12-15 (run_deploy)`, `scripts/deploy.sh:13-14 (run_deploy)`.",
		}, "\n") + "\n"

		rep := run(t, repo(t, files))
		same(t, rep.Findings)
	})

	t.Run("drifted_line_citations_emit_findings", func(t *testing.T) {
		t.Parallel()
		files := symbolCitationFixtures()
		files["README.md"] = strings.Join([]string{
			"# Drifted citations (>= 3 lines off)",
			"Go before StartLine-2: `internal/app.go:7 (Compute)` and `internal/app.go:7-11 (Compute)`.",
			"Go after EndLine+2: `internal/app.go:17 (Compute)` and `internal/app.go:13-17 (Compute)`.",
			"Go method drifted: `internal/app.go:17 (Worker.Run)` and `internal/app.go:28 ((*Worker).Run)`.",
			"TS drifted: `web/auth.ts:6 (AuthService.login)` and `web/auth.ts:15 (AuthService.login)`.",
			"Py drifted: `scripts/validator.py:6 (Validator.check_item)` and `scripts/validator.py:15 (Validator.check_item)`.",
			"Sh drifted: `scripts/deploy.sh:3 (setup_env)` and `scripts/deploy.sh:12 (setup_env)`.",
		}, "\n") + "\n"

		rep := run(t, repo(t, files))
		same(t, rep.Findings,
			"README.md:2 line", "README.md:2 line",
			"README.md:3 line", "README.md:3 line",
			"README.md:4 line", "README.md:4 line",
			"README.md:5 line", "README.md:5 line",
			"README.md:6 line", "README.md:6 line",
			"README.md:7 line", "README.md:7 line",
		)
		d, s, r, tr := Counts(rep.Findings)
		if d != 12 || s != 0 || r != 0 || tr != 0 {
			t.Errorf("Counts = (%d, %d, %d, %d), want (12, 0, 0, 0)", d, s, r, tr)
		}
		for _, f := range rep.Findings {
			if !strings.Contains(f.Text, "outside ±2 lines") {
				t.Errorf("expected drift detail in finding %q", f.Text)
			}
		}
	})

	t.Run("renamed_and_missing_symbols_emit_findings", func(t *testing.T) {
		t.Parallel()
		files := symbolCitationFixtures()
		files["README.md"] = strings.Join([]string{
			"# Missing and renamed symbols",
			"Go missing: `internal/app.go:10-14 (OldCompute)` and wrong recv `internal/app.go:20-25 (Other.Run)` and `internal/app.go:20-25 ((*Other).Run)`.",
			"TS missing: `web/auth.ts:9-12 (AuthService.logout)` and `web/auth.ts:16-18 (oldFormat)`.",
			"Py missing: `scripts/validator.py:9-12 (Validator.missing_check)` and `scripts/validator.py:15-17 (renamed_fn)`.",
			"Sh missing: `scripts/deploy.sh:6-9 (old_setup)`.",
			"Missing file: `internal/missing.go:1-5 (Compute)` and out-of-bounds `internal/app.go:1-99 (Compute)`.",
		}, "\n") + "\n"

		rep := run(t, repo(t, files))
		same(t, rep.Findings,
			"README.md:2 line", "README.md:2 line", "README.md:2 line",
			"README.md:3 line", "README.md:3 line",
			"README.md:4 line", "README.md:4 line",
			"README.md:5 line",
			"README.md:6 path", "README.md:6 line",
		)
		notFoundCount := 0
		for _, f := range rep.Findings {
			if strings.Contains(f.Text, "not found") {
				notFoundCount++
			}
		}
		if notFoundCount != 8 {
			t.Errorf("got %d not-found findings, want 8; all=%+v", notFoundCount, rep.Findings)
		}
	})

	t.Run("prose_parentheticals_and_non_code_files_skipped", func(t *testing.T) {
		t.Parallel()
		files := symbolCitationFixtures()
		files["docs/guide.md"] = "# Guide\n\nLine 3\nLine 4\nLine 5\n"
		files["config/settings.json"] = "{\n  \"port\": 8080,\n  \"mode\": \"prod\"\n}\n"
		files["config/app.yaml"] = "service:\n  name: demo\n  port: 8080\n"
		files["db/schema.sql"] = "CREATE TABLE users (\n  id INT PRIMARY KEY\n);\n"
		files["testdata/fixture.go"] = "package fixture\n\nfunc Hidden() {}\n"
		files["internal/gen.go"] = "// Code generated by mockgen. DO NOT EDIT.\n\npackage app\n\nfunc Generated() {}\n"
		files["README.md"] = strings.Join([]string{
			"# Non-symbol parentheticals and non-code files",
			"Prose parens: `internal/app.go:10 (default)`, `internal/app.go:10-14 (optional)`, `internal/app.go:10 (see ADR-542)`, `internal/app.go:10-14 (read-only)`.",
			"More prose: `web/auth.ts:9 (required)`, `scripts/validator.py:9 (deprecated)`, `scripts/deploy.sh:6 (read-only)`.",
			"Non-code files: `docs/guide.md:1-5 (Overview)`, `config/settings.json:1-4 (ServerConfig)`, `config/app.yaml:1-3 (Database)`.",
			"Non-extracted & excluded code: `db/schema.sql:1-3 (CreateUsers)`, `testdata/fixture.go:1-3 (Missing)`, `internal/gen.go:1-5 (Generated)`.",
		}, "\n") + "\n"

		rep := run(t, repo(t, files))
		same(t, rep.Findings)
	})

	t.Run("multiple_receivers_same_method_name", func(t *testing.T) {
		t.Parallel()
		multiGo := strings.Join([]string{
			"package multi",           // 1
			"",                        // 2
			"type Alpha struct{}",     // 3
			"type Beta struct{}",      // 4
			"",                        // 5
			"// pad 6",                // 6
			"// pad 7",                // 7
			"func (a *Alpha) Run() {", // 8
			"	_ = a",                  // 9
			"}",                       // 10
			"// pad 11",               // 11
			"// pad 12",               // 12
			"// pad 13",               // 13
			"// pad 14",               // 14
			"// pad 15",               // 15
			"// pad 16",               // 16
			"// pad 17",               // 17
			"// pad 18",               // 18
			"// pad 19",               // 19
			"// pad 20",               // 20
			"// pad 21",               // 21
			"// pad 22",               // 22
			"// pad 23",               // 23
			"// pad 24",               // 24
			"func (b *Beta) Run() {",  // 25
			"	_ = b",                  // 26
			"}",                       // 27
		}, "\n") + "\n"

		dir := repo(t, map[string]string{
			"internal/multi.go": multiGo,
			"README.md": strings.Join([]string{
				"Valid bare match to second receiver: `internal/multi.go:25-27 (Run)` and qualified `internal/multi.go:8-10 (Alpha.Run)`.",
				"Drifted qualified match: `internal/multi.go:25-27 (Alpha.Run)`.",
				"Drifted bare match in gap: `internal/multi.go:16-18 (Run)`.",
			}, "\n") + "\n",
		})
		rep := run(t, dir)
		same(t, rep.Findings, "README.md:2 line", "README.md:3 line")
	})

	t.Run("symlink_out_of_root_and_ignored_files", func(t *testing.T) {
		t.Parallel()
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("package s\nfunc Secret() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dir := repo(t, map[string]string{
			".gitignore":       ".agents/scratch/\n",
			".agents/keep.txt": "keep\n",
			"internal/a.go":    "package a\n\nfunc Live() {}\n",
			"README.md":        "Symlink: `internal/out/secret.go:1-2 (Secret)` and ignored `.agents/scratch/tmp.go:1-2 (Missing)`.\n",
		})
		if err := os.Symlink(outside, filepath.Join(dir, "internal", "out")); err != nil {
			t.Fatal(err)
		}
		rep := run(t, dir)
		same(t, rep.Findings, "README.md:1 path")
		if len(rep.Findings) == 1 && !strings.Contains(rep.Findings[0].Text, "does not resolve inside this checkout") {
			t.Errorf("expected symlink refusal, got %q", rep.Findings[0].Text)
		}
	})

	t.Run("living_record_and_parser_edge_cases", func(t *testing.T) {
		t.Parallel()
		files := symbolCitationFixtures()
		files[".agents/trail.jsonl"] = trailLine(t, "SPEC-demo", "spec", "current", strings.Join([]string{
			"# Spec — demo",
			"",
			"## Purpose",
			"Demo spec for symbol citations.",
			"",
			"## Behaviour",
			"Valid: `internal/app.go:10-14 (Compute)`.",
			"Drifted: `internal/app.go:7 (Compute)`.",
			"Missing: `internal/app.go:10-14 (GoneFunc)`.",
			"",
			"## Interfaces",
			"`internal/app.go:10-14 (Compute)`",
			"",
			"## Data",
			"None.",
			"",
			"## Failure modes",
			"None.",
			"",
			"## Verification",
			"`app.go`",
		}, "\n"))
		files["README.md"] = strings.Join([]string{
			"# Parser edge cases",
			"Skipped (no :line or multiple parens): `internal/app.go (Compute)` `internal/app.go:10 (a) (b)` `internal/app.go:10-14 (Compute) extra`.",
			"Invalid range & directory: `internal/app.go:0-5 (Compute)` `internal/app.go:14-10 (Compute)` `internal:1 (Compute)`.",
			"Out-of-bounds with prose paren: `internal/app.go:999 (default)`.",
		}, "\n") + "\n"

		rep := run(t, repo(t, files))
		same(t, rep.Findings,
			"README.md:3 line", "README.md:3 line", "README.md:3 line",
			"README.md:4 line",
			"SPEC-demo:8 line", "SPEC-demo:9 line",
		)
	})

	t.Run("memoizes_extracted_symbols_per_path", func(t *testing.T) {
		t.Parallel()
		orig := "package app\n\nfunc Compute() int {\n\treturn 42\n}\n\nfunc Helper() int {\n\treturn 7\n}\n"
		mutated := "package app\n\nfunc Changed() int {\n\treturn 42\n}\n\nfunc Helper() int {\n\treturn 7\n}\n"
		gen := "// Code generated by mockgen. DO NOT EDIT.\n\npackage app\n\nfunc Generated() {}\n"
		later := "package app\n\nfunc Later() int {\n\treturn 9\n}\n"
		dir := repo(t, map[string]string{
			"internal/app.go":   orig,
			"internal/gen.go":   gen,
			"internal/later.go": later,
			"README.md": strings.Join([]string{
				"Multi citations same file: `internal/app.go:3-5 (Compute)`, `./internal/app.go:3 (Compute)`, `internal/app.go:7-9 (Helper)`, `internal/app.go:3-5 (Missing)`.",
				"Generated repeated: `internal/gen.go:5 (Generated)` and `internal/gen.go:5 (Other)`.",
				"Line-only first then symbol twice: `internal/later.go:3`, `internal/later.go:3-5 (Later)`, `internal/later.go:4 (Later)`.",
			}, "\n") + "\n",
		})
		k, err := open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer k.root.Close()

		calls := map[string]int{}
		k.extractSymbols = func(p, text string) ([]symgraph.SymbolRow, []symgraph.SymRefRow) {
			calls[p]++
			return symgraph.ExtractSymbolsAndRefs(p, text)
		}

		fs := k.docsRule(k.docsFiles(), nil, vocab)
		same(t, fs, "README.md:1 line")
		for _, wantPath := range []string{"internal/app.go", "internal/gen.go", "internal/later.go"} {
			if calls[wantPath] != 1 {
				t.Errorf("extractSymbols(%q) called %d times, want 1", wantPath, calls[wantPath])
			}
		}
		if entry := k.symbols["internal/app.go"]; !entry.ok || len(entry.syms) < 2 {
			t.Errorf("cached symbols for internal/app.go = %+v, want ok with >=2 symbols", entry)
		}
		if entry := k.symbols["internal/gen.go"]; entry.ok {
			t.Errorf("cached entry for generated file = %+v, want ok=false", entry)
		}

		// Mutate the file with equal byte length; a memoized checker must not re-read/re-extract symbols.
		if err := os.WriteFile(filepath.Join(dir, "internal", "app.go"), []byte(mutated), 0o644); err != nil {
			t.Fatal(err)
		}
		c, ok := k.pathCandidate("README.md", chunk{line: 1, text: "internal/app.go:3-5 (Compute)"})
		if !ok {
			t.Fatal("pathCandidate failed for internal/app.go citation")
		}
		if f, ok := k.checkPath(c); ok {
			t.Fatalf("second citation re-read/re-extracted instead of using memoized symbols: %+v", f)
		}
		if calls["internal/app.go"] != 1 {
			t.Errorf("extractSymbols(internal/app.go) after mutation = %d, want 1", calls["internal/app.go"])
		}
	})

	t.Run("enforces_symgraph_max_file_bytes_while_keeping_line_count", func(t *testing.T) {
		t.Parallel()
		header := "package big\n\nfunc BigTarget() int {\n\treturn 1\n}\n"
		padLine := "// " + strings.Repeat("a", 96) + "\n" // 100 bytes per line
		oversizeLines := (symgraph.MaxFileBytes-len(header))/len(padLine) + 5
		oversizeSrc := header + strings.Repeat(padLine, oversizeLines)
		if len(oversizeSrc) <= symgraph.MaxFileBytes {
			t.Fatalf("oversize fixture len=%d, want > %d", len(oversizeSrc), symgraph.MaxFileBytes)
		}
		// Exact-cap fixture (== symgraph.MaxFileBytes) must still extract symbols.
		rem := symgraph.MaxFileBytes - len(header)
		exactSrc := header + strings.Repeat(padLine, rem/len(padLine))
		if left := symgraph.MaxFileBytes - len(exactSrc); left > 0 {
			exactSrc += "//" + strings.Repeat("b", max(left-3, 0)) + "\n"
			if len(exactSrc) > symgraph.MaxFileBytes {
				exactSrc = exactSrc[:symgraph.MaxFileBytes]
			}
		}
		for len(exactSrc) < symgraph.MaxFileBytes {
			exactSrc += " "
		}
		if len(exactSrc) != symgraph.MaxFileBytes {
			t.Fatalf("exactcap fixture len=%d, want %d", len(exactSrc), symgraph.MaxFileBytes)
		}

		dir := repo(t, map[string]string{
			"internal/oversize.go": oversizeSrc,
			"internal/exactcap.go": exactSrc,
			"README.md": strings.Join([]string{
				"Oversize valid line skips symbol extraction: `internal/oversize.go:3-5 (NonExistentSymbol)`.",
				"Oversize out-of-bounds line still checked: `internal/oversize.go:999999 (BigTarget)`.",
				"Exact-cap valid symbol ok: `internal/exactcap.go:3-5 (BigTarget)`.",
				"Exact-cap missing symbol caught: `internal/exactcap.go:3-5 (MissingAtCap)`.",
			}, "\n") + "\n",
		})
		rep := run(t, dir)
		same(t, rep.Findings, "README.md:2 line", "README.md:4 line")

		// Deterministic extraction counter confirms >MaxFileBytes is never fed to ExtractSymbolsAndRefs,
		// both via docsRule/checkPath and via direct checkSymbolCitation (nil or oversized preloaded bytes).
		k, err := open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer k.root.Close()
		calls := map[string]int{}
		k.extractSymbols = func(p, text string) ([]symgraph.SymbolRow, []symgraph.SymRefRow) {
			calls[p]++
			return symgraph.ExtractSymbolsAndRefs(p, text)
		}
		fs := k.docsRule(k.docsFiles(), nil, vocab)
		same(t, fs, "README.md:2 line", "README.md:4 line")
		if calls["internal/oversize.go"] != 0 {
			t.Errorf("oversize file fed to ExtractSymbolsAndRefs %d times, want 0", calls["internal/oversize.go"])
		}
		if calls["internal/exactcap.go"] != 1 {
			t.Errorf("exactcap file fed to ExtractSymbolsAndRefs %d times, want 1", calls["internal/exactcap.go"])
		}
		direct, ok := k.pathCandidate("README.md", chunk{line: 1, text: "internal/oversize.go:3-5 (NonExistentSymbol)"})
		if !ok {
			t.Fatal("pathCandidate failed for internal/oversize.go citation")
		}
		if f, ok := k.checkSymbolCitation(direct, nil); ok {
			t.Errorf("direct checkSymbolCitation(nil) on oversize file returned finding: %+v", f)
		}
		k.symbols = nil
		if f, ok := k.checkSymbolCitation(direct, []byte(oversizeSrc)); ok {
			t.Errorf("direct checkSymbolCitation(preloaded) on oversize file returned finding: %+v", f)
		}
		if calls["internal/oversize.go"] != 0 {
			t.Errorf("direct checkSymbolCitation fed oversize file to ExtractSymbolsAndRefs %d times, want 0", calls["internal/oversize.go"])
		}
	})
}

func TestSymbolCitationFilesCleanOfSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"check.go", "docs.go", "symbol_citations.go", "symbol_citations_test.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matches gate secret pattern", name, i+1)
			}
		}
	}
}
