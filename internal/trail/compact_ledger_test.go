package trail

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeConvIDForFileAndPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{"", "default"},
		{"   \t\n", "default"},
		{"../../..", "default"},
		{"///", "default"},
		{"日本語", "default"},
		{"conv_123-ABC", "conv_123-ABC"},
		{"../etc/passwd", "etcpasswd"},
		{"a/b\\c..d:e?f", "abcdef"},
		{strings.Repeat("x", 80), strings.Repeat("x", 64)},
	}
	for _, tc := range cases {
		if got := SanitizeConvIDForFile(tc.in); got != tc.want {
			t.Errorf("SanitizeConvIDForFile(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	root := filepath.Join("/tmp", "workspace")
	wantPath := filepath.Join(root, ".agents", "scratch", "compact-ledger-conv-1.md")
	if got := CompactLedgerPath(root, "../conv-1"); got != wantPath {
		t.Errorf("CompactLedgerPath = %q, want %q", got, wantPath)
	}
}

func TestFormatCompactLedgerBoundsAndTruncationOrder(t *testing.T) {
	t.Parallel()
	if CompactLedgerMaxBytes != 2048 {
		t.Fatalf("CompactLedgerMaxBytes = %d, want 2048", CompactLedgerMaxBytes)
	}

	makeItems := func(prefix string, n, width int) []string {
		out := make([]string, n)
		for i := range n {
			out[i] = fmt.Sprintf("%s_%02d_%s", prefix, i, strings.Repeat("a", width))
		}
		return out
	}

	base := CompactLedger{
		Version:        1,
		ConversationID: "conv-order",
		UpdatedAt:      "2026-11-29T16:00:00Z",
		Branch:         "work/phase-1a",
		Head:           "84a16349",
		PlanID:         "PLAN-2026-11-29-1613",
		ActivePhase:    "Phase 1A",
		NextBox:        "Add compact ledger",
		VerifyStatus:   "PASS",
		NextStep:       "NEXT_KEEP_" + strings.Repeat("n", 80),
		Decisions:      makeItems("DEC", 5, 160),
		DeadEnds:       makeItems("DEAD", 5, 160),
		ModifiedFiles:  makeItems("MOD", 5, 160),
		HotFiles:       makeItems("HOT", 5, 160),
	}

	// Deterministic output and caller slices untouched.
	origHot0 := base.HotFiles[0]
	out1 := FormatCompactLedger(base)
	out2 := FormatCompactLedger(base)
	if out1 != out2 {
		t.Fatal("FormatCompactLedger output is non-deterministic")
	}
	if len(base.HotFiles) != 5 || base.HotFiles[0] != origHot0 {
		t.Fatal("FormatCompactLedger mutated caller HotFiles slice")
	}
	if len(out1) > CompactLedgerMaxBytes {
		t.Fatalf("len(out1) = %d > %d", len(out1), CompactLedgerMaxBytes)
	}
	if !utf8.ValidString(out1) {
		t.Fatal("out1 is invalid UTF-8")
	}

	// Step 1: HotFiles must drop before ModifiedFiles, DeadEnds, Decisions, NextStep.
	if strings.Contains(out1, "HOT_04_") {
		t.Fatalf("expected HotFiles tail HOT_04_ to be dropped:\n%s", out1)
	}
	if !strings.Contains(out1, "DEC_00_") || !strings.Contains(out1, "NEXT_KEEP_") {
		t.Fatalf("expected Decisions and NextStep to remain:\n%s", out1)
	}

	// Step 2: Overflow past all HotFiles drops ModifiedFiles tail next.
	modDrop := base
	modDrop.HotFiles = makeItems("HOT", 2, 40)
	modDrop.ModifiedFiles = makeItems("MOD", 5, 180)
	modDrop.DeadEnds = makeItems("DEAD", 3, 180)
	modDrop.Decisions = makeItems("DEC", 3, 180)
	outMod := FormatCompactLedger(modDrop)
	if len(outMod) > CompactLedgerMaxBytes {
		t.Fatalf("len(outMod) = %d > %d", len(outMod), CompactLedgerMaxBytes)
	}
	if strings.Contains(outMod, "HOT_00_") || strings.Contains(outMod, "MOD_04_") {
		t.Fatalf("expected HotFiles fully dropped and MOD_04_ dropped:\n%s", outMod)
	}
	if !strings.Contains(outMod, "DEAD_02_") || !strings.Contains(outMod, "DEC_02_") || !strings.Contains(outMod, "NEXT_KEEP_") {
		t.Fatalf("expected DeadEnds, Decisions, NextStep intact when ModifiedFiles absorbed overflow:\n%s", outMod)
	}

	// Step 3: Overflow past HotFiles + ModifiedFiles drops DeadEnds tail next.
	deadDrop := base
	deadDrop.HotFiles = makeItems("HOT", 2, 40)
	deadDrop.ModifiedFiles = makeItems("MOD", 2, 40)
	deadDrop.DeadEnds = makeItems("DEAD", 5, 220)
	deadDrop.Decisions = makeItems("DEC", 3, 220)
	outDead := FormatCompactLedger(deadDrop)
	if len(outDead) > CompactLedgerMaxBytes {
		t.Fatalf("len(outDead) = %d > %d", len(outDead), CompactLedgerMaxBytes)
	}
	if strings.Contains(outDead, "HOT_00_") || strings.Contains(outDead, "MOD_00_") || strings.Contains(outDead, "DEAD_04_") {
		t.Fatalf("expected HotFiles/ModifiedFiles dropped and DEAD_04_ dropped:\n%s", outDead)
	}
	if !strings.Contains(outDead, "DEC_02_") || !strings.Contains(outDead, "NEXT_KEEP_") {
		t.Fatalf("expected Decisions and NextStep intact when DeadEnds absorbed overflow:\n%s", outDead)
	}

	// Step 4: Overflow past HotFiles + ModifiedFiles + DeadEnds drops Decisions tail next.
	decDrop := base
	decDrop.HotFiles = makeItems("HOT", 2, 40)
	decDrop.ModifiedFiles = makeItems("MOD", 2, 40)
	decDrop.DeadEnds = makeItems("DEAD", 2, 40)
	decDrop.Decisions = makeItems("DEC", 6, 300)
	outDec := FormatCompactLedger(decDrop)
	if len(outDec) > CompactLedgerMaxBytes {
		t.Fatalf("len(outDec) = %d > %d", len(outDec), CompactLedgerMaxBytes)
	}
	if strings.Contains(outDec, "DEAD_00_") || strings.Contains(outDec, "DEC_05_") {
		t.Fatalf("expected DeadEnds dropped and DEC_05_ dropped:\n%s", outDec)
	}
	if !strings.Contains(outDec, "NEXT_KEEP_") {
		t.Fatalf("expected NextStep intact when Decisions absorbed overflow:\n%s", outDec)
	}

	// Step 5: UTF-8 multi-byte safe NextStep truncation across offset alignments.
	for pad := range 6 {
		utf8Ledger := CompactLedger{
			Version:        1,
			ConversationID: "conv-utf8",
			Branch:         strings.Repeat("b", pad),
			NextStep:       strings.Repeat("日本語🚀", 300),
			HotFiles:       []string{"h1"},
			ModifiedFiles:  []string{"m1"},
			DeadEnds:       []string{"d1"},
			Decisions:      []string{"dec1"},
		}
		out := FormatCompactLedger(utf8Ledger)
		if len(out) > CompactLedgerMaxBytes {
			t.Fatalf("pad=%d len=%d > %d", pad, len(out), CompactLedgerMaxBytes)
		}
		if !utf8.ValidString(out) {
			t.Fatalf("pad=%d invalid UTF-8 after NextStep truncation", pad)
		}
		if strings.Contains(out, "- h1") || strings.Contains(out, "- m1") || strings.Contains(out, "- d1") || strings.Contains(out, "- dec1") {
			t.Fatalf("pad=%d expected all lists dropped before truncating NextStep:\n%s", pad, out)
		}
	}

	// Extreme oversized scalar metadata still stays <= CompactLedgerMaxBytes and valid UTF-8.
	hugeMeta := CompactLedger{
		Version:        1,
		ConversationID: "conv-huge",
		PlanID:         strings.Repeat("語", 900),
		NextStep:       strings.Repeat("x", 200),
	}
	outHuge := FormatCompactLedger(hugeMeta)
	if len(outHuge) > CompactLedgerMaxBytes || !utf8.ValidString(outHuge) {
		t.Fatalf("hugeMeta len=%d valid=%v", len(outHuge), utf8.ValidString(outHuge))
	}
}

func TestCompactLedgerWriteReadRemoveAndRefusals(t *testing.T) {
	t.Parallel()

	t.Run("round trip 0600 boundary and idempotent remove", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		content := bytes.Repeat([]byte("a"), CompactLedgerMaxBytes)
		dst, err := WriteCompactLedger(root, "conv-1", content)
		if err != nil {
			t.Fatalf("WriteCompactLedger(2048): %v", err)
		}
		if dst != CompactLedgerPath(root, "conv-1") {
			t.Fatalf("dst = %q, want %q", dst, CompactLedgerPath(root, "conv-1"))
		}
		fi, err := os.Lstat(dst)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("Lstat(%s) perm=%v err=%v; want 0600", dst, fi, err)
		}
		got, ok, err := ReadCompactLedger(root, "conv-1")
		if err != nil || !ok || !bytes.Equal(got, content) {
			t.Fatalf("ReadCompactLedger = (len=%d, ok=%v, err=%v)", len(got), ok, err)
		}
		if err := RemoveCompactLedger(root, "conv-1"); err != nil {
			t.Fatalf("RemoveCompactLedger: %v", err)
		}
		got, ok, err = ReadCompactLedger(root, "conv-1")
		if err != nil || ok || len(got) != 0 {
			t.Fatalf("ReadCompactLedger after remove = (%v, %v, %v); want (nil, false, nil)", got, ok, err)
		}
		if err := RemoveCompactLedger(root, "conv-1"); err != nil {
			t.Fatalf("idempotent RemoveCompactLedger: %v", err)
		}
	})

	t.Run("oversized and blank root refusals", func(t *testing.T) {
		t.Parallel()
		if _, err := WriteCompactLedger(" ", "c1", []byte("hi")); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("blank WriteCompactLedger = %v, want ErrInvalid", err)
		}
		if _, _, err := ReadCompactLedger("", "c1"); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("blank ReadCompactLedger = %v, want ErrInvalid", err)
		}
		if err := RemoveCompactLedger(" ", "c1"); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("blank RemoveCompactLedger = %v, want ErrInvalid", err)
		}
		root := t.TempDir()
		oversized := bytes.Repeat([]byte("z"), CompactLedgerMaxBytes+1)
		if _, err := WriteCompactLedger(root, "c1", oversized); err == nil {
			t.Fatal("WriteCompactLedger accepted > 2048 bytes")
		}
		if _, ok, err := ReadCompactLedger(root, "c1"); err != nil || ok {
			t.Fatalf("failed WriteCompactLedger left file behind: ok=%v err=%v", ok, err)
		}
		_ = os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755)
		if err := os.WriteFile(CompactLedgerPath(root, "c1"), oversized, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := ReadCompactLedger(root, "c1"); err == nil || ok {
			t.Fatalf("ReadCompactLedger accepted > 2048 bytes: ok=%v err=%v", ok, err)
		}
	})

	t.Run("symlinked scratch and target refusals", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		outsideDir := t.TempDir()
		outsideFile := filepath.Join(outsideDir, "outside.md")
		if err := os.WriteFile(outsideFile, []byte("keep-me"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Symlinked .agents/scratch refuses Write/Read/Remove.
		_ = os.MkdirAll(filepath.Join(root, ".agents"), 0o755)
		scratch := filepath.Join(root, ".agents", "scratch")
		if err := os.Symlink(outsideDir, scratch); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := WriteCompactLedger(root, "c1", []byte("x")); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("WriteCompactLedger(symlink scratch) = %v, want ErrStampSymlink", err)
		}
		if _, _, err := ReadCompactLedger(root, "c1"); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("ReadCompactLedger(symlink scratch) = %v, want ErrStampSymlink", err)
		}
		if err := RemoveCompactLedger(root, "c1"); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("RemoveCompactLedger(symlink scratch) = %v, want ErrStampSymlink", err)
		}

		// Real scratch dir with symlinked ledger target refuses Write/Read/Remove without touching target.
		_ = os.Remove(scratch)
		if err := os.MkdirAll(scratch, 0o755); err != nil {
			t.Fatal(err)
		}
		target := CompactLedgerPath(root, "c1")
		if err := os.Symlink(outsideFile, target); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteCompactLedger(root, "c1", []byte("overwrite")); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("WriteCompactLedger(symlink target) = %v, want ErrStampSymlink", err)
		}
		if _, _, err := ReadCompactLedger(root, "c1"); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("ReadCompactLedger(symlink target) = %v, want ErrStampSymlink", err)
		}
		if err := RemoveCompactLedger(root, "c1"); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("RemoveCompactLedger(symlink target) = %v, want ErrStampSymlink", err)
		}
		if b, err := os.ReadFile(outsideFile); err != nil || string(b) != "keep-me" {
			t.Fatalf("outsideFile mutated through symlink: %q, err=%v", string(b), err)
		}
		if _, err := os.Lstat(target); err != nil {
			t.Fatalf("RemoveCompactLedger deleted symlink instead of refusing: %v", err)
		}

		// Non-regular ledger target (directory) refuses Write/Read/Remove.
		_ = os.Remove(target)
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteCompactLedger(root, "c1", []byte("x")); !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("WriteCompactLedger(dir target) = %v, want ErrStampNotRegular", err)
		}
		if _, _, err := ReadCompactLedger(root, "c1"); !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("ReadCompactLedger(dir target) = %v, want ErrStampNotRegular", err)
		}
		if err := RemoveCompactLedger(root, "c1"); !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("RemoveCompactLedger(dir target) = %v, want ErrStampNotRegular", err)
		}
	})
}

