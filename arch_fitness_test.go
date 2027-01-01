package fyr

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	fyrModulePath          = "github.com/kesokaj/fyr"
	defaultFileLOCCeil     = 600
	defaultTestFileLOCCeil = 1000
)

// fileLOCCeilingTable grandfathers existing non-test .go and workflows/*.py
// files above defaultFileLOCCeil (600 LOC). Ceiling ratchet: shrinking or
// removing entries passes; unlisted >600-LOC files or growth above ceiling fail.
const fileLOCCeilingTable = `
	cmd/fyr/help_text.go=684
	cmd/fyr/verb_auto.go=736
	cmd/fyr/verb_gc.go=665
	internal/auto/proposal_dedupe.go=613
	internal/brain/export_sync.go=659
	internal/dream/todo_log_sync.go=610
	internal/hooks/guard/hook_bash_guard.go=1310
	internal/hooks/guard/hook_bash_relay.go=612
	internal/hooks/guard/hook_pretool_nudge.go=941
	internal/isolate/guard.go=606
	workflows/audit_parallel.py=1029
	workflows/phase_loop.py=1020
	workflows/release_gate.py=1175
`

// testFileLOCCeilingTable grandfathers existing *_test.go files strictly above
// defaultTestFileLOCCeil (1000 LOC). Ceiling ratchet: shrinking or removing
// entries passes; unlisted >1000-LOC test files or growth above ceiling fail.
const testFileLOCCeilingTable = `
	cmd/fyr/metrics_test.go=1084
	cmd/fyr/record_test.go=1276
	cmd/fyr/verb_models_test.go=1203
	internal/auto/learning_input_test.go=1426
	internal/auto/proposal_dedupe_test.go=1472
	internal/auto/run_test.go=1249
	internal/auto/session_digest_test.go=1625
	internal/auto/tasks_test.go=1191
	internal/brain/export_test.go=1088
	internal/brain/resume_test.go=1134
	internal/check/todo_sync_test.go=1004
	internal/conversations/prune_edges_test.go=1201
	internal/gate/intent_check_test.go=1138
	internal/gate/judge_test.go=2423
	internal/gate/spawn_test.go=2111
	internal/harness/fyr_audit_test.go=3112
	internal/harness/project_audit_test.go=2669
	internal/hooks/hooks_test.go=2458
	internal/isolate/guard_test.go=1031
	internal/models/catalog_test.go=1049
	internal/models/policy_test.go=1585
	internal/models/rank_feed_test.go=1040
	internal/redact/redact_test.go=1158
	internal/search/hook_guard_test.go=1479
	internal/search/hook_pre_invocation_deadline_test.go=1026
	internal/search/hook_test.go=1376
	internal/search/schema_migration_ast_test.go=1542
	workflows_edges_test.go=6753
	workflows_phase_loop_land_test.go=1098
	workflows_phase_loop_test.go=3264
	workflows_test.go=3984
`

var (
	leafPackages = map[string]bool{
		".":                      true,
		"internal/trail":         true,
		"internal/redact":        true,
		"internal/graph":         true,
		"internal/webpreview":    true,
		"internal/readledger":    true,
		"internal/isolate/acp":   true,
		"internal/isolate/creds": true,
	}
	sqliteAllowlist      = map[string]bool{"internal/sqliteutil": true}
	orchestratorPackages = map[string]bool{"internal/auto": true, "internal/dream": true, "internal/gate": true}
)

// initCeilingTable pins current production func init() counts per repo-relative
// file. Locked empty (0 production func init() repo-wide).
const initCeilingTable = ""

// dupHelperCeilingTable pins current cross-package duplicate unexported top-level
// production helper names (distinct package count). Ceiling ratchet: new
// duplicates or growth fail; shrinking or removal passes.
const dupHelperCeilingTable = `
	allowed=2 boolInt=2 brainDBExists=2 checkScratchNoSymlinks=2 classify=2
	exists=2 firstOf=2 firstString=2 isPathWordByte=2 lock=2
	oneLine=3 open=2 openStore=2 parseLine=2 printable=2
	projectKey=2 recordTime=3 runGroup=2 saveState=2 short=2
	sortFindings=3 sortedKeys=2 statePath=2 tickRun=2 tryOpen=2
	within=3
`

