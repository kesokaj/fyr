package search

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/symgraph"
)

func TestTarjanSCCExcludesIface(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/scc\n\ngo 1.24\n")
	writeFile(t, root, "internal/port/port.go", "package port\n\ntype Store interface { Save() error }\nfunc RunPort(s Store) error { return s.Save() }\n")
	writeFile(t, root, "internal/adapter/adapter.go", "package adapter\n\nimport \"example.com/scc/internal/port\"\n\ntype SQLStore struct{}\nfunc (SQLStore) Save() error { return nil }\nfunc Boot() error { return port.RunPort(SQLStore{}) }\n")
	commitAll(t, root, "seed clean hexagonal")

	snapClean, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot clean: %v", err)
	}
	if len(snapClean.PkgCycles) != 0 || snapClean.StructuralSignals.ProdPkgCycles != 0 {
		t.Fatalf("expected 0 cycles when only reverse iface_call/implements points back, got %+v", snapClean.PkgCycles)
	}

	writeFile(t, root, "internal/c1/c1.go", "package c1\nimport \"example.com/scc/internal/c2\"\nfunc A() { c2.B() }\n")
	writeFile(t, root, "internal/c2/c2.go", "package c2\nimport \"example.com/scc/internal/c3\"\nfunc B() { c3.C() }\n")
	writeFile(t, root, "internal/c3/c3.go", "package c3\nimport \"example.com/scc/internal/c1\"\nfunc C() { c1.A() }\n")
	commitAll(t, root, "seed 3-hop cycle")

	var mapBuf bytes.Buffer
	if err := Search(Options{Dir: root, Home: home, Map: true}, &mapBuf); err != nil {
		t.Fatalf("Search --map: %v", err)
	}
	if !strings.Contains(mapBuf.String(), "internal/c1 -> internal/c2 -> internal/c3 -> internal/c1") {
		t.Fatalf("expected 3-hop cycle in map, got:\n%s", mapBuf.String())
	}
	snapCyc, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot cycle: %v", err)
	}
	if len(snapCyc.PkgCycles) != 1 || len(snapCyc.PkgCycles[0]) != 3 || snapCyc.StructuralSignals.ProdPkgCycles != 1 {
		t.Fatalf("expected 1 3-node SCC cycle, got cycles=%+v sig=%+v", snapCyc.PkgCycles, snapCyc.StructuralSignals)
	}
}

func TestLouvainDeterminism(t *testing.T) {
	t.Parallel()
	edgesA := []LouvainEdge{
		{U: 0, V: 1, Weight: 12}, {U: 1, V: 2, Weight: 10}, {U: 0, V: 2, Weight: 11},
		{U: 3, V: 4, Weight: 15}, {U: 4, V: 5, Weight: 14}, {U: 3, V: 5, Weight: 13},
		{U: 2, V: 3, Weight: 1},
	}
	edgesB := []LouvainEdge{
		{U: 2, V: 3, Weight: 1},
		{U: 5, V: 3, Weight: 13}, {U: 4, V: 5, Weight: 14}, {U: 3, V: 4, Weight: 15},
		{U: 0, V: 2, Weight: 11}, {U: 2, V: 1, Weight: 10}, {U: 1, V: 0, Weight: 12},
	}
	base := LouvainCommunities(6, edgesA)
	for run := 0; run < 20; run++ {
		got := LouvainCommunities(6, edgesB)
		if !reflect.DeepEqual(got, base) {
			t.Fatalf("run %d non-deterministic Louvain: got %v, want %v", run, got, base)
		}
	}
	if base[0] != base[1] || base[1] != base[2] || base[3] != base[4] || base[4] != base[5] || base[0] == base[3] {
		t.Fatalf("expected 2 distinct dense clusters {0,1,2} and {3,4,5}, got %v", base)
	}
	// Multi-level coarsening: pairs (0,1) and (2,3) merge in Phase 1, then merge via super-node cross weight in Phase 2.
	hier := []LouvainEdge{
		{U: 0, V: 1, Weight: 20}, {U: 2, V: 3, Weight: 20},
		{U: 0, V: 2, Weight: 8}, {U: 1, V: 3, Weight: 8},
		{U: 4, V: 5, Weight: 30}, {U: 6, V: 7, Weight: 30},
	}
	hComm := LouvainCommunities(8, hier)
	if hComm[0] != hComm[1] || hComm[1] != hComm[2] || hComm[2] != hComm[3] || hComm[0] == hComm[4] {
		t.Fatalf("expected Phase 2 super-node aggregation to merge {0,1} and {2,3}, got %v", hComm)
	}
}

