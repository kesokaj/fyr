package guard

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

func TestResolveTargetAndSymlinkSegmentPreClean(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	canonRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	canonOutside, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(scratch, "escape")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing", "sub"), filepath.Join(scratch, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loopB", filepath.Join(scratch, "loopA")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loopA", filepath.Join(scratch, "loopB")); err != nil {
		t.Fatal(err)
	}

	gotEscape := ResolveTargetWithAncestors(root, ".agents/scratch/escape/../evil.go")
	wantEscape := filepath.ToSlash(filepath.Join(canonOutside, "evil.go"))
	if gotEscape != wantEscape {
		t.Errorf("ResolveTargetWithAncestors(escape/../evil.go) = %q, want %q", gotEscape, wantEscape)
	}

	gotDangling := ResolveTargetWithAncestors(root, ".agents/scratch/dangling/../evil.go")
	wantDangling := filepath.ToSlash(filepath.Join(canonOutside, "missing", "evil.go"))
	if gotDangling != wantDangling {
		t.Errorf("ResolveTargetWithAncestors(dangling/../evil.go) = %q, want %q", gotDangling, wantDangling)
	}

	gotNormal := ResolveTargetWithAncestors(root, ".agents/scratch/newdir/../ok.txt")
	wantNormal := filepath.ToSlash(filepath.Join(canonRoot, ".agents", "scratch", "ok.txt"))
	if gotNormal != wantNormal {
		t.Errorf("ResolveTargetWithAncestors(newdir/../ok.txt) = %q, want %q", gotNormal, wantNormal)
	}

	absEscape := root + string(filepath.Separator) + filepath.FromSlash(".agents/scratch/escape/../ok.txt")
	if !HasSymlinkSegmentUnder(root, root, ".agents/scratch/escape/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(rel escape/../ok.txt) = false, want true")
	}
	if !HasSymlinkSegmentUnder(root, root, absEscape) {
		t.Errorf("HasSymlinkSegmentUnder(abs %q) = false, want true", absEscape)
	}
	if !HasSymlinkSegmentUnder(root, root, ".agents/scratch/dangling/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(dangling/../ok.txt) = false, want true")
	}
	if HasSymlinkSegmentUnder(root, root, ".agents/scratch/newdir/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(newdir/../ok.txt) = true, want false")
	}

	gotLoop := ResolveTargetWithAncestors(root, ".agents/scratch/loopA/../evil.go")
	if gotLoop == "" {
		t.Error("ResolveTargetWithAncestors(loopA/../evil.go) returned empty")
	}
	if !HasSymlinkSegmentUnder(root, root, ".agents/scratch/loopA/../ok.txt") {
		t.Error("HasSymlinkSegmentUnder(loopA/../ok.txt) = false, want true")
	}
}

