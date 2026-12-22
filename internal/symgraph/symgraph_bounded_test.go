package symgraph

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestBoundedFTSDocOnlyAndExcludedDoNotSuppressLikeFallback(t *testing.T) {
	t.Parallel()
	db, root := openTestSymDB(t)

	seedTestFileSym(t, db, root, "docs/guide.md", "oid-doc", []SymbolRow{
		{Name: "Quorum Overview", Kind: "heading", Pkg: "docs", StartLine: 1, EndLine: 5, Sig: "# Quorum Overview", Exported: 0},
	}, nil)
	seedTestFileSym(t, db, root, "vendor/third/quorum.go", "oid-vendor", []SymbolRow{
		{Name: "VendorQuorum", Kind: "func", Pkg: "vendor/third", StartLine: 1, EndLine: 5, Sig: "func VendorQuorum()", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "internal/pkg/worker.go", "oid-code", []SymbolRow{
		{Name: "ProcessQuorumWidget", Kind: "func", Pkg: "internal/pkg", StartLine: 1, EndLine: 5, Sig: "func ProcessQuorumWidget()", Exported: 1},
	}, nil)

	sc := &Scope{
		DB:       db,
		Projects: []string{root},
		ExtractFTSWords: func(prompt string) []string {
			return []string{"quorum"}
		},
		FTSFallbackChunks: func(words []string, lowPrompt string) []FTSChunkHit {
			return []FTSChunkHit{
				{Path: "docs/guide.md", Line: 1, Heading: "Quorum Overview", Body: "quorum docs"},
				{Path: "vendor/third/quorum.go", Line: 1, Heading: "vendor/third/quorum.go", Body: "quorum vendor"},
			}
		},
	}

	// Doc-only and excluded FTS chunks must be filtered out so LIKE fallback finds ProcessQuorumWidget.
	g, err := sc.LoadBoundedSymGraphCtx(context.Background(), "quorum", nil, false, 2)
	if err != nil {
		t.Fatalf("LoadBoundedSymGraphCtx: %v", err)
	}
	if len(g.ByName["ProcessQuorumWidget"]) == 0 {
		t.Fatalf("doc-only/excluded FTS chunks suppressed LIKE fallback; loaded syms=%+v", g.Syms)
	}

	// Also verify mergeBoundedFTSSeedsCtx drops chunks whose OID cannot enter full seedOIDs.
	fullOIDs := map[string]bool{"oid-pre": true}
	_, _, kept, err := sc.mergeBoundedFTSSeedsCtx(
		context.Background(), "quorum", nil, false, false,
		fullOIDs, nil, []string{"quorum"}, 1,
	)
	if err != nil {
		t.Fatalf("mergeBoundedFTSSeedsCtx: %v", err)
	}
	if len(kept) != 0 {
		t.Errorf("expected 0 kept chunks for doc-only/excluded hits, got %+v", kept)
	}

	// Positive control: a valid code FTS chunk whose OID enters seedOIDs IS kept.
	scCode := &Scope{
		DB:              db,
		Projects:        []string{root},
		ExtractFTSWords: sc.ExtractFTSWords,
		FTSFallbackChunks: func(words []string, lowPrompt string) []FTSChunkHit {
			return []FTSChunkHit{
				{Path: "docs/guide.md", Line: 1, Heading: "Quorum Overview", Body: "doc"},
				{Path: "internal/pkg/worker.go", Line: 1, Heading: "internal/pkg/worker.go", Body: "code"},
			}
		},
	}
	seedOIDs := map[string]bool{}
	_, extraSyms, keptCode, err := scCode.mergeBoundedFTSSeedsCtx(
		context.Background(), "quorum", nil, false, false,
		seedOIDs, nil, []string{"quorum"}, 5,
	)
	if err != nil {
		t.Fatalf("mergeBoundedFTSSeedsCtx code: %v", err)
	}
	if len(keptCode) != 1 || keptCode[0].Path != "internal/pkg/worker.go" || len(extraSyms) != 1 {
		t.Errorf("expected only worker.go chunk kept, got kept=%+v syms=%+v", keptCode, extraSyms)
	}
	// When seedOIDs is already at maxSeedFiles, even code chunks whose OID is absent from seedOIDs are filtered out.
	cappedOIDs := map[string]bool{"oid-pre": true}
	_, _, keptCapped, err := scCode.mergeBoundedFTSSeedsCtx(
		context.Background(), "quorum", nil, false, false,
		cappedOIDs, nil, []string{"quorum"}, 1,
	)
	if err != nil {
		t.Fatalf("mergeBoundedFTSSeedsCtx capped: %v", err)
	}
	if len(keptCapped) != 0 {
		t.Errorf("expected 0 kept chunks when seedOIDs capped, got %+v", keptCapped)
	}
}

func TestTableHasColumnValidatesIdentifier(t *testing.T) {
	t.Parallel()
	db, _ := openTestSymDB(t)

	// Valid cases: strict SQL table identifiers.
	ok, err := TableHasColumn(db, "files", "oid")
	if err != nil || !ok {
		t.Fatalf("TableHasColumn(files, oid) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = TableHasColumn(db, "files", "no_such_col")
	if err != nil || ok {
		t.Fatalf("TableHasColumn(files, no_such_col) = (%v, %v), want (false, nil)", ok, err)
	}
	ok, err = TableHasColumn(db, "nonexistent_table_1", "oid")
	if err != nil || ok {
		t.Fatalf("TableHasColumn(nonexistent_table_1, oid) = (%v, %v), want (false, nil)", ok, err)
	}

	// Must-fail: invalid SQL identifiers / injection payloads must return error and not alter DB.
	badTables := []string{
		"",
		"1files",
		"files; DROP TABLE files; --",
		"files) UNION SELECT 0, 'oid', '', 0, NULL, 0 --",
		"files.oid",
		"files ",
		"files-x",
	}
	for _, bad := range badTables {
		if has, err := TableHasColumn(db, bad, "oid"); err == nil || has {
			t.Errorf("TableHasColumn(%q, oid) = (%v, %v), want (false, error)", bad, has, err)
		}
	}
	// Verify files table still exists after injection attempts.
	if ok, err := TableHasColumn(db, "files", "path"); err != nil || !ok {
		t.Fatalf("files table damaged after injection test: (%v, %v)", ok, err)
	}
}

func TestSelectDefaultFileSymbolsOmitsNestedExported(t *testing.T) {
	t.Parallel()

	// TS class containing exported constructor + method + separate top-level func.
	tsSyms := []RankedSymbol{
		{Name: "Panel", Kind: "class", StartLine: 3, EndLine: 14, Exported: true},
		{Name: "constructor", Recv: "Panel", Kind: "method", StartLine: 6, EndLine: 8, Exported: true},
		{Name: "load", Recv: "Panel", Kind: "method", StartLine: 11, EndLine: 13, Exported: true},
		{Name: "formatTitle", Kind: "func", StartLine: 16, EndLine: 18, Exported: true},
		{Name: "privateHelper", Kind: "func", StartLine: 20, EndLine: 22, Exported: false},
	}
	gotTS := selectDefaultFileSymbols(tsSyms)
	if len(gotTS) != 2 || gotTS[0].Name != "Panel" || gotTS[1].Name != "formatTitle" {
		t.Errorf("TS default symbols = %+v, want [Panel, formatTitle]", gotTS)
	}

	// Explicit filter still selects a nested method.
	gotExplicit, err := selectSymbolBodyTargets("web/panel.ts", tsSyms, []string{"Panel.load"})
	if err != nil || len(gotExplicit) != 1 || gotExplicit[0].QualName() != "Panel.load" {
		t.Errorf("explicit Panel.load = (%+v, %v), want [Panel.load]", gotExplicit, err)
	}

	// Python class with nested methods + top-level function.
	pySyms := []RankedSymbol{
		{Name: "Runner", Kind: "class", StartLine: 3, EndLine: 11, Exported: true},
		{Name: "start", Recv: "Runner", Kind: "method", StartLine: 6, EndLine: 7, Exported: true},
		{Name: "stop", Recv: "Runner", Kind: "method", StartLine: 10, EndLine: 11, Exported: true},
		{Name: "main", Kind: "func", StartLine: 13, EndLine: 14, Exported: true},
	}
	gotPy := selectDefaultFileSymbols(pySyms)
	if len(gotPy) != 2 || gotPy[0].Name != "Runner" || gotPy[1].Name != "main" {
		t.Errorf("Python default symbols = %+v, want [Runner, main]", gotPy)
	}

	// Go struct + non-nested external method: BOTH must be kept.
	goSyms := []RankedSymbol{
		{Name: "Server", Kind: "struct", StartLine: 1, EndLine: 5, Exported: true},
		{Name: "Start", Recv: "Server", Kind: "method", StartLine: 7, EndLine: 12, Exported: true},
	}
	gotGo := selectDefaultFileSymbols(goSyms)
	if len(gotGo) != 2 {
		t.Errorf("Go non-nested default symbols = %+v, want 2", gotGo)
	}

	// Unexported class with exported method: method is not inside any selected exported symbol.
	unexpClass := []RankedSymbol{
		{Name: "Store", Kind: "class", StartLine: 1, EndLine: 10, Exported: false},
		{Name: "Get", Recv: "Store", Kind: "method", StartLine: 3, EndLine: 5, Exported: true},
	}
	gotUnexp := selectDefaultFileSymbols(unexpClass)
	if len(gotUnexp) != 1 || gotUnexp[0].QualName() != "Store.Get" {
		t.Errorf("unexported class default symbols = %+v, want [Store.Get]", gotUnexp)
	}
}

func TestFileSkeletonAndSymbolBodyEscapeSQLLike(t *testing.T) {
	t.Parallel()
	db, root := openTestSymDB(t)

	seedTestFileSym(t, db, root, "pkg/aXb.go", "oid-axb", []SymbolRow{
		{Name: "FromAXB", Kind: "func", Pkg: "pkg", StartLine: 1, EndLine: 3, Sig: "func FromAXB()", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "pkg/a_b.go", "oid-aub", []SymbolRow{
		{Name: "FromUnder", Kind: "func", Pkg: "pkg", StartLine: 1, EndLine: 3, Sig: "func FromUnder()", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "pkg/cXd.go", "oid-cxd", []SymbolRow{
		{Name: "FromCXD", Kind: "func", Pkg: "pkg", StartLine: 1, EndLine: 3, Sig: "func FromCXD()", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "pkg/fooZZZbar.go", "oid-zzz", []SymbolRow{
		{Name: "FromZZZ", Kind: "func", Pkg: "pkg", StartLine: 1, EndLine: 3, Sig: "func FromZZZ()", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "pkg/foo%bar.go", "oid-pct", []SymbolRow{
		{Name: "FromPct", Kind: "func", Pkg: "pkg", StartLine: 1, EndLine: 3, Sig: "func FromPct()", Exported: 1},
	}, nil)

	sc := &Scope{DB: db, Projects: []string{root}}

	// Positive cases: literal '_' and '%' suffix matches resolve exact file, not wildcard neighbor.
	var skelBuf, symBuf bytes.Buffer
	if err := sc.BuildFileSkeleton("a_b.go", &skelBuf); err != nil {
		t.Fatalf("BuildFileSkeleton(a_b.go): %v", err)
	}
	if !strings.Contains(skelBuf.String(), "FromUnder") || strings.Contains(skelBuf.String(), "FromAXB") {
		t.Errorf("BuildFileSkeleton(a_b.go) wildcard leak:\n%s", skelBuf.String())
	}
	if err := sc.BuildSymbolBody("a_b.go", nil, 2000, &symBuf); err != nil {
		t.Fatalf("BuildSymbolBody(a_b.go): %v", err)
	}
	if !strings.Contains(symBuf.String(), "FromUnder") || strings.Contains(symBuf.String(), "FromAXB") {
		t.Errorf("BuildSymbolBody(a_b.go) wildcard leak:\n%s", symBuf.String())
	}

	skelBuf.Reset()
	symBuf.Reset()
	if err := sc.BuildFileSkeleton("foo%bar.go", &skelBuf); err != nil {
		t.Fatalf("BuildFileSkeleton(foo%%bar.go): %v", err)
	}
	if !strings.Contains(skelBuf.String(), "FromPct") || strings.Contains(skelBuf.String(), "FromZZZ") {
		t.Errorf("BuildFileSkeleton(foo%%bar.go) wildcard leak:\n%s", skelBuf.String())
	}
	if err := sc.BuildSymbolBody("foo%bar.go", nil, 2000, &symBuf); err != nil {
		t.Fatalf("BuildSymbolBody(foo%%bar.go): %v", err)
	}
	if !strings.Contains(symBuf.String(), "FromPct") || strings.Contains(symBuf.String(), "FromZZZ") {
		t.Errorf("BuildSymbolBody(foo%%bar.go) wildcard leak:\n%s", symBuf.String())
	}

	// Must-fail: non-existent file with '_' or '%' must NOT wildcard-match cXd.go or fooZZZbar.go.
	for _, missing := range []string{"c_d.go", "foo%zzz.go", "z%q.go"} {
		skelBuf.Reset()
		if err := sc.BuildFileSkeleton(missing, &skelBuf); err == nil {
			t.Errorf("BuildFileSkeleton(%q) unexpectedly matched via SQL LIKE wildcard:\n%s", missing, skelBuf.String())
		}
		symBuf.Reset()
		if err := sc.BuildSymbolBody(missing, nil, 2000, &symBuf); err == nil {
			t.Errorf("BuildSymbolBody(%q) unexpectedly matched via SQL LIKE wildcard:\n%s", missing, symBuf.String())
		}
	}
}

func TestCLIStopwordBypassVsHookProse(t *testing.T) {
	t.Parallel()
	db, root := openTestSymDB(t)

	seedTestFileSym(t, db, root, "internal/gate/gate.go", "oid-gate", []SymbolRow{
		{Name: "Verify", Kind: "func", Pkg: "internal/gate", StartLine: 1, EndLine: 4, Sig: "func Verify() error", Exported: 1},
		{Name: "Sync", Kind: "func", Pkg: "internal/gate", StartLine: 6, EndLine: 9, Sig: "func Sync() error", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "cmd/fyr/run.go", "oid-run", []SymbolRow{
		{Name: "RunVerify", Kind: "func", Pkg: "cmd/fyr", StartLine: 1, EndLine: 4, Sig: "func RunVerify() error", Exported: 1},
	}, []SymRefRow{
		{FromSym: "RunVerify", ToPkg: "", ToName: "Verify", Kind: "call", Confidence: ConfidenceExtracted, Weight: WeightExtracted, Line: 2},
	})
	seedTestFileSym(t, db, root, "internal/util/file_io.go", "oid-util", []SymbolRow{
		{Name: "ReadFileBuffer", Kind: "func", Pkg: "internal/util", StartLine: 1, EndLine: 3, Sig: "func ReadFileBuffer()", Exported: 1},
		{Name: "CheckErrorWork", Kind: "func", Pkg: "internal/util", StartLine: 5, EndLine: 7, Sig: "func CheckErrorWork()", Exported: 1},
	}, nil)

	sc := &Scope{DB: db, Projects: []string{root}}

	// CLI mode (Hook == ""): single identifiers (PascalCase & lowercase) and multi-word PascalCase bypass stopwords.
	cliCases := []struct {
		query string
		want  []string
	}{
		{"Verify", []string{"[Hop 0]", "(Verify)", "(RunVerify)"}},
		{"verify", []string{"[Hop 0]", "(Verify)"}},
		{"Sync", []string{"[Hop 0]", "(Sync)"}},
		{"how does Verify work", []string{"[Hop 0]", "(Verify)"}},
	}
	for _, tc := range cliCases {
		var buf bytes.Buffer
		if err := sc.BuildContextSlice(SliceOptions{Slice: tc.query, Hops: 2, Budget: 2000}, &buf); err != nil {
			t.Fatalf("CLI BuildContextSlice(%q): %v", tc.query, err)
		}
		out := buf.String()
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("CLI BuildContextSlice(%q) missing %q:\n%s", tc.query, w, out)
			}
		}
	}

	// CLI multi-word all-lowercase prose stopwords must remain filtered (no stopword hijack).
	var proseBuf bytes.Buffer
	if err := sc.BuildContextSlice(SliceOptions{Slice: "check the file error work", Hops: 2, Budget: 2000}, &proseBuf); err != nil {
		t.Fatalf("CLI prose BuildContextSlice: %v", err)
	}
	if proseBuf.Len() != 0 {
		t.Errorf("CLI all-lowercase multi-word prose should not bypass stopwords, got:\n%s", proseBuf.String())
	}

	// Hook mode (Hook != ""): prose stopwords MUST stay intact even for single/PascalCase stopwords.
	for _, hookQuery := range []string{"Verify", "Sync", "Please verify the sync build"} {
		var hookBuf bytes.Buffer
		if err := sc.BuildContextSlice(SliceOptions{Slice: hookQuery, Hook: "pre-invocation", Hops: 1, Budget: 600}, &hookBuf); err != nil {
			t.Fatalf("Hook BuildContextSlice(%q): %v", hookQuery, err)
		}
		if hookBuf.Len() != 0 {
			t.Errorf("Hook BuildContextSlice(%q) leaked stopword match (%d bytes):\n%s", hookQuery, hookBuf.Len(), hookBuf.String())
		}
	}

	// Public MatchesPromptTerms (used by hooks) must keep stopwords intact.
	verifySym := RankedSymbol{Path: "internal/gate/gate.go", Name: "Verify", Kind: "func", Exported: true}
	if MatchesPromptTerms(verifySym, []string{"Verify"}) {
		t.Errorf("public MatchesPromptTerms must keep hook stopwords intact for Verify")
	}
}

func TestBoundedSeedAllowsOneCharQualifiedGoSymbols(t *testing.T) {
	t.Parallel()
	db, root := openTestSymDB(t)
	seedTestFileSym(t, db, root, "internal/math/const.go", "oid-math", []SymbolRow{
		{Name: "E", Kind: "const", Pkg: "internal/math", StartLine: 1, EndLine: 2, Sig: "const E = 2.718", Exported: 1},
	}, nil)
	seedTestFileSym(t, db, root, "internal/geom/vec.go", "oid-vec", []SymbolRow{
		{Name: "X", Kind: "method", Pkg: "internal/geom", Recv: "*Vec", StartLine: 5, EndLine: 7, Sig: "func (v *Vec) X() float64", Exported: 1},
	}, nil)

	sc := &Scope{DB: db, Projects: []string{root}}
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"math.E", "internal/math/const.go"},
		{"(*Vec).X", "internal/geom/vec.go"},
	} {
		var buf bytes.Buffer
		if err := sc.BuildContextSlice(SliceOptions{Slice: tc.query, Hops: 1, Budget: 1500}, &buf); err != nil {
			t.Fatalf("BuildContextSlice(%q): %v", tc.query, err)
		}
		if !strings.Contains(buf.String(), tc.want) {
			t.Errorf("BuildContextSlice(%q) missing %q:\n%s", tc.query, tc.want, buf.String())
		}
	}
	// Wrong package hint and bare 1-char query must not match.
	for _, bad := range []string{"other.E", "E"} {
		var buf bytes.Buffer
		if err := sc.BuildContextSlice(SliceOptions{Slice: bad, Hops: 1, Budget: 1500}, &buf); err != nil {
			t.Fatalf("BuildContextSlice(%q): %v", bad, err)
		}
		if buf.Len() != 0 {
			t.Errorf("BuildContextSlice(%q) unexpectedly matched:\n%s", bad, buf.String())
		}
	}
}