func TestDecomposeSubtasksLouvain(t *testing.T) {
	t.Parallel()
	comms := map[string]int{
		"internal/a": 0, "internal/e": 0,
		"internal/b": 1, "internal/f": 1,
		"internal/c": 2, "internal/g": 2,
		"internal/d": 3,
	}
	// > 6 directories coalesces coupled packages by Louvain community.
	over6 := DecomposeSubtasks(
		"Refactor Store across internal/a/a.go, internal/b/b.go, internal/c/c.go, internal/d/d.go, internal/e/e.go, internal/f/f.go, internal/g/g.go",
		IntentTask,
		SliceResult{PkgCommunities: comms},
		nil,
		nil,
	)
	if len(over6) != 4 {
		t.Fatalf("expected 7 dirs across 4 communities to coalesce into 4 slices, got %d: %+v", len(over6), over6)
	}
	assertDisjointSubtaskFiles(t, over6)
	if !slices.Equal(over6[0].Files, []string{"internal/a/a.go", "internal/e/e.go"}) {
		t.Fatalf("expected community 0 files [internal/a/a.go internal/e/e.go], got %+v", over6[0])
	}

	// <= 6 directories preserves 1-dir-per-slice without merging.
	atMost6 := DecomposeSubtasks(
		"Refactor Store across internal/a/a.go, internal/e/e.go, internal/b/b.go",
		IntentTask,
		SliceResult{PkgCommunities: comms},
		nil,
		nil,
	)
	if len(atMost6) != 3 {
		t.Fatalf("<= 6 dirs must keep 1-dir-per-slice (got %d): %+v", len(atMost6), atMost6)
	}

	// Single-directory prompt never splits ([COORDINATOR_GUARD] safety).
	single := DecomposeSubtasks(
		"Refactor Store in internal/a/a.go and internal/a/b.go",
		IntentTask,
		SliceResult{PkgCommunities: comms},
		nil,
		nil,
	)
	if len(single) != 0 {
		t.Fatalf("single-dir prompt must return nil subtasks, got %+v", single)
	}
}