func TestGrepGuardCommandParsingAndScrubFallbacks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		cmd       string
		wantOK    bool
		wantTool  string
		wantPat   string
		wantDir   string
		wantRec   bool
		wantDash  bool
		wantTargs []string
		wantGlobs []string
	}{
		{name: "rg_basic", cmd: "rg ReconcileProjectIndex", wantOK: true, wantTool: "rg", wantPat: "ReconcileProjectIndex"},
		{name: "rg_with_stderr_redir", cmd: "rg ReconcileProjectIndex 2>/dev/null", wantOK: true, wantTool: "rg", wantPat: "ReconcileProjectIndex"},
		{name: "rg_replace_not_recursive", cmd: "rg -r repl MySym", wantOK: true, wantTool: "rg", wantPat: "MySym"},
		{name: "rg_glob_separated", cmd: `rg -g "*.md" MySym .`, wantOK: true, wantTool: "rg", wantPat: "MySym", wantTargs: []string{"."}, wantGlobs: []string{"*.md"}},
		{name: "grep_recursive_cluster", cmd: `grep -rn "error msg" .`, wantOK: true, wantTool: "grep", wantPat: "error msg", wantRec: true, wantTargs: []string{"."}},
		{name: "git_grep_repo", cmd: "git grep ReconcileProjectIndex", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex"},
		{name: "git_nopager_grep", cmd: "git --no-pager grep -n ReconcileProjectIndex", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex"},
		{name: "git_C_grep", cmd: "git -C /tmp/myrepo grep ReconcileProjectIndex", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex", wantDir: "/tmp/myrepo"},
		{name: "git_grep_dashdash_file", cmd: "git grep ReconcileProjectIndex HEAD -- service.go", wantOK: true, wantTool: "git grep", wantPat: "ReconcileProjectIndex", wantDash: true, wantTargs: []string{"service.go"}},
		{name: "git_status_ignored", cmd: "git status", wantOK: false},
		{name: "piped_grep_ignored", cmd: "go test ./... | grep ReconcileProjectIndex", wantOK: false},
		{name: "piped_stderr_rg_ignored", cmd: "go test ./... |& rg ReconcileProjectIndex", wantOK: false},
		{name: "grep_pattern_file_ignored", cmd: "grep -f patterns.txt service.go", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reqs := extractBashGrepInvocations(tc.cmd)
			if !tc.wantOK {
				if len(reqs) != 0 {
					t.Fatalf("extractBashGrepInvocations(%q) = %+v, want empty", tc.cmd, reqs)
				}
				return
			}
			if len(reqs) != 1 {
				t.Fatalf("extractBashGrepInvocations(%q) len = %d (%+v), want 1", tc.cmd, len(reqs), reqs)
			}
			got := reqs[0]
			if got.tool != tc.wantTool || got.pattern != tc.wantPat || got.workDir != tc.wantDir || got.recursive != tc.wantRec || got.dashDash != tc.wantDash {
				t.Errorf("got %+v, want tool=%q pat=%q dir=%q rec=%v dash=%v", got, tc.wantTool, tc.wantPat, tc.wantDir, tc.wantRec, tc.wantDash)
			}
			if !slices.Equal(got.targets, tc.wantTargs) || !slices.Equal(got.globs, tc.wantGlobs) {
				t.Errorf("targets=%v globs=%v, want targets=%v globs=%v", got.targets, got.globs, tc.wantTargs, tc.wantGlobs)
			}
		})
	}

	// Nil-fallback scrubbing MUST still redact synthetic secrets and strip ANSI/control bytes.
	synthVal := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("A1b2", 9)
	scrubbed := grepGuardScrubSingle(NudgeDeps{}, "func Load\x1b[31m() // "+synthVal+"\x00\u202e")
	if strings.Contains(scrubbed, synthVal) || !strings.Contains(scrubbed, "[redacted by fyr]") {
		t.Fatalf("nil-fallback Redact failed: %q", scrubbed)
	}
	cleanCtrl := grepGuardScrubSingle(NudgeDeps{}, "func Load\x1b[31m() \x00\u202e// ok")
	if strings.ContainsAny(cleanCtrl, "\x1b\x00\x7f\u202e") || !strings.Contains(cleanCtrl, "func Load") {
		t.Fatalf("nil-fallback Printable failed: %q", cleanCtrl)
	}

	// PEM block collapse inside chunk lines must emit redacted placeholder without leaking interior lines.
	pemBody := strings.Join([]string{
		"func Key() {",
		strings.Join([]string{"---", "--BEG", "IN RSA ", "PRI", "VATE K", "EY---", "--"}, ""),
		"MIIEowIBAAKCAQEA0123456789SYNTHETICLINE",
		strings.Join([]string{"---", "--E", "ND RSA ", "PRI", "VATE K", "EY---", "--"}, ""),
		"}",
	}, "\n")
	var outLines []string
	grepGuardExtractScrubbedLines(NudgeDeps{}, 1, pemBody, 1, 5, &outLines)
	joined := strings.Join(outLines, "\n")
	if strings.Contains(joined, "SYNTHETICLINE") || !strings.Contains(joined, "[redacted by fyr]") {
		t.Fatalf("PEM chunk redaction leaked or missed marker: %q", joined)
	}
}

func TestGrepGuardFixedStringFlagParsing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		cmd       string
		wantFixed bool
		wantPat   string
	}{
		{"grep_short_F", `grep -F "literal" .`, true, "literal"},
		{"grep_combined_rnF", `grep -rnF "literal" .`, true, "literal"},
		{"grep_combined_Frn", `grep -Frn "literal" .`, true, "literal"},
		{"grep_combined_Fe", `grep -Fe "literal" -r .`, true, "literal"},
		{"grep_long_fixed", `grep --fixed-strings -r "literal" .`, true, "literal"},
		{"git_grep_short_F", `git grep -F "literal"`, true, "literal"},
		{"git_grep_combined_nF", `git grep -nF "literal"`, true, "literal"},
		{"git_grep_long_fixed", `git grep --fixed-strings "literal"`, true, "literal"},
		{"grep_dashdash_F_pattern", `grep -r -- -F .`, false, "-F"},
		{"grep_dashdash_long_pattern", `grep -r -- --fixed-strings .`, false, "--fixed-strings"},
		{"grep_e_F_pattern", `grep -r -e -F .`, false, "-F"},
		{"grep_eF_attached_pattern", `grep -r -eF .`, false, "F"},
		{"grep_neF_attached_not_fixed", `grep -r -neF .`, false, "F"},
		{"grep_mid_cluster_Fe", `grep -r -FeReconcileProjectIndex .`, true, "ReconcileProjectIndex"},
		{"grep_mid_cluster_ne", `grep -r -neReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"grep_F_overridden_by_E", `grep -rF -E "literal" .`, false, "literal"},
		{"grep_valflag_label_F", `grep -r --label -F "pat" .`, false, "pat"},
		{"grep_valflag_binary_files_F", `grep -r --binary-files -F "pat" .`, false, "pat"},
		{"grep_valflag_d_F", `grep -r -d -F "pat" .`, false, "pat"},
		{"grep_valflag_directories_F", `grep -r --directories -F "pat" .`, false, "pat"},
		{"grep_valflag_D_F", `grep -r -D -F "pat" .`, false, "pat"},
		{"grep_valflag_devices_F", `grep -r --devices -F "pat" .`, false, "pat"},
		{"grep_valflag_exclude_from_F", `grep -r --exclude-from -F "pat" .`, false, "pat"},
		{"grep_cluster_d_recurse_attached", `grep -drecurse ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"grep_cluster_rd_read_attached", `grep -rdread ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"grep_cluster_dF_attached_not_fixed", `grep -r -dF ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"grep_cluster_rd_F_trailing", `grep -rd -F pat .`, false, "pat"},
		{"grep_cluster_rm_count_trailing", `grep -rm 1 ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"grep_cluster_rnA_trailing", `grep -rnA 3 ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_g_sample_attached", `rg -g*sample* ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_g_file_attached", `rg -g*file* ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_ref_attached", `rg -ref ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_ig_trailing", `rg -ig '*.go' ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_nt_trailing", `rg -nt go ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_ntpdf_attached", `rg -ntpdf ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_d_maxdepth_trailing", `rg -d 3 ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_nd_maxdepth_trailing", `rg -nd 3 ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"rg_cluster_nd3_maxdepth_attached", `rg -nd3 ReconcileProjectIndex .`, false, "ReconcileProjectIndex"},
		{"git_grep_cluster_nC_trailing", `git grep -nC 2 ReconcileProjectIndex`, false, "ReconcileProjectIndex"},
		{"git_grep_cluster_nm_trailing", `git grep -nm 1 ReconcileProjectIndex`, false, "ReconcileProjectIndex"},
		{"git_grep_dashdash_F_pattern", `git grep -- -F`, false, "-F"},
		{"git_grep_e_F_pattern", `git grep -e -F`, false, "-F"},
		{"git_grep_ne_F_pattern", `git grep -ne -F`, false, "-F"},
		{"git_grep_Fe_dash_pattern", `git grep -Fe -bar`, true, "-bar"},
		{"git_grep_eF_attached_pattern", `git grep -eF`, false, "F"},
		{"git_grep_mid_cluster_Fe", `git grep -FeReconcileProjectIndex`, true, "ReconcileProjectIndex"},
		{"git_grep_mid_cluster_ne", `git grep -neReconcileProjectIndex`, false, "ReconcileProjectIndex"},
		{"git_grep_nef_attached_pattern", `git grep -nef`, false, "f"},
		{"git_grep_F_overridden_no_fixed", `git grep -F --no-fixed-strings "literal"`, false, "literal"},
		{"git_grep_O_pager_F_not_fixed", `git grep -OFoo "literal"`, false, "literal"},
		{"git_grep_nOFoo_pager_not_fixed", `git grep -nOFoo "literal"`, false, "literal"},
		{"git_grep_nOf_pager_no_abort", `git grep -nOf "literal"`, false, "literal"},
		{"rg_F_not_exempt", `rg -F "literal"`, false, "literal"},
		{"rg_long_not_exempt", `rg --fixed-strings "literal"`, false, "literal"},
		{"fgrep_not_exempt", `fgrep -r "literal" .`, false, "literal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reqs := extractBashGrepInvocations(tc.cmd)
			if len(reqs) != 1 {
				t.Fatalf("extractBashGrepInvocations(%q) len = %d (%+v), want 1", tc.cmd, len(reqs), reqs)
			}
			got := reqs[0]
			if got.fixedString != tc.wantFixed || got.pattern != tc.wantPat {
				t.Errorf("extractBashGrepInvocations(%q) = {fixed:%v pat:%q}, want {fixed:%v pat:%q}", tc.cmd, got.fixedString, got.pattern, tc.wantFixed, tc.wantPat)
			}
		})
	}

	recCases := []struct {
		name    string
		cmd     string
		wantPat string
		wantRec bool
	}{
		{"grep_nebar_optarg_r_not_recursive", `grep -nebar .`, "bar", false},
		{"grep_rnebar_r_before_e_recursive", `grep -rnebar .`, "bar", true},
		{"grep_drecurse_sets_recursive", `grep -drecurse ReconcileProjectIndex .`, "ReconcileProjectIndex", true},
		{"grep_d_recurse_sets_recursive", `grep -d recurse ReconcileProjectIndex .`, "ReconcileProjectIndex", true},
		{"grep_directories_eq_recurse", `grep --directories=recurse ReconcileProjectIndex .`, "ReconcileProjectIndex", true},
		{"grep_directories_recurse", `grep --directories recurse ReconcileProjectIndex .`, "ReconcileProjectIndex", true},
	}
	for _, tc := range recCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reqs := extractBashGrepInvocations(tc.cmd)
			if len(reqs) != 1 {
				t.Fatalf("extractBashGrepInvocations(%q) len = %d (%+v), want 1", tc.cmd, len(reqs), reqs)
			}
			got := reqs[0]
			if got.fixedString || got.pattern != tc.wantPat || got.recursive != tc.wantRec {
				t.Errorf("extractBashGrepInvocations(%q) = {fixed:%v pat:%q rec:%v}, want {fixed:false pat:%q rec:%v}", tc.cmd, got.fixedString, got.pattern, got.recursive, tc.wantPat, tc.wantRec)
			}
		})
	}

	abortCases := []struct {
		name string
		cmd  string
	}{
		{"git_grep_nfe_aborts", `git grep -nfe foo`},
		{"git_grep_nf_attached_aborts", `git grep -nfpatterns.txt foo`},
		{"grep_nf_attached_aborts", `grep -r -nfpatterns.txt foo .`},
		{"grep_f_attached_aborts", `grep -r -fpatterns.txt foo .`},
	}
	for _, tc := range abortCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if reqs := extractBashGrepInvocations(tc.cmd); len(reqs) != 0 {
				t.Fatalf("extractBashGrepInvocations(%q) = %+v, want empty (abort on -f)", tc.cmd, reqs)
			}
		})
	}
}

func TestGrepGuardNilWriteDecisionAndDotDotPaths(t *testing.T) {
	t.Parallel()

	t.Run("nil_write_decision_returns_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		in := NudgeInput{Dir: dir, ToolName: "grep_search", ToolArgs: map[string]any{"Query": "MySymbol"}}
		var buf bytes.Buffer
		if err := HandlePreToolGrepNudgeCtx(context.Background(), in, nil, "", NudgeDeps{}, &buf); err == nil {
			t.Fatal("HandlePreToolGrepNudgeCtx(nil WriteDecision) = nil, want explicit error")
		}
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := HandlePreToolGrepNudgeCtx(cctx, in, nil, "", NudgeDeps{}, &buf); err == nil {
			t.Fatal("HandlePreToolGrepNudgeCtx(canceled ctx, nil WriteDecision) = nil, want explicit error")
		}
		disabled := NudgeDeps{HooksDisabled: func(_, _ string) bool { return true }}
		if err := HandlePreToolGrepNudgeCtx(context.Background(), in, nil, "", disabled, &buf); err == nil {
			t.Fatal("HandlePreToolGrepNudgeCtx(HooksDisabled, nil WriteDecision) = nil, want explicit error")
		}
	})

	t.Run("dotdot_relative_traversal_not_misclassified_noncode", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		outside := t.TempDir()
		sub := filepath.Join(root, "pkg")
		scratch := filepath.Join(root, ".agents", "scratch")
		for _, d := range []string{sub, scratch, filepath.Join(root, "internal"), filepath.Join(root, "src"), filepath.Join(root, "logs")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		cases := []struct {
			name string
			root string
			dir  string
			path string
			want bool
		}{
			{"scratch_dotdot_to_code", root, root, ".agents/scratch/../../internal/foo.go", false},
			{"dot_scratch_dotdot_to_code", root, root, "./.agents/scratch/../../internal/foo.go", false},
			{"logs_dotdot_to_code", root, root, "logs/../src/foo.go", false},
			{"sub_logs_dotdot_to_code", root, root, "pkg/logs/../src/foo.go", false},
			{"cwd_sub_logs_dotdot_to_code", root, sub, "logs/../src/foo.go", false},
			{"cwd_scratch_dotdot_to_code", root, scratch, "../../internal/foo.go", false},
			{"scratch_dotdot_glob_code", root, root, ".agents/scratch/../../internal/*.go", false},
			{"empty_root_scratch_dotdot_code", "", "", ".agents/scratch/../../internal/foo.go", false},
			{"empty_root_sub_logs_dotdot_code", "", "", "pkg/logs/../src/foo.go", false},
			{"bare_code_glob_from_scratch_cwd", root, scratch, "*.go", false},
			{"direct_scratch_noncode", root, root, ".agents/scratch/out.go", true},
			{"dotdot_into_scratch_noncode", root, root, "pkg/../.agents/scratch/out.go", true},
			{"scratch_sub_dotdot_stays_scratch", root, root, ".agents/scratch/sub/../out.go", true},
			{"cwd_scratch_rel_file_noncode", root, scratch, "out.go", true},
			{"nested_logs_noncode", root, root, "pkg/logs/server.go", true},
			{"root_logs_noncode", root, root, "logs/server.go", true},
			{"cwd_sub_logs_noncode", root, sub, "logs/server.go", true},
			{"doc_ext_noncode", root, root, "README.md", true},
			{"bare_doc_glob_noncode", root, root, "*.md", true},
			{"abs_outside_root_noncode", root, root, filepath.Join(outside, "foo.go"), true},
			{"rel_escapes_root_noncode", root, root, "../outside/foo.go", true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := isNonCodePathTarget(tc.root, tc.dir, tc.path, grepGuardNonCodeExts); got != tc.want {
					t.Errorf("isNonCodePathTarget(%q, %q, %q) = %v, want %v", tc.root, tc.dir, tc.path, got, tc.want)
				}
			})
		}
		if isNonCodeSearchScope(root, root, []string{".agents/scratch/../../internal/foo.go"}) {
			t.Error("isNonCodeSearchScope(.agents/scratch/../../internal/foo.go) = true, want false")
		}
		if isNonCodeSearchScope(root, root, []string{"logs/../src/foo.go"}) {
			t.Error("isNonCodeSearchScope(logs/../src/foo.go) = true, want false")
		}
		if err := os.WriteFile(ProjectDB(root), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
		gotRoot := grepGuardResolveActiveRoot(
			NudgeInput{Dir: scratch},
			root,
			NudgeDeps{},
			grepGuardRequest{globs: []string{"sub/*.go"}},
		)
		if gotRoot != root {
			t.Errorf("grepGuardResolveActiveRoot(dir=.agents/scratch, globs=[sub/*.go]) = %q, want %q", gotRoot, root)
		}
	})
}

func TestGuardFilesNoAddedSecretPatterns(t *testing.T) {
	t.Parallel()
	// Must-fail positive control: confirm redact.Redact catches a runtime-built credential needle.
	sample := strings.Join([]string{"tok", "en=examplevalue"}, "")
	if redact.Redact(sample) == sample {
		t.Fatal("redact.Redact self-check failed to flag literal credential assignment")
	}
	for _, rel := range []string{"guard_test.go", "guard_grep_test.go", "hook_pretool_nudge.go"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matched secret pattern", rel, i+1)
			}
		}
	}
}
