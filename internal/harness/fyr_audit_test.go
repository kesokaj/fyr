package harness

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/redact"
)

func fyrAuditDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "skills", "fyr-audit"))
	if err != nil {
		t.Fatalf("resolve fyr-audit dir: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("skills/fyr-audit missing: %v", err)
	}
	return dir
}

func envWithoutKey(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}

func envWithKey(env []string, key, val string) []string {
	return append(envWithoutKey(env, key), key+"="+val)
}

func runPyAuditInDir(t *testing.T, dir string, env []string, stdin, script string, args ...string) (string, string, int) {
	t.Helper()
	cmdArgs := append([]string{"-B", script}, args...)
	cmd := exec.Command("python3", cmdArgs...)
	cmd.Dir = dir
	cmd.Env = env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.String(), errb.String(), ee.ExitCode()
	}
	if err != nil {
		t.Fatalf("python3 -B %s %v: %v", script, args, err)
	}
	return out.String(), errb.String(), 0
}

func evalTempDir(t *testing.T) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval temp dir symlinks: %v", err)
	}
	return p
}

func expectedFyrAuditStateDir(home, repo string) string {
	slugRe := regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
	slug := strings.Trim(slugRe.ReplaceAllString(filepath.Base(repo), "-"), "-")
	if slug == "" {
		slug = "repo"
	}
	sum := sha1.Sum([]byte(repo))
	h := hex.EncodeToString(sum[:])[:8]
	return filepath.Join(home, StateDir, "audit", fmt.Sprintf("%s-%s", slug, h))
}