func seedStructuralSignalsRepo(t *testing.T) string {
	t.Helper()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/sig\n\ngo 1.24\n")
	var hub strings.Builder
	hub.WriteString("package core\n\nfunc CentralHub() error {\n\treturn nil\n}\n")
	for i := 0; i < 360; i++ {
		fmt.Fprintf(&hub, "// line %d\n", i)
	}
	writeFile(t, root, "internal/core/hub.go", hub.String())
	writeFile(t, root, "internal/api/api.go", "package api\nimport \"example.com/sig/internal/core\"\nfunc Handle() error { return core.CentralHub() }\n")
	writeFile(t, root, "internal/cli/cli.go", "package cli\nimport \"example.com/sig/internal/core\"\nfunc RunCLI() error { return core.CentralHub() }\n")
	commitAll(t, root, "seed structural repo")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"CentralHub"}})

	db := openDB(t, root)
	defer db.Close()
	hubAbs := CanonicalizePath(root, "internal/core/hub.go")
	recent := time.Now().Unix() - 60
	if _, err := db.Exec(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES
		('s1', 0, ?, -5, -5, 'h1', 1, 2, ?),
		('s1', 0, ?, 1, 50, 'h1', 2, 4, ?)`, hubAbs, recent, hubAbs, recent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES
		('internal/api/api.go', 'internal/cli/cli.go', 'co_modified', 5, ?),
		('internal/api/api.go', 'internal/core/hub.go', 'co_modified', 4, ?)`, recent, recent); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestReadStructuralSignals(t *testing.T) {
	t.Parallel()
	root := seedStructuralSignalsRepo(t)
	home := t.TempDir()
	dbPath := projectDB(root)

	sig, err := ReadStructuralSignals(dbPath, root)
	if err != nil {
		t.Fatalf("ReadStructuralSignals: %v", err)
	}
	if sig.TotalCodeFiles != 3 || sig.TotalProdPkgs != 3 || sig.LargeFilesOver350 != 1 {
		t.Fatalf("counts mismatch: %+v", sig)
	}
	if sig.GodNodeClampHits != 2 || sig.GodNodeRepeatReads != 3 || sig.GodNodeChurnRate <= 0 {
		t.Fatalf("god node churn mismatch: %+v", sig)
	}
	if sig.HiddenCouplingPairs != 1 || sig.HiddenCouplingEditPairs != 1 || sig.HiddenCouplingReadPairs != 0 || sig.HiddenCouplingRate != 0.5 || sig.HubConcentration <= 0 {
		t.Fatalf("coupling/hub mismatch: %+v", sig)
	}

	hints, err := ReadHiddenCouplingHints(dbPath, root, 3, 10)
	if err != nil {
		t.Fatalf("ReadHiddenCouplingHints: %v", err)
	}
	if len(hints) != 1 || hints[0].FileA != "internal/api/api.go" || hints[0].FileB != "internal/cli/cli.go" || hints[0].Count != 5 {
		t.Fatalf("unexpected hidden coupling hints: %+v", hints)
	}

	snap, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot: %v", err)
	}
	if len(snap.HiddenCoupling) != 1 || len(snap.Packages) != 3 || len(snap.Files) != 3 {
		t.Fatalf("snapshot mismatch: pkgs=%d files=%d hidden=%+v", len(snap.Packages), len(snap.Files), snap.HiddenCoupling)
	}
	for _, f := range snap.Files {
		if f.Path == "internal/core/hub.go" && (f.LineCount <= 350 || f.ClampHits != 2 || f.RepeatReads != 3) {
			t.Fatalf("hub.go file telemetry mismatch: %+v", f)
		}
	}
	assertNestedGoModSignals(t)
}

func assertNestedGoModSignals(t *testing.T) {
	t.Helper()
	root, home := newRepo(t), t.TempDir()
	writeFile(t, root, "sub/go.mod", "module example.com/nested\n\ngo 1.24\n")
	writeFile(t, root, "sub/p1/a.go", "package p1\nimport \"example.com/nested/p2\"\nfunc A() { p2.B() }\n")
	writeFile(t, root, "sub/p2/b.go", "package p2\nimport \"example.com/nested/p1\"\nfunc B() { p1.A() }\n")
	commitAll(t, root, "nested mod cycle")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"nested"}})

	sig, err := ReadStructuralSignals(projectDB(root), root)
	if err != nil || sig.ProdPkgCycles != 1 {
		t.Fatalf("nested go.mod ReadStructuralSignals = %+v, err=%v; want ProdPkgCycles=1", sig, err)
	}
}

func TestFindPackageCyclesBoundedOnDenseClique(t *testing.T) {
	t.Parallel()
	deps := map[string][]string{"p00": {"p01"}, "p01": {"p00"}}
	for i := 1; i < 20; i++ {
		u := fmt.Sprintf("p%02d", i)
		for j := 1; j < 20; j++ {
			if i != j {
				deps[u] = append(deps[u], fmt.Sprintf("p%02d", j))
			}
		}
	}
	start := time.Now()
	cycles := findPackageCycles(deps)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("findPackageCycles took %v on 20-node dense clique, want < 500ms", elapsed)
	}
	if !slices.Contains(cycles, "p00 -> p01 -> p00") {
		t.Fatalf("expected canonical cycle p00 -> p01 -> p00 in %+v", cycles)
	}
}

