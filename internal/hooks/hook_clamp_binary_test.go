package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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

func makePlainTextPayload(totalBytes int) []byte {
	var b strings.Builder
	b.Grow(totalBytes + 128)
	for i := 1; b.Len() < totalBytes; i++ {
		fmt.Fprintf(&b, "line %06d %s\n", i, strings.Repeat("a", 48))
	}
	return []byte(b.String())
}

func makeTestFIFO(t *testing.T, path string) bool {
	t.Helper()
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		return false
	}
	if err := exec.Command(mkfifo, path).Run(); err != nil {
		return false
	}
	return true
}

func TestIsBinaryFilePrefix(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	over1MiB := 1<<20 + 4096
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	elfLarge := write("raw-elf", makeLargeBinaryPayload([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}, over1MiB))
	nulLarge := write("raw-nul", makeLargeBinaryPayload(append(bytes.Repeat([]byte("A"), 64), 0x00, 'B'), over1MiB))
	plainLarge := write("plain-large", makePlainTextPayload(over1MiB))
	symToELF, symPNGToText := filepath.Join(dir, "link-elf"), filepath.Join(dir, "sneaky.png")
	if err := os.Symlink(elfLarge, symToELF); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(plainLarge, symPNGToText); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path string
		want       bool
	}{
		{"regular png ext", write("shot.png", []byte("not-opened")), true},
		{"missing png ext", filepath.Join(dir, "missing.PNG"), true},
		{"over-1MiB extensionless ELF", elfLarge, true},
		{"over-1MiB extensionless NUL", nulLarge, true},
		{"NUL at offset 511", write("nul-511", append(bytes.Repeat([]byte("x"), 511), 0x00, 'y')), true},
		{"NUL at offset 512", write("nul-512", append(bytes.Repeat([]byte("x"), 512), 0x00, 'y')), false},
		{"over-1MiB plain text", plainLarge, false},
		{"empty file", write("empty", nil), false},
		{"symlink to ELF", symToELF, false},
		{"symlink png to text", symPNGToText, false},
		{"directory", dir, false},
		{"missing extensionless", filepath.Join(dir, "missing"), false},
		{"empty path", "", false},
	}
	for _, tc := range cases {
		if got, err := IsBinaryFilePrefix(tc.path); err != nil || got != tc.want {
			t.Errorf("%s: IsBinaryFilePrefix(%q) = (%v, %v), want (%v, nil)", tc.name, tc.path, got, err, tc.want)
		}
	}
	assertPrefixFIFONonBlocking(t, filepath.Join(dir, "pipe"))
}

func assertPrefixFIFONonBlocking(t *testing.T, fifo string) {
	t.Helper()
	if !makeTestFIFO(t, fifo) {
		return
	}
	done := make(chan bool, 1)
	go func() {
		got, err := IsBinaryFilePrefix(fifo)
		if err != nil {
			t.Errorf("fifo unexpected err: %v", err)
		}
		done <- got
	}()
	select {
	case got := <-done:
		if got {
			t.Errorf("IsBinaryFilePrefix(fifo) = true, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("IsBinaryFilePrefix blocked on FIFO without writer")
	}
}

func seedLargeExtensionlessBlobs(t *testing.T, repo string) string {
	t.Helper()
	over1MiB := 1<<20 + 4096
	blobsDir := filepath.Join(repo, "blobs")
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nulHeader := append(bytes.Repeat([]byte("header"), 12), 0x00, 0x01, 0x02)
	files := map[string][]byte{
		"large-elf":  makeLargeBinaryPayload([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}, over1MiB),
		"large-nul":  makeLargeBinaryPayload(nulHeader, over1MiB),
		"mid-nul":    makeLargeBinaryPayload(nulHeader, 48*1024),
		"large-text": makePlainTextPayload(over1MiB),
		"mid-text":   makePlainTextPayload(48 * 1024),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(blobsDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(blobsDir, "mid-text"), filepath.Join(blobsDir, "link-text")); err != nil {
		t.Fatal(err)
	}
	return blobsDir
}

func newCountingReadDeps(repo, dbPath string, st *Store, openCalls, ledgerCalls *int) Deps {
	return Deps{
		Now:                     func() time.Time { return time.Unix(1700000400, 0) },
		ProjectDB:               func(r string) string { return filepath.Join(r, ".agents", "scratch", "search.db") },
		ResolveSessionLedgerDir: func(sessionDir, _ string) string { return sessionDir },
		OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
			*openCalls++
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		CheckAndRecordResolvedRead: func(s *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
			*ledgerCalls++
			return readledger.CheckAndRecordResolvedRead(s, readledger.Hooks{
				Now: func() time.Time { return time.Unix(1700000400, 0) },
			}, root, convID, resolved, start, end, turn)
		},
	}
}

func TestPreToolReadLargeExtensionlessBinary(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openPhase1TestStore(t, repo)
	home, ctx := t.TempDir(), context.Background()
	var openCalls, ledgerCalls int
	d := newCountingReadDeps(repo, dbPath, st, &openCalls, &ledgerCalls)
	blobsDir := seedLargeExtensionlessBlobs(t, repo)

	callRead := func(convID, rel string) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{
			ConversationID: convID,
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "read_file", Args: map[string]any{"Path": rel}},
		}
		if err := handlePreToolReadCtx(ctx, d, home, repo, nil, "", in, &buf); err != nil {
			t.Fatalf("handlePreToolReadCtx(%s): %v", rel, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}

	for _, rel := range []string{"blobs/large-elf", "blobs/large-nul", "blobs/mid-nul"} {
		for pass := 1; pass <= 2; pass++ {
			if dec := callRead("conv-bin-"+rel, rel); dec.Decision != "allow" || dec.Reason != "" {
				t.Errorf("pass %d %s = %+v, want allow with empty reason", pass, rel, dec)
			}
		}
	}
	if openCalls != 0 || ledgerCalls != 0 {
		t.Errorf("binary reads touched ledger: openCalls=%d ledgerCalls=%d, want 0/0", openCalls, ledgerCalls)
	}
	if dec := callRead("conv-large-text", "blobs/large-text"); dec.Decision != "allow" || openCalls == 0 || ledgerCalls == 0 {
		t.Errorf("large plain text = %+v (open=%d ledger=%d), want allow via ledger", dec, openCalls, ledgerCalls)
	}
	for _, rel := range []string{"blobs/mid-text", "blobs/link-text"} {
		if dec := callRead("conv-"+rel, rel); dec.Decision != "deny" || !strings.HasPrefix(dec.Reason, "[CLAMPED]\n") {
			t.Errorf("%s = %+v, want deny [CLAMPED]", rel, dec)
		}
	}
	if makeTestFIFO(t, filepath.Join(blobsDir, "pipe")) {
		done := make(chan HookDecisionOutput, 1)
		go func() { done <- callRead("conv-fifo", "blobs/pipe") }()
		select {
		case dec := <-done:
			if dec.Decision != "allow" {
				t.Errorf("fifo read = %+v, want allow fail-open", dec)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("handlePreToolReadCtx blocked on FIFO")
		}
	}
}
