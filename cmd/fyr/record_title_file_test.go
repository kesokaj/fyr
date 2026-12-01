package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// add --title-file reads the title from a file, one trailing newline
// dropped (ADR-501); with --title too it is a usage error; a missing file,
// one over the cap, or a title of two lines is refused and stores nothing.
func TestRecordAddTitleFile(t *testing.T) {
	recordRepo(t)
	home := t.TempDir()
	dir := t.TempDir()
	file := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	title := "Handoff — 2026-11-03 — a worker's $(title) `with` 'quotes'"
	good := file("good.title", title+"\n")
	id, err := recordCmd(t, "the body\n", "record", "add", "handoff", "--id", "HANDOFF-2026-11-03-0900-w", "--title-file", good, "--home", home)
	if err != nil || strings.TrimSpace(id) != "HANDOFF-2026-11-03-0900-w" {
		t.Fatalf("add --title-file: %v %q", err, id)
	}
	if out, err := recordCmd(t, "", "record", "get", "HANDOFF-2026-11-03-0900-w", "--home", home); err != nil || !strings.Contains(out, "  "+title+"\n") || !strings.Contains(out, "the body") {
		t.Errorf("get: %v %q", err, out)
	}
	if out, err := recordCmd(t, "b\n", "record", "add", "change", "--title", "t", "--title-file", good, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "not both") {
		t.Errorf("both: exit %d %q", exitOf(err), out)
	}
	for name, p := range map[string]string{
		"missing":   filepath.Join(dir, "none.title"),
		"over cap":  file("big.title", strings.Repeat("a", maxTitleFile+1)),
		"two lines": file("two.title", "one\ntwo\n"),
		"empty":     file("empty.title", "\n"),
		"dir":       dir,
	} {
		if out, err := recordCmd(t, "b\n", "record", "add", "change", "--title-file", p, "--home", home); err == nil {
			t.Errorf("%s: stored %q", name, out)
		}
	}
	symTitle := filepath.Join(dir, "sym.title")
	if err := os.Symlink(good, symTitle); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "b\n", "record", "add", "change", "--title-file", symTitle, "--home", home); err == nil {
		t.Errorf("symlink --title-file succeeded unexpectedly: %q", out)
	}
	if out, _ := recordCmd(t, "", "record", "list", "--kind", "change", "--home", home); strings.TrimSpace(out) != "" {
		t.Errorf("a refused add stored a record: %q", out)
	}
	if out, err := recordCmd(t, "", "record", "edit", "HANDOFF-2026-11-03-0900-w", "--title-file", good, "--home", home); exitOf(err) != 2 {
		t.Errorf("edit takes no --title-file: exit %d %q", exitOf(err), out)
	}
}

// --title-file usage and refusal errors must name "--title-file" and never
// leak "--body-file", while --body-file errors stay unchanged.
func TestRecordAddTitleFileRefusalMessages(t *testing.T) {
	recordRepo(t)
	t.Setenv("HOME", t.TempDir())
	home := t.TempDir()
	dir := t.TempDir()

	good := filepath.Join(dir, "good.txt")
	if err := os.WriteFile(good, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(dir, "sym.txt")
	if err := os.Symlink(good, sym); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")

	titleCases := []struct {
		name     string
		path     string
		wantExit int
		wantSub  string
	}{
		{name: "empty path", path: "", wantExit: 2, wantSub: "--title-file needs a path"},
		{name: "missing file", path: missing, wantExit: 1, wantSub: "--title-file " + missing},
		{name: "directory", path: dir, wantExit: 1, wantSub: "--title-file " + dir + " is not a regular file"},
		{name: "symlink", path: sym, wantExit: 1, wantSub: "--title-file " + sym + " is a symlink"},
	}
	for _, tc := range titleCases {
		t.Run("title-file/"+tc.name, func(t *testing.T) {
			out, err := recordCmd(t, "body\n", "record", "add", "change", "--title-file", tc.path, "--home", home)
			if exitOf(err) != tc.wantExit {
				t.Errorf("exit = %d, want %d (err=%v, out=%q)", exitOf(err), tc.wantExit, err, out)
			}
			if !strings.Contains(out, tc.wantSub) {
				t.Errorf("out = %q, want substring %q", out, tc.wantSub)
			}
			if strings.Contains(out, "--body-file") {
				t.Errorf("out = %q, must not mention --body-file", out)
			}
		})
	}

	bodyCases := []struct {
		name     string
		path     string
		wantExit int
		wantSub  string
	}{
		{name: "empty path", path: "", wantExit: 2, wantSub: "--body-file needs a path"},
		{name: "missing file", path: missing, wantExit: 1, wantSub: "--body-file " + missing},
		{name: "directory", path: dir, wantExit: 1, wantSub: "--body-file " + dir + " is not a regular file"},
		{name: "symlink", path: sym, wantExit: 1, wantSub: "--body-file " + sym + " is a symlink"},
	}
	for _, tc := range bodyCases {
		t.Run("body-file/"+tc.name, func(t *testing.T) {
			out, err := recordCmd(t, "", "record", "add", "change", "--title", "t", "--body-file", tc.path, "--home", home)
			if exitOf(err) != tc.wantExit {
				t.Errorf("exit = %d, want %d (err=%v, out=%q)", exitOf(err), tc.wantExit, err, out)
			}
			if !strings.Contains(out, tc.wantSub) {
				t.Errorf("out = %q, want substring %q", out, tc.wantSub)
			}
			if strings.Contains(out, "--title-file") {
				t.Errorf("out = %q, must not mention --title-file", out)
			}
		})
	}

	if out, _ := recordCmd(t, "", "record", "list", "--kind", "change", "--home", home); strings.TrimSpace(out) != "" {
		t.Errorf("refused adds stored a record: %q", out)
	}
}