func TestLoadGraphSnapshotIncludeVendored(t *testing.T) {
	t.Parallel()
	root, home := newRepo(t), t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/vend\n\ngo 1.24\n")
	writeFile(t, root, "internal/app/app.go", "package app\n\nfunc ServeApp() {}\n")
	writeFile(t, root, "skills/demo/SKILL.md", "# Demo Skill\n")
	writeFile(t, root, "skills/demo/references/helper.ts", "export function helperFn() { return 1 }\n")
	writeFile(t, root, "skills/demo/references/widget.ts", "import { helperFn } from './helper'\nexport function renderWidget() { return helperFn() }\n")
	writeFile(t, root, "skills/demo/references/guide.md", "# Ref Guide\n\nUses `renderWidget`.\n")
	writeFile(t, root, "skills/demo/assets/theme.js", "export function themeToken() { return 'ok' }\n")
	commitAll(t, root, "seed vendored skill")

	if err := Index(Options{Dir: root, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	assertZeroVendoredRowsInDB(t, root)

	snapDefault, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{IncludeVendored: false})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot default: %v", err)
	}
	if hasSnapshotFile(snapDefault, "skills/demo/references/widget.ts") || hasSnapshotFile(snapDefault, "skills/demo/assets/theme.js") {
		t.Fatalf("IncludeVendored=false unexpectedly included vendored files: %+v", snapDefault.Files)
	}

	snapCodeOnly, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{IncludeVendored: true})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot IncludeVendored=true: %v", err)
	}
	assertVendoredCodeSnapshot(t, snapCodeOnly)

	snapWithDocs, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{IncludeVendored: true, IncludeDocs: true})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot IncludeVendored+IncludeDocs: %v", err)
	}
	if !hasSnapshotFile(snapWithDocs, "skills/demo/references/guide.md") || !hasSnapshotSymbol(snapWithDocs, "Ref Guide") {
		t.Fatalf("expected guide.md heading when IncludeVendored && IncludeDocs")
	}
	assertZeroVendoredRowsInDB(t, root)
}

func assertVendoredCodeSnapshot(t *testing.T, snap *GraphSnapshot) {
	t.Helper()
	for _, want := range []string{"skills/demo/references/widget.ts", "skills/demo/references/helper.ts", "skills/demo/assets/theme.js"} {
		if !hasSnapshotFile(snap, want) {
			t.Fatalf("IncludeVendored=true missing %s in files", want)
		}
	}
	if hasSnapshotFile(snap, "skills/demo/references/guide.md") {
		t.Fatalf("IncludeDocs=false unexpectedly included guide.md")
	}
	for _, sym := range []string{"renderWidget", "helperFn", "themeToken"} {
		if !hasSnapshotSymbol(snap, sym) {
			t.Fatalf("IncludeVendored=true missing symbol %s", sym)
		}
	}
	if len(snap.FileEdges) == 0 {
		t.Fatalf("expected import edge widget.ts -> helper.ts in FileEdges")
	}
}

func assertZeroVendoredRowsInDB(t *testing.T, root string) {
	t.Helper()
	db := openDB(t, root)
	defer db.Close()
	const where = `(f.path LIKE 'skills/%/references/%' OR f.path LIKE 'skills/%/assets/%')`
	if n := count(t, db, `SELECT count(*) FROM symbols sy JOIN files f ON f.oid = sy.oid WHERE `+where); n != 0 {
		t.Fatalf("SKILL_SYMBOLS in search.db = %d, want 0", n)
	}
	if n := count(t, db, `SELECT count(*) FROM sym_refs sr JOIN files f ON f.oid = sr.oid WHERE `+where); n != 0 {
		t.Fatalf("vendored sym_refs in search.db = %d, want 0", n)
	}
	if n := count(t, db, `SELECT count(*) FROM symbols sy JOIN files f ON f.oid = sy.oid WHERE f.path = 'skills/demo/SKILL.md'`); n == 0 {
		t.Fatalf("SKILL.md symbols unexpectedly 0")
	}
}

func hasSnapshotFile(snap *GraphSnapshot, p string) bool {
	for _, f := range snap.Files {
		if f.Path == p {
			return true
		}
	}
	return false
}

func hasSnapshotSymbol(snap *GraphSnapshot, name string) bool {
	for _, s := range snap.Symbols {
		if s.Name == name {
			return true
		}
	}
	return false
}

