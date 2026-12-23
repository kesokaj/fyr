package fyr_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

var (
	forbiddenHomePrefixes = []string{
		"/home/" + "kesokaj",
		"/Users/" + "kesokaj",
	}
	shippedTextDirs = []string{
		"skills/",
		"commands/",
		"context/",
		"rules/",
		"agents/",
		"workflows/",
		"docs/",
		"features/",
	}
)

func scanPublicHygiene(relPath string, data []byte) []string {
	if bytes.IndexByte(data[:min(len(data), 4096)], 0) >= 0 {
		return nil
	}
	text := string(data)
	var hits []string
	for _, needle := range forbiddenHomePrefixes {
		if strings.Contains(text, needle) {
			hits = append(hits, relPath+": contains hardcoded operator home path "+needle)
		}
	}
	for _, dir := range shippedTextDirs {
		if strings.HasPrefix(relPath, dir) && strings.Contains(strings.ToLower(text), "@gmail."+"com") {
			hits = append(hits, relPath+": contains personal gmail address in shipped docs/harness")
		}
	}
	return hits
}

func TestPublicRepoHygiene(t *testing.T) {
	t.Parallel()

	// Must-fail self-check: confirm the scanner catches both forbidden patterns.
	if got := scanPublicHygiene("internal/example_test.go", []byte(`path="/home/`+`kesokaj/src"`)); len(got) != 1 {
		t.Fatalf("must-fail home-path check failed: got %v, want 1 hit", got)
	}
	if got := scanPublicHygiene("skills/demo/SKILL.md", []byte("contact user@gmail."+"com")); len(got) != 1 {
		t.Fatalf("must-fail gmail check failed: got %v, want 1 hit", got)
	}
	if got := scanPublicHygiene("workflows/demo.py", []byte("# owner: user@gmail."+"com")); len(got) != 1 {
		t.Fatalf("must-fail workflows gmail check failed: got %v, want 1 hit", got)
	}
	if got := scanPublicHygiene("internal/example_test.go", []byte(`path="/home/alice/src"`)); len(got) != 0 {
		t.Fatalf("must-pass clean check failed: got %v, want 0 hits", got)
	}

	out, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files -z: %v", err)
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		info, err := os.Lstat(rel)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			t.Errorf("lstat %s: %v", rel, err)
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Errorf("read %s: %v", rel, err)
			continue
		}
		for _, hit := range scanPublicHygiene(rel, data) {
			t.Error(hit)
		}
	}
}
