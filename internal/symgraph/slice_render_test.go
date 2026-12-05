package symgraph

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