// TestPackageLayeringAndSQLiteConfinement enforces package architecture
// boundaries across all production Go files:
//   - zero-outbound module imports on leaf packages;
//   - internal/harness imports only root module package (.);
//   - modernc.org/sqlite* direct imports confined to the SQLite allowlist;
//   - zero downward fan-in from orchestrators into domain packages.
func TestPackageLayeringAndSQLiteConfinement(t *testing.T) {
	t.Parallel()
	requireGitCheckout(t)
	files := guardedGoFiles(t)
	if len(files) == 0 {
		t.Fatal("git lists no non-test .go files; test ran in wrong directory")
	}
	pkgImports := collectProdPackageImports(t, files)
	for _, msg := range layeringFindings(fyrModulePath, pkgImports) {
		t.Error(msg)
	}
}

// TestNoNewInitOrDuplicateHelpers enforces ceiling ratchets on production
// func init() declarations and cross-package duplicate top-level prod helper
// names (failing on new/grown offenders while allowing shrinking/removal).
func TestNoNewInitOrDuplicateHelpers(t *testing.T) {
	t.Parallel()
	requireGitCheckout(t)
	files := guardedGoFiles(t)
	if len(files) == 0 {
		t.Fatal("git lists no non-test .go files; test ran in wrong directory")
	}
	inits, dups := collectInitAndDupHelpers(t, files)
	for _, msg := range initCeilingFindings(inits, parseCeilingTable(t, initCeilingTable)) {
		t.Error(msg)
	}
	for _, msg := range dupHelperCeilingFindings(dups, parseCeilingTable(t, dupHelperCeilingTable)) {
		t.Error(msg)
	}
}

// TestTrack1DocsSTESentenceRatchet lives in arch_fitness_docs_test.go
// (package fyr_test) to avoid an import cycle with internal/check.

func requireGitCheckout(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if _, err := os.Stat(".git"); err != nil {
		t.Skip("not a git checkout")
	}
}

func collectProdPackageImports(t *testing.T, files []string) map[string][]string {
	t.Helper()
	seen := map[string]map[string]bool{}
	fset := token.NewFileSet()
	for _, f := range files {
		parsed, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s does not parse: %v", f, err)
		}
		pkg := path.Dir(f)
		if seen[pkg] == nil {
			seen[pkg] = map[string]bool{}
		}
		for _, imp := range parsed.Imports {
			if p, err := strconv.Unquote(imp.Path.Value); err == nil {
				seen[pkg][p] = true
			}
		}
	}
	out := make(map[string][]string, len(seen))
	for pkg, m := range seen {
		out[pkg] = slices.Sorted(maps.Keys(m))
	}
	return out
}

func layeringFindings(mod string, pkgImports map[string][]string) []string {
	var msgs []string
	for pkg, imports := range pkgImports {
		for _, imp := range imports {
			msgs = append(msgs, checkOneImportLayer(mod, pkg, imp)...)
		}
	}
	sort.Strings(msgs)
	return msgs
}

func checkOneImportLayer(mod, pkg, imp string) []string {
	var msgs []string
	isMod := imp == mod || strings.HasPrefix(imp, mod+"/")
	relImp := strings.TrimPrefix(imp, mod+"/")
	if imp == mod {
		relImp = "."
	}
	if leafPackages[pkg] && isMod {
		msgs = append(msgs, fmt.Sprintf("leaf package %s must have zero outbound module imports, found %s", pkg, imp))
	}
	if pkg == "internal/harness" && isMod && relImp != "." {
		msgs = append(msgs, fmt.Sprintf("internal/harness may only import root module %s, found %s", mod, imp))
	}
	if (imp == "modernc.org/sqlite" || strings.HasPrefix(imp, "modernc.org/sqlite/")) && !sqliteAllowlist[pkg] {
		msgs = append(msgs, fmt.Sprintf("package %s directly imports %s outside sqlite allowlist", pkg, imp))
	}
	if isMod && !isOrchestratorOrCLI(pkg) && isOrchestratorImport(relImp) {
		msgs = append(msgs, fmt.Sprintf("domain package %s must not import orchestrator %s", pkg, relImp))
	}
	return msgs
}

