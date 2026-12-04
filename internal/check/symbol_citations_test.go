package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
}
