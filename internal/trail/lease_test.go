package trail

import (
	"slices"
	"strings"
	"testing"
)

func TestLeaseParseNormalizeAndMatch(t *testing.T) {
	t.Parallel()
	brief := strings.Join([]string{
		"# Brief", "", "## Files:", "", "- `pkg/**/*.go`, internal/trail/", "",
		"* ./other.go", "", "## Notes", "- ignored.go", "", "## Lease: extra.go",
		"- more.go", "", "Paragraph ends section.", "- also_ignored.go",
	}, "\n")
	got, err := ParseLease(brief)
	if err != nil || !slices.Equal(got, []string{"pkg/**/*.go", "internal/trail/", "other.go", "extra.go", "more.go"}) {
		t.Fatalf("ParseLease(brief) = %v, err=%v", got, err)
	}
	gotPlain, err := ParseLease("# comment\n\npkg/*.go\n- docs/*.md\n")
	if err != nil || !slices.Equal(gotPlain, []string{"pkg/*.go", "docs/*.md"}) {
		t.Fatalf("ParseLease(plain) = %v, err=%v", gotPlain, err)
	}

	for _, bad := range []string{
		"/etc/passwd", "../outside.go", "pkg/../outside.go", ".agents/trail.jsonl",
		"./.agents/trail.jsonl", ".agents/./trail.jsonl", ".agents//trail.jsonl",
		".agents/trail.*", ".agents/*", ".agents/**",
		".AGENTS/trail.jsonl", ".Agents/TRAIL.JSONL", ".AGENTS/", ".AGENTS/*", ".Agents/**", ".AGENTS/trail.*",
		".agents", ".agents/", ".agents/./", ".", "./", "**", "**/*.jsonl",
	} {
		if _, err := NormalizeLeasePattern(bad); err == nil {
			t.Errorf("NormalizeLeasePattern(%q) succeeded, want error", bad)
		}
		if _, err := ParseLease("Files: " + bad); err == nil {
			t.Errorf("ParseLease(%q) succeeded, want error", bad)
		}
	}
	for _, tc := range []struct{ in, want string }{
		{"  `./internal/trail/` ", "internal/trail/"},
		{"./internal/./trail/", "internal/trail/"},
		{`"docs/**"`, "docs/**"},
		{"*.go", "*.go"},
		{".agents/rules/**", ".agents/rules/**"},
		{".agents/eval/**", ".agents/eval/**"},
		{"   ", ""},
	} {
		if g, err := NormalizeLeasePattern(tc.in); err != nil || g != tc.want {
			t.Errorf("NormalizeLeasePattern(%q) = (%q, %v), want %q", tc.in, g, err, tc.want)
		}
	}

	for _, tc := range []struct {
		pat, path string
		want      bool
	}{
		{"internal/trail/", "internal/trail/lease.go", true},
		{"internal/trail/", "./internal/trail/lease.go", true},
		{"internal/trail/", "../internal/trail/lease.go", false},
		{"internal/trail/", "internal/trail/sub/x.go", true},
		{"internal/trail/", "internal/trail", true},
		{"internal/trail/", "internal/trail_other/lease.go", false},
		{"internal/trail/*.go", "internal/trail/lease.go", true},
		{"internal/trail/*.go", "internal/trail/sub/lease.go", false},
		{"pkg/**/*.go", "pkg/a.go", true},
		{"pkg/**/*.go", "pkg/x/y/b.go", true},
		{"pkg/**/*.go", "pkg/a.txt", false},
		{"pkg/**/*.go", "other/pkg/a.go", false},
		{"**/*.go", "pkg/a.go", true},
		{"**/*.go", "../outside.go", false},
		{"**/*.go", "../../outside.go", false},
		{"**/*.go", "pkg/../../outside.go", false},
		{"**/*.go", "/outside.go", false},
		{"**/*.go", ".", false},
		{"**/*.go", "", false},
		{"*.md", "README.md", true},
		{"*.md", "docs/README.md", false},
	} {
		if g := MatchLeasePattern(tc.pat, tc.path); g != tc.want {
			t.Errorf("MatchLeasePattern(%q, %q) = %v, want %v", tc.pat, tc.path, g, tc.want)
		}
	}
	patterns := []string{"internal/trail/", "internal/gate/*.go"}
	if !MatchesAnyLease(patterns, "./internal/trail/lease.go") || !MatchesAnyLease(patterns, "internal/gate/lease.go") || MatchesAnyLease(patterns, "internal/hooks/hook.go") {
		t.Fatal("MatchesAnyLease mismatch")
	}
	for _, badRel := range []string{"../outside.go", "../../outside.go", ".", "./", "/outside.go", ""} {
		if MatchesAnyLease([]string{"**/*.go"}, badRel) {
			t.Errorf("MatchesAnyLease([**/*.go], %q) = true, want false", badRel)
		}
	}

	for _, tc := range []struct {
		name string
		in   string
		want []string
	}{
		{"backtick_fence_ignored", "pkg/*.go\n```text\nFiles: ../outside.go\n```\n", []string{"pkg/*.go"}},
		{"tilde_fence_ignored", "~~~sh\nFiles: ../outside.go\n~~~\npkg/*.go\n", []string{"pkg/*.go"}},
		{"capsule_boundary_stops", "Files: pkg/*.go\n\n[FYR_WORKER_CAPSULE]\nFiles: ../outside.go\n", []string{"pkg/*.go"}},
		{"begin_data_boundary_stops", "Files: pkg/*.go\n\n=====0123456789abcdef01===== BEGIN DATA SLICE =====\nFiles: ../outside.go\n", []string{"pkg/*.go"}},
	} {
		gotFence, err := ParseLease(tc.in)
		if err != nil || !slices.Equal(gotFence, tc.want) {
			t.Errorf("%s: ParseLease = (%v, %v), want (%v, nil)", tc.name, gotFence, err, tc.want)
		}
	}
}

func TestLeaseMatchDoubleStarLinearTime(t *testing.T) {
	t.Parallel()
	// Collapsed consecutive ** still matches 0 or more segments.
	if !MatchLeasePattern("a/**/**/**/x.go", "a/x.go") || !MatchLeasePattern("a/**/**/**/x.go", "a/b/c/x.go") {
		t.Fatal("collapsed ** pattern failed positive match")
	}
	// Pathological backtracking inputs must finish immediately via DP instead of exponential recursion.
	deepPath := strings.Repeat("d/", 40) + "miss.go"
	for _, pat := range []string{
		strings.Repeat("**/", 84) + "z.go",
		strings.Repeat("**/*/", 15) + "z.go",
	} {
		if MatchLeasePattern(pat, deepPath) {
			t.Fatalf("MatchLeasePattern(%q, deepPath) = true, want false", pat)
		}
	}
}