func TestFormatCompactLedgerStripsControlAndANSI(t *testing.T) {
	t.Parallel()
	ansi := "\x1b[31mred\x1b[0m\x07\x7f"
	out := FormatCompactLedger(CompactLedger{
		Version:        1,
		ConversationID: "conv-" + ansi,
		UpdatedAt:      "2026-11-29T20:00:00Z" + ansi,
		Branch:         "work/" + ansi + "\nline2",
		Head:           "abc1234" + ansi,
		PlanID:         "PLAN-1" + ansi,
		ActivePhase:    "Phase 1\t" + ansi,
		NextBox:        "Fix\r" + ansi,
		VerifyStatus:   "PASS" + ansi,
		NextStep:       "line1\n" + ansi + "\r\n\tline2",
		Decisions:      []string{"D1 " + ansi},
		DeadEnds:       []string{"DE1 " + ansi},
		ModifiedFiles:  []string{"a.go" + ansi},
		HotFiles:       []string{"b.go" + ansi},
	})
	for i := 0; i < len(out); i++ {
		b := out[i]
		if (b < 0x20 && b != '\n') || b == 0x7f {
			t.Fatalf("FormatCompactLedger output retained control byte 0x%02x at %d:\n%q", b, i, out)
		}
	}
	if !strings.Contains(out, "line1\n[31mred[0m\nline2") {
		t.Fatalf("NextStep did not preserve newline while stripping ESC/C0/DEL:\n%q", out)
	}
	if !strings.Contains(out, "- Branch: work/[31mred[0m line2\n") {
		t.Fatalf("single-line field did not fold newline and strip ESC/C0/DEL:\n%q", out)
	}
}