func isOrchestratorOrCLI(pkg string) bool {
	if pkg == "cmd/fyr" || strings.HasPrefix(pkg, "cmd/") {
		return true
	}
	return orchestratorPackages[pkg] || isOrchestratorImport(pkg)
}

func isOrchestratorImport(rel string) bool {
	if orchestratorPackages[rel] {
		return true
	}
	for orch := range orchestratorPackages {
		if strings.HasPrefix(rel, orch+"/") {
			return true
		}
	}
	return false
}

func collectInitAndDupHelpers(t *testing.T, files []string) (map[string]int, map[string][]string) {
	t.Helper()
	inits := map[string]int{}
	helperPkgs := map[string]map[string]bool{}
	fset := token.NewFileSet()
	for _, f := range files {
		parsed, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s does not parse: %v", f, err)
		}
		pkg := path.Dir(f)
		for _, d := range parsed.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv != nil || fd.Body == nil {
				continue
			}
			name := fd.Name.Name
			if name == "init" {
				inits[f]++
				continue
			}
			if name == "main" || ast.IsExported(name) {
				continue
			}
			if helperPkgs[name] == nil {
				helperPkgs[name] = map[string]bool{}
			}
			helperPkgs[name][pkg] = true
		}
	}
	dups := map[string][]string{}
	for name, pkgs := range helperPkgs {
		if len(pkgs) > 1 {
			dups[name] = slices.Sorted(maps.Keys(pkgs))
		}
	}
	return inits, dups
}

func initCeilingFindings(got, ceiling map[string]int) []string {
	var msgs []string
	for file, n := range got {
		maxN, ok := ceiling[file]
		switch {
		case !ok:
			msgs = append(msgs, fmt.Sprintf("unlisted prod init() in %s (%d): avoid new init() functions", file, n))
		case n > maxN:
			msgs = append(msgs, fmt.Sprintf("prod init() count in %s grew to %d (ceiling %d)", file, n, maxN))
		}
	}
	sort.Strings(msgs)
	return msgs
}

func dupHelperCeilingFindings(got map[string][]string, ceiling map[string]int) []string {
	var msgs []string
	for name, pkgs := range got {
		maxN, ok := ceiling[name]
		switch {
		case !ok:
			msgs = append(msgs, fmt.Sprintf("new cross-package duplicate prod helper %q in %d packages (%s): share or rename", name, len(pkgs), strings.Join(pkgs, ", ")))
		case len(pkgs) > maxN:
			msgs = append(msgs, fmt.Sprintf("duplicate prod helper %q grew to %d packages (ceiling %d: %s)", name, len(pkgs), maxN, strings.Join(pkgs, ", ")))
		}
	}
	sort.Strings(msgs)
	return msgs
}

func TestPackageLayeringBites(t *testing.T) {
	t.Parallel()
	good := map[string][]string{
		".":                   {"embed"},
		"internal/trail":      {"os", "strings"},
		"internal/harness":    {fyrModulePath, "os"},
		"internal/search":     {fyrModulePath + "/internal/trail", fyrModulePath + "/internal/sqliteutil"},
		"internal/sqliteutil": {"database/sql", "modernc.org/sqlite", "modernc.org/sqlite/lib"},
		"internal/auto":       {fyrModulePath + "/internal/dream", fyrModulePath + "/internal/brain"},
		"cmd/fyr":             {fyrModulePath + "/internal/auto", fyrModulePath + "/internal/gate"},
	}
	if msgs := layeringFindings(fyrModulePath, good); len(msgs) != 0 {
		t.Fatalf("clean layering got findings: %v", msgs)
	}
	bad := map[string][]string{
		"internal/trail":   {fyrModulePath + "/internal/redact"},
		"internal/harness": {fyrModulePath, fyrModulePath + "/internal/trail"},
		"internal/brain":   {"modernc.org/sqlite", fyrModulePath + "/internal/auto"},
		"internal/search":  {"modernc.org/sqlite/lib"},
		"internal/metrics": {"modernc.org/sqlite"},
		"internal/check":   {fyrModulePath + "/internal/gate"},
	}
	got := layeringFindings(fyrModulePath, bad)
	wantSubstrings := []string{
		"leaf package internal/trail",
		"internal/harness may only import root module",
		"package internal/brain directly imports modernc.org/sqlite",
		"package internal/search directly imports modernc.org/sqlite/lib",
		"package internal/metrics directly imports modernc.org/sqlite",
		"domain package internal/brain must not import orchestrator internal/auto",
		"domain package internal/check must not import orchestrator internal/gate",
	}
	if len(got) != len(wantSubstrings) {
		t.Fatalf("bad layering findings (%d): %v, want %d", len(got), got, len(wantSubstrings))
	}
	for _, sub := range wantSubstrings {
		if !slices.ContainsFunc(got, func(m string) bool { return strings.Contains(m, sub) }) {
			t.Errorf("missing expected finding containing %q in %v", sub, got)
		}
	}
}

