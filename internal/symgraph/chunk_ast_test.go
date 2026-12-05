package symgraph

import (
	"fmt"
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
