package brain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScratchFileIO(t *testing.T) {
	t.Parallel()
	proj := repo(t)

	// OpenBodyFile: empty, missing, directory, symlink, and valid regular file.
	if _, err := OpenBodyFile(""); !IsUsage(err) {
		t.Fatalf("OpenBodyFile empty: got %v, want usage error", err)
	}
	if _, err := OpenBodyFile(filepath.Join(proj, "missing.md")); err == nil {
		t.Fatal("OpenBodyFile missing: got nil, want error")
	}
	if _, err := OpenBodyFile(proj); err == nil {
		t.Fatal("OpenBodyFile dir: got nil, want error")
	}
	bodyPath := filepath.Join(proj, "body.md")
	if err := os.WriteFile(bodyPath, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(proj, "link.md")
	if err := os.Symlink(bodyPath, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBodyFile(linkPath); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("OpenBodyFile symlink: got %v", err)
	}
	f, err := OpenBodyFile(bodyPath)
	if err != nil {
		t.Fatalf("OpenBodyFile regular: %v", err)
	}
	f.Close()

	// StdinPiped: idle pipe vs written pipe vs regular file.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()
	if StdinPiped(pr) {
		t.Fatal("StdinPiped on idle pipe returned true, want false")
	}
	if _, err := pw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if !StdinPiped(pr) {
		t.Fatal("StdinPiped on non-empty pipe returned false, want true")
	}
	if err := RefusePipedBodyFile(); err == nil {
		t.Fatal("RefusePipedBodyFile returned nil")
	}

	// CheckScratchOut and WriteScratch: path validation, symlink, hardlink, and write.
	if _, _, err := CheckScratchOut(proj, ""); !IsUsage(err) {
		t.Fatalf("CheckScratchOut empty: got %v, want usage error", err)
	}
	for _, bad := range []string{"outside.md", ".agents/scratch/../escape.md", ".agents/scratch/"} {
		if _, _, err := CheckScratchOut(proj, bad); err == nil {
			t.Errorf("CheckScratchOut(%q): got nil, want error", bad)
		}
	}
	relOut := filepath.Join(".agents", "scratch", "sub", "out.md")
	if err := WriteScratch(proj, relOut, "# Plan\n- [ ] step"); err != nil {
		t.Fatalf("WriteScratch: %v", err)
	}
	absOut := filepath.Join(proj, relOut)
	got, err := os.ReadFile(absOut)
	if err != nil || string(got) != "# Plan\n- [ ] step\n" {
		t.Fatalf("ReadFile(%s) = %q, %v", absOut, got, err)
	}
	hardOut := filepath.Join(proj, ".agents", "scratch", "hard.md")
	if err := os.Link(bodyPath, hardOut); err != nil {
		t.Fatal(err)
	}
	if err := WriteScratch(proj, ".agents/scratch/hard.md", "overwrite"); err == nil || !strings.Contains(err.Error(), "hardlink") {
		t.Fatalf("WriteScratch hardlink: got %v, want hardlink refusal", err)
	}
}

func TestOpenInputFileLabels(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	reg := filepath.Join(dir, "input.txt")
	if err := os.WriteFile(reg, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(dir, "sym.txt")
	if err := os.Symlink(reg, sym); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")

	t.Run("custom flagName labels errors without leaking --body-file", func(t *testing.T) {
		cases := []struct {
			name      string
			path      string
			wantUsage bool
			wantExact string
			wantPref  string
		}{
			{name: "empty", path: "", wantUsage: true, wantExact: "--title-file needs a path"},
			{name: "missing", path: missing, wantPref: "--title-file " + missing + ": "},
			{name: "dir", path: dir, wantExact: "--title-file " + dir + " is not a regular file"},
			{name: "symlink", path: sym, wantExact: "--title-file " + sym + " is a symlink"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f, err := OpenInputFile("--title-file", tc.path)
				if f != nil {
					f.Close()
				}
				if err == nil {
					t.Fatalf("OpenInputFile(--title-file, %q) = nil, want error", tc.path)
				}
				if tc.wantUsage && !IsUsage(err) {
					t.Errorf("want usage error, got %T (%v)", err, err)
				}
				if !tc.wantUsage && !IsRefusal(err) {
					t.Errorf("want refusal error, got %T (%v)", err, err)
				}
				msg := err.Error()
				if tc.wantExact != "" && msg != tc.wantExact {
					t.Errorf("err = %q, want %q", msg, tc.wantExact)
				}
				if tc.wantPref != "" && !strings.HasPrefix(msg, tc.wantPref) {
					t.Errorf("err = %q, want prefix %q", msg, tc.wantPref)
				}
				if strings.Contains(msg, "--body-file") {
					t.Errorf("err = %q, must not mention --body-file", msg)
				}
			})
		}

		f, err := OpenInputFile("--title-file", reg)
		if err != nil {
			t.Fatalf("OpenInputFile(--title-file, regular): %v", err)
		}
		f.Close()
	})

	t.Run("empty flagName defaults to --body-file and matches OpenBodyFile", func(t *testing.T) {
		for _, p := range []string{"", missing, dir, sym} {
			_, errBody := OpenBodyFile(p)
			_, errDefault := OpenInputFile("", p)
			_, errExplicit := OpenInputFile("--body-file", p)
			if errBody == nil || errDefault == nil || errExplicit == nil {
				t.Fatalf("path %q: expected all errors non-nil: body=%v default=%v explicit=%v", p, errBody, errDefault, errExplicit)
			}
			if errBody.Error() != errDefault.Error() || errBody.Error() != errExplicit.Error() {
				t.Errorf("path %q: mismatch body=%q default=%q explicit=%q", p, errBody.Error(), errDefault.Error(), errExplicit.Error())
			}
			if !strings.HasPrefix(errBody.Error(), "--body-file") {
				t.Errorf("path %q: body err = %q, want --body-file prefix", p, errBody.Error())
			}
			if IsUsage(errBody) != IsUsage(errDefault) || IsRefusal(errBody) != IsRefusal(errDefault) {
				t.Errorf("path %q: error kind mismatch between OpenBodyFile and OpenInputFile", p)
			}
		}

		f, err := OpenInputFile("", reg)
		if err != nil {
			t.Fatalf("OpenInputFile('', regular): %v", err)
		}
		f.Close()
	})
}
