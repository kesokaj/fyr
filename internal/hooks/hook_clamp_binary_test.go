package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/readledger"
)

func makeLargeBinaryPayload(header []byte, totalBytes int) []byte {
	out := make([]byte, 0, totalBytes)
	out = append(out, header...)
	// Embed 0x0a bytes every 128 bytes so line-counting heuristics see >300 "lines"
	// just like real compressed PNG DEFLATE streams.
	for len(out) < totalBytes {
		if len(out)%128 == 0 {
			out = append(out, '\n')
		} else {
			out = append(out, byte((len(out)*31+7)&0xff))
		}
	}
	return out[:totalBytes]
}

func TestPreToolReadSkipsBinaryAndImageFiles(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openPhase1TestStore(t, repo)
	home := t.TempDir()
	ctx := context.Background()

	d := Deps{
		Now:                     func() time.Time { return time.Unix(1700000400, 0) },
		ProjectDB:               func(r string) string { return filepath.Join(r, ".agents", "scratch", "search.db") },
		ResolveSessionLedgerDir: func(sessionDir, _ string) string { return sessionDir },
		OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		CheckAndRecordResolvedRead: func(s *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
			return readledger.CheckAndRecordResolvedRead(s, readledger.Hooks{
				Now: func() time.Time { return time.Unix(1700000400, 0) },
			}, root, convID, resolved, start, end, turn)
		},
	}

	callRead := func(convID string, args map[string]any) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{
			ConversationID: convID,
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "read_file", Args: args},
		}
		if err := handlePreToolReadCtx(ctx, d, home, repo, st, repo, in, &buf); err != nil {
			t.Fatalf("handlePreToolReadCtx(%+v): %v", args, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}

	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}
	jpgHeader := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	webpHeader := []byte{'R', 'I', 'F', 'F', 0x24, 0x9c, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	gifHeader := []byte("GIF89a\x20\x01\x20\x01")
	heicHeader := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c', 0, 0, 0, 0}
	pdfHeader := []byte("%PDF-1.7\n1 0 obj\n")

	// 1. Large (>= 40 KiB) in-workspace image extensions must NEVER [CLAMPED] or [UNCHANGED].
	imageCases := []struct {
		rel    string
		header []byte
	}{
		{"docs/home-desktop.png", pngHeader},
		{"docs/HOME-UPPER.PNG", pngHeader},
		{"docs/photo.jpg", jpgHeader},
		{"docs/photo.jpeg", jpgHeader},
		{"docs/banner.webp", webpHeader},
		{"docs/anim.gif", gifHeader},
		{"docs/ios.heic", heicHeader},
		{"docs/ios.heif", heicHeader},
	}
	for _, tc := range imageCases {
		p := filepath.Join(repo, filepath.FromSlash(tc.rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, makeLargeBinaryPayload(tc.header, 48*1024), 0o644); err != nil {
			t.Fatal(err)
		}
		conv := "conv-img-" + tc.rel
		if d1 := callRead(conv, map[string]any{"Path": tc.rel}); d1.Decision != "allow" || d1.Reason != "" {
			t.Errorf("1st read %s = %+v, want allow with empty reason", tc.rel, d1)
		}
		if d2 := callRead(conv, map[string]any{"Path": tc.rel, "ImageOptions": map[string]any{"MediaResolution": "high"}}); d2.Decision != "allow" || d2.Reason != "" {
			t.Errorf("2nd read %s = %+v, want allow without [UNCHANGED]", tc.rel, d2)
		}
	}

	// 2. Sub-32-KiB (> 12 KiB) binary/media files must NOT deny repeat multimodal reads with [UNCHANGED].
	smallPNG := filepath.Join(repo, "docs", "small-shot.png")
	if err := os.WriteFile(smallPNG, makeLargeBinaryPayload(pngHeader, 20*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if d1 := callRead("conv-small-png", map[string]any{"Path": "docs/small-shot.png"}); d1.Decision != "allow" {
		t.Fatalf("1st read small-shot.png = %+v, want allow", d1)
	}
	if d2 := callRead("conv-small-png", map[string]any{"Path": "docs/small-shot.png", "ImageOptions": map[string]any{"MediaResolution": "high"}}); d2.Decision != "allow" {
		t.Errorf("2nd read small-shot.png = %+v, want allow without [UNCHANGED]", d2)
	}

	smallPDF := filepath.Join(repo, "docs", "spec.pdf")
	if err := os.WriteFile(smallPDF, makeLargeBinaryPayload(pdfHeader, 20*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if d1 := callRead("conv-small-pdf", map[string]any{"Path": "docs/spec.pdf", "DocumentOptions": map[string]any{"StartPage": 1, "EndPage": 5}}); d1.Decision != "allow" {
		t.Fatalf("1st read spec.pdf = %+v, want allow", d1)
	}
	if d2 := callRead("conv-small-pdf", map[string]any{"Path": "docs/spec.pdf", "DocumentOptions": map[string]any{"StartPage": 6, "EndPage": 10}}); d2.Decision != "allow" {
		t.Errorf("2nd read spec.pdf pages 6-10 = %+v, want allow without [UNCHANGED]", d2)
	}

	// 3. Extensionless binary files with magic headers must also skip [CLAMPED] and [UNCHANGED].
	magicCases := []struct {
		rel    string
		header []byte
	}{
		{"blobs/raw-png", pngHeader},
		{"blobs/raw-jpg", jpgHeader},
		{"blobs/raw-webp", webpHeader},
		{"blobs/raw-gif", gifHeader},
		{"blobs/raw-heic", heicHeader},
		{"blobs/raw-pdf", pdfHeader},
	}
	for _, tc := range magicCases {
		p := filepath.Join(repo, filepath.FromSlash(tc.rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, makeLargeBinaryPayload(tc.header, 48*1024), 0o644); err != nil {
			t.Fatal(err)
		}
		conv := "conv-magic-" + tc.rel
		if d1 := callRead(conv, map[string]any{"Path": tc.rel}); d1.Decision != "allow" {
			t.Errorf("1st read extensionless %s = %+v, want allow", tc.rel, d1)
		}
		if d2 := callRead(conv, map[string]any{"Path": tc.rel}); d2.Decision != "allow" {
			t.Errorf("2nd read extensionless %s = %+v, want allow", tc.rel, d2)
		}
	}

	// 4. Bash unranged reads of a PNG or extensionless magic binary must not clamp, while text still clamps.
	for _, rel := range []string{"docs/home-desktop.png", "blobs/raw-png"} {
		bashReads := []readledger.BashFileRead{{Tool: "cat", Path: rel}}
		deny, _, err := enforceBashFileReads(ctx, d, home, repo, st, repo, HookInput{
			ConversationID: "conv-bash-" + rel,
			WorkspacePaths: []string{repo},
		}, bashReads)
		if err != nil {
			t.Fatalf("enforceBashFileReads(%s): %v", rel, err)
		}
		if deny != "" {
			t.Errorf("enforceBashFileReads(%s) denied with %q, want allow", rel, deny)
		}
	}

	// 5. Must-still-clamp controls: large .go, large text .svg, symlink sneaky.png -> big.go, and bash cat big.go MUST still clamp.
	var bigGo strings.Builder
	bigGo.WriteString("package sample\n")
	for i := 2; i <= 700; i++ {
		fmt.Fprintf(&bigGo, "// line %04d %s\n", i, strings.Repeat("x", 50))
	}
	bigGoPath := filepath.Join(repo, "big.go")
	if err := os.WriteFile(bigGoPath, []byte(bigGo.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if dGo := callRead("conv-ctrl-go", map[string]any{"Path": "big.go"}); dGo.Decision != "deny" || !strings.HasPrefix(dGo.Reason, "[CLAMPED]\n") {
		t.Errorf("control big.go = %+v, want deny [CLAMPED]", dGo)
	}
	if bashDeny, _, err := enforceBashFileReads(ctx, d, home, repo, st, repo, HookInput{
		ConversationID: "conv-bash-ctrl-go",
		WorkspacePaths: []string{repo},
	}, []readledger.BashFileRead{{Tool: "cat", Path: "big.go"}}); err != nil || !strings.HasPrefix(bashDeny, "[CLAMPED]\n") {
		t.Errorf("control bash big.go = (%q, %v), want deny [CLAMPED]", bashDeny, err)
	}

	var bigSVG strings.Builder
	bigSVG.WriteString("<svg xmlns=\"http://www.w3.org/2000/svg\">\n")
	for i := 2; i <= 700; i++ {
		fmt.Fprintf(&bigSVG, "  <rect x=\"%d\" y=\"0\" width=\"10\" height=\"10\" data-pad=\"%s\"/>\n", i, strings.Repeat("a", 30))
	}
	bigSVG.WriteString("</svg>\n")
	if err := os.WriteFile(filepath.Join(repo, "chart.svg"), []byte(bigSVG.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if dSVG := callRead("conv-ctrl-svg", map[string]any{"Path": "chart.svg"}); dSVG.Decision != "deny" || !strings.HasPrefix(dSVG.Reason, "[CLAMPED]\n") {
		t.Errorf("control chart.svg = %+v, want deny [CLAMPED]", dSVG)
	}

	sneakyLink := filepath.Join(repo, "sneaky.png")
	if err := os.Symlink(bigGoPath, sneakyLink); err != nil {
		t.Fatal(err)
	}
	if dLink := callRead("conv-ctrl-symlink", map[string]any{"Path": "sneaky.png"}); dLink.Decision != "deny" || !strings.HasPrefix(dLink.Reason, "[CLAMPED]\n") {
		t.Errorf("control symlink sneaky.png -> big.go = %+v, want deny [CLAMPED]", dLink)
	}

	// 6. buildClampSkeleton defense-in-depth never emits raw PNG bytes.
	if skel := buildClampSkeleton("docs/home-desktop.png", string(makeLargeBinaryPayload(pngHeader, 4096))); skel != "" {
		t.Errorf("buildClampSkeleton(png) = %q, want empty string", skel)
	}
}