func TestHiddenCouplingSplitEditAndRead(t *testing.T) {
	t.Parallel()
	root := seedStructuralSignalsRepo(t)
	home := t.TempDir()
	db := openDB(t, root)
	recent := time.Now().Unix() - 60
	if _, err := db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES
		('internal/api/api.go', 'internal/cli/cli.go', 'co_read', 6, ?),
		('internal/cli/cli.go', 'internal/core/hub.go', 'co_read', 4, ?)`, recent, recent); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	// Add a 4th disconnected file so co_read-only pair lacks AST edge.
	writeFile(t, root, "internal/aux/aux.go", "package aux\nfunc Aux() {}\n")
	commitAll(t, root, "add aux")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"Aux"}})
	db2 := openDB(t, root)
	if _, err := db2.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('internal/aux/aux.go', 'internal/cli/cli.go', 'co_read', 7, ?)`, recent); err != nil {
		db2.Close()
		t.Fatal(err)
	}
	db2.Close()

	sig, err := ReadStructuralSignals(projectDB(root), root)
	if err != nil {
		t.Fatalf("ReadStructuralSignals: %v", err)
	}
	if sig.HiddenCouplingPairs != 2 || sig.HiddenCouplingEditPairs != 1 || sig.HiddenCouplingReadPairs != 2 {
		t.Fatalf("split coupling signals = %+v, want total=2 edit=1 read=2", sig)
	}
	snap, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot: %v", err)
	}
	if len(snap.HiddenCoupling) != 3 {
		t.Fatalf("expected 3 per-kind GraphHiddenCoupling entries, got %+v", snap.HiddenCoupling)
	}
}

