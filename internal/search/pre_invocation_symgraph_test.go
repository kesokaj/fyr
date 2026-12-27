package search

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestBoundedSymGraphPriorityHopsAndSingleWordFTS(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()

	// 1. Active file with 85 symbols must not starve prompt symbol UniqueTargetSymbol or its caller.
	var helpers strings.Builder
	helpers.WriteString("package app\n\n")
	for i := 0; i < 85; i++ {
		fmt.Fprintf(&helpers, "func Helper%02d() int { return %d }\n", i, i)
	}
	writeFile(t, dir, "a_active.go", helpers.String())
	writeFile(t, dir, "z_target.go", "package app\n\n// Backpressure telemetry coordinator handles queue draining.\nfunc UniqueTargetSymbol() int {\n\treturn 42\n}\n")
	writeFile(t, dir, "z_caller.go", "package app\n\nfunc InvokeTargetAlpha() int {\n\treturn UniqueTargetSymbol()\n}\n")

	// 2. 4-file 3-hop chain for --hops 3 verification.
	writeFile(t, dir, "hop_a.go", "package app\nfunc ChainHopZero() int { return ChainHopOne() }\n")
	writeFile(t, dir, "hop_b.go", "package app\nfunc ChainHopOne() int { return ChainHopTwo() }\n")
	writeFile(t, dir, "hop_c.go", "package app\nfunc ChainHopTwo() int { return ChainHopThree() }\n")
	writeFile(t, dir, "hop_d.go", "package app\nfunc ChainHopThree() int { return 7 }\n")

	commitAll(t, dir, "priority hops and single-word fts fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	sc, err := prepareHookScope(dir)
	if err != nil {
		t.Fatalf("prepareHookScope: %v", err)
	}
	defer sc.close()

	g, err := sc.loadBoundedSymGraph("Update UniqueTargetSymbol", map[string]bool{"a_active.go": true}, 2)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph: %v", err)
	}
	if len(g.ByPath["z_caller.go"]) == 0 {
		t.Fatalf("bounded graph starved z_caller.go; loaded paths=%v", mapKeysSlice(g.ByPath))
	}

	// Single conceptual non-symbol word matches comment via 1-word FTS seeding.
	var singleBuf bytes.Buffer
	if err := BuildContextSlice(Options{Dir: dir, Home: home, Slice: "backpressure", Hops: 1, Budget: 600}, &singleBuf); err != nil {
		t.Fatalf("BuildContextSlice 1-word: %v", err)
	}
	if !strings.Contains(singleBuf.String(), "UniqueTargetSymbol") {
		t.Errorf("1-word FTS --slice missed UniqueTargetSymbol:\n%s", singleBuf.String())
	}

	// --hops 3 routes cleanly without error and emits full 0..2 hop slice.
	var hopsBuf bytes.Buffer
	if err := BuildContextSlice(Options{Dir: dir, Home: home, Slice: "ChainHopZero", Hops: 3, Budget: 1200}, &hopsBuf); err != nil {
		t.Fatalf("BuildContextSlice hops=3: %v", err)
	}
	for _, want := range []string{"ChainHopZero", "ChainHopOne", "ChainHopTwo"} {
		if !strings.Contains(hopsBuf.String(), want) {
			t.Errorf("--hops 3 slice missing %q:\n%s", want, hopsBuf.String())
		}
	}

	// Leading >12 stopwords must not crowd out trailing symbol or path seed tokens.
	stopCandidates := []string{
		"the", "and", "for", "with", "from", "that", "this", "what", "when", "where",
		"which", "who", "why", "how", "are", "was", "were", "have", "has", "had",
		"will", "would", "could", "should", "can", "not", "but", "into", "about",
		"there", "their", "then", "than", "your", "our",
	}
	var stops []string
	for _, w := range stopCandidates {
		if ftsFallbackStopwords[w] {
			stops = append(stops, w)
			if len(stops) == maxBoundedQueryTerms+3 {
				break
			}
		}
	}
	if len(stops) <= maxBoundedQueryTerms {
		t.Fatalf("need >%d stopwords for test, got %d", maxBoundedQueryTerms, len(stops))
	}
	stopPrefix := strings.Join(stops, " ")
	gStop, err := sc.loadBoundedSymGraph(stopPrefix+" UniqueTargetSymbol", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph stopwords symbol: %v", err)
	}
	if len(gStop.ByPath["z_target.go"]) == 0 || len(gStop.ByPath["z_caller.go"]) == 0 {
		t.Fatalf("leading stopwords crowded out target/caller; paths=%v", mapKeysSlice(gStop.ByPath))
	}
	gFileStop, err := sc.loadBoundedSymGraph(stopPrefix+" hop_d.go", nil, 0)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph stopwords file: %v", err)
	}
	if len(gFileStop.ByPath["hop_d.go"]) == 0 {
		t.Fatalf("leading stopwords crowded out hop_d.go file seed; paths=%v", mapKeysSlice(gFileStop.ByPath))
	}
	gSlug, err := sc.loadBoundedSymGraph(".agents/skills/auto-distilled-uniquetargetsymbol-run", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph compound slug: %v", err)
	}
	if len(gSlug.ByPath["z_target.go"]) == 0 || len(gSlug.ByPath["z_caller.go"]) == 0 {
		t.Fatalf("compound slug missed target/caller; paths=%v", mapKeysSlice(gSlug.ByPath))
	}
}