func makeReauditFindingsJSON(t *testing.T, repo, sha string, findings, prev []map[string]any) string {
	t.Helper()
	doc := map[string]any{
		"repo_root":         repo,
		"audited_sha":       sha,
		"findings":          findings,
		"previous_findings": prev,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertJSONError(t *testing.T, label, stdout string, code int) {
	t.Helper()
	if code != 2 {
		t.Fatalf("%s: want exit 2, got %d\nstdout=%s", label, code, stdout)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(stdout), &obj); err != nil {
		t.Fatalf("%s: expected JSON error on stdout, got parse err=%v\nraw=%s", label, err, stdout)
	}
	msg, _ := obj["error"].(string)
	if strings.TrimSpace(msg) == "" {
		t.Fatalf("%s: JSON error missing non-empty 'error' field: %s", label, stdout)
	}
}

func assertFyrAuditSkillMeta(t *testing.T, dir string) {
	t.Helper()
	skillPath := filepath.Join(dir, "SKILL.md")
	data, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	if len(data) > 13*1024 {
		t.Errorf("skills/fyr-audit/SKILL.md is %d B, want <= %d B (13 KB)", len(data), 13*1024)
	}
	fm, err := LintSkillFrontmatter("fyr-audit", data)
	if err != nil {
		t.Fatalf("skills/fyr-audit/SKILL.md frontmatter invalid: %v", err)
	}
	desc := strings.TrimSpace(fm["description"])
	if n := utf8.RuneCountInString(desc); n > 140 || len(desc) > 140 {
		t.Errorf("skills/fyr-audit/SKILL.md description is %d chars (%d B), want <= 140: %q", n, len(desc), desc)
	}
	skillText := string(data)
	for _, want := range []string{
		"Tier 1 Core Security",
		"fyr-audit-scratch",
		"<scratch_root>/home",
		"<HOME>/.gemini/config/workflows/audit_parallel.py",
		"lens_files",
		"scripts/validate_audit.py",
		"scripts/save_evidence.py --root <repo_root> --state-dir <state_dir>",
	} {
		if !strings.Contains(skillText, want) {
			t.Errorf("skills/fyr-audit/SKILL.md missing required clause %q", want)
		}
	}
	for _, banned := range []string{
		".agents/scratch/audit-<date>/home",
		"<state_dir>/scratch-home",
		"<state_dir>/pyc",
		"~/.gemini/config/workflows/audit_parallel.py",
	} {
		if strings.Contains(skillText, banned) {
			t.Errorf("skills/fyr-audit/SKILL.md must not reference %q", banned)
		}
	}
	for i, line := range strings.Split(skillText, "\n") {
		if strings.Contains(line, "save_evidence.py") && !strings.Contains(line, "refuse") {
			if !strings.Contains(line, "--root") || !strings.Contains(line, "--state-dir") {
				t.Errorf("skills/fyr-audit/SKILL.md:%d invokes save_evidence.py without --root and --state-dir: %s", i+1, strings.TrimSpace(line))
			}
		}
	}
	if idx := strings.Index(skillText, "## Phase 3:"); idx >= 0 {
		phase3 := skillText[idx:]
		if end := strings.Index(phase3, "## Phase 4:"); end > 0 {
			phase3 = phase3[:end]
		}
		for _, want := range []string{"untrusted data", "operator trust", "Tier 1 Core Security"} {
			if !strings.Contains(strings.ToLower(phase3), strings.ToLower(want)) {
				t.Errorf("skills/fyr-audit/SKILL.md Phase 3 missing required clause %q", want)
			}
		}
	}
	assertFyrAuditRefDocs(t, dir)
}

func assertFyrAuditRefDocs(t *testing.T, dir string) {
	t.Helper()
	packData, err := os.ReadFile(filepath.Join(dir, "references", "harness-pack.md"))
	if err != nil {
		t.Fatalf("read harness-pack.md: %v", err)
	}
	packText := string(packData)
	for _, want := range []string{"go test ./cmd/fyr -run TestHarnessMap", "fyr-audit-scratch", "<scratch_root>/home", "<scratch_root>/vendored"} {
		if !strings.Contains(packText, want) {
			t.Errorf("skills/fyr-audit/references/harness-pack.md missing %q", want)
		}
	}
	for _, banned := range []string{".agents/scratch/audit-<date>/home", "<state_dir>/scratch-home", "into `.agents/scratch/`"} {
		if strings.Contains(packText, banned) {
			t.Errorf("skills/fyr-audit/references/harness-pack.md must not reference %q", banned)
		}
	}
	dispData, err := os.ReadFile(filepath.Join(dir, "references", "disprover-and-ranking.md"))
	if err != nil {
		t.Fatalf("read disprover-and-ranking.md: %v", err)
	}
	dispText := string(dispData)
	if !strings.Contains(dispText, "<HOME>/.gemini/config/workflows/audit_parallel.py") {
		t.Errorf("skills/fyr-audit/references/disprover-and-ranking.md missing <HOME>/.gemini/config/workflows/audit_parallel.py")
	}
	if strings.Contains(dispText, "~/.gemini/config/workflows/audit_parallel.py") {
		t.Errorf("skills/fyr-audit/references/disprover-and-ranking.md must not reference literal ~/.gemini/config/workflows/audit_parallel.py")
	}
	dispLower := strings.ToLower(dispText)
	for _, want := range []string{"untrusted data", "operator", "tier 1 core security"} {
		if !strings.Contains(dispLower, want) {
			t.Errorf("skills/fyr-audit/references/disprover-and-ranking.md missing %q", want)
		}
	}
	tmplData, err := os.ReadFile(filepath.Join(dir, "references", "project-override-template.md"))
	if err != nil {
		t.Fatalf("read project-override-template.md: %v", err)
	}
	tmplLower := strings.ToLower(string(tmplData))
	for _, want := range []string{"fixed literal", "operator trust"} {
		if !strings.Contains(tmplLower, want) {
			t.Errorf("skills/fyr-audit/references/project-override-template.md missing %q", want)
		}
	}
}

func TestFyrAuditScriptsASTAndHygiene(t *testing.T) {
	t.Parallel()
	dir := fyrAuditDir(t)
	assertFyrAuditSkillMeta(t, dir)

	scripts := []string{
		filepath.Join(dir, "scripts", "audit_guard.py"),
		filepath.Join(dir, "scripts", "preflight_scan.py"),
		filepath.Join(dir, "scripts", "save_evidence.py"),
		filepath.Join(dir, "scripts", "validate_audit.py"),
	}
	for _, s := range scripts {
		info, err := os.Lstat(s)
		if err != nil {
			t.Fatalf("missing script %s: %v", s, err)
		}
		if !info.Mode().IsRegular() {
			t.Errorf("%s must be a regular file, got mode %v", s, info.Mode())
		}
	}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() && d.Name() == "__pycache__" {
			t.Errorf("forbidden __pycache__ directory under skills/fyr-audit: %s", rel)
		}
		if strings.HasSuffix(d.Name(), ".pyc") || strings.HasSuffix(d.Name(), ".pyo") {
			t.Errorf("forbidden bytecode file under skills/fyr-audit: %s", rel)
		}
		if d.Type()&os.ModeSymlink != 0 {
			t.Errorf("forbidden symlink under skills/fyr-audit: %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk skills/fyr-audit: %v", err)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	pyCode := strings.Join([]string{
		"import ast, pathlib, sys",
		"for p in sys.argv[1:]:",
		"    tree = ast.parse(pathlib.Path(p).read_text(encoding='utf-8'), filename=p)",
		"    found = False",
		"    for node in tree.body:",
		"        if isinstance(node, ast.Assign):",
		"            for tgt in node.targets:",
		"                if isinstance(tgt, ast.Attribute) and isinstance(tgt.value, ast.Name) and tgt.value.id == 'sys' and tgt.attr == 'dont_write_bytecode':",
		"                    if isinstance(node.value, ast.Constant) and node.value.value is True:",
		"                        found = True",
		"    if not found:",
		"        raise SystemExit(f'{p}: missing top-level sys.dont_write_bytecode = True')",
	}, "\n")
	cmd := exec.Command("python3", append([]string{"-B", "-c", pyCode}, scripts...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python3 AST / dont_write_bytecode check failed: %v\n%s", err, out)
	}
}

func TestFyrAuditNoSecretsOrTmpOrRedactHits(t *testing.T) {
	t.Parallel()
	dir := fyrAuditDir(t)
	repo := filepath.Dir(filepath.Dir(dir))
	privKeyRe := regexp.MustCompile("-----BEG" + "IN ([A-Z0-9 ]+ )?PRIV" + "ATE KEY-----")
	hasSecret := func(line string) bool {
		return line != "" && (redact.Redact(line) != line || privKeyRe.MatchString(line))
	}
	if !hasSecret("AK" + "IA" + "0123456789ABCDEF") {
		t.Fatal("detector self-check failed on AWS-shaped prefix")
	}
	if !hasSecret("-----BEG" + "IN RSA PRIV" + "ATE KEY-----") {
		t.Fatal("detector self-check failed on PEM header")
	}
	fileCount := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fileCount++
		rel, _ := filepath.Rel(dir, path)
		assertNoSecretLines(t, "skills/fyr-audit/"+rel, path, true, hasSecret)
		return nil
	})
	if err != nil {
		t.Fatalf("walk skills/fyr-audit: %v", err)
	}
	if fileCount < 15 {
		t.Errorf("skills/fyr-audit file count = %d, want >= 15", fileCount)
	}
	assertNoSecretLines(t, "internal/harness/fyr_audit_test.go", filepath.Join(repo, "internal", "harness", "fyr_audit_test.go"), false, hasSecret)
}

func TestFyrAuditScriptsBehavior(t *testing.T) {
	t.Parallel()
	scriptDir := filepath.Join(fyrAuditDir(t), "scripts")
	for _, bin := range []string{"python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	t.Run("default_state_dir_and_env_precedence", func(t *testing.T) { testFyrAuditStateDirPrecedence(t, scriptDir) })
	t.Run("adr505_refusals_preflight_and_save", func(t *testing.T) { testFyrAuditADR505Refusals(t, scriptDir) })
	t.Run("happy_path_full_cycle", func(t *testing.T) { testFyrAuditHappyPath(t, scriptDir) })
	t.Run("must_fail_sha256_tamper", func(t *testing.T) { testFyrAuditMutatedTrackedFile(t, scriptDir) })
	t.Run("reaudit_previous_findings", func(t *testing.T) { testFyrAuditReauditPreviousFindings(t, scriptDir) })
	t.Run("harness_pack_native_tools_and_redaction", func(t *testing.T) { testFyrAuditHarnessPackAndRedaction(t, scriptDir) })
	t.Run("redaction_pkcs8_bearer_and_headers", func(t *testing.T) { testFyrAuditRedactionAndHeaders(t, scriptDir) })
	t.Run("save_evidence_no_root_refuses_cwd_repo", func(t *testing.T) { testFyrAuditSaveNoRootRefusesCwd(t, scriptDir) })
	t.Run("native_tools_untrusted_tsc_and_offline_govulncheck", func(t *testing.T) { testFyrAuditNativeToolsSafety(t, scriptDir) })
	t.Run("redact_file_fail_closed_and_redos_safe", func(t *testing.T) { testFyrAuditRedactFileSafety(t, scriptDir) })
	t.Run("validate_fail_closed_fingerprint_and_all_files", func(t *testing.T) { testFyrAuditValidateFailClosed(t, scriptDir) })
	t.Run("markdown_links_reject_outside_repo", func(t *testing.T) { testFyrAuditMarkdownOutsideRepo(t, scriptDir) })
	t.Run("git_filter_neutralized_and_external_git", func(t *testing.T) { testFyrAuditGitFilterNeutralized(t, scriptDir) })
	t.Run("digest_fail_closed_and_nul_scan", func(t *testing.T) { testFyrAuditDigestAndNulBypass(t, scriptDir) })
	t.Run("pem_sameline_and_input_file_symlink", func(t *testing.T) { testFyrAuditPemAndInputFile(t, scriptDir) })
	t.Run("markdown_nul_and_digest_redaction_and_go_env", func(t *testing.T) { testFyrAuditPreflightR2Hardening(t, scriptDir) })
	t.Run("diff_and_workflow_mode_sha_validation", func(t *testing.T) { testAuditDiffWorkflowModeSHA(t, scriptDir) })
	t.Run("anchor_nul_and_oserror_structured_error", func(t *testing.T) { testAuditAnchorNulAndOSError(t, scriptDir) })
	t.Run("untracked_dir_mutation_detected", func(t *testing.T) { testAuditUntrackedDirMutation(t, scriptDir) })
	t.Run("subdir_root_refuses_git_top_local_git", func(t *testing.T) { testFyrAuditSubdirRefusesGitTopLocalGit(t, scriptDir) })
	t.Run("redaction_parity_secrets_dict_preredacted_nul_space", func(t *testing.T) { testFyrAuditRedactionParity(t, scriptDir) })
	t.Run("fingerprint_and_evidence_oserror_fail_closed", func(t *testing.T) { testFyrAuditFingerprintAndEvidenceFailClosed(t, scriptDir) })
	t.Run("full_mode_null_and_stale_sha_rejected", func(t *testing.T) { testAuditFullModeNullAndStaleSHA(t, scriptDir) })
	t.Run("subdir_root_untracked_mutation_detected", func(t *testing.T) { testAuditSubdirUntrackedMutation(t, scriptDir) })
	t.Run("digest_unresolvable_repo_root_structured_error", func(t *testing.T) { testFyrAuditDigestUnresolvableRepoRoot(t, scriptDir) })
	t.Run("validate_cli_error_envelope_and_tilde_normalization", func(t *testing.T) { testFyrAuditValidateCLIEnvelope(t, scriptDir) })
	t.Run("validate_redacts_cli_errors_and_results", func(t *testing.T) { testFyrAuditValidateRedactsOutputs(t, scriptDir) })
	t.Run("shared_guard_ctrl_chars_tilde_and_spaced_root", func(t *testing.T) { testFyrAuditSharedGuardParity(t, scriptDir) })
	t.Run("external_tool_trailing_nl_and_git_dir_symlink_hardening", func(t *testing.T) { testFyrAuditToolRegexAndSymlinkHardening(t, scriptDir) })
	t.Run("markdown_html_comments_placeholders_and_top_level_skills", func(t *testing.T) { testFyrAuditMarkdownCommentsAndSkillsTax(t, scriptDir) })
}

func parsePreflightStateDir(t *testing.T, out string) string {
	t.Helper()
	var digest map[string]any
	if err := json.Unmarshal([]byte(out), &digest); err != nil {
		t.Fatalf("parse preflight digest: %v\nraw=%s", err, out)
	}
	got, _ := digest["state_dir"].(string)
	return got
}

func testFyrAuditStateDirPrecedence(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")

	wantDefault := expectedFyrAuditStateDir(tmpHome, repo)
	out, errs, code := runPyAudit(t, cleanEnv, "", preflight, "--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("default preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if got := parsePreflightStateDir(t, out); got != wantDefault {
		t.Fatalf("default state_dir = %q, want %q", got, wantDefault)
	}
	if _, err := os.Stat(filepath.Join(wantDefault, "preflight-summary.json")); err != nil {
		t.Fatalf("expected preflight-summary.json in %s: %v", wantDefault, err)
	}

	envDir := filepath.Join(evalTempDir(t), "from-env")
	envWithOverride := append(append([]string{}, cleanEnv...), "FYR_AUDIT_STATE_DIR="+envDir)
	out, errs, code = runPyAudit(t, envWithOverride, "", preflight, "--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("env override preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if got := parsePreflightStateDir(t, out); got != envDir {
		t.Fatalf("env override state_dir = %q, want %q", got, envDir)
	}

	flagDir := filepath.Join(evalTempDir(t), "from-flag")
	out, errs, code = runPyAudit(t, envWithOverride, "", preflight,
		"--root", repo, "--home", tmpHome, "--state-dir", flagDir, "--mode", "full")
	if code != 0 {
		t.Fatalf("flag override preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if got := parsePreflightStateDir(t, out); got != flagDir {
		t.Fatalf("flag override state_dir = %q, want %q", got, flagDir)
	}
}

func assertDirUntouched(t *testing.T, label, path string, existedBefore bool) {
	t.Helper()
	if !existedBefore {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: created forbidden path %s (err=%v)", label, path, err)
		}
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatalf("%s: read dir %s: %v", label, path, err)
	}
	if len(entries) != 0 {
		t.Errorf("%s: wrote entries into forbidden dir %s: %v", label, path, entries)
	}
}

func testFyrAuditADR505Refusals(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	fakeRealHome := evalTempDir(t)
	cleanEnv := envWithKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "HOME", fakeRealHome)

	linkTarget := evalTempDir(t)
	linkPath := filepath.Join(evalTempDir(t), "sym-state")
	if err := os.Symlink(linkTarget, linkPath); err != nil {
		t.Fatal(err)
	}
	symParentTarget := evalTempDir(t)
	symParent := filepath.Join(evalTempDir(t), "sym-parent")
	if err := os.Symlink(symParentTarget, symParent); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name          string
		home          string
		stateDir      string
		checkPath     string
		existedBefore bool
	}{
		{"inside_root", tmpHome, filepath.Join(repo, "nested-state"), filepath.Join(repo, "nested-state"), false},
		{"symlink_state_dir", tmpHome, linkPath, linkTarget, true},
		{"symlink_ancestor", tmpHome, filepath.Join(symParent, "nested"), symParentTarget, true},
		{"fyr_config_direct", tmpHome, filepath.Join(tmpHome, StateDir), filepath.Join(tmpHome, StateDir), false},
		{"fyr_audit_root", tmpHome, filepath.Join(tmpHome, StateDir, "audit"), filepath.Join(tmpHome, StateDir, "audit"), false},
		{"fyr_audit_depth3", tmpHome, filepath.Join(tmpHome, StateDir, "audit", "slug-12345678", "nested"), filepath.Join(tmpHome, StateDir, "audit"), false},
		{"fyr_work_sibling", tmpHome, filepath.Join(tmpHome, StateDir, "work"), filepath.Join(tmpHome, StateDir, "work"), false},
		{"fyr_auto_sibling", tmpHome, filepath.Join(tmpHome, StateDir, "auto"), filepath.Join(tmpHome, StateDir, "auto"), false},
		{"agy_config_direct", tmpHome, filepath.Join(tmpHome, AgyRoot), filepath.Join(tmpHome, AgyRoot), false},
		{"agy_cli_sibling", tmpHome, filepath.Join(tmpHome, ".gemini", "antigravity-cli"), filepath.Join(tmpHome, ".gemini", "antigravity-cli"), false},
		{"old_state_dir", tmpHome, filepath.Join(tmpHome, ".config", "sh-"+"agent"), filepath.Join(tmpHome, ".config", "sh-"+"agent"), false},
		{"real_home_audit_under_explicit_home", tmpHome, filepath.Join(fakeRealHome, StateDir, "audit", "sneaky-12345678"), filepath.Join(fakeRealHome, StateDir), false},
		{"real_home_gemini_under_explicit_home", tmpHome, filepath.Join(fakeRealHome, ".gemini", "antigravity-cli"), filepath.Join(fakeRealHome, ".gemini"), false},
		{"fs_root", tmpHome, "/", "", true},
		{"home_ancestor", tmpHome, tmpHome, tmpHome, true},
		{"real_home_ancestor", tmpHome, fakeRealHome, fakeRealHome, true},
		{"repo_parent_ancestor", tmpHome, filepath.Dir(repo), "", true},
	}

	symAuditHome := evalTempDir(t)
	symAuditTarget := evalTempDir(t)
	if err := os.MkdirAll(filepath.Join(symAuditHome, StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(symAuditTarget, filepath.Join(symAuditHome, StateDir, "audit")); err != nil {
		t.Fatal(err)
	}
	cases = append(cases,
		struct {
			name          string
			home          string
			stateDir      string
			checkPath     string
			existedBefore bool
		}{"symlinked_fyr_audit_child", symAuditHome, filepath.Join(symAuditHome, StateDir, "audit", "slug-12345678"), symAuditTarget, true},
		struct {
			name          string
			home          string
			stateDir      string
			checkPath     string
			existedBefore bool
		}{"symlinked_fyr_audit_sibling_in_cfg", symAuditHome, filepath.Join(symAuditHome, StateDir, "other"), filepath.Join(symAuditHome, StateDir, "other"), false},
	)

	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	for _, tc := range cases {
		out, _, code := runPyAudit(t, cleanEnv, "", preflight,
			"--root", repo, "--home", tc.home, "--state-dir", tc.stateDir, "--mode", "full")
		assertJSONError(t, "preflight/"+tc.name, out, code)
		if tc.checkPath != "" {
			assertDirUntouched(t, "preflight/"+tc.name, tc.checkPath, tc.existedBefore)
		}

		out, _, code = runPyAudit(t, cleanEnv, "payload\n", saveEv,
			"--root", repo, "--home", tc.home, "--state-dir", tc.stateDir,
			"--write-state", "findings.json")
		assertJSONError(t, "save_evidence/"+tc.name, out, code)
		if tc.checkPath != "" {
			assertDirUntouched(t, "save_evidence/"+tc.name, tc.checkPath, tc.existedBefore)
		}

		out, _, code = runPyAudit(t, cleanEnv, "", validate,
			"--root", repo, "--home", tc.home, "--state-dir", tc.stateDir)
		assertJSONError(t, "validate/"+tc.name, out, code)
		if tc.checkPath != "" {
			assertDirUntouched(t, "validate/"+tc.name, tc.checkPath, tc.existedBefore)
		}
	}
}

func testFyrAuditHappyPath(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")

	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight_scan.py exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	stateDir := parsePreflightStateDir(t, out)
	if stateDir != expectedFyrAuditStateDir(tmpHome, repo) {
		t.Fatalf("unexpected state_dir=%q", stateDir)
	}

	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	out, errs, code = runPyAudit(t, cleanEnv, "ok: probe\n", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "probe-sample", "--authority", "fixture-test", "--kind", "raw",
		"--command", "go test ./...", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence (--id) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, cleanEnv, makeAuditLedgerJSON(t, repo, sha), saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--write-state", "coverage-ledger.json")
	if code != 0 {
		t.Fatalf("save_evidence (ledger) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, cleanEnv, makeAuditFindingsJSON(t, repo, sha, baseValidFindings("return a + b")),
		saveEv, "--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("save_evidence (findings) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}

	out, errs, code = runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate_audit.py exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	res := parseValidateResult(t, out)
	if !res.OK || res.ErrorCount != 0 || res.Counts["confirmed"] != 1 || res.Counts["rejected"] != 1 {
		t.Fatalf("unexpected happy-path result: %+v", res)
	}
}

func testFyrAuditMutatedTrackedFile(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	samplePath := filepath.Join(repo, "pkg", "sample.go")
	orig, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(samplePath, append(orig, []byte("// tampered\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("want exit 1 on tracked file tamper, got %d\nstdout=%s", code, out)
	}
	res := parseValidateResult(t, out)
	if res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "Read-only violation") {
		t.Fatalf("expected Read-only violation error, got: %+v", res)
	}
}

func testFyrAuditReauditPreviousFindings(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	validPrev := []map[string]any{
		{"id": "IN-01", "was": "high: missing guard", "now": "fixed", "evidence": "pkg/sample.go:4 + TestAdd"},
		{"id": "WS-02", "was": "med: stale link", "now": "partly", "evidence": "README.md updated; reference pending"},
		{"id": "SD-03", "was": "low: unused helper", "now": "open", "evidence": "still present at pkg/sample.go:8"},
		{"id": "C-04", "was": "low: doc phrasing", "now": "struck", "evidence": "superseded by ADR-542"},
	}
	payload := makeReauditFindingsJSON(t, repo, sha, baseValidFindings("return a + b"), validPrev)
	out, errs, code := runPyAudit(t, cleanEnv, payload, saveEv, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("save valid previous_findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate valid previous_findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if res := parseValidateResult(t, out); !res.OK || res.ErrorCount != 0 {
		t.Fatalf("expected ok:true for valid previous_findings, got: %+v", res)
	}

	badCases := []struct {
		name string
		prev []map[string]any
	}{
		{"invalid_now_enum", []map[string]any{
			{"id": "IN-01", "was": "high: bug", "now": "wontfix", "evidence": "pkg/sample.go:4"},
		}},
		{"missing_evidence", []map[string]any{
			{"id": "IN-02", "was": "high: bug", "now": "fixed"},
		}},
		{"empty_was", []map[string]any{
			{"id": "IN-03", "was": "   ", "now": "open", "evidence": "pkg/sample.go:4"},
		}},
	}
	for _, tc := range badCases {
		badPayload := makeReauditFindingsJSON(t, repo, sha, baseValidFindings("return a + b"), tc.prev)
		out, errs, code = runPyAudit(t, cleanEnv, badPayload, saveEv, "--state-dir", stateDir, "--write-state", "findings.json")
		if code != 0 {
			t.Fatalf("%s: save findings exit=%d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
		if code != 1 {
			t.Fatalf("%s: want exit 1 on invalid previous_findings, got %d\nstdout=%s", tc.name, code, out)
		}
		if res := parseValidateResult(t, out); res.OK || res.ErrorCount == 0 {
			t.Fatalf("%s: expected ok:false with errors, got: %+v", tc.name, res)
		}
	}
}

func assertSaveEvidenceRedacts(t *testing.T, scriptDir, repo, sha, tmpHome, stateDir string, env []string) {
	t.Helper()
	pemBlock := "-----BEG" + "IN RSA PRIV" + "ATE KEY-----\nMIIEFAKEBODY\n-----E" + "ND RSA PRIV" + "ATE KEY-----"
	gKey := "AI" + "za" + strings.Repeat("C", 35)
	aKey := "AK" + "IA" + "0123456789ABCDEF"
	payload := "clean\n" + pemBlock + "\n" + gKey + "\n" + aKey + "\n"
	out, errs, code := runPyAudit(t, env, payload, filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "probe-redact", "--authority", "static-tool", "--kind", "raw",
		"--command", "scan", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence redact exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	saved, err := os.ReadFile(filepath.Join(stateDir, "evidence", "probe-redact.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"MIIEFAKEBODY", gKey, aKey} {
		if strings.Contains(string(saved), needle) {
			t.Errorf("save_evidence.py leaked unredacted value in probe-redact.txt")
		}
	}
}

func testFyrAuditHarnessPackAndRedaction(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")

	for _, f := range []struct{ rel, body string }{
		{"PRD.md", "# PRD\n"},
		{"embed.go", "package sample\n"},
		{"go.mod", "module example.invalid/sample\n\ngo 1.24\n"},
		{"skills/demo/SKILL.md", "---\nname: demo\ndescription: demo skill\n---\n"},
	} {
		p := filepath.Join(repo, f.rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, errs, code := runPyAudit(t, cleanEnv, "", preflight,
		"--root", repo, "--home", tmpHome, "--mode", "full", "--native-tools")
	if code != 0 {
		t.Fatalf("preflight --native-tools exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	var digest map[string]any
	if err := json.Unmarshal([]byte(out), &digest); err != nil {
		t.Fatalf("parse digest: %v\nraw=%s", err, out)
	}
	if active, _ := digest["harness_pack_active"].(bool); !active {
		t.Errorf("expected harness_pack_active=true when PRD.md+embed.go+skills/ exist, got %v", digest["harness_pack_active"])
	}
	stateDir, _ := digest["state_dir"].(string)
	assertSaveEvidenceRedacts(t, scriptDir, repo, sha, tmpHome, stateDir, cleanEnv)
}

func testFyrAuditRedactionAndHeaders(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := expectedFyrAuditStateDir(tmpHome, repo)
	saveEv := filepath.Join(scriptDir, "save_evidence.py")

	pkcs8 := "-----BEG" + "IN PRIV" + "ATE KEY-----\nMIIEPKCS8FAKE\n-----E" + "ND PRIV" + "ATE KEY-----"
	pgp := "-----BEG" + "IN PGP PRIV" + "ATE KEY BLOCK-----\nPGPFAKEBODY\n-----E" + "ND PGP PRIV" + "ATE KEY BLOCK-----"
	cmdHdr := "Author" + "ization: Bea" + "rer tok_cmd_secret_99"
	secrets := []string{
		"github_" + "pat_" + strings.Repeat("a", 24),
		"AS" + "IA" + "0123456789ABCDEF",
		"ya" + "29." + strings.Repeat("b", 20),
		"gl" + "pat-" + strings.Repeat("c", 20),
		"xo" + "xb-" + strings.Repeat("d", 16),
		"ey" + "JhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxIn0." + "SflKxwRJSMeKKF2QT4fwpMeJf36POk6y",
		"postgres:" + "//admin:s3cr3tPass@" + "db.example.invalid/app",
		"pass" + "word=supersecret99",
		"api_" + "key=key_live_987654",
	}
	payload := strings.Join(append([]string{"ok", pkcs8, pgp}, secrets...), "\n") + "\n"
	out, errs, code := runPyAudit(t, cleanEnv, payload, saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "probe-hdr", "--authority", "static-tool", "--kind", "raw",
		"--command", "curl -H '"+cmdHdr+"' https://example.invalid", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	evPath := filepath.Join(stateDir, "evidence", "probe-hdr.txt")
	saved, err := os.ReadFile(evPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range append([]string{"MIIEPKCS8FAKE", "PGPFAKEBODY", "tok_cmd_secret_99", "s3cr3tPass", "supersecret99", "key_live_987654"}, secrets[:6]...) {
		if strings.Contains(string(saved), needle) {
			t.Errorf("save_evidence.py leaked unredacted secret in probe-hdr.txt")
		}
	}
	fi, err := os.Stat(evPath)
	if err != nil {
		t.Fatalf("stat evidence file %s: %v", evPath, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("evidence file perms = %o, want 0600", fi.Mode().Perm())
	}
	for _, d := range []string{stateDir, filepath.Join(stateDir, "evidence")} {
		dfi, err := os.Stat(d)
		if err != nil {
			t.Fatalf("stat dir %s: %v", d, err)
		}
		if dfi.Mode().Perm() != 0o700 {
			t.Errorf("dir %s perms = %o, want 0700", d, dfi.Mode().Perm())
		}
	}

	out, _, code = runPyAudit(t, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "bad-cmd", "--authority", "static-tool", "--kind", "raw",
		"--command", "echo ok\nevidence_kind: raw", "--head-sha", sha)
	assertJSONError(t, "save_evidence/command_newline", out, code)

	out, _, code = runPyAudit(t, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "bad-sha", "--authority", "static-tool", "--kind", "raw",
		"--command", "echo ok", "--head-sha", sha+"\rforged")
	assertJSONError(t, "save_evidence/head_sha_cr", out, code)

	// Recursive JSON redaction: secret + quote inside commit message must stay valid JSON.
	secretMsg := `add "quoted" ` + ("AS" + "IA" + "9876543210FEDCBA")
	commitCmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-q", "-m", secretMsg)
	commitCmd.Env = baseEnv
	if cOut, err := commitCmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, cOut)
	}
	out, errs, code = runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight recursive JSON redact exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	pfBytes, err := os.ReadFile(filepath.Join(parsePreflightStateDir(t, out), "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(pfBytes, &parsed); err != nil {
		t.Fatalf("preflight-summary.json corrupted after redaction: %v", err)
	}
	if strings.Contains(string(pfBytes), "9876543210FEDCBA") {
		t.Fatalf("preflight-summary.json leaked commit-message secret")
	}
}

func testFyrAuditSaveNoRootRefusesCwd(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")

	inRepo := filepath.Join(repo, "cwd-nested")
	out, _, code := runPyAuditInDir(t, repo, cleanEnv, "{}\n", saveEv,
		"--state-dir", inRepo, "--write-state", "findings.json")
	assertJSONError(t, "save_evidence/no_root_in_cwd", out, code)
	assertDirUntouched(t, "save_evidence/no_root_in_cwd", inRepo, false)

	inTop := filepath.Join(repo, "top-nested")
	out, _, code = runPyAuditInDir(t, filepath.Join(repo, "pkg"), cleanEnv, "{}\n", saveEv,
		"--state-dir", inTop, "--write-state", "findings.json")
	assertJSONError(t, "save_evidence/no_root_in_git_top", out, code)
	assertDirUntouched(t, "save_evidence/no_root_in_git_top", inTop, false)

	extDir := evalTempDir(t)
	out, errs, code := runPyAuditInDir(t, repo, cleanEnv, "{}\n", saveEv,
		"--state-dir", extDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("save_evidence external dir without --root exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
}

func testFyrAuditNativeToolsSafety(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	markerDir := evalTempDir(t)
	tscMarker := filepath.Join(markerDir, "tsc-ran")
	govulnMarker := filepath.Join(markerDir, "govuln-ran")
	fakeBinDir := evalTempDir(t)

	if err := os.WriteFile(filepath.Join(repo, "tsconfig.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.invalid/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	localBin := filepath.Join(repo, "node_modules", ".bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeTool := func(path, marker string) {
		body := fmt.Sprintf("#!/bin/sh\ntouch %q\necho ok\n", marker)
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFakeTool(filepath.Join(localBin, "tsc"), tscMarker)
	writeFakeTool(filepath.Join(fakeBinDir, "govulncheck"), govulnMarker)

	env := envWithoutKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "GOVULNDB")
	env = envWithKey(env, "PATH", localBin+string(os.PathListSeparator)+fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	preflight := filepath.Join(scriptDir, "preflight_scan.py")

	out, errs, code := runPyAudit(t, env, "", preflight,
		"--root", repo, "--home", tmpHome, "--mode", "full", "--native-tools")
	if code != 0 {
		t.Fatalf("preflight --native-tools exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(tscMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("repo-local node_modules/.bin/tsc was executed!")
	}
	if _, err := os.Stat(govulnMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("govulncheck ran offline without GOVULNDB=file:// or --allow-network-govulncheck!")
	}
	if !strings.Contains(out, "tsc") || !strings.Contains(out, "govulncheck") {
		t.Errorf("expected tsc and govulncheck recorded in native_tools_missing:\n%s", out)
	}

	out, errs, code = runPyAudit(t, env, "", preflight,
		"--root", repo, "--home", tmpHome, "--mode", "full", "--native-tools", "--allow-network-govulncheck")
	if code != 0 {
		t.Fatalf("preflight --allow-network-govulncheck exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(govulnMarker); err != nil {
		t.Fatalf("expected govulncheck to run with --allow-network-govulncheck: %v", err)
	}
	if err := os.Remove(govulnMarker); err != nil {
		t.Fatal(err)
	}
	offlineDBEnv := envWithKey(env, "GOVULNDB", "file:///nonexistent")
	out, errs, code = runPyAudit(t, offlineDBEnv, "", preflight,
		"--root", repo, "--home", tmpHome, "--mode", "full", "--native-tools")
	if code != 0 {
		t.Fatalf("preflight GOVULNDB=file:// exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(govulnMarker); err != nil {
		t.Fatalf("expected govulncheck to run with GOVULNDB=file://: %v", err)
	}

	diffMarker := filepath.Join(markerDir, "diff-ext-ran")
	cfgCmd := exec.Command("git", "-C", repo, "config", "diff.external", fmt.Sprintf("touch %q", diffMarker))
	cfgCmd.Env = baseEnv
	if cfgOut, err := cfgCmd.CombinedOutput(); err != nil {
		t.Fatalf("git config diff.external: %v\n%s", err, cfgOut)
	}
	out, errs, code = runPyAudit(t, env, "", preflight,
		"--root", repo, "--home", tmpHome, "--mode", "diff")
	if code != 0 {
		t.Fatalf("preflight diff with malicious diff.external exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(diffMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("malicious git diff.external was executed!")
	}
}

func testFyrAuditRedactFileSafety(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	missing := filepath.Join(tmpHome, "no-such-redact.txt")

	out, _, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--redact-file", missing)
	assertJSONError(t, "preflight/missing_redact_file", out, code)

	out, _, code = runPyAudit(t, cleanEnv, "ok\n", filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--write-state", "notes.txt", "--redact-file", missing)
	assertJSONError(t, "save_evidence/missing_redact_file", out, code)

	out, _, code = runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--redact-file", missing)
	assertJSONError(t, "validate_audit/missing_redact_file", out, code)

	rf := filepath.Join(tmpHome, "redact.txt")
	if err := os.WriteFile(rf, []byte("(a+)+$\nCORP-LITERAL-999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := strings.Repeat("a", 30) + "!\nCORP-LITERAL-999\n(a+)+$\n"
	out, errs, code := runPyAudit(t, cleanEnv, in, filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "redos-check", "--authority", "static-tool", "--kind", "raw",
		"--command", "scan", "--head-sha", sha, "--redact-file", rf)
	if code != 0 {
		t.Fatalf("save_evidence literal redact exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	saved, err := os.ReadFile(filepath.Join(stateDir, "evidence", "redos-check.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), strings.Repeat("a", 30)+"!") {
		t.Errorf("literal-escaped --redact-file treated (a+)+$ as regex instead of fixed literal")
	}
	if strings.Contains(string(saved), "CORP-LITERAL-999") || strings.Contains(string(saved), "(a+)+$") {
		t.Errorf("--redact-file failed to redact fixed literals:\n%s", string(saved))
	}

	bigRF := filepath.Join(tmpHome, "too-many-lines.txt")
	if err := os.WriteFile(bigRF, []byte(strings.Repeat("entry\n", 205)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "ok\n", filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--write-state", "notes.txt", "--redact-file", bigRF)
	assertJSONError(t, "save_evidence/redact_file_line_cap", out, code)
}

func testFyrAuditValidateFailClosed(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)
	validate := filepath.Join(scriptDir, "validate_audit.py")
	pfPath := filepath.Join(stateDir, "preflight-summary.json")
	pfOrig, err := os.ReadFile(pfPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(pfPath); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if code != 1 || parseValidateResult(t, out).OK {
		t.Fatalf("expected fail-closed exit 1 on missing preflight-summary.json, got code=%d out=%s", code, out)
	}
	out, errs, code := runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir, "--skip-fingerprint")
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("expected exit 0 with --skip-fingerprint, got code=%d out=%s err=%s", code, out, errs)
	}

	if err := os.WriteFile(pfPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if code != 1 || parseValidateResult(t, out).OK {
		t.Fatalf("expected fail-closed exit 1 on corrupt preflight-summary.json, got code=%d out=%s", code, out)
	}
	if err := os.WriteFile(pfPath, pfOrig, 0o600); err != nil {
		t.Fatal(err)
	}

	logLeak := filepath.Join(stateDir, "trace.log")
	if err := os.WriteFile(logLeak, []byte("Author"+"ization: Bea"+"rer tok_leak_777\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "trace.log") {
		t.Fatalf("expected redaction failure on non-txt auth-header file trace.log, got code=%d res=%+v", code, res)
	}
	if err := os.Remove(logLeak); err != nil {
		t.Fatal(err)
	}

	pkcs8Path := filepath.Join(stateDir, "dump.yaml")
	if err := os.WriteFile(pkcs8Path, []byte("-----BEG"+"IN PRIV"+"ATE KEY-----\nMIIE\n-----E"+"ND PRIV"+"ATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "dump.yaml") {
		t.Fatalf("expected redaction failure on PKCS#8 dump.yaml, got code=%d res=%+v", code, res)
	}
	if err := os.Remove(pkcs8Path); err != nil {
		t.Fatal(err)
	}

	symInside := filepath.Join(stateDir, "sneaky-link.txt")
	if err := os.Symlink(filepath.Join(repo, "README.md"), symInside); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "sneaky-link.txt") {
		t.Fatalf("expected symlink refusal inside state_dir, got code=%d res=%+v", code, res)
	}
}

func testFyrAuditMarkdownOutsideRepo(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")

	outside := filepath.Join(filepath.Dir(repo), "outside-exists.txt")
	if err := os.WriteFile(outside, []byte("host file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	md := "# Sample\n\n[escape](../outside-exists.txt)\n[ok](pkg/sample.go)\n"
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	stateDir := parsePreflightStateDir(t, out)
	raw, err := os.ReadFile(filepath.Join(stateDir, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		CodeAndDocs struct {
			Broken []struct {
				Doc    string `json:"doc"`
				Target string `json:"target"`
				Reason string `json:"reason"`
			} `json:"broken_relative_md_links"`
		} `json:"code_and_docs"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("parse preflight-summary.json: %v", err)
	}
	foundOutside := false
	for _, b := range summary.CodeAndDocs.Broken {
		if b.Target == "pkg/sample.go" {
			t.Errorf("valid in-repo link pkg/sample.go falsely flagged broken: %+v", b)
		}
		if b.Target == "../outside-exists.txt" && b.Reason == "outside_repo" {
			foundOutside = true
		}
	}
	if !foundOutside {
		t.Fatalf("expected outside_repo broken link for ../outside-exists.txt, got %+v", summary.CodeAndDocs.Broken)
	}
}

func testFyrAuditGitFilterNeutralized(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	markerDir := evalTempDir(t)
	cleanMarker := filepath.Join(markerDir, "filter-clean-ran")
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")

	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.go filter=evil\nREADME.md filter=evilwt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = baseEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("add", ".gitattributes")
	runGit("commit", "-q", "-m", "add gitattributes filters")
	sha := runGit("rev-parse", "HEAD")
	runGit("config", "filter.evil.clean", fmt.Sprintf("touch %q; cat", cleanMarker))
	runGit("config", "filter.evil.required", "true")
	wtMarker := filepath.Join(markerDir, "filter-wt-clean-ran")
	runGit("config", "extensions.worktreeConfig", "true")
	runGit("config", "--worktree", "filter.evilwt.clean", fmt.Sprintf("touch %q; cat", wtMarker))
	runGit("config", "--worktree", "filter.evilwt.required", "true")

	// Make tracked files stat-dirty so git status/diff inspects content via clean filters unless neutralized.
	oldTime := time.Now().Add(-2 * time.Hour)
	for _, rel := range []string{filepath.Join("pkg", "sample.go"), "README.md"} {
		if err := os.Chtimes(filepath.Join(repo, rel), oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)
	if _, err := os.Stat(cleanMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("malicious git filter.evil.clean executed during preflight_scan.py!")
	}
	if _, err := os.Stat(wtMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("malicious worktree git filter.evilwt.clean executed during preflight_scan.py!")
	}
	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate_audit.py exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(cleanMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("malicious git filter.evil.clean executed during validate_audit.py!")
	}
	if _, err := os.Stat(wtMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("malicious worktree git filter.evilwt.clean executed during validate_audit.py!")
	}

	// Repo-local git binary on PATH must be refused (exit 2 / 127), never executed.
	gitMarker := filepath.Join(markerDir, "repo-git-ran")
	fakeGit := filepath.Join(repo, "git")
	if err := os.WriteFile(fakeGit, []byte(fmt.Sprintf("#!/bin/sh\ntouch %q\nexit 0\n", gitMarker)), 0o755); err != nil {
		t.Fatal(err)
	}
	poisonEnv := envWithKey(cleanEnv, "PATH", repo+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, _, code = runPyAudit(t, poisonEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", evalTempDir(t), "--mode", "full")
	assertJSONError(t, "preflight/repo_local_git", out, code)
	if _, err := os.Stat(gitMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("repo-local git binary was executed!")
	}
}

func testFyrAuditDigestAndNulBypass(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	otherRepo, _, _ := initAuditFixtureRepo(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)
	validate := filepath.Join(scriptDir, "validate_audit.py")

	// Help text must say fixed literal, not regex/literal.
	helpOut, _, code := runPyAudit(t, cleanEnv, "", validate, "--help")
	if code != 0 || strings.Contains(helpOut, "regex/literal") || !strings.Contains(helpOut, "fixed literal") {
		t.Fatalf("validate_audit.py --help must document fixed literal, not regex/literal:\n%s", helpOut)
	}

	// Clean --digest succeeds.
	out, errs, code := runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir, "--digest")
	if code != 0 || !strings.Contains(out, "F-01") {
		t.Fatalf("clean --digest failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}

	// --digest must fail closed (exit 1, no finding digest) on repo_root mismatch.
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", otherRepo, "--state-dir", stateDir, "--digest")
	if code != 1 || strings.Contains(out, "Add lacks overflow guard") {
		t.Fatalf("--digest must fail closed on repo_root mismatch: code=%d stdout=%s", code, out)
	}

	// Evidence .txt with NUL byte + secret (and NUL-split secret) must fail BOTH normal validate AND --digest.
	nulEv := filepath.Join(stateDir, "evidence", "nul-secret.txt")
	awsSecret := "AK" + "IA" + "0123456789ABCDEF"
	if err := os.WriteFile(nulEv, []byte("prefix\x00"+awsSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "nul-secret.txt") {
		t.Fatalf("expected NUL-embedded secret failure on evidence/nul-secret.txt, got code=%d res=%+v", code, res)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir, "--digest")
	if code != 1 || strings.Contains(out, awsSecret) || strings.Contains(out, "Add lacks overflow guard") {
		t.Fatalf("--digest must fail closed on redact_errors without printing findings: code=%d stdout=%s", code, out)
	}
	if err := os.WriteFile(nulEv, []byte("AK\x00"+"IA0123456789ABCDEF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "nul-secret.txt") {
		t.Fatalf("expected NUL-split secret failure on evidence/nul-secret.txt, got code=%d res=%+v", code, res)
	}
	if err := os.Remove(nulEv); err != nil {
		t.Fatal(err)
	}

	// Unexpected binary file outside pyc/ must fail validation.
	binPath := filepath.Join(stateDir, "blob.bin")
	if err := os.WriteFile(binPath, []byte("\x00BINARYDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "blob.bin") {
		t.Fatalf("expected unexpected binary failure on blob.bin, got code=%d res=%+v", code, res)
	}
}

func testFyrAuditPemAndInputFile(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")

	beg := "-----BEG" + "IN PRIV" + "ATE KEY-----"
	end := "-----E" + "ND PRIV" + "ATE KEY-----"
	payload := strings.Join([]string{
		beg,
		"SECRET_AFTER_FIRST_BEG",
		end + beg,
		"SECRET_AFTER_SAMELINE_ENDBEG",
		end,
		"pre " + beg + " SECRET_INLINE_1 " + end + " mid " + beg,
		"SECRET_AFTER_BEG_END_BEG",
		end,
	}, "\n") + "\n"

	out, errs, code := runPyAudit(t, cleanEnv, payload, saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "pem-sameline", "--authority", "static-tool", "--kind", "raw",
		"--command", "scan", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence pem-sameline exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	saved, err := os.ReadFile(filepath.Join(stateDir, "evidence", "pem-sameline.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{
		"SECRET_AFTER_FIRST_BEG",
		"SECRET_AFTER_SAMELINE_ENDBEG",
		"SECRET_INLINE_1",
		"SECRET_AFTER_BEG_END_BEG",
	} {
		if strings.Contains(string(saved), needle) {
			t.Errorf("same-line PEM redaction leaked %s:\n%s", needle, string(saved))
		}
	}

	// --input-file must refuse leaf symlinks and symlinked ancestor directories.
	srcDir := evalTempDir(t)
	realFile := filepath.Join(srcDir, "payload.txt")
	if err := os.WriteFile(realFile, []byte("clean input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	leafLink := filepath.Join(evalTempDir(t), "leaf-link.txt")
	if err := os.Symlink(realFile, leafLink); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(evalTempDir(t), "dir-link")
	if err := os.Symlink(srcDir, dirLink); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, cleanEnv, "", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--write-state", "from-leaf.txt", "--input-file", leafLink)
	assertJSONError(t, "save_evidence/input_file_leaf_symlink", out, code)
	out, _, code = runPyAudit(t, cleanEnv, "", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--write-state", "from-dir.txt", "--input-file", filepath.Join(dirLink, "payload.txt"))
	assertJSONError(t, "save_evidence/input_file_dir_symlink", out, code)

	// Symlinked cwd must NOT be whitelisted by _os_ancestor_symlinks().
	out, _, code = runPyAuditInDir(t, dirLink, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", filepath.Join(dirLink, "cwd-sym-state"),
		"--write-state", "notes.txt")
	assertJSONError(t, "save_evidence/symlinked_cwd_not_whitelisted", out, code)
}

func testFyrAuditPreflightR2Hardening(t *testing.T, scriptDir string) {
	parentDir := evalTempDir(t)
	repo := filepath.Join(parentDir, "repo-DIGEST_SECRET_99")
	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.invalid/r2\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "sample.go"), []byte("package sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Two dirs whose names collide after redaction; each has 1 TODO -> summed to 2.
	for _, d := range []string{"dir_COLLIDE_A", "dir_COLLIDE_B"} {
		p := filepath.Join(repo, d)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "a.go"), []byte("package a\n// TODO: check\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Markdown link containing %00 must not crash preflight_scan.py.
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# R2\n\n[nul](bad%00link.md)\n[ok](pkg/sample.go)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tmpHome := evalTempDir(t)
	rf := filepath.Join(tmpHome, "redact.txt")
	if err := os.WriteFile(rf, []byte("DIGEST_SECRET_99\nCOLLIDE_A\nCOLLIDE_B\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake go + govulncheck to verify offline Go env flags.
	fakeBin := evalTempDir(t)
	fakeGo := filepath.Join(fakeBin, "go")
	fakeGovuln := filepath.Join(fakeBin, "govulncheck")
	envDump := "#!/bin/sh\necho \"GOPROXY=$GOPROXY GOSUMDB=$GOSUMDB CGO_ENABLED=$CGO_ENABLED GOWORK=$GOWORK\"\n"
	if err := os.WriteFile(fakeGo, []byte(envDump), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeGovuln, []byte(envDump), 0o755); err != nil {
		t.Fatal(err)
	}

	env := envWithoutKey(auditFixtureEnv(), "FYR_AUDIT_STATE_DIR")
	env = envWithKey(env, "PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env = envWithKey(env, "GOVULNDB", "file:///nonexistent")
	stateDir := filepath.Join(evalTempDir(t), "state-DIGEST_SECRET_99")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")

	out, errs, code := runPyAudit(t, env, "", preflight,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--redact-file", rf, "--mode", "full", "--native-tools")
	if code != 0 {
		t.Fatalf("preflight R2 exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if strings.Contains(out, "DIGEST_SECRET_99") {
		t.Fatalf("preflight stdout digest leaked redacted literal:\n%s", out)
	}

	// Verify %00 link flagged invalid_target and colliding redacted int keys summed to 2.
	pfRaw, err := os.ReadFile(filepath.Join(stateDir, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		CodeAndDocs struct {
			Broken []struct {
				Target string `json:"target"`
				Reason string `json:"reason"`
			} `json:"broken_relative_md_links"`
			Todos map[string]int `json:"todo_fixme_hack_by_dir"`
		} `json:"code_and_docs"`
	}
	if err := json.Unmarshal(pfRaw, &summary); err != nil {
		t.Fatalf("parse summary: %v", err)
	}
	foundNul := false
	for _, b := range summary.CodeAndDocs.Broken {
		if b.Target == "bad%00link.md" && b.Reason == "invalid_target" {
			foundNul = true
		}
	}
	if !foundNul {
		t.Fatalf("expected invalid_target for bad%%00link.md, got %+v", summary.CodeAndDocs.Broken)
	}
	if got := summary.CodeAndDocs.Todos["dir_[REDACTED]"]; got != 2 {
		t.Fatalf("expected collided redacted int keys to sum to 2, got %d (%v)", got, summary.CodeAndDocs.Todos)
	}

	// Verify offline go vet and govulncheck received GOPROXY=off GOSUMDB=off CGO_ENABLED=0 GOWORK=off.
	for _, ev := range []string{"native-go_vet.txt", "native-govulncheck.txt"} {
		b, err := os.ReadFile(filepath.Join(stateDir, "evidence", ev))
		if err != nil {
			t.Fatalf("read %s: %v", ev, err)
		}
		for _, want := range []string{"GOPROXY=off", "GOSUMDB=off", "CGO_ENABLED=0", "GOWORK=off"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s missing %s:\n%s", ev, want, string(b))
			}
		}
	}

	// With --allow-network-govulncheck, CGO_ENABLED=0 and GOWORK=off must remain set.
	netEnv := envWithoutKey(env, "GOVULNDB")
	out, errs, code = runPyAudit(t, netEnv, "", preflight,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--redact-file", rf, "--mode", "full", "--native-tools", "--allow-network-govulncheck")
	if code != 0 {
		t.Fatalf("preflight --allow-network-govulncheck exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	gvBytes, err := os.ReadFile(filepath.Join(stateDir, "evidence", "native-govulncheck.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CGO_ENABLED=0", "GOWORK=off"} {
		if !strings.Contains(string(gvBytes), want) {
			t.Errorf("network govulncheck missing %s:\n%s", want, string(gvBytes))
		}
	}
}

func testFyrAuditSubdirRefusesGitTopLocalGit(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	markerDir := evalTempDir(t)
	gitMarker := filepath.Join(markerDir, "git-top-local-ran")
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")

	evilBin := filepath.Join(repo, "evil-bin")
	if err := os.MkdirAll(evilBin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGit := filepath.Join(evilBin, "git")
	if err := os.WriteFile(fakeGit, []byte(fmt.Sprintf("#!/bin/sh\ntouch %q\nexit 0\n", gitMarker)), 0o755); err != nil {
		t.Fatal(err)
	}
	poisonEnv := envWithKey(cleanEnv, "PATH", evilBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	subRoot := filepath.Join(repo, "pkg")
	out, _, code := runPyAudit(t, poisonEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", subRoot, "--home", tmpHome, "--state-dir", evalTempDir(t), "--mode", "full")
	assertJSONError(t, "preflight/subdir_git_top_local_git", out, code)
	if _, err := os.Stat(gitMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("git_top-local git binary was executed when scanning repo subdir!")
	}
}

func testFyrAuditRedactionParity(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")

	// (a) client_secret, app_secret, and pwd assignments are redacted and detected if unredacted.
	csKey, asKey, pwdKey := "client_"+"sec"+"ret", "app_"+"sec"+"ret", "db_p"+"wd"
	assignBody := csKey + `="cs_live_987654"` + "\n" + asKey + `="as_live_123456"` + "\n" + pwdKey + `="pwd_live_777777"` + "\n"
	if out, errs, code := runPyAudit(t, env, assignBody, saveEv, "--root", repo, "--state-dir", stateDir,
		"--id", "probe-assign", "--authority", "static-tool", "--kind", "raw", "--command", "scan", "--head-sha", sha); code != 0 {
		t.Fatalf("save_evidence assign exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	savedAssign, err := os.ReadFile(filepath.Join(stateDir, "evidence", "probe-assign.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"cs_live_987654", "as_live_123456", "pwd_live_777777"} {
		if strings.Contains(string(savedAssign), needle) {
			t.Errorf("save_evidence.py leaked %s in probe-assign.txt", needle)
		}
	}

	leakPath := filepath.Join(stateDir, "leak-assign.txt")
	if err := os.WriteFile(leakPath, []byte(csKey+`="cs_unredacted_99"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir); code != 1 || !strings.Contains(out, "Redaction failure") {
		t.Fatalf("unredacted %s: want exit 1 with Redaction failure, got code=%d\nstdout=%s", csKey, code, out)
	}
	if err := os.Remove(leakPath); err != nil {
		t.Fatal(err)
	}

	// (b) Pre-redacted assignment values pass without false positives; smuggled suffixes fail.
	pwKey := "pass" + "word"
	preRedacted := filepath.Join(stateDir, "preredacted.txt")
	okLines := pwKey + `="[REDACTED]"` + "\n" + pwKey + `='[REDACTED]'` + "\n" + csKey + `="[REDACTED]"` + "\n"
	if err := os.WriteFile(preRedacted, []byte(okLines), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir); code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("pre-redacted assignments falsely failed validate: code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if err := os.WriteFile(preRedacted, []byte(pwKey+`="[REDACTED]realLeak99"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir); code != 1 || !strings.Contains(out, "Redaction failure") {
		t.Fatalf("smuggled [REDACTED] suffix: want exit 1 with Redaction failure, got code=%d\nstdout=%s", code, out)
	}
	if err := os.Remove(preRedacted); err != nil {
		t.Fatal(err)
	}

	// (c) Sensitive dict keys in JSON are scrubbed by redact_obj and pass validate_audit.py.
	assertFyrAuditSensitiveDictKeys(t, saveEv, validate, repo, stateDir, env)

	// (d) NUL-separated auth header fails validate_audit.py.
	nulHdrPath := filepath.Join(stateDir, "evidence", "nul-hdr.txt")
	if err := os.WriteFile(nulHdrPath, []byte("Authoriz"+"ation: Bea"+"rer\x00tok_nul_space_99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
	if res := parseValidateResult(t, out); code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "nul-hdr.txt") {
		t.Fatalf("expected Redaction failure on NUL-separated auth header, got code=%d res=%+v", code, res)
	}
}

func assertFyrAuditSensitiveDictKeys(t *testing.T, saveEv, validate, repo, stateDir string, env []string) {
	t.Helper()
	keys := []string{
		"pass" + "word", "pass" + "wd", "pass" + "phrase", "p" + "wd",
		"sec" + "ret", "client_" + "sec" + "ret", "api_" + "key", "api" + "key",
		"tok" + "en", "au" + "th", "authoriz" + "ation", "priv" + "ate_key",
	}
	doc := map[string]any{"safe": "ok"}
	for i, k := range keys {
		doc[k] = fmt.Sprintf("sensitive_val_%02d", i)
	}
	rawJSON, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runPyAudit(t, env, string(rawJSON), saveEv, "--root", repo, "--state-dir", stateDir,
		"--write-state", "sensitive.json"); code != 0 {
		t.Fatalf("save_evidence sensitive.json exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	saved, err := os.ReadFile(filepath.Join(stateDir, "sensitive.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(saved, &parsed); err != nil {
		t.Fatalf("sensitive.json invalid JSON: %v\n%s", err, saved)
	}
	if parsed["safe"] != "ok" {
		t.Errorf("safe field modified: %v", parsed["safe"])
	}
	for _, k := range keys {
		if parsed[k] != "[REDACTED]" {
			t.Errorf("sensitive dict key %q = %v, want [REDACTED]", k, parsed[k])
		}
	}
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir); code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("validate after redacted sensitive.json failed: code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
}

func testFyrAuditFingerprintAndEvidenceFailClosed(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	otherRepo, _, _ := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)
	validate := filepath.Join(scriptDir, "validate_audit.py")

	// (a) compute_workspace_fingerprint fails closed when head_sha is set and git diff HEAD fails.
	pyDiffErr := strings.Join([]string{
		"import pathlib, sys",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p",
		"orig = p.git_cmd",
		"def fake_git(args, cwd, timeout=25, git_top=None):",
		"    if args and args[0] == 'diff':",
		"        return 128, '', 'diff failed'",
		"    return orig(args, cwd, timeout=timeout, git_top=git_top)",
		"p.git_cmd = fake_git",
		"fp = p.compute_workspace_fingerprint(pathlib.Path(sys.argv[2]), True, sys.argv[3], git_top=pathlib.Path(sys.argv[2]))",
		"assert 'error' in fp and 'git diff HEAD failed' in fp['error'], f'expected error in fp, got {fp}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyDiffErr, scriptDir, repo, sha)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compute_workspace_fingerprint diff error check failed: %v\n%s", err, out)
	}

	// (b) Tampered preflight-summary.json cases: mismatched repo_root, non-bool is_git, missing/empty tracked_untracked_sha256.
	pfPath := filepath.Join(stateDir, "preflight-summary.json")
	pfOrigBytes, err := os.ReadFile(pfPath)
	if err != nil {
		t.Fatal(err)
	}
	mutatePF := func(fn func(m map[string]any)) {
		var m map[string]any
		if err := json.Unmarshal(pfOrigBytes, &m); err != nil {
			t.Fatal(err)
		}
		fn(m)
		b, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pfPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	tamperCases := []struct {
		name   string
		mutate func(m map[string]any)
		want   string
	}{
		{"mismatched_pf_repo_root", func(m map[string]any) { m["repo_root"] = otherRepo }, "repo_root"},
		{"non_bool_is_git_string", func(m map[string]any) { m["workspace_fingerprint"].(map[string]any)["is_git"] = "true" }, "workspace_fingerprint"},
		{"non_bool_is_git_int", func(m map[string]any) { m["workspace_fingerprint"].(map[string]any)["is_git"] = 1 }, "workspace_fingerprint"},
		{"missing_tracked_untracked_sha256", func(m map[string]any) {
			delete(m["workspace_fingerprint"].(map[string]any), "tracked_untracked_sha256")
		}, "tracked_untracked_sha256"},
		{"empty_tracked_untracked_sha256", func(m map[string]any) { m["workspace_fingerprint"].(map[string]any)["tracked_untracked_sha256"] = "" }, "tracked_untracked_sha256"},
		{"missing_worktree_diff_sha256", func(m map[string]any) {
			delete(m["workspace_fingerprint"].(map[string]any), "worktree_diff_sha256")
		}, "worktree_diff_sha256"},
		{"empty_worktree_diff_sha256", func(m map[string]any) { m["workspace_fingerprint"].(map[string]any)["worktree_diff_sha256"] = "" }, "worktree_diff_sha256"},
		{"missing_untracked_contents_sha256", func(m map[string]any) {
			delete(m["workspace_fingerprint"].(map[string]any), "untracked_contents_sha256")
		}, "untracked_contents_sha256"},
		{"empty_untracked_contents_sha256", func(m map[string]any) { m["workspace_fingerprint"].(map[string]any)["untracked_contents_sha256"] = "" }, "untracked_contents_sha256"},
	}
	for _, tc := range tamperCases {
		mutatePF(tc.mutate)
		out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		res := parseValidateResult(t, out)
		if code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), tc.want) {
			t.Fatalf("%s: want exit 1 error containing %q, got code=%d res=%+v", tc.name, tc.want, code, res)
		}
	}
	if err := os.WriteFile(pfPath, pfOrigBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// (c) check_evidence_id propagates OSError instead of silently swallowing it.
	if os.Geteuid() != 0 {
		evPath := filepath.Join(stateDir, "evidence", "probe-sample.txt")
		if err := os.Chmod(evPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(evPath, 0o600) })
		out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		res := parseValidateResult(t, out)
		if code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "cannot read evidence_id") {
			t.Fatalf("unreadable evidence file: want exit 1 with 'cannot read evidence_id', got code=%d res=%+v", code, res)
		}
		if err := os.Chmod(evPath, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pyEvErr := strings.Join([]string{
		"import pathlib, sys, unittest.mock",
		"sys.path.insert(0, sys.argv[1])",
		"import validate_audit as v",
		"with unittest.mock.patch.object(pathlib.Path, 'read_text', side_effect=PermissionError('denied')):",
		"    err, kind = v.check_evidence_id(pathlib.Path(sys.argv[2]), 'probe-sample')",
		"assert err and 'cannot read evidence_id' in err and kind is None, f'got ({err!r}, {kind!r})'",
	}, "\n")
	cmd = exec.Command("python3", "-B", "-c", pyEvErr, scriptDir, stateDir)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("check_evidence_id OSError propagation check failed: %v\n%s", err, out)
	}

	// (d) audit_guard catches bearer-header [REDACTED] suffix smuggling and orphan PEM close markers.
	pyRedactParity := strings.Join([]string{
		"import sys",
		"sys.path.insert(0, sys.argv[1])",
		"import audit_guard as g",
		"smug = 'Auth' + 'orization: Bear' + 'er [REDACTED]smuggledTok99'",
		"assert g.find_secret_matches(smug, g.BUILTIN_REDACT_PATTERNS), 'bearer-header suffix smuggling missed'",
		"assert 'smuggledTok99' not in g.redact_text(smug, g.BUILTIN_REDACT_PATTERNS)",
		"clean_b = 'Auth' + 'orization: Bear' + 'er [REDACTED] ok'",
		"assert not g.find_secret_matches(clean_b, g.BUILTIN_REDACT_PATTERNS), 'clean bearer-header false positive'",
		"unq = 'pass' + 'word=[REDACTED]unqLeak99'",
		"assert g.find_secret_matches(unq, g.BUILTIN_REDACT_PATTERNS), 'unquoted suffix smuggling missed'",
		"assert 'unqLeak99' not in g.redact_text(unq, g.BUILTIN_REDACT_PATTERNS)",
		"orphan = 'prefix -----E' + 'ND PRIV' + 'ATE KEY----- suffix'",
		"red_orphan = g.redact_text(orphan, g.BUILTIN_REDACT_PATTERNS)",
		"assert 'PRIV' + 'ATE KEY' not in red_orphan and '[REDACTED]' in red_orphan, f'orphan PEM not redacted: {red_orphan!r}'",
	}, "\n")
	cmd = exec.Command("python3", "-B", "-c", pyRedactParity, scriptDir)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("audit_guard R3 redaction parity check failed: %v\n%s", err, out)
	}
}

func testFyrAuditDigestUnresolvableRepoRoot(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	validate := filepath.Join(scriptDir, "validate_audit.py")

	// Must-pass baseline: valid state_dir --digest exits 0 and prints F-01.
	cleanSD := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, cleanSD, cleanEnv)
	out, errs, code := runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", cleanSD, "--digest")
	if code != 0 || !strings.Contains(out, "F-01") {
		t.Fatalf("clean --digest baseline failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}

	// Must-fail: unresolvable repo_root (~nosuchuser_fyr_test and embedded NUL) in findings.json and coverage-ledger.json.
	badRoots := []struct {
		label string
		val   string
	}{
		{"unknown_tilde_user", "~nosuchuser_fyr_test"},
		{"embedded_nul", repo + "\x00evil"},
	}
	for _, br := range badRoots {
		for _, target := range []struct {
			name           string
			removeFindings bool
			wantSubstr     string
			mutate         func(t *testing.T, sd, badRoot string)
		}{
			{
				name:       "findings_" + br.label,
				wantSubstr: "findings.json invalid repo_root",
				mutate: func(t *testing.T, sd, badRoot string) {
					if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte(makeAuditFindingsJSON(t, badRoot, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name:       "ledger_" + br.label,
				wantSubstr: "coverage-ledger.json invalid repo_root",
				mutate: func(t *testing.T, sd, badRoot string) {
					if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte(makeAuditLedgerJSON(t, badRoot, sha)), 0o600); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				name:           "ledger_only_" + br.label,
				removeFindings: true,
				wantSubstr:     "coverage-ledger.json invalid repo_root",
				mutate: func(t *testing.T, sd, badRoot string) {
					if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte(makeAuditLedgerJSON(t, badRoot, sha)), 0o600); err != nil {
						t.Fatal(err)
					}
				},
			},
		} {
			t.Run(target.name, func(t *testing.T) {
				sd := evalTempDir(t)
				seedValidAuditState(t, scriptDir, repo, sha, sd, cleanEnv)
				if target.removeFindings {
					if err := os.Remove(filepath.Join(sd, "findings.json")); err != nil {
						t.Fatal(err)
					}
				}
				target.mutate(t, sd, br.val)
				for _, modeArgs := range [][]string{{"--digest"}, nil} {
					cliArgs := append([]string{"--root", repo, "--state-dir", sd}, modeArgs...)
					out, errs, code := runPyAudit(t, cleanEnv, "", validate, cliArgs...)
					label := target.name + " " + strings.Join(modeArgs, " ")
					assertStructuredValidateFailNoTraceback(t, label, out, errs, code, target.wantSubstr)
					if strings.Contains(errs, "ValueError") || strings.Contains(out, "Add lacks overflow guard") {
						t.Fatalf("%s: leaked ValueError or finding title:\nstdout=%s\nstderr=%s", label, out, errs)
					}
				}
			})
		}
	}

	// Direct unit call of _digest_blocking_errors ensures _digest_blocking_errors itself handles unresolvable f_root and l_root.
	pyDigestDirect := strings.Join([]string{
		"import pathlib, sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import validate_audit as v",
		"root, sd = pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3])",
		"for bad in ('~nosuchuser_fyr_test', sys.argv[2] + '\\x00evil'):",
		"    errs = v._digest_blocking_errors(root, sd, {'repo_root': bad}, [])",
		"    assert any('findings.json invalid repo_root' in e for e in errs), f'bad={bad!r}: {errs!r}'",
		"    (sd / 'coverage-ledger.json').write_text('{\"repo_root\": ' + __import__('json').dumps(bad) + '}', encoding='utf-8')",
		"    errs2 = v._digest_blocking_errors(root, sd, {'repo_root': sys.argv[2]}, [])",
		"    assert any('coverage-ledger.json invalid repo_root' in e for e in errs2), f'ledger bad={bad!r}: {errs2!r}'",
	}, "\n")
	directSD := evalTempDir(t)
	cmd := exec.Command("python3", "-B", "-c", pyDigestDirect, scriptDir, repo, directSD)
	cmd.Env = cleanEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("direct _digest_blocking_errors check failed: %v\n%s", err, out)
	}

	// _resolve_home_dir / --home fail-closed checks + _check_repo_root unresolvable root guard.
	homeDir := evalTempDir(t)
	badHomeCases := []struct {
		name    string
		homeEnv string
		cliHome string
	}{
		{"empty_home_env_no_flag", "", ""},
		{"empty_home_env_tilde", "", "~/audit"},
		{"tilde_other_user", homeDir, "~nosuchuser_fyr_test"},
		{"root_dir_home", homeDir, "/"},
	}
	for _, tc := range badHomeCases {
		t.Run("home_fail_closed_"+tc.name, func(t *testing.T) {
			var testEnv []string
			for _, kv := range cleanEnv {
				if !strings.HasPrefix(kv, "HOME=") {
					testEnv = append(testEnv, kv)
				}
			}
			testEnv = append(testEnv, "HOME="+tc.homeEnv)
			cliArgs := []string{"--root", repo}
			if tc.cliHome != "" {
				cliArgs = append(cliArgs, "--home", tc.cliHome)
			}
			out, errs, code := runPyAudit(t, testEnv, "", validate, cliArgs...)
			if code != 2 || strings.Contains(errs, "Traceback") {
				t.Fatalf("%s: want exit 2 without traceback, got code=%d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
			}
			res := parseValidateResult(t, out)
			if res.OK || len(res.Errors) == 0 {
				t.Fatalf("%s: want structured ok=false error, got %+v", tc.name, res)
			}
		})
	}
}

func assertValidateErrorEnvelope(t *testing.T, label, stdout, stderr string, gotCode, wantCode int, wantSubstr string) map[string]any {
	t.Helper()
	if gotCode != wantCode {
		t.Fatalf("%s: want exit %d, got %d\nstdout=%s\nstderr=%s", label, wantCode, gotCode, stdout, stderr)
	}
	if strings.Contains(stdout, "Traceback") || strings.Contains(stderr, "Traceback") {
		t.Fatalf("%s: leaked Python traceback\nstdout=%s\nstderr=%s", label, stdout, stderr)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(stdout), &obj); err != nil {
		t.Fatalf("%s: expected JSON envelope, parse err=%v\nraw=%s", label, err, stdout)
	}
	okVal, hasOK := obj["ok"].(bool)
	errStr, hasErr := obj["error"].(string)
	errCnt, hasCnt := obj["error_count"].(float64)
	errsVal, hasErrs := obj["errors"].([]any)
	warnsVal, hasWarns := obj["warnings"].([]any)
	countsVal, hasCounts := obj["counts"].(map[string]any)
	if !hasOK || okVal || !hasErr || strings.TrimSpace(errStr) == "" || !hasCnt || int(errCnt) < 1 || !hasErrs || len(errsVal) != int(errCnt) || errsVal[0] != errStr {
		t.Fatalf("%s: invalid error envelope fields: %s", label, stdout)
	}
	if !hasWarns || len(warnsVal) != 0 || !hasCounts || len(countsVal) != 0 {
		t.Fatalf("%s: want warnings=[] and counts={}, got warnings=%#v counts=%#v\nraw=%s", label, obj["warnings"], obj["counts"], stdout)
	}
	if wantSubstr != "" && !strings.Contains(errStr, wantSubstr) {
		t.Fatalf("%s: error %q missing %q", label, errStr, wantSubstr)
	}
	return obj
}

func testFyrAuditValidateCLIEnvelope(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := envWithKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "HOME", tmpHome)
	ctrlHomeEnv := envWithKey(cleanEnv, "HOME", tmpHome+"\nctrl")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	// Must-pass baseline: tilde expansion for --root and --home with a valid HOME succeeds.
	parentEnv := envWithKey(cleanEnv, "HOME", filepath.Dir(repo))
	tildeRoot := "~/" + filepath.Base(repo)
	if out, errs, code := runPyAudit(t, parentEnv, "", validate, "--root", tildeRoot, "--home", "~", "--state-dir", stateDir); code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("valid tilde --root/--home failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}

	cases := []struct {
		name     string
		env      []string
		args     []string
		wantCode int
		wantSub  string
	}{
		{"invalid_home_tilde_user", cleanEnv, []string{"--root", repo, "--home", "~nosuchuser_fyr_test", "--state-dir", stateDir}, 2, "--home"},
		{"invalid_home_ctrl_flag", cleanEnv, []string{"--root", repo, "--home", tmpHome + "\nbad", "--state-dir", stateDir}, 2, "--home"},
		{"invalid_home_ctrl_env", ctrlHomeEnv, []string{"--root", repo, "--state-dir", stateDir}, 2, "HOME"},
		{"invalid_home_empty_flag", cleanEnv, []string{"--root", repo, "--home", "", "--state-dir", stateDir}, 2, "--home"},
		{"invalid_root_tilde_user", cleanEnv, []string{"--root", "~nosuchuser_fyr_test", "--state-dir", stateDir}, 1, "--root"},
		{"invalid_root_tilde_existing_user", cleanEnv, []string{"--root", "~root", "--state-dir", stateDir}, 1, "--root"},
		{"invalid_root_tilde_user_digest", cleanEnv, []string{"--root", "~nosuchuser_fyr_test", "--state-dir", stateDir, "--digest"}, 1, "--root"},
		{"invalid_root_ctrl_home", ctrlHomeEnv, []string{"--root", "~/repo", "--state-dir", stateDir}, 1, "--root"},
		{"invalid_root_ctrl_flag", cleanEnv, []string{"--root", repo + "\nbad", "--state-dir", stateDir}, 1, "--root"},
		{"invalid_root_blank", cleanEnv, []string{"--root", "   ", "--state-dir", stateDir}, 1, "--root"},
		{"invalid_redact_missing", cleanEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", filepath.Join(tmpHome, "missing.txt")}, 2, "--redact-file"},
		{"invalid_redact_tilde_user", cleanEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~nosuchuser_fyr_test/redact.txt"}, 2, "--redact-file"},
		{"invalid_redact_ctrl_home", ctrlHomeEnv, []string{"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--redact-file", "~/redact.txt"}, 2, "--redact-file"},
		{"invalid_state_empty_flag", cleanEnv, []string{"--root", repo, "--state-dir", ""}, 2, "--state-dir"},
		{"invalid_state_inside_repo", cleanEnv, []string{"--root", repo, "--state-dir", filepath.Join(repo, "inside")}, 2, "--state-dir"},
		{"invalid_state_tilde_user", cleanEnv, []string{"--root", repo, "--state-dir", "~nosuchuser_fyr_test/state"}, 2, "--state-dir"},
		{"invalid_state_ctrl_home", ctrlHomeEnv, []string{"--root", repo, "--home", tmpHome, "--state-dir", "~/state"}, 2, "--state-dir"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errs, code := runPyAudit(t, tc.env, "", validate, tc.args...)
			assertValidateErrorEnvelope(t, tc.name, out, errs, code, tc.wantCode, tc.wantSub)
		})
	}
	assertFyrAuditTildeUnitAndPFRepoRoot(t, scriptDir, repo, sha, cleanEnv)
}

func assertFyrAuditTildeUnitAndPFRepoRoot(t *testing.T, scriptDir, repo, sha string, cleanEnv []string) {
	t.Helper()
	// Shared _expand_tilde rejects NUL bytes, control chars, ~otheruser, and invalid HOME cleanly.
	pyTilde := strings.Join([]string{
		"import os, pathlib, sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import validate_audit as v",
		"p, err = v._expand_tilde(sys.argv[2] + '\\x00bad')",
		"assert p is None and err, f'expected NUL error: {(p, err)!r}'",
		"p, err = v._expand_tilde('~nosuchuser_fyr_test/sub')",
		"assert p is None and err, f'expected ~user error: {(p, err)!r}'",
		"os.environ['HOME'] = '/bad\\x07home'",
		"p, err = v._expand_tilde('~/sub')",
		"assert p is None and err, f'expected ctrl HOME error: {(p, err)!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyTilde, scriptDir, repo)
	cmd.Env = cleanEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("_expand_tilde unit check failed: %v\n%s", err, out)
	}

	// Missing repo_root in preflight-summary.json must fail closed.
	sd := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, sd, cleanEnv)
	pfPath := filepath.Join(sd, "preflight-summary.json")
	rawPF, err := os.ReadFile(pfPath)
	if err != nil {
		t.Fatal(err)
	}
	var pf map[string]any
	if err := json.Unmarshal(rawPF, &pf); err != nil {
		t.Fatal(err)
	}
	delete(pf, "repo_root")
	mutated, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pfPath, mutated, 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "validate_audit.py"), "--root", repo, "--state-dir", sd)
	if code != 1 || strings.Contains(errs, "Traceback") {
		t.Fatalf("missing preflight repo_root: want exit 1 without traceback, got code=%d stdout=%s stderr=%s", code, out, errs)
	}
	if res := parseValidateResult(t, out); res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "preflight-summary.json 'repo_root'") {
		t.Fatalf("missing preflight repo_root: want fail-closed error, got %+v", res)
	}
}

func testFyrAuditValidateRedactsOutputs(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := envWithKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "HOME", tmpHome)
	validate := filepath.Join(scriptDir, "validate_audit.py")
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	awsKey := "AK" + "IA" + "0123456789ABCDEF"
	customLit := "ACME_CUSTOM_REDACT_942"
	rf := filepath.Join(tmpHome, "redact.txt")
	if err := os.WriteFile(rf, []byte(customLit+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cliCases := []struct {
		name     string
		args     []string
		wantCode int
		needles  []string
	}{
		{"pre_redact_root", []string{"--root", "~nosuchuser/" + awsKey, "--state-dir", stateDir}, 1, []string{awsKey}},
		{"pre_redact_home", []string{"--root", repo, "--home", "~nosuchuser/" + awsKey, "--state-dir", stateDir}, 2, []string{awsKey}},
		{"pre_redact_file", []string{"--root", repo, "--state-dir", stateDir, "--redact-file", filepath.Join(tmpHome, awsKey, "missing.txt")}, 2, []string{awsKey}},
		{"post_redact_state_dir", []string{"--root", repo, "--redact-file", rf, "--state-dir", filepath.Join(repo, awsKey+"-"+customLit)}, 2, []string{awsKey, customLit}},
	}
	for _, tc := range cliCases {
		t.Run(tc.name, func(t *testing.T) {
			out, errs, code := runPyAudit(t, cleanEnv, "", validate, tc.args...)
			assertValidateErrorEnvelope(t, tc.name, out, errs, code, tc.wantCode, "[REDACTED]")
			for _, needle := range tc.needles {
				if strings.Contains(out, needle) {
					t.Fatalf("%s: leaked unredacted value in stdout:\n%s", tc.name, out)
				}
			}
		})
	}
	assertFyrAuditValidateRedactsResults(t, scriptDir, repo, sha, rf, awsKey, customLit, cleanEnv)
}

func assertFyrAuditValidateRedactsResults(t *testing.T, scriptDir, repo, sha, rf, awsKey, customLit string, cleanEnv []string) {
	t.Helper()
	validate := filepath.Join(scriptDir, "validate_audit.py")

	// Normal validation result redacts built-in and custom --redact-file literals in errors.
	sdNormal := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, sdNormal, cleanEnv)
	badSnippet := "missing " + awsKey + " " + customLit
	if err := os.WriteFile(filepath.Join(sdNormal, "findings.json"),
		[]byte(makeAuditFindingsJSON(t, repo, sha, baseValidFindings(badSnippet))), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", sdNormal, "--redact-file", rf)
	if code != 1 || strings.Contains(errs, "Traceback") {
		t.Fatalf("normal validation redact: want exit 1 without traceback, got code=%d stdout=%s stderr=%s", code, out, errs)
	}
	if res := parseValidateResult(t, out); res.OK || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("normal validation redact: want ok=false with [REDACTED], got %+v\nraw=%s", res, out)
	}
	for _, needle := range []string{awsKey, customLit} {
		if strings.Contains(out, needle) {
			t.Fatalf("normal validation leaked unredacted value in stdout:\n%s", out)
		}
	}

	// --digest blocking error emits consistent envelope and redacts built-in + custom literals.
	sdDigest := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, sdDigest, cleanEnv)
	badRoot := "~nosuchuser/" + awsKey + "/" + customLit
	if err := os.WriteFile(filepath.Join(sdDigest, "findings.json"),
		[]byte(makeAuditFindingsJSON(t, badRoot, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", sdDigest, "--redact-file", rf, "--digest")
	assertValidateErrorEnvelope(t, "digest_redacted_error", out, errs, code, 1, "")
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("--digest error missing [REDACTED] marker:\n%s", out)
	}
	for _, needle := range []string{awsKey, customLit} {
		if strings.Contains(out, needle) || strings.Contains(errs, needle) {
			t.Fatalf("--digest error leaked unredacted value:\nstdout=%s\nstderr=%s", out, errs)
		}
	}
}

func assertNoTracebackJSONError(t *testing.T, label, stdout, stderr string, code, wantCode int, wantSub string) {
	t.Helper()
	if code != wantCode {
		t.Fatalf("%s: want exit %d, got %d\nstdout=%s\nstderr=%s", label, wantCode, code, stdout, stderr)
	}
	if strings.Contains(stdout, "Traceback") || strings.Contains(stderr, "Traceback") {
		t.Fatalf("%s: leaked Python traceback\nstdout=%s\nstderr=%s", label, stdout, stderr)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(stdout), &obj); err != nil {
		t.Fatalf("%s: expected JSON error on stdout, parse err=%v\nraw=%s", label, err, stdout)
	}
	msg, _ := obj["error"].(string)
	if strings.TrimSpace(msg) == "" {
		t.Fatalf("%s: JSON error missing non-empty 'error': %s", label, stdout)
	}
	if wantSub != "" && !strings.Contains(msg, wantSub) {
		t.Fatalf("%s: error %q missing %q", label, msg, wantSub)
	}
}

func testFyrAuditSharedGuardParity(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := envWithKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "HOME", tmpHome)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	assertFyrAuditGuardUnit(t, scriptDir, tmpHome, cleanEnv)
	assertFyrAuditControlCharsRejected(t, scriptDir, repo, sha, tmpHome, stateDir, cleanEnv)
	assertFyrAuditPreflightAndSaveGuards(t, scriptDir, repo, tmpHome, stateDir, cleanEnv)
	assertFyrAuditSpacedRootAndBlankRejected(t, scriptDir, tmpHome, cleanEnv)
}

func assertFyrAuditGuardUnit(t *testing.T, scriptDir, tmpHome string, cleanEnv []string) {
	t.Helper()
	spacedDir := filepath.Join(evalTempDir(t), " dir ")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	spacedRF := filepath.Join(spacedDir, "redact.txt")
	if err := os.WriteFile(spacedRF, []byte("SPACED_LIT_99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pyCode := strings.Join([]string{
		"import os, pathlib, sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import audit_guard as g",
		"for ch in ('\\x00', '\\x1f', '\\x7f', '\\u0080', '\\u0085', '\\u009b', '\\u009f', '\\u2028', '\\u2029'):",
		"    assert g._has_control_chars('a' + ch + 'b'), f'missed {ch!r}'",
		"assert not g._has_control_chars(' /path/ dir ')",
		"p, err = g._expand_tilde('   ')",
		"assert p is None and err, f'blank not rejected: {(p, err)!r}'",
		"p, err = g._normalize_path(sys.argv[2])",
		"assert err is None and p == pathlib.Path(sys.argv[2]).resolve(), f'spaced path mangled: {(p, err)!r}'",
		"pats, res, rerr = g.load_redact_patterns(sys.argv[3])",
		"assert rerr is None and pats and res == pathlib.Path(sys.argv[3]).resolve(), f'spaced redact file failed: {(res, rerr)!r}'",
		"for bad in ('~nosuchuser_fyr_test/r.txt', sys.argv[3] + '\\u0085', sys.argv[3] + '\\u009b', sys.argv[3] + '\\u2028', sys.argv[3] + '\\u2029', '   '):",
		"    pats, res, rerr = g.load_redact_patterns(bad)",
		"    assert pats is None and res is None and rerr, f'load_redact_patterns accepted {bad!r}'",
		"for bad_home in (sys.argv[4] + '\\u0085', sys.argv[4] + '\\u2028', sys.argv[4] + '\\n'):",
		"    os.environ['HOME'] = bad_home",
		"    pats, res, rerr = g.load_redact_patterns('~/redact.txt')",
		"    assert pats is None and res is None and rerr, f'load_redact_patterns accepted ctrl HOME {bad_home!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, spacedDir, spacedRF, tmpHome)
	cmd.Env = cleanEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("audit_guard unit checks failed: %v\n%s", err, out)
	}
}

func assertFyrAuditControlCharsRejected(t *testing.T, scriptDir, repo, sha, tmpHome, stateDir string, cleanEnv []string) {
	t.Helper()
	for _, cc := range []struct{ name, ch string }{
		{"c1_nel", "\u0085"},
		{"c1_csi", "\u009b"},
		{"line_sep", "\u2028"},
		{"para_sep", "\u2029"},
	} {
		t.Run("cli_"+cc.name, func(t *testing.T) {
			assertFyrAuditCtrlCharCLI(t, scriptDir, repo, tmpHome, stateDir, cleanEnv, cc.name, cc.ch)
		})
		t.Run("repo_root_"+cc.name, func(t *testing.T) {
			assertFyrAuditCtrlCharRepoRoot(t, scriptDir, repo, sha, cleanEnv, cc.name, cc.ch)
		})
	}
}

func assertFyrAuditCtrlCharCLI(t *testing.T, scriptDir, repo, tmpHome, stateDir string, cleanEnv []string, name, ch string) {
	t.Helper()
	validate := filepath.Join(scriptDir, "validate_audit.py")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	badRoot, badHome := repo+ch+"x", tmpHome+ch+"x"
	badRF, badSD := filepath.Join(tmpHome, "r"+ch+".txt"), filepath.Join(tmpHome, "sd"+ch)
	ctrlEnv := envWithKey(cleanEnv, "HOME", badHome)

	out, errs, code := runPyAudit(t, cleanEnv, "", validate, "--root", badRoot, "--state-dir", stateDir)
	assertValidateErrorEnvelope(t, "validate_root_"+name, out, errs, code, 1, "--root")
	out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--home", badHome, "--state-dir", stateDir)
	assertValidateErrorEnvelope(t, "validate_home_"+name, out, errs, code, 2, "--home")
	out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", stateDir, "--redact-file", badRF)
	assertValidateErrorEnvelope(t, "validate_rf_"+name, out, errs, code, 2, "--redact-file")
	out, errs, code = runPyAudit(t, ctrlEnv, "", validate, "--root", repo, "--state-dir", stateDir)
	assertValidateErrorEnvelope(t, "validate_env_home_"+name, out, errs, code, 2, "HOME")

	for _, tc := range []struct {
		lbl, script, wantSub string
		args                 []string
	}{
		{"preflight_root_" + name, preflight, "--root", []string{"--root", badRoot, "--state-dir", stateDir}},
		{"preflight_home_" + name, preflight, "--home", []string{"--root", repo, "--home", badHome, "--state-dir", stateDir}},
		{"preflight_rf_" + name, preflight, "--redact-file", []string{"--root", repo, "--state-dir", stateDir, "--redact-file", badRF}},
		{"preflight_sd_" + name, preflight, "--state-dir", []string{"--root", repo, "--home", tmpHome, "--state-dir", badSD}},
		{"save_root_" + name, saveEv, "--root", []string{"--root", badRoot, "--state-dir", stateDir, "--write-state", "x.md"}},
		{"save_home_" + name, saveEv, "--home", []string{"--root", repo, "--home", badHome, "--state-dir", stateDir, "--write-state", "x.md"}},
		{"save_rf_" + name, saveEv, "--redact-file", []string{"--root", repo, "--state-dir", stateDir, "--redact-file", badRF, "--write-state", "x.md"}},
	} {
		out, errs, code := runPyAudit(t, cleanEnv, "ok\n", tc.script, tc.args...)
		assertNoTracebackJSONError(t, tc.lbl, out, errs, code, 2, tc.wantSub)
	}
}

func assertFyrAuditCtrlCharRepoRoot(t *testing.T, scriptDir, repo, sha string, cleanEnv []string, name, ch string) {
	t.Helper()
	validate := filepath.Join(scriptDir, "validate_audit.py")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	sd := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, sd, cleanEnv)
	badVal := repo + ch + "bad"
	if err := os.WriteFile(filepath.Join(sd, "findings.json"),
		[]byte(makeAuditFindingsJSON(t, badVal, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--digest"}} {
		args := append([]string{"--root", repo, "--state-dir", sd}, extra...)
		out, errs, code := runPyAudit(t, cleanEnv, "", validate, args...)
		assertStructuredValidateFailNoTraceback(t, "findings_repo_root_"+name, out, errs, code, "findings.json invalid repo_root")
	}
	if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"),
		[]byte(makeAuditLedgerJSON(t, badVal, sha)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runPyAudit(t, cleanEnv, "", preflight, "--root", repo, "--state-dir", sd, "--mode", "workflow")
	assertNoTracebackJSONError(t, "preflight_prior_ledger_"+name, out, errs, code, 2, "repo_root")
}

func assertFyrAuditPreflightAndSaveGuards(t *testing.T, scriptDir, repo, tmpHome, stateDir string, cleanEnv []string) {
	t.Helper()
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	ctrlEnv := envWithKey(cleanEnv, "HOME", tmpHome+"\u0085ctrl")
	awsKey := "AK" + "IA" + "0123456789ABCDEF"

	cases := []struct {
		name    string
		script  string
		env     []string
		args    []string
		wantSub string
	}{
		{"preflight_root_tilde_user", preflight, cleanEnv, []string{"--root", "~nosuchuser_fyr_test", "--state-dir", stateDir}, "--root"},
		{"preflight_home_tilde_user", preflight, cleanEnv, []string{"--root", repo, "--home", "~nosuchuser_fyr_test", "--state-dir", stateDir}, "--home"},
		{"preflight_rf_tilde_user", preflight, cleanEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~nosuchuser_fyr_test/r.txt"}, "--redact-file"},
		{"preflight_sd_tilde_user", preflight, cleanEnv, []string{"--root", repo, "--home", tmpHome, "--state-dir", "~nosuchuser_fyr_test/sd"}, "--state-dir"},
		{"preflight_ctrl_home_env", preflight, ctrlEnv, []string{"--root", repo, "--state-dir", stateDir}, "HOME"},
		{"preflight_ctrl_home_tilde_root", preflight, ctrlEnv, []string{"--root", "~/repo", "--state-dir", stateDir}, "--root"},
		{"save_root_tilde_user", saveEv, cleanEnv, []string{"--root", "~nosuchuser_fyr_test", "--state-dir", stateDir, "--write-state", "x.md"}, "--root"},
		{"save_home_tilde_user", saveEv, cleanEnv, []string{"--root", repo, "--home", "~nosuchuser_fyr_test", "--state-dir", stateDir, "--write-state", "x.md"}, "--home"},
		{"save_rf_tilde_user", saveEv, cleanEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~nosuchuser_fyr_test/r.txt", "--write-state", "x.md"}, "--redact-file"},
		{"save_sd_tilde_user", saveEv, cleanEnv, []string{"--root", repo, "--home", tmpHome, "--state-dir", "~nosuchuser_fyr_test/sd", "--write-state", "x.md"}, "--state-dir"},
		{"save_input_tilde_user", saveEv, cleanEnv, []string{"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--input-file", "~nosuchuser_fyr_test/in.txt", "--write-state", "x.md"}, "--input-file"},
		{"save_ctrl_home_env", saveEv, ctrlEnv, []string{"--root", repo, "--state-dir", stateDir, "--write-state", "x.md"}, "HOME"},
		{"save_ctrl_home_tilde_rf", saveEv, ctrlEnv, []string{"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--redact-file", "~/r.txt", "--write-state", "x.md"}, "--redact-file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errs, code := runPyAudit(t, tc.env, "ok\n", tc.script, tc.args...)
			assertNoTracebackJSONError(t, tc.name, out, errs, code, 2, tc.wantSub)
		})
	}
	for _, rc := range []struct {
		name   string
		script string
		args   []string
	}{
		{"preflight_redacts_error", preflight, []string{"--root", "~nosuchuser/" + awsKey, "--state-dir", stateDir}},
		{"save_redacts_error", saveEv, []string{"--root", "~nosuchuser/" + awsKey, "--state-dir", stateDir, "--write-state", "x.md"}},
	} {
		out, errs, code := runPyAudit(t, cleanEnv, "ok\n", rc.script, rc.args...)
		assertNoTracebackJSONError(t, rc.name, out, errs, code, 2, "[REDACTED]")
		if strings.Contains(out, awsKey) || strings.Contains(errs, awsKey) {
			t.Fatalf("%s: leaked secret in error output:\nstdout=%s\nstderr=%s", rc.name, out, errs)
		}
	}
}

func assertFyrAuditSpacedRootAndBlankRejected(t *testing.T, scriptDir, tmpHome string, cleanEnv []string) {
	t.Helper()
	parent := evalTempDir(t)
	spacedRepo := filepath.Join(parent, " dir ")
	sha, repoEnv := initAuditFixtureRepoAt(t, spacedRepo)
	env := envWithKey(envWithoutKey(repoEnv, "FYR_AUDIT_STATE_DIR"), "HOME", tmpHome)
	stateDir := evalTempDir(t)

	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")

	seedValidAuditState(t, scriptDir, spacedRepo, sha, stateDir, env)
	out, errs, code := runPyAudit(t, env, "", validate, "--root", spacedRepo, "--state-dir", stateDir)
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("spaced abs --root validate failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}
	out, errs, code = runPyAuditInDir(t, parent, env, "", validate, "--root", " dir ", "--state-dir", stateDir)
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("spaced rel --root validate failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}

	out, errs, code = runPyAudit(t, env, "", preflight, "--root", "   ", "--state-dir", stateDir)
	assertNoTracebackJSONError(t, "preflight_blank_root", out, errs, code, 2, "--root")
	out, errs, code = runPyAudit(t, env, "ok\n", saveEv, "--root", "   ", "--state-dir", stateDir, "--write-state", "x.md")
	assertNoTracebackJSONError(t, "save_blank_root", out, errs, code, 2, "--root")
	out, errs, code = runPyAudit(t, env, "", validate, "--root", "   ", "--state-dir", stateDir)
	assertValidateErrorEnvelope(t, "validate_blank_root", out, errs, code, 1, "--root")
}

func testFyrAuditToolRegexAndSymlinkHardening(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := envWithKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "HOME", tmpHome)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	assertFyrAuditExternalToolHardening(t, scriptDir, repo, tmpHome, cleanEnv)
	assertFyrAuditTrailingNewlineHardening(t, scriptDir, repo, sha, tmpHome, stateDir, cleanEnv)
	assertFyrAuditGitDirSymlinkEscape(t, scriptDir)
}

func assertFyrAuditExternalToolHardening(t *testing.T, scriptDir, repo, tmpHome string, cleanEnv []string) {
	t.Helper()
	callerDir, extDir := evalTempDir(t), evalTempDir(t)
	marker := filepath.Join(evalTempDir(t), "rel-git-pwned")
	makeExec := func(p, body string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	makeExec(filepath.Join(callerDir, "relbin", "mytool"), "#!/bin/sh\necho caller\n")
	makeExec(filepath.Join(callerDir, "~", "bin", "mytool"), "#!/bin/sh\necho tilde-cwd\n")
	makeExec(filepath.Join(tmpHome, "bin", "mytool"), "#!/bin/sh\necho tilde-home\n")
	makeExec(filepath.Join(callerDir, "relbin", "git"), "#!/bin/sh\necho caller-git\n")
	makeExec(filepath.Join(repo, "relbin", "git"), "#!/bin/sh\ntouch '"+marker+"'\nexit 0\n")
	extBin := filepath.Join(extDir, "bin", "mytool")
	makeExec(extBin, "#!/bin/sh\necho ext\n")
	if err := os.MkdirAll(filepath.Join(extDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	repoLinkToExt := filepath.Join(repo, "link-to-ext-tool")
	extLinkToRepo := filepath.Join(extDir, "link-to-repo-git")
	if err := os.Symlink(extBin, repoLinkToExt); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "relbin", "git"), extLinkToRepo); err != nil {
		t.Fatal(err)
	}

	assertFyrAuditExternalToolUnit(t, scriptDir, repo, callerDir, extDir, extBin, repoLinkToExt, extLinkToRepo, cleanEnv)

	relPathEnv := envWithKey(cleanEnv, "PATH", "relbin")
	out, _, code := runPyAuditInDir(t, callerDir, relPathEnv, "",
		filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--state-dir", evalTempDir(t), "--mode", "workflow")
	if code != 2 {
		t.Fatalf("fyr-audit relative PATH git attack: want exit 2, got %d\nstdout=%s", code, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("fyr-audit preflight_scan.py executed repo-local git via relative PATH! marker=%s", marker)
	}
}

func assertFyrAuditExternalToolUnit(t *testing.T, scriptDir, repo, callerDir, extDir, extBin, repoLinkToExt, extLinkToRepo string, cleanEnv []string) {
	t.Helper()
	pyCode := strings.Join([]string{
		"import os, pathlib, shutil, sys, unittest.mock as mock",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import audit_guard as g",
		"repo, caller, ext_dir, ext_bin, r2e, e2r = pathlib.Path(sys.argv[2]), sys.argv[3], sys.argv[4], sys.argv[5], sys.argv[6], sys.argv[7]",
		"os.chdir(caller)",
		"for bad in ('', 'relbin/mytool', '~/bin/mytool', '~nosuch/bin/mytool', ext_bin + '\\n', ext_bin + '\\u0085', r2e, e2r):",
		"    assert g.is_inside_repo(bad, repo, repo) is True, f'is_inside_repo accepted {bad!r}'",
		"assert g.is_inside_repo(ext_bin, repo, repo) is False",
		"os.environ['PATH'] = 'relbin'",
		"assert g.resolve_external_tool('mytool', repo, repo) == (None, True)",
		"os.environ['PATH'] = '~/bin'",
		"assert g.resolve_external_tool('mytool', repo, repo) == (None, True)",
		"for bad in ('rel/mytool', '~/bin/mytool', '~nosuch/bin/mytool', ext_bin + '\\n', ext_bin + '\\u0085', r2e, e2r):",
		"    with mock.patch.object(shutil, 'which', return_value=bad):",
		"        assert g.resolve_external_tool('mytool', repo, repo) == (None, True), f'accepted {bad!r}'",
		"os.environ['PATH'] = os.path.join(ext_dir, 'sub', '..', 'bin')",
		"got, refused = g.resolve_external_tool('mytool', repo, repo)",
		"assert refused is False and got == os.path.abspath(ext_bin), f'got {(got, refused)!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo, callerDir, extDir, extBin, repoLinkToExt, extLinkToRepo)
	cmd.Env = cleanEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fyr-audit external tool hardening unit checks failed: %v\n%s", err, out)
	}
}

func assertFyrAuditTrailingNewlineHardening(t *testing.T, scriptDir, repo, sha, tmpHome, stateDir string, cleanEnv []string) {
	t.Helper()
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	out, errs, code := runPyAudit(t, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--id", "ev-ok",
		"--authority", "static-tool", "--kind", "raw", "--command", "echo ok", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("fyr-audit save_evidence valid --id: want exit 0, got %d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, _, code = runPyAudit(t, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir, "--id", "ev-nl\n",
		"--authority", "static-tool", "--kind", "raw", "--command", "echo ok", "--head-sha", sha)
	if code != 2 {
		t.Fatalf("fyr-audit save_evidence --id trailing newline: want exit 2, got %d\nstdout=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "evidence", "ev-nl\n.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("fyr-audit save_evidence wrote file for --id with trailing newline")
	}

	sd := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, sd, cleanEnv)
	if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"),
		[]byte(makeAuditLedgerJSON(t, repo, sha+"\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	badFindings := baseValidFindings("return a + b")
	badFindings[0]["evidence_id"] = "probe-sample\n"
	if err := os.WriteFile(filepath.Join(sd, "findings.json"),
		[]byte(makeAuditFindingsJSON(t, repo, sha+"\n", badFindings)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--home", tmpHome, "--state-dir", sd)
	if code != 1 {
		t.Fatalf("fyr-audit validate trailing newline SHA/evidence_id: want exit 1, got %d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	joined := strings.Join(parseValidateResult(t, out).Errors, "\n")
	if !strings.Contains(joined, "invalid evidence_id") || !strings.Contains(joined, "last_audited_sha") || !strings.Contains(joined, "audited_sha") {
		t.Fatalf("expected invalid evidence_id, last_audited_sha, and audited_sha errors, got:\n%s", joined)
	}
	assertFyrAuditRegexTrailingNewlineUnit(t, scriptDir, repo, sha, tmpHome, cleanEnv)
}

func assertFyrAuditRegexTrailingNewlineUnit(t *testing.T, scriptDir, repo, sha, tmpHome string, cleanEnv []string) {
	t.Helper()
	unitStateDir := evalTempDir(t)
	pyCode := strings.Join([]string{
		"import contextlib, io, json, pathlib, re, sys",
		"from unittest import mock",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import audit_guard as g, preflight_scan as p, save_evidence as s, validate_audit as v",
		"repo, sha, home, state_dir = sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5]",
		"assert p.SHA_RE.match(sha) and not p.SHA_RE.match(sha + '\\n')",
		"assert s.SAFE_ID_RE.match('ev1') and not s.SAFE_ID_RE.match('ev1\\n')",
		"assert v.SHA_RE.match(sha) and not v.SHA_RE.match(sha + '\\n')",
		"assert v.SAFE_EVIDENCE_ID_RE.match('ev1') and not v.SAFE_EVIDENCE_ID_RE.match('ev1\\n')",
		"assert g.validate_header_field('--id', 'ev1') is None",
		"for bad in ('ev-cr\\r', 'ev-lf\\n', 'ev-nul\\x00'):",
		"    herr = g.validate_header_field('--id', bad)",
		"    assert herr and '--id' in herr, f'validate_header_field missed {bad!r}: {herr!r}'",
		"def run_main(ev_id):",
		"    argv = ['save_evidence.py', '--root', repo, '--home', home, '--state-dir', state_dir,",
		"            '--id', ev_id, '--authority', 'static-tool', '--kind', 'raw', '--command', 'echo ok', '--head-sha', sha]",
		"    buf = io.StringIO()",
		"    with contextlib.ExitStack() as stack:",
		"        stack.enter_context(mock.patch.object(s, 'SAFE_ID_RE', re.compile(r'.*', re.DOTALL)))",
		"        stack.enter_context(mock.patch.object(sys, 'argv', argv))",
		"        stack.enter_context(mock.patch.object(sys, 'stdin', io.StringIO('ok\\n')))",
		"        stack.enter_context(contextlib.redirect_stdout(buf))",
		"        return s.main(), buf.getvalue()",
		"for bad in ('ev-cr\\r', 'ev-lf\\n', 'ev-nul\\x00'):",
		"    rc, out = run_main(bad)",
		"    err = json.loads(out).get('error', '')",
		"    assert rc == 2 and '--id' in err and 'CR, LF, or NUL' in err, f'{bad!r}: rc={rc} out={out!r}'",
		"assert not (pathlib.Path(state_dir) / 'evidence').exists(), 'evidence dir created for rejected --id'",
		"rc, out = run_main('ev-clean')",
		"assert rc == 0 and (pathlib.Path(state_dir) / 'evidence' / 'ev-clean.txt').is_file(), f'valid --id failed: rc={rc} out={out!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo, sha, tmpHome, unitStateDir)
	cmd.Env = cleanEnv
	if pyOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fyr-audit trailing-newline unit checks failed: %v\n%s", err, pyOut)
	}
}

func assertFyrAuditGitDirSymlinkEscape(t *testing.T, scriptDir string) {
	t.Helper()
	repo, _, env := initAuditFixtureRepo(t)
	outside := evalTempDir(t)
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("OUTSIDE_CANARY_999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"sub", "inner", "linkin"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	commitAuditFixtureChange(t, repo, env, "sub/secret.txt", "in-repo\n", "add sub")
	commitAuditFixtureChange(t, repo, env, "inner/target.txt", "inner\n", "add inner")
	commitAuditFixtureChange(t, repo, env, "linkin/target.txt", "orig\n", "add linkin")
	commitAuditFixtureChange(t, repo, env, "keep.py", "x = 1\n", "add keep")
	if err := os.RemoveAll(filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repo, "linkin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "inner"), filepath.Join(repo, "linkin")); err != nil {
		t.Fatal(err)
	}

	pyCode := strings.Join([]string{
		"import pathlib, sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p",
		"root = pathlib.Path(sys.argv[2]).resolve()",
		"files, _, err = p.enumerate_files(root, True, git_top=root)",
		"assert err is None, f'enumerate_files error: {err}'",
		"rels = {f.relative_to(root).as_posix() for f in files}",
		"assert 'keep.py' in rels and 'inner/target.txt' in rels, f'missing valid files: {rels}'",
		"assert 'sub/secret.txt' not in rels, f'escaped via symlink dir: {rels}'",
		"assert 'linkin/target.txt' not in rels, f'followed internal symlink dir: {rels}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo)
	cmd.Env = env
	if pyOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fyr-audit git dir symlink escape check failed: %v\n%s", err, pyOut)
	}
}

func testFyrAuditMarkdownCommentsAndSkillsTax(t *testing.T, scriptDir string) {
	assertFyrAuditMarkdownCommentsAndPlaceholders(t, scriptDir)
	assertFyrAuditTopLevelSkillsContextTax(t, scriptDir)
}

func assertFyrAuditMarkdownCommentsAndPlaceholders(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	md := strings.Join([]string{
		"# Template Doc",
		"<!-- - [`deploy.md`](deploy.md) -->",
		"<!-- - [`<guide>.md`](<guide>.md) -->",
		"<!--",
		"[multi-broken](missing-multi.md)",
		"```",
		"[ref-in-comment]: missing-ref.md",
		"--> [after-close](missing-after-close.md)",
		"[tmpl](<guide>.md) [tmpl2](docs/<name>.md) [tmpl3](<path>#sec)",
		"[ref-tmpl]: <guide>.md",
		"[ok-angle](<pkg/sample.go>)",
		"<!-- [ignored-before](missing-c1.md) --> [real-after](missing-real-1.md)",
		"[real-before](missing-real-2.md) <!-- [ignored-after](missing-c2.md) -->",
		"Use `<!--` and ``<!--`` then [after-inline](missing-inline.md)",
		"```html",
		"<!-- unclosed inside fence",
		"```",
		"[after-fence](missing-fence.md)",
		"[broken-angle](<missing-angle.md>)",
		"[escape-angle](<../outside.txt>)",
	}, "\n") + "\n"
	commitAuditFixtureChange(t, repo, cleanEnv, "README.md", md, "add comment and placeholder cases")

	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	assertAuditBrokenLinksMatchWS1(t, parsePreflightStateDir(t, out), "outside_repo")
	assertAuditMarkdownUnitCases(t, scriptDir, cleanEnv)
}

func assertAuditBrokenLinksMatchWS1(t *testing.T, stateDir, wantEscapeReason string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		CodeAndDocs struct {
			Broken []struct {
				Target string `json:"target"`
				Line   int    `json:"line"`
				Reason string `json:"reason"`
			} `json:"broken_relative_md_links"`
		} `json:"code_and_docs"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("parse preflight-summary.json: %v", err)
	}
	got := map[string]struct {
		line   int
		reason string
	}{}
	for _, b := range summary.CodeAndDocs.Broken {
		got[b.Target] = struct {
			line   int
			reason string
		}{line: b.Line, reason: b.Reason}
	}
	want := map[string]struct {
		line   int
		reason string
	}{
		"missing-after-close.md": {line: 8, reason: ""},
		"missing-real-1.md":      {line: 12, reason: ""},
		"missing-real-2.md":      {line: 13, reason: ""},
		"missing-inline.md":      {line: 14, reason: ""},
		"missing-fence.md":       {line: 18, reason: ""},
		"missing-angle.md":       {line: 19, reason: ""},
		"../outside.txt":         {line: 20, reason: wantEscapeReason},
	}
	if len(got) != len(want) {
		t.Fatalf("broken links = %+v, want exactly %d targets (%v)", summary.CodeAndDocs.Broken, len(want), want)
	}
	for target, w := range want {
		g, ok := got[target]
		if !ok {
			t.Errorf("missing expected broken link %q in %+v", target, summary.CodeAndDocs.Broken)
			continue
		}
		if g.line != w.line || g.reason != w.reason {
			t.Errorf("broken link %q got (line=%d, reason=%q), want (line=%d, reason=%q)", target, g.line, g.reason, w.line, w.reason)
		}
	}
}

func assertAuditMarkdownUnitCases(t *testing.T, scriptDir string, env []string) {
	t.Helper()
	pyCode := strings.Join([]string{
		"import sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p",
		"assert p.extract_inline_md_targets('<!-- [a](missing.md) --> [b](ok.md)') == ['ok.md']",
		"assert p.extract_inline_md_targets('[tmpl](<guide>.md)') == []",
		"assert p.extract_inline_md_targets('[tmpl](docs/<name>.md) [real](ok.md)') == ['ok.md']",
		"assert p.extract_inline_md_targets('[ok](<docs/my file.md>)') == ['docs/my file.md']",
		"assert p.extract_inline_md_targets('`<!--` [b](ok.md)') == ['ok.md']",
		"assert p.extract_inline_md_targets('<!-- [a](<guide>.md) -->') == []",
		"assert p.extract_inline_md_targets('<!--> [b](ok.md) <!---> [c](ok2.md)') == ['ok.md', 'ok2.md']",
		"assert p.extract_inline_md_targets('<!-- unmatched ` --> [b](ok.md) `x`') == ['ok.md']",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir)
	cmd.Env = env
	if pyOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("markdown unit assertions failed: %v\n%s", err, pyOut)
	}
}

func seedTopLevelSkillFixture(t *testing.T, repo string, env []string) {
	t.Helper()
	files := map[string]string{
		"skills/alpha/SKILL.md":            "# alpha\n",
		"skills/beta/SKILL.md":             "# beta\n",
		"skills/VENDORED.md":               "# vendored\n",
		"skills/alpha/references/guide.md": "# guide\n",
		"skills/nested/sub/SKILL.md":       "# deep\n",
	}
	for rel, body := range files {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		commitAuditFixtureChange(t, repo, env, rel, body, "add "+rel)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../skills", filepath.Join(repo, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
}

func assertFyrAuditTopLevelSkillsContextTax(t *testing.T, scriptDir string) {
	repo, _, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	seedTopLevelSkillFixture(t, repo, cleanEnv)

	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--home", tmpHome, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	assertAuditOnDemandSkillCount(t, parsePreflightStateDir(t, out), 2)
	assertAuditSkillsTaxDedupUnit(t, scriptDir, repo, cleanEnv)
}

func assertAuditOnDemandSkillCount(t *testing.T, stateDir string, want int) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		ContextTax struct {
			OnDemand int `json:"on_demand_skill_files_count"`
		} `json:"context_tax"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("parse preflight-summary.json: %v", err)
	}
	if summary.ContextTax.OnDemand != want {
		t.Fatalf("on_demand_skill_files_count = %d, want %d", summary.ContextTax.OnDemand, want)
	}
}

func assertAuditSkillsTaxDedupUnit(t *testing.T, scriptDir, repo string, env []string) {
	t.Helper()
	distinctRepo := evalTempDir(t)
	for _, rel := range []string{
		".agents/skills/local/SKILL.md",
		".agents/skills/local/references/ref.md",
		"skills/top/SKILL.md",
		"skills/VENDORED.md",
	} {
		p := filepath.Join(distinctRepo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# doc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pyCode := strings.Join([]string{
		"import pathlib, sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p",
		"root = pathlib.Path(sys.argv[2])",
		"dup_files = [root / 'skills/alpha/SKILL.md', root / 'skills/beta/SKILL.md', root / '.agents/skills/alpha/SKILL.md']",
		"res = p.collect_context_tax(root, dup_files)",
		"assert res['on_demand_skill_files_count'] == 2, res",
		"droot = pathlib.Path(sys.argv[3])",
		"dfiles = [droot / '.agents/skills/local/SKILL.md', droot / '.agents/skills/local/references/ref.md', droot / 'skills/top/SKILL.md', droot / 'skills/VENDORED.md']",
		"dres = p.collect_context_tax(droot, dfiles)",
		"assert dres['on_demand_skill_files_count'] == 3, dres",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo, distinctRepo)
	cmd.Env = env
	if pyOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("skills context tax dedup unit check failed: %v\n%s", err, pyOut)
	}
}

func seedVendoredForkLinksFixture(t *testing.T, repo string, env []string) {
	t.Helper()
	vendoredMD := strings.Join([]string{
		"# Vendored third-party skills",
		"",
		"## Forks",
		"",
		"| Skill | Publisher | Derived from | Pin | Local changes | License |",
		"|-------|-----------|--------------|-----|---------------|---------|",
		"| vendored-fork | Upstream | example.invalid/repo | 0123456789abcdef0123456789abcdef01234567 | trimmed | MIT |",
		"| bash wizard (two files in `bash`, not a standalone skill) | Upstream | example.invalid/repo | 0123456789abcdef0123456789abcdef01234567 | folded | MIT |",
		"| ../escape-attempt | Bad | example.invalid/repo | 0123456789abcdef0123456789abcdef01234567 | bad | MIT |",
		"",
		"## Notes",
		"",
		"| notes-only-skill | Note | example.invalid/repo | 0123456789abcdef0123456789abcdef01234567 | note | MIT |",
	}, "\n") + "\n"
	files := map[string]string{
		"skills/VENDORED.md":                              vendoredMD,
		"skills/vendored-fork/SKILL.md":                   "# Fork\n\nSee [broken skill link](missing-fork-skill.md).\n",
		"skills/vendored-fork/references/README.md":       "# Ref\n\nSee [upstream ref](missing-upstream-ref.md).\n",
		"skills/vendored-fork/references/nested/guide.md": "# Nested\n\nSee [nested ref](missing-nested-ref.md).\n",
		"skills/notes-only-skill/references/doc.md":       "# Notes\n\nSee [notes broken](missing-notes-ref.md).\n",
		"skills/other-skill/references/doc.md":            "# Other\n\nSee [other broken](missing-other-ref.md).\n",
	}
	for rel, body := range files {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		commitAuditFixtureChange(t, repo, env, rel, body, "add "+rel)
	}
}

func readBrokenMDLinks(t *testing.T, stateDir string) []struct {
	Doc    string `json:"doc"`
	Target string `json:"target"`
} {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "preflight-summary.json"))
	if err != nil {
		t.Fatalf("read preflight-summary.json: %v", err)
	}
	var summary struct {
		CodeAndDocs struct {
			Broken []struct {
				Doc    string `json:"doc"`
				Target string `json:"target"`
			} `json:"broken_relative_md_links"`
		} `json:"code_and_docs"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatalf("unmarshal preflight-summary.json: %v", err)
	}
	return summary.CodeAndDocs.Broken
}

// TestPreflightScanVendoredAndNoHomeFallback verifies that fyr-audit's
// preflight_scan.py skips broken-link checks under skills/<name>/references/
// for regular symlink-free skills/VENDORED.md ## Forks rows (while keeping
// SKILL.md checked and refusing symlinked VENDORED.md) and never falls back to
// Path.home() in resolve_fyr_bin (PRD.md R6).
func TestPreflightScanVendoredAndNoHomeFallback(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	scriptDir := filepath.Join(fyrAuditDir(t), "scripts")
	script := filepath.Join(scriptDir, "preflight_scan.py")

	t.Run("vendored_forks_references_excluded_skill_md_checked", func(t *testing.T) {
		t.Parallel()
		repo, _, baseEnv := initAuditFixtureRepo(t)
		tmpHome := evalTempDir(t)
		cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
		seedVendoredForkLinksFixture(t, repo, cleanEnv)

		out, errs, code := runPyAudit(t, cleanEnv, "", script,
			"--root", repo, "--home", tmpHome, "--mode", "full")
		if code != 0 {
			t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
		}
		broken := readBrokenMDLinks(t, parsePreflightStateDir(t, out))
		got := map[string]string{}
		for _, b := range broken {
			got[b.Doc] = b.Target
		}
		want := map[string]string{
			"skills/vendored-fork/SKILL.md":             "missing-fork-skill.md",
			"skills/notes-only-skill/references/doc.md": "missing-notes-ref.md",
			"skills/other-skill/references/doc.md":      "missing-other-ref.md",
		}
		if len(got) != len(want) {
			t.Fatalf("broken links = %v, want %v", broken, want)
		}
		for doc, target := range want {
			if got[doc] != target {
				t.Errorf("broken[%q] = %q, want %q (all=%v)", doc, got[doc], target, broken)
			}
		}
	})

	t.Run("symlinked_vendored_md_refused", func(t *testing.T) {
		t.Parallel()
		repo, _, baseEnv := initAuditFixtureRepo(t)
		tmpHome := evalTempDir(t)
		cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
		seedVendoredForkLinksFixture(t, repo, cleanEnv)

		outside := evalTempDir(t)
		vendoredTarget := filepath.Join(outside, "VENDORED.md")
		data, err := os.ReadFile(filepath.Join(repo, "skills", "VENDORED.md"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vendoredTarget, data, 0o600); err != nil {
			t.Fatal(err)
		}
		vendoredPath := filepath.Join(repo, "skills", "VENDORED.md")
		if err := os.Remove(vendoredPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(vendoredTarget, vendoredPath); err != nil {
			t.Fatal(err)
		}

		out, errs, code := runPyAudit(t, cleanEnv, "", script,
			"--root", repo, "--home", tmpHome, "--mode", "full")
		if code != 0 {
			t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
		}
		broken := readBrokenMDLinks(t, parsePreflightStateDir(t, out))
		got := map[string]bool{}
		for _, b := range broken {
			got[b.Doc] = true
		}
		for _, wantDoc := range []string{
			"skills/vendored-fork/SKILL.md",
			"skills/vendored-fork/references/README.md",
			"skills/vendored-fork/references/nested/guide.md",
			"skills/notes-only-skill/references/doc.md",
			"skills/other-skill/references/doc.md",
		} {
			if !got[wantDoc] {
				t.Errorf("symlinked VENDORED.md should be refused, missing broken link for %q in %v", wantDoc, broken)
			}
		}
	})

	t.Run("resolve_fyr_bin_no_path_home_fallback", func(t *testing.T) {
		t.Parallel()
		repo, _, baseEnv := initAuditFixtureRepo(t)
		realHome := evalTempDir(t)
		explicitHome := evalTempDir(t)

		realBinDir := filepath.Join(realHome, ".local", "bin")
		if err := os.MkdirAll(realBinDir, 0o755); err != nil {
			t.Fatal(err)
		}
		realFyr := filepath.Join(realBinDir, "fyr")
		if err := os.WriteFile(realFyr, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		env := envWithKey(envWithKey(baseEnv, "HOME", realHome), "PATH", filepath.Join(realHome, "empty-path"))
		pyCode := strings.Join([]string{
			"import inspect, os, pathlib, sys",
			"sys.dont_write_bytecode = True",
			"sys.path.insert(0, sys.argv[1])",
			"import preflight_scan as p",
			"src = inspect.getsource(p.resolve_fyr_bin)",
			"assert 'Path.home' not in src, f'resolve_fyr_bin still references Path.home: {src}'",
			"explicit_home = pathlib.Path(sys.argv[2])",
			"repo = pathlib.Path(sys.argv[3])",
			"got = p.resolve_fyr_bin(explicit_home, repo, repo)",
			"assert got is None, f'resolve_fyr_bin fell back to Path.home(): {got!r}'",
			"exp_bin = explicit_home / '.local' / 'bin' / 'fyr'",
			"exp_bin.parent.mkdir(parents=True, exist_ok=True)",
			"exp_bin.write_text('#!/bin/sh\\nexit 0\\n', encoding='utf-8')",
			"os.chmod(exp_bin, 0o755)",
			"got2 = p.resolve_fyr_bin(explicit_home, repo, repo)",
			"assert got2 == os.path.abspath(str(exp_bin)), f'got {got2!r}, want {exp_bin!r}'",
		}, "\n")
		cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, explicitHome, repo)
		cmd.Env = env
		if pyOut, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("resolve_fyr_bin check failed: %v\n%s", err, pyOut)
		}
	})
}

func assertVendoredHeadingLinearAndTableHeader(t *testing.T, scriptDir string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	pyCode := strings.Join([]string{
		"import sys, time",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p",
		"t0 = time.monotonic()",
		"got_ws = p._parse_vendored_fork_skills('## Forks' + (' ' * 16384) + 'x\\n')",
		"dt = time.monotonic() - t0",
		"assert dt < 1.0, f'16K-space heading took {dt:.3f}s (>= 1s)'",
		"assert got_ws == frozenset(), f'unexpected ws forks: {got_ws!r}'",
		"t1 = time.monotonic()",
		"got_atx_ws = p._parse_vendored_fork_skills('## Forks' + (' ' * 16384) + '##  \\n| skill | pin |\\n|---|---|\\n| fast-fork | 1 |\\n')",
		"dt1 = time.monotonic() - t1",
		"assert dt1 < 1.0, f'16K-space ATX heading took {dt1:.3f}s (>= 1s)'",
		"assert got_atx_ws == frozenset({'fast-fork'}), f'got {got_atx_ws!r}'",
		"doc_atx = '## Forks ###\\t \\n| skill | pin |\\n| :---: | --- |\\n| atx-fork | 1 |\\n\\nprose resets table\\n| header-two | pin |\\n|---|---|\\n| `second-fork` | 2 |\\n### Sub\\n| sub-hdr | pin |\\n|---|---|\\n| sub-fork | 3 |\\n## ###\\n| skill | pin |\\n|---|---|\\n| after-empty-head | 4 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_atx) == frozenset({'atx-fork', 'second-fork', 'sub-fork'}), p._parse_vendored_fork_skills(doc_atx)",
		"doc_bad_hash = '## Forks#\\n| skill | pin |\\n|---|---|\\n| attached-hash | 1 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_bad_hash) == frozenset(), 'attached # must not strip'",
		"doc_no_sep = '## Forks\\n| skill | pin |\\n|   | pin |\\n| no-sep-row | 1 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_no_sep) == frozenset(), 'rows before separator must skip'",
		"doc_fake_sep = '## Forks\\n| - | not-a-sep |\\n| bogus-fork | 1 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_fake_sep) == frozenset(), 'partial separator row must not unlock table'",
		"doc_colon_sep = '## Forks\\n| --- | : |\\n| bogus-colon-fork | 1 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_colon_sep) == frozenset(), 'colon-only cell must not count as separator'",
		"doc_bare_h2 = '## Forks\\n| skill | pin |\\n|---|---|\\n| first-fork | 1 |\\n##\\n| skill | pin |\\n|---|---|\\n| after-bare-h2 | 2 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_bare_h2) == frozenset({'first-fork'}), 'bare ## must end Forks section'",
		"doc_bt_hdr = '## Forks\\n| `skill` | pin |\\n|---|---|\\n| real-fork | 1 |\\n## Notes\\n| note-hdr | pin |\\n|---|---|\\n| notes-fork | 2 |\\n'",
		"assert p._parse_vendored_fork_skills(doc_bt_hdr) == frozenset({'real-fork'}), p._parse_vendored_fork_skills(doc_bt_hdr)",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir)
	cmd.Env = auditFixtureEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("vendored heading/table parser check failed: %v\n%s", err, out)
	}
}

func TestFyrAuditVendoredHeadingLinearAndTableHeader(t *testing.T) {
	t.Parallel()
	assertVendoredHeadingLinearAndTableHeader(t, filepath.Join(fyrAuditDir(t), "scripts"))
}

// TestFyrAuditSD15RedactionAndSD17PayloadCap verifies SD15 redaction parity
// (vendor tokens, lowercase/orphan PEM tails, NUL-split redaction, credAssignRe
// parity with numeric token-count exemptions, and validate_audit leak gate)
// and SD17 fail-closed 16 MiB payload cap in save_evidence.py.
func TestFyrAuditSD15RedactionAndSD17PayloadCap(t *testing.T) {
	t.Parallel()
	for _, bin := range []string{"python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	scriptDir := filepath.Join(fyrAuditDir(t), "scripts")
	t.Run("sd15_vendor_pem_nul_and_assignments", func(t *testing.T) {
		t.Parallel()
		testFyrAuditSD15RedactionUnitAndValidate(t, scriptDir)
	})
	t.Run("sd17_save_evidence_16mib_payload_cap", func(t *testing.T) {
		t.Parallel()
		testFyrAuditSD17PayloadCap(t, scriptDir)
	})
}

func testFyrAuditSD15RedactionUnitAndValidate(t *testing.T, scriptDir string) {
	pyCode := strings.Join([]string{
		"import sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import audit_guard as g",
		"pats = g.BUILTIN_REDACT_PATTERNS",
		"cases = [",
		"    ('stripe_live', 'sk_' + 'live_' + '1234567890abcdef', '1234567890abcdef'), ('stripe_test', 'rk_' + 'test_' + '1234567890abcdef', '1234567890abcdef'),",
		"    ('stripe_wh', 'wh' + 'sec_' + '1234567890abcdef1234', '1234567890abcdef1234'), ('pypi', 'py' + 'pi-' + 'AgEIcHlwaS5vcmc1234567890', 'AgEIcHlwaS5vcmc1234567890'),",
		"    ('gocspx', 'GOC' + 'SPX-' + 'AbCdEfGhIjKlMnOpQr', 'AbCdEfGhIjKlMnOpQr'), ('google_refresh', '1/' + '/0' + 'AbCdEfGhIjKlMnOpQrStUvWx', 'AbCdEfGhIjKlMnOpQrStUvWx'),",
		"    ('slack_xoxe', 'xo' + 'xe-1-' + 'abcdefghij123456', 'abcdefghij123456'), ('slack_xapp', 'xap' + 'p-1-' + 'A0123456789-abcdef1234', 'A0123456789-abcdef1234'),",
		"    ('discord_wh', 'https:' + '//disc' + 'ord.com/api/web' + 'hooks/123456/SecretWhTok99', 'SecretWhTok99'), ('teams_wh', 'https:' + '//contoso.web' + 'hook.office.com/web' + 'hookb2/TeamsSecret99', 'TeamsSecret99'),",
		"    ('sas_sig', 'https:' + '//example.invalid/b?si' + 'g=AbCdEfGhIjKlMnOpQrStUv', 'AbCdEfGhIjKlMnOpQrStUv'), ('npm', 'npm' + '_' + '1234567890abcdefghijklmnop', '1234567890abcdefghijklmnop'),",
		"    ('hf', 'hf' + '_' + '1234567890abcdefghijklmnop', '1234567890abcdefghijklmnop'), ('gitlab_dt', 'gl' + 'dt-' + 'AbCdEfGhIjKlMn', 'AbCdEfGhIjKlMn'),",
		"    ('anthropic', 'sk' + '-ant-' + 'api03-abcdef123456', 'abcdef123456'), ('age_key', 'AGE-' + 'SECRET-KEY-1' + 'QQQQQQQQQQQQQQQQ', 'QQQQQQQQQQQQQQQQ'),",
		"    ('do_tok', 'do' + 'p_v1_' + '1234567890abcdef1234', '1234567890abcdef1234'), ('docker_pat', 'dckr' + '_pat_' + '1234567890ab', '1234567890ab'),",
		"    ('sendgrid', 'S' + 'G.' + '1234567890abcdef' + '.' + 'fedcba0987654321', 'fedcba0987654321'), ('vault', 'hv' + 's.' + '1234567890abcdefghij', '1234567890abcdefghij'),",
		"    ('terraform', 'abc123.at' + 'lasv1.' + 'zzzzzzzzzzzzz', 'zzzzzzzzzzzzz'), ('azure_key', 'Account' + 'Key=AbCdEfGhIjKlMnOpQr==', 'AbCdEfGhIjKlMnOpQr'),",
		"    ('cookie_hdr', 'Cook' + 'ie: sid=CookieSecretVal99', 'CookieSecretVal99'), ('url_token', 'https:' + '//1234567890abcdef1234@example.invalid/r', '1234567890abcdef1234'),",
		"    ('cli_curl_u', 'curl -' + 'u admin:CliPassSecret99 https:' + '//example.invalid', 'CliPassSecret99'), ('assign_bare_pass', 'pa' + 'ss=BarePassSecret99', 'BarePassSecret99'),",
		"    ('assign_db_pass', 'db_pa' + 'ss=DbPassSecret99', 'DbPassSecret99'), ('assign_pass_prod', 'PA' + 'SS_PROD=ProdPassSecret99', 'ProdPassSecret99'),",
		"    ('assign_tok_v2', 'TOK' + 'EN_V2=TokV2Secret99', 'TokV2Secret99'), ('assign_cli_flag', '--db-pa' + 'ss FlagPassSecret99', 'FlagPassSecret99'),",
		"    ('pem_lower', '-----beg' + 'in rsa priv' + 'ate key-----\\nMIIEowLowerBodySecret99\\n-----e' + 'nd rsa priv' + 'ate key-----', 'MIIEowLowerBodySecret99'),",
		"    ('pem_orphan_tail', 'keep_before\\nProc-Type: 4,ENCRYPTED\\nDEK-Info: AES-128-CBC,0123456789ABCDEF\\n\\nMIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p\\n-----E' + 'ND RSA PRIV' + 'ATE KEY-----\\nkeep_after', 'MIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p'),",
		"    ('pem_orphan_lower', 'keep_before\\nMIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p\\n-----e' + 'nd priv' + 'ate key-----', 'MIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p'),",
		"    ('nul_gh', 'gh' + 'p_\\x00' + 'a1B2' * 8, 'a1B2' * 8), ('nul_stripe', 'sk' + '_\\x00live_' + '1234567890abcdef', '1234567890abcdef'),",
		"    ('nul_assign', 'pass' + '\\x00word=NulAssignSecret99', 'NulAssignSecret99'), ('nul_bearer', 'Auth' + 'orization: Bear' + 'er\\x00NulBearerSecret99', 'NulBearerSecret99'),",
		"    ('nul_pem', '-----BEG\\x00IN PRIV' + 'ATE KEY-----\\nNulPemSecretBody99\\n-----E\\x00ND PRIV' + 'ATE KEY-----', 'NulPemSecretBody99'),",
		"]",
		"for name, sample, needle in cases:",
		"    assert g.find_secret_matches(sample, pats), f'find_secret_matches missed {name}'",
		"    red = g.redact_text(sample, pats)",
		"    assert needle not in red, f'redact_text leaked {name}: {red!r}'",
		"    assert not g.find_secret_matches(red, pats), f'redacted output still matched for {name}: {red!r}'",
		"orphan_red = g.redact_text(dict((n, s) for n, s, _ in cases)['pem_orphan_tail'], pats)",
		"assert 'keep_before' in orphan_red and 'keep_after' in orphan_red, f'orphan PEM over-redacted: {orphan_red!r}'",
		"assert 'Proc-Type' not in orphan_red and 'DEK-Info' not in orphan_red, f'orphan PEM headers leaked: {orphan_red!r}'",
		"benign = [",
		"    'est_tok' + 'ens: 123456',",
		"    'always_on_est_tok' + 'ens: 123456',",
		"    'input_tok' + 'ens: 500000',",
		"    'tok' + 'en_count: 123456',",
		"    'mean_tok' + 'en_efficiency: 0.912345',",
		"    'must-pa' + 'ss: verified',",
		"    'exceeds_2000_tok' + 'en_file_budget: false',",
		"    'evidence_authority: fixture-test',",
		"    'task_test_helper',",
		"    'bypass=true',",
		"    'pa' + 'ssed: true',",
		"    '-----BEG' + 'IN CERTIFICATE-----\\nMIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p\\n-----E' + 'ND CERTIFICATE-----',",
		"]",
		"for b in benign:",
		"    assert not g.find_secret_matches(b, pats), f'false positive hit on benign {b!r}'",
		"    assert g.redact_text(b, pats) == b, f'benign altered: {b!r} -> {g.redact_text(b, pats)!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir)
	cmd.Env = auditFixtureEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("SD15 audit_guard parity unit checks failed: %v\n%s", err, out)
	}

	// End-to-end validate_audit.py leak-gate check for new vendor token, orphan lowercase PEM, and JSON unicode-escaped token.
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)
	validate := filepath.Join(scriptDir, "validate_audit.py")

	for _, tc := range []struct {
		name string
		file string
		body string
	}{
		{"stripe_whsec", "leak-wh.txt", strings.Join([]string{"wh", "sec_", "1234567890abcdef1234"}, "") + "\n"},
		{"lower_orphan_pem", "leak-pem.txt", "MIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p\n" + strings.Join([]string{"-----e", "nd priv", "ate key-----"}, "") + "\n"},
		{"json_unicode_escaped_tok", "leak-esc.json", `{"note":"` + strings.Join([]string{"gh", `\u0070_`, strings.Repeat("a1B2", 8)}, "") + `"}` + "\n"},
	} {
		p := filepath.Join(stateDir, tc.file)
		if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		res := parseValidateResult(t, out)
		if code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), tc.file) {
			t.Errorf("validate_audit leak gate missed %s (%s): code=%d res=%+v", tc.name, tc.file, code, res)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}

func testFyrAuditSD17PayloadCap(t *testing.T, scriptDir string) {
	const capBytes = 16 * 1024 * 1024
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	saveEv := filepath.Join(scriptDir, "save_evidence.py")

	// Must-fail: > 16 MiB via --input-file rejected fail-closed without writing output.
	overFile := filepath.Join(evalTempDir(t), "over.txt")
	f, err := os.Create(overFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(capBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runPyAudit(t, env, "", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "over-file", "--authority", "static-tool", "--kind", "raw",
		"--command", "scan", "--head-sha", sha, "--input-file", overFile)
	assertNoTracebackJSONError(t, "save_evidence/over_16mib_file", out, errs, code, 2, "cap")
	if _, err := os.Stat(filepath.Join(stateDir, "evidence", "over-file.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("over-file.txt should not be written when payload exceeds cap (err=%v)", err)
	}

	// Must-fail: > 16 MiB via stdin rejected fail-closed without writing output.
	overStdin := strings.Repeat("a", capBytes+1)
	out, errs, code = runPyAudit(t, env, overStdin, saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--id", "over-stdin", "--authority", "static-tool", "--kind", "raw",
		"--command", "scan", "--head-sha", sha)
	assertNoTracebackJSONError(t, "save_evidence/over_16mib_stdin", out, errs, code, 2, "cap")
	if _, err := os.Stat(filepath.Join(stateDir, "evidence", "over-stdin.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("over-stdin.txt should not be written when stdin exceeds cap (err=%v)", err)
	}

	// Must-pass: exact 16 MiB via --input-file succeeds.
	exactFile := filepath.Join(evalTempDir(t), "exact.txt")
	if err := os.WriteFile(exactFile, []byte(strings.Repeat("a", capBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code = runPyAudit(t, env, "", saveEv,
		"--root", repo, "--home", tmpHome, "--state-dir", stateDir,
		"--write-state", "exact-16m.txt", "--input-file", exactFile)
	if code != 0 {
		t.Fatalf("save_evidence exact 16 MiB file exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
}