func TestQuerySeedSymbolsLikeDBFiltersByProjectAndDocs(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/likefilter\n\ngo 1.24\n")
	writeFile(t, root, "internal/app/target.go", "package app\n\nfunc TargetAlphaHelper() int { return 1 }\nfunc DocMaskHelper() int { return 2 }\n")
	commitAll(t, root, "seed target")
	if err := Index(Options{Dir: root, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	db := openDB(t, root)
	defer db.Close()

	// Insert >= 85 matching symbols in an unrelated project with lexically earlier paths
	// AND >= 85 matching doc headings in the target project with lexically earlier paths.
	for i := 0; i < 85; i++ {
		otherOID := fmt.Sprintf("other-oid-%02d", i)
		otherPath := fmt.Sprintf("00_other_%02d.go", i)
		otherSym := fmt.Sprintf("TargetAlphaOther%02d", i)
		if _, err := db.Exec(`INSERT INTO files(project, path, oid, state) VALUES ('/unrelated/proj', ?, ?, 'tracked')`, otherPath, otherOID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, '', 'func', 'other', 1, 2, 'func()', 1, 'h')`, otherOID, otherSym); err != nil {
			t.Fatal(err)
		}

		docOID := fmt.Sprintf("doc-oid-%02d", i)
		docPath := fmt.Sprintf("00_doc_%02d.md", i)
		docSym := fmt.Sprintf("DocMaskHeading%02d", i)
		if _, err := db.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, root, docPath, docOID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, '', 'heading', '', 1, 2, '', 0, 'h')`, docOID, docSym); err != nil {
			t.Fatal(err)
		}
	}

	gotProj, err := querySeedSymbolsLikeMinLenDBCtx(context.Background(), db, []string{root}, false, []string{"TargetAlpha"}, maxBoundedSeedNames, 4)
	if err != nil {
		t.Fatalf("querySeedSymbolsLikeMinLenDBCtx project filter: %v", err)
	}
	if !hasSeedSymbolName(gotProj, "TargetAlphaHelper") {
		t.Fatalf("target project symbol TargetAlphaHelper starved by unrelated project: %+v", gotProj)
	}

	gotDocs, err := querySeedSymbolsLikeMinLenDBCtx(context.Background(), db, []string{root}, false, []string{"DocMask"}, maxBoundedSeedNames, 4)
	if err != nil {
		t.Fatalf("querySeedSymbolsLikeMinLenDBCtx doc filter: %v", err)
	}
	if !hasSeedSymbolName(gotDocs, "DocMaskHelper") {
		t.Fatalf("target code symbol DocMaskHelper starved by excluded docs: %+v", gotDocs)
	}
}

func hasSeedSymbolName(syms []RankedSymbol, name string) bool {
	for _, s := range syms {
		if s.Name == name {
			return true
		}
	}
	return false
}

func TestHiddenCouplingExcludesNonCodeDocsAndDataFiles(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/filter\n\ngo 1.24\n")
	writeFile(t, root, "pkg/a/a.go", "package a\nfunc Alpha() {}\n")
	writeFile(t, root, "pkg/b/b.go", "package b\nfunc Beta() {}\n")
	writeFile(t, root, "scripts/x.py", "def run_x():\n    return 1\n")
	writeFile(t, root, "scripts/y.py", "def run_y():\n    return 2\n")
	writeFile(t, root, "web/a.ts", "export function viewA() { return 1; }\n")
	writeFile(t, root, "web/b.ts", "export function viewB() { return 2; }\n")
	writeFile(t, root, "PRD.md", "# PRD\n")
	writeFile(t, root, "TODO.md", "# TODO\n")
	writeFile(t, root, "LOG.md", "# LOG\n")
	writeFile(t, root, ".agents/rules/x.md", "# Rule\n")
	writeFile(t, root, "skills/a/SKILL.md", "# Skill\n")
	writeFile(t, root, ".agents/trail.jsonl", "{}\n")
	writeFile(t, root, "package.json", "{}\n")
	writeFile(t, root, "config.json", "{}\n")
	commitAll(t, root, "seed coupling filter repo")
	if err := Index(Options{Dir: root, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	db := openDB(t, root)
	recent := time.Now().Unix() - 60
	if _, err := db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES
		('PRD.md', 'TODO.md', 'co_modified', 8, ?),
		('TODO.md', 'LOG.md', 'co_read', 7, ?),
		('.agents/rules/x.md', 'skills/a/SKILL.md', 'co_modified', 6, ?),
		('.agents/trail.jsonl', 'package.json', 'co_modified', 5, ?),
		('config.json', 'PRD.md', 'co_read', 5, ?),
		('pkg/a/a.go', 'TODO.md', 'co_modified', 9, ?),
		('pkg/a/a.go', 'package.json', 'co_read', 9, ?),
		('pkg/a/a.go', 'pkg/b/b.go', 'co_modified', 5, ?),
		('scripts/x.py', 'scripts/y.py', 'co_read', 4, ?),
		('web/a.ts', 'web/b.ts', 'co_modified', 3, ?)`,
		recent, recent, recent, recent, recent, recent, recent, recent, recent, recent); err != nil {
		db.Close()
		t.Fatal(err)
	}
	var rawCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM co_activity`).Scan(&rawCount); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	if rawCount != 10 {
		t.Fatalf("raw co_activity rows = %d, want 10", rawCount)
	}

	sig, err := ReadStructuralSignals(projectDB(root), root)
	if err != nil {
		t.Fatalf("ReadStructuralSignals: %v", err)
	}
	if sig.HiddenCouplingPairs != 3 || sig.HiddenCouplingEditPairs != 2 || sig.HiddenCouplingReadPairs != 1 {
		t.Fatalf("structural signals = %+v, want total=3 edit=2 read=1", sig)
	}

	hints, err := ReadHiddenCouplingHints(projectDB(root), root, 3, 20)
	if err != nil {
		t.Fatalf("ReadHiddenCouplingHints: %v", err)
	}
	if len(hints) != 3 {
		t.Fatalf("ReadHiddenCouplingHints = %+v, want 3 code pairs", hints)
	}
	wantPairs := map[[2]string]string{
		{"pkg/a/a.go", "pkg/b/b.go"}:     "co_modified",
		{"scripts/x.py", "scripts/y.py"}: "co_read",
		{"web/a.ts", "web/b.ts"}:         "co_modified",
	}
	for _, h := range hints {
		if wantKind, ok := wantPairs[[2]string{h.FileA, h.FileB}]; !ok || h.Kind != wantKind {
			t.Errorf("unexpected hidden coupling hint: %+v", h)
		}
	}

	snap, err := LoadGraphSnapshot(Options{Dir: root, Home: home}, GraphOptions{IncludeDocs: true})
	if err != nil {
		t.Fatalf("LoadGraphSnapshot: %v", err)
	}
	if len(snap.HiddenCoupling) != 3 {
		t.Fatalf("GraphSnapshot.HiddenCoupling = %+v, want 3 code pairs", snap.HiddenCoupling)
	}
	for _, h := range snap.HiddenCoupling {
		if _, ok := wantPairs[[2]string{h.FileA, h.FileB}]; !ok {
			t.Errorf("unexpected GraphSnapshot.HiddenCoupling entry: %+v", h)
		}
	}
}

func TestGodNodeFilesAggregatedByFile(t *testing.T) {
	t.Parallel()
	var syms []RankedSymbol
	addSym := func(p, name, kind string) {
		syms = append(syms, RankedSymbol{Idx: len(syms), Path: p, Name: name, Kind: kind, Exported: true, StartLine: len(syms) + 1})
	}
	for i := 0; i < 6; i++ {
		addSym("pkg/hub0/hub0.go", fmt.Sprintf("HubZeroLong%d", i), "func")
	}
	for i := 0; i < 3; i++ {
		addSym("pkg/hub1/hub1.go", fmt.Sprintf("HubOneLong%d", i), "func")
	}
	for i := 2; i <= 8; i++ {
		addSym(fmt.Sprintf("pkg/f%02d/f%02d.go", i, i), fmt.Sprintf("MidFileLong%02d", i), "func")
	}
	addSym("pkg/f09/f09.go", "F09A", "func")
	addSym("pkg/f09/f09.go", "F09B", "func")
	addSym("pkg/f10/f10.go", "F10", "func")
	addSym("pkg/f11/f11.go", "F11", "func")
	addSym("pkg/hub0/hub0_test.go", "TestHubZeroIgnored", "func")
	addSym("docs/guide.md", "GuideHeadingIgnored", "heading")

	g := &symGraph{Syms: syms, Out: make([][]symgraph.Edge, len(syms)), In: make([][]symgraph.Edge, len(syms))}
	godFiles, hubShare := computeGodNodeFilesAndHubShare(g)
	if len(godFiles) != 10 {
		t.Fatalf("len(godFiles) = %d, want 10 distinct hub files: %+v", len(godFiles), godFiles)
	}
	for _, want := range []string{"pkg/hub0/hub0.go", "pkg/hub1/hub1.go", "pkg/f02/f02.go", "pkg/f08/f08.go", "pkg/f09/f09.go"} {
		if !godFiles[want] {
			t.Errorf("godFiles missing expected hub file %s: %+v", want, godFiles)
		}
	}
	for _, reject := range []string{"pkg/f10/f10.go", "pkg/f11/f11.go", "pkg/hub0/hub0_test.go", "docs/guide.md"} {
		if godFiles[reject] {
			t.Errorf("godFiles unexpectedly included %s", reject)
		}
	}
	wantShare := roundSignal4(90.0 / 164.0)
	if hubShare != wantShare {
		t.Fatalf("hubShare = %.4f, want %.4f (aggregated top-2 of 12 files)", hubShare, wantShare)
	}

	emptyGraph := &symGraph{
		Syms: []RankedSymbol{
			{Idx: 0, Path: "pkg/a/a_test.go", Name: "TestOnly", Kind: "func", Exported: true},
			{Idx: 1, Path: "docs/a.md", Name: "DocHeading", Kind: "heading", Exported: true},
		},
		Out: make([][]symgraph.Edge, 2), In: make([][]symgraph.Edge, 2),
	}
	if gf, share := computeGodNodeFilesAndHubShare(emptyGraph); len(gf) != 0 || share != 0 {
		t.Fatalf("non-prod-only graph = (%+v, %.4f), want (empty, 0)", gf, share)
	}
}