func mapKeysSlice[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestBoundedSymGraphQueryPlansUseIndexes(t *testing.T) {
	expanded := expandBoundedSymbolTerms([]string{"internal/search/reconcile.go"})
	for _, forbidden := range []string{"internal", "search", "internal/search/reconcile.go"} {
		for _, tok := range expanded {
			if tok == forbidden {
				t.Fatalf("expandBoundedSymbolTerms included %q in %v", forbidden, expanded)
			}
		}
	}
	if !sliceContainsString(expanded, "reconcile") {
		t.Fatalf("expandBoundedSymbolTerms missing basename stem reconcile in %v", expanded)
	}
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "internal/sub/sample.go", "package sub\n\nfunc MyCustomReconcileHelper() int { return HelperLeaf() }\nfunc HelperLeaf() int { return 7 }\n")
	commitAll(t, dir, "bounded sql fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	assertQueryPlanUses(t, st, "SELECT f.project, f.path, sy.oid FROM symbols sy CROSS JOIN files f ON f.oid = sy.oid WHERE f.project IN (?) AND sy.oid IN (?)", []any{dir, "x"}, "symbols_oid", "files_oid")
	assertQueryPlanUses(t, st, "SELECT f.path, r.oid FROM sym_refs r CROSS JOIN files f ON f.oid = r.oid WHERE f.project IN (?) AND r.oid IN (?)", []any{dir, "x"}, "sym_refs_oid", "files_oid")
	assertQueryPlanUses(t, st, "SELECT f.path, r.oid FROM sym_refs r CROSS JOIN files f ON f.oid = r.oid WHERE f.project IN (?) AND r.to_name IN (?) ORDER BY f.path, r.line LIMIT 400", []any{dir, "x"}, "sym_refs_to_name", "files_oid")
	assertQueryPlanUses(t, st, "SELECT DISTINCT f.path, sy.oid FROM symbols sy CROSS JOIN files f ON f.oid = sy.oid WHERE f.project IN (?) AND sy.name IN (?)", []any{dir, "x"}, "symbols_name", "files_oid")
	assertQueryPlanSingle(t, st, "SELECT DISTINCT name FROM symbols", "COVERING INDEX symbols_name")
	assertFTSFallbackQueryPlan(t, st, dir)
	sc := &scope{st: st, projects: []string{dir}}
	g, err := sc.loadBoundedSymGraph("customreconcile", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph fallback: %v", err)
	}
	if len(g.ByName["MyCustomReconcileHelper"]) == 0 {
		t.Fatalf("lowercase substring fallback missed MyCustomReconcileHelper: syms=%d", len(g.Syms))
	}
}

func explainQueryPlan(t *testing.T, st *store, query string, args ...any) []string {
	t.Helper()
	rows, err := st.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %s: %v", query, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	return lines
}

func assertQueryPlanUses(t *testing.T, st *store, query string, args []any, wantFirst, wantSecond string) {
	t.Helper()
	lines := explainQueryPlan(t, st, query, args...)
	if len(lines) < 2 || !strings.Contains(lines[0], wantFirst) || !strings.Contains(lines[1], wantSecond) {
		t.Fatalf("query plan = %v, want outer %q then %q", lines, wantFirst, wantSecond)
	}
}

func assertQueryPlanSingle(t *testing.T, st *store, query, want string) {
	t.Helper()
	lines := explainQueryPlan(t, st, query)
	if len(lines) < 1 || !strings.Contains(lines[0], want) {
		t.Fatalf("query plan = %v, want %q in first row", lines, want)
	}
}

func assertFTSFallbackQueryPlan(t *testing.T, st *store, dir string) {
	t.Helper()
	q := `WITH m AS MATERIALIZED (
			SELECT rowid AS id, bm25(chunks_fts, 5.0, 1.0, 1.0) AS score
			FROM chunks_fts WHERE chunks_fts MATCH ?
			ORDER BY score LIMIT ?
		)
		SELECT f.path, c.line, c.heading, c.body
		FROM m
		JOIN chunks c ON c.id = m.id
		JOIN files f ON f.oid = c.oid
		WHERE f.project IN (?)
		ORDER BY m.score`
	lines := explainQueryPlan(t, st, q, `"sample"`, ftsFallbackLimit*8, dir)
	wantOrder := []string{"MATERIALIZE m", "SCAN chunks_fts", "SCAN m", "SEARCH c", "SEARCH f"}
	wi := 0
	for _, line := range lines {
		if wi < len(wantOrder) && strings.Contains(line, wantOrder[wi]) {
			wi++
		}
	}
	if wi != len(wantOrder) {
		t.Fatalf("fts fallback query plan = %#v, want ordered substrings %v (matched %d/%d)", lines, wantOrder, wi, len(wantOrder))
	}
}

func sliceContainsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func TestBoundedSymGraphHop1ScopesToPrioritySymbol(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "target.go", "package sample\n\nfunc PriorityTargetFunc() int { return TargetCallee() }\nfunc NonPriorityHelper() { CloseAll() }\n")
	writeFile(t, dir, "callee.go", "package sample\n\nfunc TargetCallee() int { return 42 }\n")
	writeFile(t, dir, "caller.go", "package sample\n\nfunc PriorityCaller() int { return PriorityTargetFunc() }\n")
	writeFile(t, dir, "hub.go", "package sample\n\nfunc CloseAll() {}\n")
	for i := 1; i <= 5; i++ {
		writeFile(t, dir, fmt.Sprintf("noise%d.go", i), fmt.Sprintf("package sample\n\nfunc Noise%d() { CloseAll() }\n", i))
	}
	commitAll(t, dir, "priority hop1 scope fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	sc := &scope{st: st, projects: []string{dir}}
	g, err := sc.loadBoundedSymGraph("Modify PriorityTargetFunc in target.go", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph: %v", err)
	}
	for _, want := range []string{"target.go", "callee.go", "caller.go"} {
		if len(g.ByPath[want]) == 0 {
			t.Errorf("hop1 graph missing %s; got %v", want, mapKeysSlice(g.ByPath))
		}
	}
	for _, unwanted := range []string{"hub.go", "noise1.go", "noise2.go", "noise3.go", "noise4.go", "noise5.go"} {
		if len(g.ByPath[unwanted]) > 0 {
			t.Errorf("hop1 graph leaked unrelated CloseAll file %s; got %v", unwanted, mapKeysSlice(g.ByPath))
		}
	}
}

func TestExtractFTSFallbackWordsStripsPathDirs(t *testing.T) {
	words := extractFTSFallbackWords("Update ReconcileProjectIndex in internal/search/reconcile.go")
	for _, want := range []string{"reconcileprojectindex", "reconcile"} {
		if !sliceContainsString(words, want) {
			t.Fatalf("extractFTSFallbackWords missing %q in %v", want, words)
		}
	}
	for _, forbidden := range []string{"internal", "search"} {
		if sliceContainsString(words, forbidden) {
			t.Fatalf("extractFTSFallbackWords included path dir %q in %v", forbidden, words)
		}
	}
}
