package symgraph

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTruncateBytesUTF8Bounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		maxB int
		want string
	}{
		{name: "negative_one", in: "hello", maxB: -1, want: ""},
		{name: "negative_large", in: "hello world", maxB: -100, want: ""},
		{name: "zero_nonempty", in: "hello", maxB: 0, want: ""},
		{name: "zero_empty", in: "", maxB: 0, want: ""},
		{name: "negative_empty", in: "", maxB: -5, want: ""},
		{name: "fits_exact", in: "  abc  ", maxB: 3, want: "abc"},
		{name: "ascii_trim", in: "abcdef", maxB: 4, want: "abcd"},
		{name: "utf8_boundary", in: "a\u20acbc", maxB: 3, want: "a"},
		{name: "utf8_fits_rune", in: "a\u20acbc", maxB: 4, want: "a\u20ac"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := TruncateBytesUTF8(tc.in, tc.maxB); got != tc.want {
				t.Errorf("TruncateBytesUTF8(%q, %d) = %q, want %q", tc.in, tc.maxB, got, tc.want)
			}
		})
	}
}

func TestReadIndexableAndBoundedRootFileGuards(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok.go"), []byte("package ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exact.txt"), []byte(strings.Repeat("a", MaxFileBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "over.txt"), []byte(strings.Repeat("a", MaxFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte("abc\x00def"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}

	fsRoot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fsRoot.Close()

	if got, ok := ReadIndexable(fsRoot, "ok.go"); !ok || got != "package ok\n" {
		t.Errorf("ReadIndexable(ok.go) = (%q, %v), want (package ok\\n, true)", got, ok)
	}
	if got, ok := ReadIndexable(fsRoot, "exact.txt"); !ok || len(got) != MaxFileBytes {
		t.Errorf("ReadIndexable(exact.txt) len=%d ok=%v, want %d/true", len(got), ok, MaxFileBytes)
	}
	for _, bad := range []string{"over.txt", "bin.dat", "sub", "link.txt", "missing.go"} {
		if got, ok := ReadIndexable(fsRoot, bad); ok || got != "" {
			t.Errorf("ReadIndexable(%s) = (len=%d, %v), want empty/false", bad, len(got), ok)
		}
	}
	if got, ok := readBoundedRootFile(dir, "ok.go"); !ok || string(got) != "package ok\n" {
		t.Errorf("readBoundedRootFile(ok.go) = (%q, %v), want (package ok\\n, true)", got, ok)
	}
	if got, ok := readBoundedRootFile(dir, "exact.txt"); !ok || len(got) != MaxFileBytes {
		t.Errorf("readBoundedRootFile(exact.txt) len=%d ok=%v, want %d/true", len(got), ok, MaxFileBytes)
	}
	for _, bad := range []string{"over.txt", "sub", "link.txt", "missing.go"} {
		if got, ok := readBoundedRootFile(dir, bad); ok || got != nil {
			t.Errorf("readBoundedRootFile(%s) = (len=%d, %v), want nil/false", bad, len(got), ok)
		}
	}
}