func TestNoNewInitOrDuplicateHelpersBites(t *testing.T) {
	t.Parallel()
	// Ceiling ratchet: shrinking or removing allowlisted entries must NOT fail.
	if msgs := initCeilingFindings(map[string]int{"a.go": 1}, map[string]int{"a.go": 2, "gone.go": 1}); len(msgs) != 0 {
		t.Fatalf("shrunk init ceiling failed: %v", msgs)
	}
	if msgs := dupHelperCeilingFindings(map[string][]string{"h": {"p1", "p2"}}, map[string]int{"h": 3, "gone": 2}); len(msgs) != 0 {
		t.Fatalf("shrunk dup helper ceiling failed: %v", msgs)
	}
	// Must-fail: unlisted or grown init() and duplicate helpers must fail.
	initBad := initCeilingFindings(map[string]int{"new.go": 1, "a.go": 2}, map[string]int{"a.go": 1})
	if len(initBad) != 2 || !strings.Contains(initBad[0], "a.go") || !strings.Contains(initBad[1], "new.go") {
		t.Fatalf("initCeilingFindings bad = %v, want 2 findings", initBad)
	}
	dupBad := dupHelperCeilingFindings(
		map[string][]string{"newDup": {"p1", "p2"}, "grew": {"p1", "p2", "p3"}},
		map[string]int{"grew": 2},
	)
	if len(dupBad) != 2 || !strings.Contains(dupBad[0], "grew") || !strings.Contains(dupBad[1], "newDup") {
		t.Fatalf("dupHelperCeilingFindings bad = %v, want 2 findings", dupBad)
	}
	// Same unexported helper name in two files of the SAME package is NOT a cross-package duplicate.
	dir := t.TempDir()
	f1, f2 := dir+"/open_unix.go", dir+"/open_other.go"
	for _, p := range []string{f1, f2} {
		if err := os.WriteFile(p, []byte("package p\nfunc openHelper() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inits, dups := collectInitAndDupHelpers(t, []string{f1, f2})
	if len(inits) != 0 || len(dups) != 0 {
		t.Fatalf("same-package helpers flagged: inits=%v dups=%v", inits, dups)
	}
}

// TestGoModNoToolchainDirective enforces AGENTS.md / ADR-029: go.mod must stay
// pinned at `go 1.24.4` and must not contain a non-comment `toolchain` directive.
//
// GO-2026-5024 (B6, closed wontfix per ADR-029 and HANDOFF-2026-12-12-0111-close-b6-wontfix):
// Enters transitively via modernc.org/sqlite -> golang.org/x/sys@v0.37.0
// (NewNTUnicodeString in golang.org/x/sys/windows), is Windows-only and unreachable
// on fyr's Linux/macOS targets (0 reachable findings on `govulncheck ./...`), and
// bumping golang.org/x/sys to v0.44.0 would force `go 1.25.0`, breaking offline
// GOTOOLCHAIN=local builds on Go 1.24.4 hosts. Do not raise `go 1.24.4` or bump
// golang.org/x/sys to v0.44.0 unless intentionally adopting Go 1.25+ with a new ADR.
func TestGoModNoToolchainDirective(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	for _, msg := range goModPinFindings(string(data)) {
		t.Error(msg)
	}
	t.Run("accepts_pinned_go_1_24_4_without_toolchain", func(t *testing.T) {
		t.Parallel()
		clean := "module example.com/clean\n\ngo 1.24.4\n// toolchain go1.99.0\n// go 1.25.0\n"
		if msgs := goModPinFindings(clean); len(msgs) != 0 {
			t.Fatalf("clean go.mod flagged: %v", msgs)
		}
	})
	t.Run("rejects_synthetic_toolchain_directive", func(t *testing.T) {
		t.Parallel()
		bad := "module example.com/bad\n\ngo 1.24.4\n\ntoolchain go1.99.0\n"
		msgs := goModPinFindings(bad)
		if len(msgs) != 1 || !strings.Contains(msgs[0], "toolchain go1.99.0") {
			t.Fatalf("bad go.mod findings = %v, want 1 finding mentioning toolchain go1.99.0", msgs)
		}
	})
	t.Run("rejects_bumped_go_version", func(t *testing.T) {
		t.Parallel()
		bumped := "module example.com/bumped\n\ngo 1.25.0\n"
		msgs := goModPinFindings(bumped)
		if len(msgs) != 1 || !strings.Contains(msgs[0], "go 1.24.4") || !strings.Contains(msgs[0], "ADR-029") {
			t.Fatalf("bumped go.mod findings = %v, want 1 finding mentioning go 1.24.4 and ADR-029", msgs)
		}
	})
	t.Run("rejects_missing_and_duplicate_go_directive", func(t *testing.T) {
		t.Parallel()
		missing := "module example.com/missing\n"
		if msgs := goModPinFindings(missing); len(msgs) != 1 || !strings.Contains(msgs[0], "missing") {
			t.Fatalf("missing go directive findings = %v, want 1 finding mentioning missing", msgs)
		}
		dup := "module example.com/dup\n\ngo 1.24.4\ngo 1.24.4\n"
		if msgs := goModPinFindings(dup); len(msgs) != 1 || !strings.Contains(msgs[0], "duplicate") {
			t.Fatalf("duplicate go directive findings = %v, want 1 finding mentioning duplicate", msgs)
		}
	})
}

const pinnedGoModVersion = "1.24.4"

func goModPinFindings(content string) []string {
	var msgs []string
	goLines := 0
	for i, raw := range strings.Split(content, "\n") {
		code, _, _ := strings.Cut(raw, "//")
		line := strings.TrimSpace(code)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch fields[0] {
		case "toolchain":
			msgs = append(msgs, fmt.Sprintf("go.mod:%d: forbidden toolchain directive %q (ADR-029)", i+1, line))
		case "go":
			goLines++
			if goLines > 1 {
				msgs = append(msgs, fmt.Sprintf("go.mod:%d: duplicate go directive %q (ADR-029)", i+1, line))
			} else if len(fields) != 2 || fields[1] != pinnedGoModVersion {
				msgs = append(msgs, fmt.Sprintf("go.mod:%d: go directive %q must stay pinned at %q (ADR-029; GO-2026-5024 wontfix)", i+1, line, "go "+pinnedGoModVersion))
			}
		}
	}
	if goLines == 0 {
		msgs = append(msgs, fmt.Sprintf("go.mod: missing required %q directive (ADR-029)", "go "+pinnedGoModVersion))
	}
	return msgs
}

// TestFileLOCCeilingRatchet enforces the 600-LOC file ceiling on all non-test
// .go files and workflows/*.py files, using fileLOCCeilingTable as a strict
// grandfather ratchet (shrinking/removal passes; unlisted >600 LOC or growth
// above a grandfathered ceiling fails).
func TestFileLOCCeilingRatchet(t *testing.T) {
	t.Parallel()
	requireGitCheckout(t)
	files := append(guardedGoFiles(t), guardedWorkflowPyFiles(t)...)
	if len(files) == 0 {
		t.Fatal("git lists no guarded .go or workflows/*.py files")
	}
	got := collectFileLOC(t, files)
	ceilings := parseCeilingTable(t, fileLOCCeilingTable)
	for _, msg := range fileLOCCeilingFindings(got, defaultFileLOCCeil, ceilings) {
		t.Error(msg)
	}
	t.Run("catches_unlisted_and_grown_files", testFileLOCCeilingRatchetBites)
}

// TestTestFileLOCCeilingRatchet enforces the 1000-LOC file ceiling on all
// *_test.go files, using testFileLOCCeilingTable as a strict grandfather
// ratchet (shrinking/removal passes; unlisted >1000 LOC or growth above a
// grandfathered ceiling fails).
func TestTestFileLOCCeilingRatchet(t *testing.T) {
	t.Parallel()
	requireGitCheckout(t)
	files := guardedTestGoFiles(t)
	if len(files) == 0 {
		t.Fatal("git lists no *_test.go files")
	}
	got := collectFileLOC(t, files)
	ceilings := parseCeilingTable(t, testFileLOCCeilingTable)
	for _, msg := range fileLOCCeilingFindings(got, defaultTestFileLOCCeil, ceilings) {
		t.Error(msg)
	}
	t.Run("catches_unlisted_and_grown_test_files", testTestFileLOCCeilingRatchetBites)
}

func testFileLOCCeilingRatchetBites(t *testing.T) {
	t.Parallel()
	ceilings := map[string]int{"big.go": 700, "gone.py": 800}
	clean := map[string]int{"ok.go": 600, "big.go": 650}
	if msgs := fileLOCCeilingFindings(clean, defaultFileLOCCeil, ceilings); len(msgs) != 0 {
		t.Fatalf("clean/shrunk files flagged: %v", msgs)
	}
	bad := map[string]int{"unlisted.go": 601, "big.go": 701, "workflows/new.py": 605}
	got := fileLOCCeilingFindings(bad, defaultFileLOCCeil, ceilings)
	if len(got) != 3 {
		t.Fatalf("bad LOC findings (%d) = %v, want 3", len(got), got)
	}
	for _, want := range []string{"big.go", "unlisted.go", "workflows/new.py"} {
		if !slices.ContainsFunc(got, func(m string) bool { return strings.Contains(m, want) }) {
			t.Errorf("missing expected LOC finding for %q in %v", want, got)
		}
	}
}

func testTestFileLOCCeilingRatchetBites(t *testing.T) {
	t.Parallel()
	ceilings := map[string]int{"big_test.go": 1200, "gone_test.go": 1500}
	clean := map[string]int{"ok_test.go": defaultTestFileLOCCeil, "big_test.go": 1150}
	if msgs := fileLOCCeilingFindings(clean, defaultTestFileLOCCeil, ceilings); len(msgs) != 0 {
		t.Fatalf("clean/shrunk/removed test files flagged: %v", msgs)
	}
	bad := map[string]int{"unlisted_test.go": defaultTestFileLOCCeil + 1, "big_test.go": 1201}
	got := fileLOCCeilingFindings(bad, defaultTestFileLOCCeil, ceilings)
	if len(got) != 2 {
		t.Fatalf("bad test LOC findings (%d) = %v, want 2", len(got), got)
	}
	for _, want := range []string{"big_test.go", "unlisted_test.go"} {
		if !slices.ContainsFunc(got, func(m string) bool { return strings.Contains(m, want) }) {
			t.Errorf("missing expected test LOC finding for %q in %v", want, got)
		}
	}
}

func collectFileLOC(t *testing.T, files []string) map[string]int {
	t.Helper()
	got := make(map[string]int, len(files))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		got[f] = countFileLines(data)
	}
	return got
}

func guardedWorkflowPyFiles(t *testing.T) []string {
	t.Helper()
	return guardedGitFiles(t, "workflows/*.py")
}

func guardedTestGoFiles(t *testing.T) []string {
	t.Helper()
	return guardedGitFiles(t, "*_test.go")
}

func guardedGitFiles(t *testing.T, pattern string) []string {
	t.Helper()
	out, err := exec.Command("git", "ls-files", "-z", "-co", "--exclude-standard", "--", pattern).Output()
	if err != nil {
		t.Fatalf("git ls-files %s: %v", pattern, err)
	}
	var files []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		files = append(files, p)
	}
	return files
}

func countFileLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}

func fileLOCCeilingFindings(got map[string]int, defaultCeiling int, ceiling map[string]int) []string {
	var msgs []string
	for file, loc := range got {
		if maxLOC, ok := ceiling[file]; ok {
			if loc > maxLOC {
				msgs = append(msgs, fmt.Sprintf("%s has %d LOC (grandfathered ceiling %d): split before growing", file, loc, maxLOC))
			}
			continue
		}
		if loc > defaultCeiling {
			msgs = append(msgs, fmt.Sprintf("%s has %d LOC (default ceiling %d): split into cohesive files", file, loc, defaultCeiling))
		}
	}
	sort.Strings(msgs)
	return msgs
}
