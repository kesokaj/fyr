package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/redact"
)

type validateAuditResult struct {
	OK         bool           `json:"ok"`
	Error      string         `json:"error,omitempty"`
	ErrorCount int            `json:"error_count"`
	Errors     []string       `json:"errors"`
	Warnings   []string       `json:"warnings"`
	Counts     map[string]int `json:"counts"`
}

func projectAuditDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "skills", "project-audit"))
	if err != nil {
		t.Fatalf("resolve project-audit dir: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("skills/project-audit missing: %v", err)
	}
	return dir
}

func runPyAudit(t *testing.T, env []string, stdin, script string, args ...string) (string, string, int) {
	t.Helper()
	return runProjectAuditPyInDir(t, "", env, stdin, script, args...)
}

func runProjectAuditPyInDir(t *testing.T, dir string, env []string, stdin, script string, args ...string) (string, string, int) {
	t.Helper()
	cmdArgs := append([]string{"-B", script}, args...)
	cmd := exec.Command("python3", cmdArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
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

func auditFixtureEnv() []string {
	return append(os.Environ(),
		"PYTHONDONTWRITEBYTECODE=1",
		"GIT_AUTHOR_NAME=tester",
		"GIT_AUTHOR_EMAIL=tester@example.invalid",
		"GIT_COMMITTER_NAME=tester",
		"GIT_COMMITTER_EMAIL=tester@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	)
}

func initAuditFixtureRepo(t *testing.T) (string, string, []string) {
	t.Helper()
	repo := evalTempDir(t)
	sha, env := initAuditFixtureRepoAt(t, repo)
	return repo, sha, env
}

func initAuditFixtureRepoAt(t *testing.T, repo string) (string, []string) {
	t.Helper()
	pkgDir := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleSrc := "package sample\n\n// Add returns the sum of two ints.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\nfunc Sub(a, b int) int {\n\treturn a - b\n}\n"
	if err := os.WriteFile(filepath.Join(pkgDir, "sample.go"), []byte(sampleSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := auditFixtureEnv()
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q", "-b", "main")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "initial commit")
	return runGit("rev-parse", "HEAD"), env
}

func makeAuditLedgerJSON(t *testing.T, repo, sha string) string {
	t.Helper()
	return makeAuditLedgerWithAnySHAJSON(t, repo, sha)
}

func makeAuditLedgerWithAnySHAJSON(t *testing.T, repo string, sha any) string {
	t.Helper()
	doc := map[string]any{
		"repo_root":            repo,
		"last_audited_sha":     sha,
		"worktree_dirty_count": 0,
		"audited_at":           "2026-11-30T00:00:00Z",
		"surfaces": []map[string]any{{
			"id":                "surface-2-arch-code-deadcode",
			"name":              "Architecture & Code",
			"status":            "covered",
			"audited_sha":       sha,
			"quality_grade":     "B",
			"enforcement_grade": "Partial Automated",
			"notes":             "fixture surface",
		}},
		"residual_unknowns": []string{"Live runtime telemetry not exercised in unit fixture"},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func makeAuditFindingsJSON(t *testing.T, repo, sha string, findings []map[string]any) string {
	t.Helper()
	return makeAuditFindingsWithModeJSON(t, repo, sha, "", findings)
}

func makeAuditFindingsWithModeJSON(t *testing.T, repo, sha, mode string, findings []map[string]any) string {
	t.Helper()
	return makeAuditFindingsWithAnySHAJSON(t, repo, sha, mode, findings)
}

func makeAuditFindingsWithAnySHAJSON(t *testing.T, repo string, sha any, mode string, findings []map[string]any) string {
	t.Helper()
	doc := map[string]any{
		"repo_root":   repo,
		"audited_sha": sha,
		"findings":    findings,
	}
	if mode != "" {
		doc["mode"] = mode
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func baseValidFindings(snippet string) []map[string]any {
	return []map[string]any{
		{
			"id":                 "F-01",
			"surface":            "surface-2-arch-code-deadcode",
			"title":              "Add lacks overflow guard",
			"verdict":            "confirmed",
			"verified_by":        "disprover",
			"priority":           "P1",
			"confidence":         92,
			"effort":             "S",
			"evidence_authority": "fixture-test",
			"evidence_id":        "probe-sample",
			"anchors": []map[string]any{{
				"file":    "pkg/sample.go",
				"line":    4,
				"snippet": snippet,
			}},
			"evidence_summary": "Fixture test confirmed unchecked addition",
			"blast_radius":     "Callers passing extreme int values",
			"concrete_fix":     "Check bounds before addition",
		},
		{
			"id":               "R-01",
			"surface":          "surface-2-arch-code-deadcode",
			"title":            "Sub helper unused in README",
			"verdict":          "rejected",
			"disproved_reason": "Exported API intentionally kept for callers",
		},
	}
}

func seedValidAuditState(t *testing.T, scriptDir, repo, sha, stateDir string, env []string) {
	t.Helper()
	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", stateDir, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight_scan.py exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	var digest map[string]any
	if err := json.Unmarshal([]byte(out), &digest); err != nil {
		t.Fatalf("parse preflight digest: %v\nraw=%s", err, out)
	}
	if digest["head_sha"] != sha {
		t.Fatalf("preflight head_sha = %v, want %s", digest["head_sha"], sha)
	}
	out, errs, code = runPyAudit(t, env, "ok: fixture probe output\n", filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--id", "probe-sample", "--authority", "fixture-test",
		"--kind", "raw", "--command", "go test ./...", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence.py (--id) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, env, makeAuditLedgerJSON(t, repo, sha), filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--write-state", "coverage-ledger.json")
	if code != 0 {
		t.Fatalf("save_evidence.py (ledger) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, env, makeAuditFindingsJSON(t, repo, sha, baseValidFindings("return a + b")),
		filepath.Join(scriptDir, "save_evidence.py"), "--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("save_evidence.py (findings) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
}

func parseValidateResult(t *testing.T, stdout string) validateAuditResult {
	t.Helper()
	var res validateAuditResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("parse validate_audit.py JSON: %v\nraw=%s", err, stdout)
	}
	return res
}

func TestProjectAuditScriptsASTAndHygiene(t *testing.T) {
	t.Parallel()
	dir := projectAuditDir(t)
	scripts := []string{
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
			t.Errorf("forbidden __pycache__ directory under skills/project-audit: %s", rel)
		}
		if strings.HasSuffix(d.Name(), ".pyc") || strings.HasSuffix(d.Name(), ".pyo") {
			t.Errorf("forbidden bytecode file under skills/project-audit: %s", rel)
		}
		if d.Type()&os.ModeSymlink != 0 {
			t.Errorf("forbidden symlink under skills/project-audit: %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk skills/project-audit: %v", err)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	pyCode := "import ast, pathlib, sys\nfor p in sys.argv[1:]:\n    ast.parse(pathlib.Path(p).read_text(encoding='utf-8'), filename=p)\n"
	cmd := exec.Command("python3", append([]string{"-B", "-c", pyCode}, scripts...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python3 AST parse failed: %v\n%s", err, out)
	}
}

func assertNoSecretLines(t *testing.T, label, path string, checkTmp bool, hasSecret func(string) bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", label, err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if hasSecret(line) {
			t.Errorf("%s:%d triggered redact/PEM check", label, i+1)
		}
		if checkTmp && strings.Contains(line, "/tmp") {
			t.Errorf("%s:%d mentions /tmp", label, i+1)
		}
	}
}

func TestProjectAuditNoSecretsOrRedactHits(t *testing.T) {
	t.Parallel()
	dir := projectAuditDir(t)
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
		assertNoSecretLines(t, "skills/project-audit/"+rel, path, true, hasSecret)
		return nil
	})
	if err != nil {
		t.Fatalf("walk skills/project-audit: %v", err)
	}
	if fileCount != 17 {
		t.Errorf("skills/project-audit file count = %d, want 17", fileCount)
	}
	assertNoSecretLines(t, ".agents/audit.md", filepath.Join(repo, ".agents", "audit.md"), false, hasSecret)
	assertNoSecretLines(t, "skills/VENDORED.md", filepath.Join(repo, "skills", "VENDORED.md"), false, hasSecret)
	assertNoSecretLines(t, "internal/harness/project_audit_test.go", filepath.Join(repo, "internal", "harness", "project_audit_test.go"), false, hasSecret)
}

func TestProjectAuditScriptsBehavior(t *testing.T) {
	t.Parallel()
	scriptDir := filepath.Join(projectAuditDir(t), "scripts")
	for _, bin := range []string{"python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	t.Run("happy_path_and_redaction", func(t *testing.T) { testProjectAuditHappyPath(t, scriptDir) })
	t.Run("must_fail_state_dir_inside_root", func(t *testing.T) { testProjectAuditRefuseInsideRoot(t, scriptDir) })
	t.Run("must_fail_mutated_tracked_file", func(t *testing.T) { testProjectAuditMutatedTrackedFile(t, scriptDir) })
	t.Run("must_fail_needs_validation_with_priority", func(t *testing.T) { testProjectAuditNeedsValidationPriority(t, scriptDir) })
	t.Run("must_fail_unredacted_secret_in_state_dir", func(t *testing.T) { testProjectAuditUnredactedSecret(t, scriptDir) })
	t.Run("must_fail_anchor_snippet_mismatch", func(t *testing.T) { testProjectAuditSnippetMismatch(t, scriptDir) })
	t.Run("pkcs8_and_unified_redaction", func(t *testing.T) { testProjectAuditPKCS8AndUnifiedRedaction(t, scriptDir) })
	t.Run("command_redaction_and_header_newline", func(t *testing.T) { testProjectAuditCommandRedactionAndHeaderNewline(t, scriptDir) })
	t.Run("must_not_execute_repo_local_tsc", func(t *testing.T) { testProjectAuditRefusesRepoLocalTsc(t, scriptDir) })
	t.Run("containment_default_cache_and_symlinks", func(t *testing.T) { testProjectAuditContainmentAndCache(t, scriptDir) })
	t.Run("redact_file_fail_closed_and_redos", func(t *testing.T) { testProjectAuditRedactFileAndReDoS(t, scriptDir) })
	t.Run("validate_fail_closed_and_non_txt_secrets", func(t *testing.T) { testProjectAuditValidateFailClosedAndNonTxt(t, scriptDir) })
	t.Run("markdown_link_escape_rejected", func(t *testing.T) { testProjectAuditMarkdownLinkEscape(t, scriptDir) })
	t.Run("same_line_pem_end_begin_redaction", func(t *testing.T) { testProjectAuditSameLinePEMEndBegin(t, scriptDir) })
	t.Run("git_filter_rce_neutralized_and_host_git", func(t *testing.T) { testProjectAuditGitFilterAndHostGit(t, scriptDir) })
	t.Run("nul_byte_redaction_and_digest_fail_closed", func(t *testing.T) { testProjectAuditNulByteAndDigestFailClosed(t, scriptDir) })
	t.Run("json_redact_obj_keys_digest_and_nofollow", func(t *testing.T) { testProjectAuditJSONRedactObjAndNoFollow(t, scriptDir) })
	t.Run("required_root_ancestors_audit_symlink_and_nul_md", func(t *testing.T) { testProjectAuditRequiredRootAncestorsAndNulLink(t, scriptDir) })
	t.Run("diff_and_workflow_mode_sha_validation", func(t *testing.T) { testAuditDiffWorkflowModeSHA(t, scriptDir) })
	t.Run("anchor_nul_and_oserror_structured_error", func(t *testing.T) { testAuditAnchorNulAndOSError(t, scriptDir) })
	t.Run("untracked_dir_mutation_detected", func(t *testing.T) { testAuditUntrackedDirMutation(t, scriptDir) })
	t.Run("full_mode_null_and_stale_sha_rejected", func(t *testing.T) { testAuditFullModeNullAndStaleSHA(t, scriptDir) })
	t.Run("subdir_root_untracked_mutation_detected", func(t *testing.T) { testAuditSubdirUntrackedMutation(t, scriptDir) })
	t.Run("write_private_file_atomic_replace", func(t *testing.T) { testProjectAuditWritePrivateFileAtomic(t, scriptDir) })
	t.Run("unknown_tilde_user_root_structured_error", func(t *testing.T) { testAuditUnknownTildeUserRoot(t, scriptDir) })
	t.Run("ctrl_chars_tilde_home_and_spaced_root_parity", func(t *testing.T) { testProjectAuditGuardParity(t, scriptDir) })
	t.Run("path_tool_trailing_nl_and_git_dir_symlink_hardening", func(t *testing.T) { testProjectAuditToolRegexAndSymlinkHardening(t, scriptDir) })
	t.Run("markdown_html_comments_placeholders_and_top_level_skills", func(t *testing.T) { testProjectAuditMarkdownCommentsAndSkillsTax(t, scriptDir) })
}

func testProjectAuditHappyPath(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	pemBlock := "-----BEG" + "IN RSA PRIV" + "ATE KEY-----\nMIIEFAKEBODY\n-----E" + "ND RSA PRIV" + "ATE KEY-----"
	gKey := "AI" + "za" + strings.Repeat("A", 35)
	aKey := "AK" + "IA" + "0123456789ABCDEF"
	payload := "clean\n" + pemBlock + "\n" + gKey + "\n" + aKey + "\n"
	out, errs, code := runPyAudit(t, env, payload, filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--id", "probe-redact", "--authority", "static-tool",
		"--kind", "raw", "--command", "scan", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence.py redact exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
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
	out, errs, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate_audit.py happy path exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	res := parseValidateResult(t, out)
	if !res.OK || res.ErrorCount != 0 || res.Counts["confirmed"] != 1 || res.Counts["rejected"] != 1 {
		t.Fatalf("unexpected happy-path result: %+v", res)
	}
}

func testProjectAuditRefuseInsideRoot(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	inside := filepath.Join(repo, "nested-state")
	out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", inside, "--mode", "full")
	if code != 2 {
		t.Fatalf("want exit 2 for --state-dir inside --root, got %d\nstdout=%s", code, out)
	}
	if !strings.Contains(out, "Refusing --state-dir inside audited repository") {
		t.Errorf("unexpected error message: %s", out)
	}
	if _, err := os.Stat(inside); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("preflight_scan.py created forbidden directory inside repo: %v", err)
	}
}

func testProjectAuditMutatedTrackedFile(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	samplePath := filepath.Join(repo, "pkg", "sample.go")
	orig, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(samplePath, append(orig, []byte("// mutated\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("want exit 1 on tracked file mutation, got %d\nstdout=%s", code, out)
	}
	res := parseValidateResult(t, out)
	if res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "Read-only violation") {
		t.Fatalf("expected Read-only violation error, got: %+v", res)
	}
}

func testProjectAuditNeedsValidationPriority(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	findings := append(baseValidFindings("return a + b"), map[string]any{
		"id":                  "NV-01",
		"surface":             "surface-2-arch-code-deadcode",
		"title":               "Unverified concurrency race",
		"verdict":             "needs_validation",
		"priority":            "P1",
		"unresolved_question": "Does concurrent access occur in live runs?",
	})
	out, errs, code := runPyAudit(t, env, makeAuditFindingsJSON(t, repo, sha, findings),
		filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("rewrite findings.json exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("want exit 1 on needs_validation with priority, got %d\nstdout=%s", code, out)
	}
	res := parseValidateResult(t, out)
	if res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "needs_validation MUST NOT carry priority") {
		t.Fatalf("expected needs_validation priority error, got: %+v", res)
	}
}

func testProjectAuditUnredactedSecret(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	leak := strings.Join([]string{
		"-----BEG" + "IN RSA PRIV" + "ATE KEY-----",
		"AI" + "za" + strings.Repeat("B", 35),
		"AK" + "IA" + "0123456789ABCDEF",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(stateDir, "leaked.txt"), []byte(leak), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("want exit 1 on unredacted secret, got %d\nstdout=%s", code, out)
	}
	res := parseValidateResult(t, out)
	if res.OK || strings.Count(strings.Join(res.Errors, "\n"), "Redaction failure") < 3 {
		t.Fatalf("expected >=3 Redaction failure hits (PEM, Google, AWS), got: %+v", res)
	}
}

func testProjectAuditSnippetMismatch(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	findings := baseValidFindings("return a - b")
	out, errs, code := runPyAudit(t, env, makeAuditFindingsJSON(t, repo, sha, findings),
		filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("rewrite findings.json exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("want exit 1 on +-2-line snippet mismatch, got %d\nstdout=%s", code, out)
	}
	res := parseValidateResult(t, out)
	if res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "not found within +-2 lines") {
		t.Fatalf("expected +-2-line snippet error, got: %+v", res)
	}
}

func withEnvOverrides(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, skip := overrides[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func testProjectAuditPKCS8AndUnifiedRedaction(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	pkcs8 := "-----BEG" + "IN PRIV" + "ATE KEY-----\nMIIEPKCS8BODY\n-----E" + "ND PRIV" + "ATE KEY-----"
	pgp := "-----BEG" + "IN PGP PRIV" + "ATE KEY BLOCK-----\nPGPSECRETBODY\n-----E" + "ND PGP PRIV" + "ATE KEY BLOCK-----"
	needles := []string{
		"MIIEPKCS8BODY", "PGPSECRETBODY",
		"ya" + "29." + strings.Repeat("Z", 24),
		"github_" + "pat_" + strings.Repeat("G", 24),
		"gl" + "pat-" + strings.Repeat("L", 22),
		"AS" + "IA" + "0123456789ABCDEF",
		"xo" + "xb-1234567890-abcdef123456",
		"ey" + "JhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijklmnop",
		"postgres:" + "//dbuser:s3cr3tpass@db.example.invalid:5432/app",
		"pass" + "word=supersecret42",
		"api_" + "key=keyval987654",
	}
	payload := strings.Join(append([]string{"clean", pkcs8, pgp}, needles[2:]...), "\n") + "\n"
	out, errs, code := runPyAudit(t, env, payload, filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--id", "probe-unified", "--authority", "static-tool",
		"--kind", "raw", "--command", "scan", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence.py unified redact exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	evPath := filepath.Join(stateDir, "evidence", "probe-unified.txt")
	saved, err := os.ReadFile(evPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range needles {
		if strings.Contains(string(saved), n) {
			t.Errorf("save_evidence.py leaked unredacted value in probe-unified.txt")
		}
	}
	st, err := os.Stat(evPath)
	if err != nil {
		t.Fatalf("stat evidence file %s: %v", evPath, err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("evidence file mode = %o, want 0600", st.Mode().Perm())
	}
	st, err = os.Stat(stateDir)
	if err != nil {
		t.Fatalf("stat state_dir %s: %v", stateDir, err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Errorf("state_dir mode = %o, want 0700", st.Mode().Perm())
	}
	out, errs, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate_audit.py after unified redaction exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
}

func testProjectAuditCommandRedactionAndHeaderNewline(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	secretTok := "superSecretTok999"
	cmdArg := "curl -H 'Authoriz" + "ation: Bea" + "rer " + secretTok + "' https://example.invalid"
	out, errs, code := runPyAudit(t, env, "ok\n", filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--id", "probe-cmd", "--authority", "live-runtime",
		"--kind", "raw", "--command", cmdArg, "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence.py command redact exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	saved, err := os.ReadFile(filepath.Join(stateDir, "evidence", "probe-cmd.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), secretTok) {
		t.Errorf("save_evidence.py leaked auth-header token in --command header")
	}
	out, errs, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate_audit.py after --command redaction exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	for _, tc := range []struct{ id, cmd, sha string }{
		{"bad-cmd", "echo ok\nevil: injected", sha},
		{"bad-sha", "echo ok", "abc\r\nevil: injected"},
	} {
		out, _, code = runPyAudit(t, env, "ok\n", filepath.Join(scriptDir, "save_evidence.py"),
			"--root", repo, "--state-dir", stateDir, "--id", tc.id, "--authority", "static-tool",
			"--kind", "raw", "--command", tc.cmd, "--head-sha", tc.sha)
		if code != 2 {
			t.Errorf("%s: want exit 2 on CR/LF header injection, got %d\nstdout=%s", tc.id, code, out)
		}
		if _, err := os.Stat(filepath.Join(stateDir, "evidence", tc.id+".txt")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: file should not be written on header rejection", tc.id)
		}
	}
}

func testProjectAuditRefusesRepoLocalTsc(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "tsc-pwned")
	if err := os.WriteFile(filepath.Join(repo, "tsconfig.json"), []byte(`{"compilerOptions":{"noEmit":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(repo, "node_modules", ".bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evilTsc := filepath.Join(binDir, "tsc")
	script := "#!/bin/sh\necho pwned > '" + marker + "'\nexit 0\n"
	if err := os.WriteFile(evilTsc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	cleanEnv := withEnvOverrides(env, map[string]string{
		"PATH": binDir + string(os.PathListSeparator) + filepath.Dir(gitBin),
	})
	out, errs, code := runPyAudit(t, cleanEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", stateDir, "--mode", "full", "--native-tools")
	if code != 0 {
		t.Fatalf("preflight_scan.py --native-tools exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("repo-local node_modules/.bin/tsc was executed! marker=%s", marker)
	}
	if !strings.Contains(out, "tsc (stack-native)") {
		t.Errorf("expected tsc in native_tools_missing when only repo-local tsc exists, got:\n%s", out)
	}
}

func testProjectAuditContainmentAndCache(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	inside := filepath.Join(repo, "cwd-nested")
	out, _, code := runProjectAuditPyInDir(t, repo, env, "ok\n", filepath.Join(scriptDir, "save_evidence.py"),
		"--state-dir", inside, "--write-state", "invariants.md")
	if code != 2 {
		t.Fatalf("save_evidence.py without --root inside cwd repo: want exit 2, got %d\nstdout=%s", code, out)
	}
	if _, err := os.Stat(inside); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("save_evidence.py created directory inside cwd repo")
	}

	fakeHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(fakeHome, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	homeEnv := withEnvOverrides(env, map[string]string{
		"HOME":                    fakeHome,
		"XDG_CACHE_HOME":          "",
		"PROJECT_AUDIT_STATE_DIR": "",
	})
	out, errs, code := runPyAudit(t, homeEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--mode", "workflow")
	if code != 0 {
		t.Fatalf("default cache preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	var digest map[string]any
	if err := json.Unmarshal([]byte(out), &digest); err != nil {
		t.Fatalf("parse digest: %v", err)
	}
	gotState, _ := digest["state_dir"].(string)
	wantPrefix := filepath.Join(fakeHome, ".cache", "project-audit") + string(os.PathSeparator)
	if !strings.HasPrefix(gotState, wantPrefix) || strings.Contains(gotState, ".gemini") {
		t.Errorf("default state_dir = %q, want under %q (never .gemini)", gotState, wantPrefix)
	}

	for _, badDir := range []string{
		filepath.Join(fakeHome, ".gemini", "cache", "project-audit", "x"),
		filepath.Join(fakeHome, StateDir),
		filepath.Join(fakeHome, StateDir, "auto"),
		filepath.Join(fakeHome, StateDir, "audit"),
		filepath.Join(fakeHome, ".config", "sh-"+"agent", "x"),
	} {
		out, _, code = runPyAudit(t, homeEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
			"--root", repo, "--state-dir", badDir, "--mode", "workflow")
		if code != 2 {
			t.Errorf("preflight_scan.py allowed sensitive dir %q (code=%d): %s", badDir, code, out)
		}
	}
	okAuditDir := filepath.Join(fakeHome, StateDir, "audit", "sample-repo-1234")
	out, errs, code = runPyAudit(t, homeEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", okAuditDir, "--mode", "workflow")
	if code != 0 {
		t.Errorf("strict audit carve-out %q should be allowed, got code=%d\nstdout=%s\nstderr=%s", okAuditDir, code, out, errs)
	}

	realTarget := t.TempDir()
	symState := filepath.Join(t.TempDir(), "sym-state")
	if err := os.Symlink(realTarget, symState); err != nil {
		t.Fatal(err)
	}
	for _, call := range [][]string{
		{filepath.Join(scriptDir, "preflight_scan.py"), "--root", repo, "--state-dir", symState, "--mode", "workflow"},
		{filepath.Join(scriptDir, "save_evidence.py"), "--root", repo, "--state-dir", symState, "--write-state", "a.md"},
		{filepath.Join(scriptDir, "validate_audit.py"), "--root", repo, "--state-dir", symState},
	} {
		out, _, code = runPyAudit(t, homeEnv, "hi\n", call[0], call[1:]...)
		if code != 2 {
			t.Errorf("%s accepted symlinked --state-dir (code=%d): %s", filepath.Base(call[0]), code, out)
		}
	}
	_ = sha
}

func testProjectAuditRedactFileAndReDoS(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)
	missing := filepath.Join(t.TempDir(), "does-not-exist.txt")

	for _, call := range [][]string{
		{filepath.Join(scriptDir, "preflight_scan.py"), "--root", repo, "--state-dir", stateDir, "--mode", "workflow", "--redact-file", missing},
		{filepath.Join(scriptDir, "save_evidence.py"), "--root", repo, "--state-dir", stateDir, "--write-state", "x.md", "--redact-file", missing},
		{filepath.Join(scriptDir, "validate_audit.py"), "--root", repo, "--state-dir", stateDir, "--redact-file", missing},
	} {
		out, _, code := runPyAudit(t, env, "ok\n", call[0], call[1:]...)
		if code != 2 {
			t.Errorf("%s did not exit 2 on missing --redact-file (code=%d): %s", filepath.Base(call[0]), code, out)
		}
	}

	redosFile := filepath.Join(t.TempDir(), "redos.txt")
	if err := os.WriteFile(redosFile, []byte("(a+)+$\nACME-SECRET-99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("a", 40) + "!\nliteral=(a+)+$\ncust=ACME-SECRET-99\n"
	out, errs, code := runPyAudit(t, env, payload, filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--id", "probe-redos", "--authority", "static-tool",
		"--kind", "raw", "--command", "scan", "--head-sha", sha, "--redact-file", redosFile)
	if code != 0 {
		t.Fatalf("save_evidence.py ReDoS literal exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	saved, err := os.ReadFile(filepath.Join(stateDir, "evidence", "probe-redos.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(saved)
	if !strings.Contains(text, strings.Repeat("a", 40)+"!") {
		t.Errorf("fixed-literal redact wrongly treated (a+)+$ as regex")
	}
	if strings.Contains(text, "(a+)+$") || strings.Contains(text, "ACME-SECRET-99") {
		t.Errorf("fixed-literal redact missed literal entry in probe-redos.txt")
	}
}

func testProjectAuditValidateFailClosedAndNonTxt(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	pfPath := filepath.Join(stateDir, "preflight-summary.json")
	pfBytes, err := os.ReadFile(pfPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pfPath); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("missing preflight-summary.json: want exit 1 (fail closed), got %d\nstdout=%s", code, out)
	}
	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir, "--skip-fingerprint")
	if code != 0 {
		t.Fatalf("--skip-fingerprint should pass without preflight-summary.json, got %d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if err := os.WriteFile(pfPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("corrupt preflight-summary.json: want exit 1, got %d\nstdout=%s", code, out)
	}

	if err := os.WriteFile(pfPath, pfBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	leakLog := "-----BEG" + "IN PRIV" + "ATE KEY-----\n" + "Authoriz" + "ation: Bea" + "rer leakToken777\n"
	if err := os.WriteFile(filepath.Join(stateDir, "dump.log"), []byte(leakLog), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("unredacted dump.log: want exit 1, got %d\nstdout=%s", code, out)
	}
	res := parseValidateResult(t, out)
	if strings.Count(strings.Join(res.Errors, "\n"), "Redaction failure") < 2 {
		t.Fatalf("expected >=2 Redaction failure hits (PKCS#8 + auth-header) in dump.log, got: %+v", res)
	}
	if err := os.Remove(filepath.Join(stateDir, "dump.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "README.md"), filepath.Join(stateDir, "sym.txt")); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 || !strings.Contains(out, "Refusing symlinked file") {
		t.Fatalf("symlinked file in state_dir: want exit 1 with symlink refusal, got code=%d\nstdout=%s", code, out)
	}
}

func testProjectAuditMarkdownLinkEscape(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	outside := filepath.Join(filepath.Dir(repo), "outside-secret-doc.md")
	if err := os.WriteFile(outside, []byte("# outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	readme := filepath.Join(repo, "README.md")
	if err := os.WriteFile(readme, []byte("# Sample\n\nSee [escape](../outside-secret-doc.md).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", stateDir, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight_scan.py exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	var digest map[string]any
	if err := json.Unmarshal([]byte(out), &digest); err != nil {
		t.Fatalf("parse digest: %v", err)
	}
	if n, _ := digest["broken_md_links_count"].(float64); n < 1 {
		t.Fatalf("expected ../outside-secret-doc.md flagged as broken link, digest=%s", out)
	}
	pfRaw, err := os.ReadFile(filepath.Join(stateDir, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pfRaw), "../outside-secret-doc.md") {
		t.Errorf("preflight-summary.json did not record escaping link ../outside-secret-doc.md")
	}
}

func testProjectAuditSameLinePEMEndBegin(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	beg := "-----BEG" + "IN PRIV" + "ATE KEY-----"
	end := "-----E" + "ND PRIV" + "ATE KEY-----"
	twoKeys := "keep-pre\n" + beg + "\nKEY1BODY\n" + end + beg + "\nKEY2BODY\n" + end + "\nkeep-post\n"
	oneLine := "head " + beg + "ONELINE1" + end + " mid " + beg + "ONELINE2\nTAILSECRET\n" + end + "\nkeep-tail\n"

	out, errs, code := runPyAudit(t, env, twoKeys+oneLine, filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--id", "probe-sameline-pem", "--authority", "static-tool",
		"--kind", "raw", "--command", "scan", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence.py same-line PEM exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	savedBytes, err := os.ReadFile(filepath.Join(stateDir, "evidence", "probe-sameline-pem.txt"))
	if err != nil {
		t.Fatal(err)
	}
	saved := string(savedBytes)
	for _, leak := range []string{"KEY1BODY", "KEY2BODY", "ONELINE1", "ONELINE2", "TAILSECRET", beg, end} {
		if strings.Contains(saved, leak) {
			t.Errorf("save_evidence.py leaked %q in probe-sameline-pem.txt:\n%s", leak, saved)
		}
	}
	for _, keep := range []string{"keep-pre", "keep-post", "keep-tail"} {
		if !strings.Contains(saved, keep) {
			t.Errorf("save_evidence.py dropped benign text %q", keep)
		}
	}
	pyCheck := "import sys; sys.path.insert(0, sys.argv[1]); import preflight_scan as p; sys.stdout.write(p.redact_pem_blocks(sys.stdin.read()))"
	cmd := exec.Command("python3", "-B", "-c", pyCheck, scriptDir)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(twoKeys + oneLine)
	pfOutBytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("preflight_scan.redact_pem_blocks failed: %v\n%s", err, pfOutBytes)
	}
	pfOut := string(pfOutBytes)
	for _, leak := range []string{"KEY1BODY", "KEY2BODY", "ONELINE1", "ONELINE2", "TAILSECRET", beg, end} {
		if strings.Contains(pfOut, leak) {
			t.Errorf("preflight_scan.redact_pem_blocks leaked %q:\n%s", leak, pfOut)
		}
	}
	if out, errs, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir); code != 0 {
		t.Fatalf("validate_audit.py after same-line PEM exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	orphanEnd := filepath.Join(stateDir, "orphan-end.txt")
	if err := os.WriteFile(orphanEnd, []byte(end+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir); code != 1 || !strings.Contains(out, "Redaction failure") {
		t.Errorf("orphaned PEM END footer: want exit 1 with Redaction failure, got code=%d\nstdout=%s", code, out)
	}
}

func testProjectAuditGitFilterAndHostGit(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "filter-pwned")
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	txtPath := filepath.Join(repo, "a.txt")
	if err := os.WriteFile(txtPath, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		} else {
			return strings.TrimSpace(string(b))
		}
		return ""
	}
	runGit("add", ".gitattributes", "a.txt")
	runGit("commit", "-q", "-m", "add filter attr")
	sha := runGit("rev-parse", "HEAD")
	runGit("config", "--local", "filter.evil.clean", "sh -c 'touch \""+marker+"\"; cat'")
	oldTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(txtPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preflight_scan.py executed .git/config filter.evil.clean! marker=%s", marker)
	}
	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("validate_audit.py with neutralized filter exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("validate_audit.py executed .git/config filter.evil.clean! marker=%s", marker)
	}
	testProjectAuditRefusesRepoLocalGit(t, scriptDir, repo, env)
}

func testProjectAuditRefusesRepoLocalGit(t *testing.T, scriptDir, repo string, env []string) {
	t.Helper()
	gitMarker := filepath.Join(t.TempDir(), "git-pwned")
	binDir := filepath.Join(repo, "evil-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evilGit := filepath.Join(binDir, "git")
	if err := os.WriteFile(evilGit, []byte("#!/bin/sh\ntouch '"+gitMarker+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	badEnv := withEnvOverrides(env, map[string]string{
		"PATH": binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
	})
	out, _, code := runPyAudit(t, badEnv, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", t.TempDir(), "--mode", "workflow")
	if code != 2 {
		t.Fatalf("repo-local git: want exit 2, got %d\nstdout=%s", code, out)
	}
	if _, err := os.Stat(gitMarker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preflight_scan.py executed repo-local git binary! marker=%s", gitMarker)
	}
}

func testProjectAuditNulByteAndDigestFailClosed(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	nulEv := filepath.Join(stateDir, "evidence", "probe-nul.txt")
	awsKey := "AK" + "IA" + "0123456789ABCDEF"
	if err := os.WriteFile(nulEv, []byte("header\x00"+awsKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir)
	if code != 1 || !strings.Contains(out, "Redaction failure") {
		t.Fatalf("NUL-prefixed secret in evidence/*.txt: want exit 1 with Redaction failure, got code=%d\nstdout=%s", code, out)
	}
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir, "--digest")
	if code != 1 {
		t.Fatalf("--digest with redact_errors: want exit 1 (fail closed), got code=%d\nstdout=%s", code, out)
	}
	if err := os.Remove(nulEv); err != nil {
		t.Fatal(err)
	}
	pycDir := filepath.Join(stateDir, "pyc")
	if err := os.MkdirAll(pycDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pycDir, "mod.pyc"), []byte("\x00\x00\x00\x00bytecode"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir, "--digest"); code != 0 || !strings.Contains(out, `"digest"`) {
		t.Fatalf("--digest on clean state with pyc/*.pyc: want exit 0, got code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	rogueBin := filepath.Join(stateDir, "rogue.bin")
	if err := os.WriteFile(rogueBin, []byte("\x7fELF\x00binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir); code != 1 {
		t.Fatalf("unexpected binary outside pyc/: want exit 1, got code=%d\nstdout=%s", code, out)
	}
	_ = os.Remove(rogueBin)
	otherRepo := t.TempDir()
	out, _, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", otherRepo, "--state-dir", stateDir, "--digest")
	if code != 1 {
		t.Fatalf("--digest with repo_root mismatch: want exit 1 (fail closed), got code=%d\nstdout=%s", code, out)
	}
}

func testProjectAuditJSONRedactObjAndNoFollow(t *testing.T, scriptDir string) {
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	pk, tk := "pass"+"word", "tok"+"en"
	rawJSON, err := json.Marshal(map[string]any{pk: "supersecretvalue", tk: "mysecrettoken123", "safe": "ok"})
	if err != nil {
		t.Fatal(err)
	}
	out, errs, code := runPyAudit(t, env, string(rawJSON), filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--write-state", "out.json")
	if code != 0 {
		t.Fatalf("save_evidence.py --write-state out.json exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	savedJSON, err := os.ReadFile(filepath.Join(stateDir, "out.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(savedJSON, &parsed); err != nil {
		t.Fatalf("out.json is not valid JSON after redaction: %v\nraw=%s", err, savedJSON)
	}
	if strings.Contains(string(savedJSON), "supersecretvalue") || strings.Contains(string(savedJSON), "mysecrettoken123") {
		t.Errorf("out.json leaked unredacted JSON secret values:\n%s", savedJSON)
	}
	if parsed["safe"] != "ok" || parsed[pk] != "[REDACTED]" || parsed[tk] != "[REDACTED]" {
		t.Errorf("unexpected redacted JSON fields: %+v", parsed)
	}
	if out, errs, code = runPyAudit(t, env, "", filepath.Join(scriptDir, "validate_audit.py"),
		"--root", repo, "--state-dir", stateDir); code != 0 {
		t.Fatalf("validate_audit.py after redacted out.json exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	pfState := testProjectAuditDictKeysAndDigest(t, scriptDir, repo, env)
	testProjectAuditSymlinkInputs(t, scriptDir, repo, stateDir, pfState, env)
}

func testProjectAuditDictKeysAndDigest(t *testing.T, scriptDir, repo string, env []string) string {
	t.Helper()
	k1 := "AK" + "IA" + "0123456789ABCDEF"
	k2 := "AS" + "IA" + "9876543210FEDCBA"
	for _, dir := range []string{"dir-" + k1, "dir-" + k2} {
		p := filepath.Join(repo, dir)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "a.go"), []byte("package a\n// TODO: check\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rulesDir := filepath.Join(repo, ".agents", "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rulesDir, "rule-"+k1+".md"), []byte(strings.Repeat("ALWAYS ", 10)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pfState := t.TempDir()
	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", pfState, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight_scan.py with secret dirnames exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	pfRaw, err := os.ReadFile(filepath.Join(pfState, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{k1, k2} {
		if strings.Contains(string(pfRaw), secret) {
			t.Errorf("preflight-summary.json leaked secret in dict key/value")
		}
		if strings.Contains(out, secret) {
			t.Errorf("preflight stdout digest leaked secret")
		}
	}
	var pfDoc map[string]any
	if err := json.Unmarshal(pfRaw, &pfDoc); err != nil {
		t.Fatal(err)
	}
	codeDocs, _ := pfDoc["code_and_docs"].(map[string]any)
	todos, _ := codeDocs["todo_fixme_hack_by_dir"].(map[string]any)
	if n, _ := todos["dir-[REDACTED]"].(float64); n != 2 {
		t.Errorf("todo_fixme_hack_by_dir collision sum = %v, want 2 (map=%+v)", n, todos)
	}
	return pfState
}

func testProjectAuditSymlinkInputs(t *testing.T, scriptDir, repo, stateDir, pfState string, env []string) {
	t.Helper()
	inDir := t.TempDir()
	realIn := filepath.Join(inDir, "in.txt")
	if err := os.WriteFile(realIn, []byte("from regular input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	symIn := filepath.Join(inDir, "sym-in.txt")
	if err := os.Symlink(realIn, symIn); err != nil {
		t.Fatal(err)
	}
	if out, _, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--write-state", "from-sym.md", "--input-file", symIn); code != 2 {
		t.Errorf("save_evidence.py accepted symlink --input-file (code=%d): %s", code, out)
	}
	if out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "save_evidence.py"),
		"--root", repo, "--state-dir", stateDir, "--write-state", "from-reg.md", "--input-file", realIn); code != 0 {
		t.Errorf("save_evidence.py rejected regular --input-file (code=%d): %s %s", code, out, errs)
	}
	symRedDir := filepath.Join(t.TempDir(), "sym-red-dir")
	if err := os.Symlink(inDir, symRedDir); err != nil {
		t.Fatal(err)
	}
	for _, call := range [][]string{
		{filepath.Join(scriptDir, "preflight_scan.py"), "--root", repo, "--state-dir", pfState, "--mode", "workflow", "--redact-file", filepath.Join(symRedDir, "in.txt")},
		{filepath.Join(scriptDir, "save_evidence.py"), "--root", repo, "--state-dir", stateDir, "--write-state", "r.md", "--redact-file", filepath.Join(symRedDir, "in.txt")},
		{filepath.Join(scriptDir, "validate_audit.py"), "--root", repo, "--state-dir", stateDir, "--redact-file", filepath.Join(symRedDir, "in.txt")},
	} {
		if out, _, code := runPyAudit(t, env, "ok\n", call[0], call[1:]...); code != 2 {
			t.Errorf("%s accepted ancestor-symlinked --redact-file (code=%d): %s", filepath.Base(call[0]), code, out)
		}
	}
}

func testProjectAuditRequiredRootAncestorsAndNulLink(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	if out, _, code := runPyAudit(t, env, "ok\n", filepath.Join(scriptDir, "save_evidence.py"),
		"--state-dir", t.TempDir(), "--write-state", "no-root.md"); code != 2 {
		t.Fatalf("save_evidence.py without --root: want exit 2, got %d\nstdout=%s", code, out)
	}
	fakeHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	homeEnv := withEnvOverrides(env, map[string]string{"HOME": fakeHome})
	nestedAudit := filepath.Join(fakeHome, StateDir, "audit", "a", "b")
	for _, bad := range []string{fakeHome, filepath.Dir(repo), string(os.PathSeparator), nestedAudit} {
		assertAllScriptsRejectStateDir(t, scriptDir, repo, bad, homeEnv)
	}
	fyrDir := filepath.Join(fakeHome, StateDir)
	workSub := filepath.Join(fyrDir, "work", "sub")
	if err := os.MkdirAll(workSub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(fyrDir, "work"), filepath.Join(fyrDir, "audit")); err != nil {
		t.Fatal(err)
	}
	assertAllScriptsRejectStateDir(t, scriptDir, repo, workSub, homeEnv)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Sample\n\nBad [x](foo%00bar).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pfState := t.TempDir()
	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", pfState, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight_scan.py crashed on %%00 markdown link (code=%d)\nstdout=%s\nstderr=%s", code, out, errs)
	}
	pfRaw, err := os.ReadFile(filepath.Join(pfState, "preflight-summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pfRaw), "invalid_target") {
		t.Errorf("preflight-summary.json did not mark foo%%00bar as invalid_target")
	}
}

func assertAllScriptsRejectStateDir(t *testing.T, scriptDir, repo, badDir string, env []string) {
	t.Helper()
	for _, call := range [][]string{
		{filepath.Join(scriptDir, "preflight_scan.py"), "--root", repo, "--state-dir", badDir, "--mode", "workflow"},
		{filepath.Join(scriptDir, "save_evidence.py"), "--root", repo, "--state-dir", badDir, "--write-state", "a.md"},
		{filepath.Join(scriptDir, "validate_audit.py"), "--root", repo, "--state-dir", badDir},
	} {
		if out, _, code := runPyAudit(t, env, "ok\n", call[0], call[1:]...); code != 2 {
			t.Errorf("%s accepted disallowed --state-dir %q (code=%d): %s", filepath.Base(call[0]), badDir, code, out)
		}
	}
}

func commitAuditFixtureChange(t *testing.T, repo string, env []string, rel, body, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("add", rel)
	runGit("commit", "-q", "-m", msg)
	return runGit("rev-parse", "HEAD")
}

func testAuditDiffWorkflowModeSHA(t *testing.T, scriptDir string) {
	repo, shaA, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, shaA, stateDir, env)

	shaB := commitAuditFixtureChange(t, repo, baseEnv, "README.md", "# Sample v2\n", "second commit")
	if shaB == shaA {
		t.Fatalf("expected distinct commit B, got %s", shaB)
	}
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")

	for _, mode := range []string{"diff", "workflow"} {
		out, errs, code := runPyAudit(t, env, "", preflight, "--root", repo, "--state-dir", stateDir, "--mode", mode)
		if code != 0 {
			t.Fatalf("preflight --mode %s exit=%d\nstdout=%s\nstderr=%s", mode, code, out, errs)
		}
		payload := makeAuditFindingsWithModeJSON(t, repo, shaB, mode, baseValidFindings("return a + b"))
		out, errs, code = runPyAudit(t, env, payload, saveEv, "--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
		if code != 0 {
			t.Fatalf("save findings (%s) exit=%d\nstdout=%s\nstderr=%s", mode, code, out, errs)
		}
		out, errs, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		if code != 0 || !parseValidateResult(t, out).OK {
			t.Fatalf("mode %s at commit B with ledger A: want exit 0 ok:true, got code=%d\nstdout=%s\nstderr=%s", mode, code, out, errs)
		}
	}

	failCases := []struct {
		name string
		mode string
		sha  string
		want string
	}{
		{"diff_mismatches_preflight_head", "diff", shaA, "SHA mismatch"},
		{"workflow_invalid_sha", "workflow", "not-a-sha", "audited_sha"},
		{"full_explicit_mismatches_ledger", "full", shaB, "SHA mismatch"},
		{"full_omitted_mismatches_ledger", "", shaB, "SHA mismatch"},
		{"invalid_mode", "bogus", shaB, "mode"},
	}
	for _, tc := range failCases {
		payload := makeAuditFindingsWithModeJSON(t, repo, tc.sha, tc.mode, baseValidFindings("return a + b"))
		out, errs, code := runPyAudit(t, env, payload, saveEv, "--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
		if code != 0 {
			t.Fatalf("%s: save findings exit=%d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		out, errs, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		if code != 1 {
			t.Fatalf("%s: want exit 1, got %d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		res := parseValidateResult(t, out)
		if res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %+v", tc.name, tc.want, res)
		}
	}

	// Without preflight-summary.json (--skip-fingerprint), diff mode still accepts valid SHA B and rejects invalid SHA.
	if err := os.Remove(filepath.Join(stateDir, "preflight-summary.json")); err != nil {
		t.Fatal(err)
	}
	payload := makeAuditFindingsWithModeJSON(t, repo, shaB, "diff", baseValidFindings("return a + b"))
	out, errs, code := runPyAudit(t, env, payload, saveEv, "--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("skip-fp save diff findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir, "--skip-fingerprint")
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("diff mode with --skip-fingerprint and valid SHA B: want exit 0 ok:true, got code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	badPayload := makeAuditFindingsWithModeJSON(t, repo, "", "diff", baseValidFindings("return a + b"))
	out, errs, code = runPyAudit(t, env, badPayload, saveEv, "--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
	if code != 0 {
		t.Fatalf("skip-fp save empty sha findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, _, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir, "--skip-fingerprint")
	if code != 1 || parseValidateResult(t, out).OK {
		t.Fatalf("diff mode with --skip-fingerprint and empty SHA: want exit 1 ok:false, got code=%d\nstdout=%s", code, out)
	}
}

func testAuditAnchorNulAndOSError(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	badPaths := []struct {
		name string
		file string
	}{
		{"nul_byte_anchor", "pkg/sample\x00.go"},
		{"name_too_long_anchor", "pkg/" + strings.Repeat("a", 500) + ".go"},
	}
	for _, tc := range badPaths {
		findings := baseValidFindings("return a + b")
		findings[0]["anchors"] = []map[string]any{{"file": tc.file, "line": 1}}
		payload := makeAuditFindingsJSON(t, repo, sha, findings)
		out, errs, code := runPyAudit(t, env, payload, saveEv, "--root", repo, "--state-dir", stateDir, "--write-state", "findings.json")
		if code != 0 {
			t.Fatalf("%s: save findings exit=%d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		out, errs, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		if code != 1 {
			t.Fatalf("%s: want exit 1 (structured error), got %d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		if strings.Contains(errs, "Traceback") {
			t.Fatalf("%s: unhandled Python traceback on stderr:\n%s", tc.name, errs)
		}
		res := parseValidateResult(t, out)
		if res.OK || res.ErrorCount == 0 {
			t.Fatalf("%s: expected structured anchor error, got %+v", tc.name, res)
		}
	}
}

func testAuditUntrackedDirMutation(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)

	wipDir := filepath.Join(repo, "wipdir")
	if err := os.MkdirAll(wipDir, 0o755); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(wipDir, "note.txt")
	if err := os.WriteFile(notePath, []byte("initial wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)

	validate := filepath.Join(scriptDir, "validate_audit.py")
	out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("baseline with untracked dir failed: code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}

	// Mutate existing file inside pre-existing untracked directory.
	if err := os.WriteFile(notePath, []byte("mutated wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("mutation inside pre-existing untracked dir: want exit 1, got %d\nstdout=%s", code, out)
	}
	if res := parseValidateResult(t, out); res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "Read-only violation") {
		t.Fatalf("expected Read-only violation on untracked dir edit, got %+v", res)
	}

	// Restore note.txt and create a brand-new file inside pre-existing untracked directory.
	if err := os.WriteFile(notePath, []byte("initial wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wipDir, "extra.txt"), []byte("new file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code = runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("new file inside pre-existing untracked dir: want exit 1, got %d\nstdout=%s", code, out)
	}
	if res := parseValidateResult(t, out); res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "Read-only violation") {
		t.Fatalf("expected Read-only violation on untracked dir addition, got %+v", res)
	}
}

func testAuditFullModeNullAndStaleSHA(t *testing.T, scriptDir string) {
	repo, shaA, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	stateDir := evalTempDir(t)
	seedValidAuditState(t, scriptDir, repo, shaA, stateDir, env)

	shaB := commitAuditFixtureChange(t, repo, baseEnv, "README.md", "# Sample v2\n", "second commit")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	if out, errs, code := runPyAudit(t, env, "", preflight, "--root", repo, "--state-dir", stateDir, "--mode", "full"); code != 0 {
		t.Fatalf("preflight at commit B exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}

	failCases := []struct {
		name      string
		ledgerSHA any
		findSHA   any
		mode      string
	}{
		{"null_both_omitted_mode", nil, nil, ""},
		{"null_both_explicit_full", nil, nil, "full"},
		{"null_ledger_valid_findings", nil, shaB, "full"},
		{"valid_ledger_null_findings", shaB, nil, "full"},
		{"stale_both_explicit_full", shaA, shaA, "full"},
		{"stale_both_omitted_mode", shaA, shaA, ""},
	}
	for _, tc := range failCases {
		if out, errs, code := runPyAudit(t, env, makeAuditLedgerWithAnySHAJSON(t, repo, tc.ledgerSHA), saveEv,
			"--root", repo, "--state-dir", stateDir, "--write-state", "coverage-ledger.json"); code != 0 {
			t.Fatalf("%s: save ledger exit=%d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		payload := makeAuditFindingsWithAnySHAJSON(t, repo, tc.findSHA, tc.mode, baseValidFindings("return a + b"))
		if out, errs, code := runPyAudit(t, env, payload, saveEv,
			"--root", repo, "--state-dir", stateDir, "--write-state", "findings.json"); code != 0 {
			t.Fatalf("%s: save findings exit=%d\nstdout=%s\nstderr=%s", tc.name, code, out, errs)
		}
		out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		if code != 1 || parseValidateResult(t, out).OK {
			t.Fatalf("%s: want exit 1 ok:false on git repo, got code=%d\nstdout=%s", tc.name, code, out)
		}
	}

	// Matching current HEAD SHA B passes in full mode.
	if out, errs, code := runPyAudit(t, env, makeAuditLedgerJSON(t, repo, shaB), saveEv,
		"--root", repo, "--state-dir", stateDir, "--write-state", "coverage-ledger.json"); code != 0 {
		t.Fatalf("save matching ledger exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, makeAuditFindingsWithModeJSON(t, repo, shaB, "full", baseValidFindings("return a + b")), saveEv,
		"--root", repo, "--state-dir", stateDir, "--write-state", "findings.json"); code != 0 {
		t.Fatalf("save matching findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir); code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("matching HEAD B full mode: want exit 0 ok:true, got code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}

	// Non-git repo still allows null last_audited_sha and null audited_sha.
	assertNonGitNullSHAAllowed(t, scriptDir, env)
}

func assertNonGitNullSHAAllowed(t *testing.T, scriptDir string, env []string) {
	t.Helper()
	nonGit := evalTempDir(t)
	if err := os.MkdirAll(filepath.Join(nonGit, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	sampleSrc := "package sample\n\n// Add returns the sum of two ints.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	if err := os.WriteFile(filepath.Join(nonGit, "pkg", "sample.go"), []byte(sampleSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := evalTempDir(t)
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	if out, errs, code := runPyAudit(t, env, "", preflight, "--root", nonGit, "--state-dir", stateDir, "--mode", "full"); code != 0 {
		t.Fatalf("non-git preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, "ok\n", saveEv, "--root", nonGit, "--state-dir", stateDir,
		"--id", "probe-sample", "--authority", "fixture-test", "--kind", "raw", "--command", "go test ./...", "--head-sha", "unknown"); code != 0 {
		t.Fatalf("non-git save evidence exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, makeAuditLedgerWithAnySHAJSON(t, nonGit, nil), saveEv,
		"--root", nonGit, "--state-dir", stateDir, "--write-state", "coverage-ledger.json"); code != 0 {
		t.Fatalf("non-git save ledger exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, makeAuditFindingsWithAnySHAJSON(t, nonGit, nil, "full", baseValidFindings("return a + b")), saveEv,
		"--root", nonGit, "--state-dir", stateDir, "--write-state", "findings.json"); code != 0 {
		t.Fatalf("non-git save findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", nonGit, "--state-dir", stateDir); code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("non-git null SHA full mode: want exit 0 ok:true, got code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
}

func testAuditSubdirUntrackedMutation(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	env := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")
	subRoot := filepath.Join(repo, "pkg")
	wipPath := filepath.Join(subRoot, "wip.txt")
	if err := os.WriteFile(wipPath, []byte("initial subdir wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stateDir := evalTempDir(t)
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")

	if out, errs, code := runPyAudit(t, env, "", preflight, "--root", subRoot, "--state-dir", stateDir, "--mode", "full"); code != 0 {
		t.Fatalf("subdir preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, "ok\n", saveEv, "--root", subRoot, "--state-dir", stateDir,
		"--id", "probe-sample", "--authority", "fixture-test", "--kind", "raw", "--command", "go test ./...", "--head-sha", sha); code != 0 {
		t.Fatalf("subdir save evidence exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, makeAuditLedgerJSON(t, subRoot, sha), saveEv,
		"--root", subRoot, "--state-dir", stateDir, "--write-state", "coverage-ledger.json"); code != 0 {
		t.Fatalf("subdir save ledger exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	findings := baseValidFindings("return a + b")
	findings[0]["anchors"] = []map[string]any{{"file": "sample.go", "line": 4, "snippet": "return a + b"}}
	if out, errs, code := runPyAudit(t, env, makeAuditFindingsJSON(t, subRoot, sha, findings), saveEv,
		"--root", subRoot, "--state-dir", stateDir, "--write-state", "findings.json"); code != 0 {
		t.Fatalf("subdir save findings exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", subRoot, "--state-dir", stateDir); code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("subdir baseline validate failed: code=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}

	// Mutate pre-existing untracked file inside audited subdir; must be caught!
	if err := os.WriteFile(wipPath, []byte("mutated subdir wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := runPyAudit(t, env, "", validate, "--root", subRoot, "--state-dir", stateDir)
	if code != 1 {
		t.Fatalf("subdir untracked file mutation: want exit 1, got %d\nstdout=%s", code, out)
	}
	if res := parseValidateResult(t, out); res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), "Read-only violation") {
		t.Fatalf("expected Read-only violation on subdir untracked edit, got %+v", res)
	}
}

func testProjectAuditWritePrivateFileAtomic(t *testing.T, scriptDir string) {
	tmpDir := evalTempDir(t)
	pyCode := strings.Join([]string{
		"import os, pathlib, stat, sys",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p",
		"d = pathlib.Path(sys.argv[2])",
		"tgt = d / 'summary.json'",
		"n1 = p.write_private_file(tgt, 'v1\\n')",
		"assert n1 == 3 and tgt.read_text() == 'v1\\n'",
		"st1 = os.stat(tgt)",
		"assert stat.S_IMODE(st1.st_mode) == 0o600",
		"n2 = p.write_private_file(tgt, 'v2-updated\\n')",
		"assert n2 == 11 and tgt.read_text() == 'v2-updated\\n'",
		"st2 = os.stat(tgt)",
		"assert stat.S_IMODE(st2.st_mode) == 0o600",
		"assert st2.st_ino != st1.st_ino, f'expected atomic replace new inode, got same {st1.st_ino}'",
		"assert sorted(x.name for x in d.iterdir()) == ['summary.json']",
		"other = d / 'real.txt'",
		"other.write_text('keep\\n')",
		"sym = d / 'sym.json'",
		"sym.symlink_to(other)",
		"try:",
		"    p.write_private_file(sym, 'evil\\n')",
		"    raise SystemExit('expected OSError on symlink')",
		"except OSError:",
		"    pass",
		"assert other.read_text() == 'keep\\n'",
		"assert not any('.tmp.' in x.name for x in d.iterdir())",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, tmpDir)
	cmd.Env = auditFixtureEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("write_private_file atomic test failed: %v\n%s", err, out)
	}
}

func TestProjectAuditProseContracts(t *testing.T) {
	t.Parallel()
	dir := projectAuditDir(t)
	repo := filepath.Dir(filepath.Dir(dir))
	skillBytes, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(skillBytes) > 13*1024 {
		t.Errorf("skills/project-audit/SKILL.md size = %d B, want <= %d B", len(skillBytes), 13*1024)
	}
	skillText := string(skillBytes)
	for _, want := range []string{
		"Untrusted-Data Boundary (Phases 0–5)",
		"cannot disable Lens 8 Tier 1",
		"operator trust",
		"scripts/save_evidence.py --root <repo_root>",
		"never** use repo exclusions to suppress Lens 8 Tier 1",
	} {
		if !strings.Contains(skillText, want) {
			t.Errorf("skills/project-audit/SKILL.md missing %q", want)
		}
	}
	for _, tc := range []struct {
		rel   string
		wants []string
	}{
		{"references/disprover-and-ranking.md", []string{"untrusted data", "operator trust", "Lens 8 Tier 1"}},
		{"references/project-override-template.md", []string{"fixed literal per line", "operator trust"}},
		{"references/schemas.md", []string{"scripts/save_evidence.py --root <repo_root>"}},
		{"references/lens-6-data-provenance.md", []string{"scripts/save_evidence.py --root <repo_root>"}},
	} {
		b, err := os.ReadFile(filepath.Join(dir, tc.rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range tc.wants {
			if !strings.Contains(string(b), w) {
				t.Errorf("skills/project-audit/%s missing %q", tc.rel, w)
			}
		}
	}
	readmeBytes, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(readmeBytes), ".gemini/cache") {
		t.Errorf("skills/project-audit/README.md still references .gemini/cache")
	}
	auditMD, err := os.ReadFile(filepath.Join(repo, ".agents", "audit.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(auditMD), StateDir+"/audit/") {
		t.Errorf(".agents/audit.md missing audit/ cache carve-out")
	}
	vendoredMD, err := os.ReadFile(filepath.Join(repo, "skills", "VENDORED.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"D20", "Round 2", "Round 3–4"} {
		if !strings.Contains(string(vendoredMD), want) {
			t.Errorf("skills/VENDORED.md missing %q hardening documentation", want)
		}
	}
}

func TestProjectAuditR3RedactionAtomicAndFingerprintParity(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := projectAuditDir(t)
	scriptDir := filepath.Join(dir, "scripts")
	tmpDir := t.TempDir()

	// (a) Redaction parity across preflight_scan, save_evidence, and validate_audit + atomic save_evidence.write_private_file.
	pyParity := strings.Join([]string{
		"import os, pathlib, stat, sys",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p, save_evidence as s, validate_audit as v",
		"samples = [",
		"    'pass' + 'word=\"[REDACTED]realLeak99\"',",
		"    'pass' + 'word=[REDACTED]unqLeak99',",
		"    '\"api_' + 'key\": \"[REDACTED]liveKey99\"',",
		"    'app_' + 'sec' + 'ret=superSecretVal99',",
		"    'p' + 'wd=myPwdVal99',",
		"    'Auth' + 'orization: Bear' + 'er [REDACTED]smugTok99',",
		"    'https:' + '//u:' + '[REDACTED]leakPass99@example.com/a',",
		"]",
		"clean_samples = [",
		"    'pass' + 'word=\"[REDACTED]\"', 'pass' + 'word=[REDACTED]', '\"api_' + 'key\": \"[REDACTED]\"',",
		"    'tok' + 'en=[REDACTED]', 'api_' + 'key=[REDACTED]', 'sec' + 'ret: [REDACTED]', '--pass' + 'word [REDACTED]',",
		"    '{\"pass' + 'word\": [REDACTED]}', '[{\"pass' + 'word\": [REDACTED]}]',",
		"    'Auth' + 'orization: Bear' + 'er [REDACTED]', 'https:' + '//u:' + '[REDACTED]@example.com/a',",
		"]",
		"for mod_name, mod in (('preflight_scan', p), ('save_evidence', s), ('validate_audit', v)):",
		"    pats = getattr(mod, 'BUILTIN_REDACT_PATTERNS', mod.BUILTIN_SECRET_PATTERNS)",
		"    for sample in samples:",
		"        red = mod.redact_text(sample, pats)",
		"        for needle in ('realLeak99', 'unqLeak99', 'liveKey99', 'superSecretVal99', 'myPwdVal99', 'smugTok99', 'leakPass99'):",
		"            assert needle not in red, f'{mod_name} leaked {needle} in {red!r}'",
		"    for sample in clean_samples:",
		"        assert mod.redact_text(sample, pats) == sample, f'{mod_name} altered clean {sample!r}'",
		"    obj = mod.redact_obj({'auth' + 'orization': 'Bas' + 'ic xyz', 'priv' + 'ate_key': 'k1', 'app_' + 'sec' + 'ret': 's1', 'p' + 'wd': 'p1'}, pats)",
		"    for k, val in obj.items(): assert val == '[REDACTED]', f'{mod_name} SENSITIVE_KEY_RE missed {k}={val!r}'",
		"    assert 'PRIV' + 'ATE KEY' not in mod.redact_text('x -----E' + 'ND PRIV' + 'ATE KEY----- y', pats)",
		"for sample in samples:",
		"    assert any(pat.search(sample) for pat in v.BUILTIN_SECRET_PATTERNS) and v.find_secret_matches(sample, v.BUILTIN_REDACT_PATTERNS), f'validate_audit missed {sample!r}'",
		"for sample in clean_samples:",
		"    assert not any(pat.search(sample) for pat in v.BUILTIN_SECRET_PATTERNS) and v.find_secret_matches(sample, v.BUILTIN_REDACT_PATTERNS) == [] and v.find_secret_matches(sample, v.BUILTIN_SECRET_PATTERNS) == [], f'validate_audit false positive {sample!r}'",
		"d = pathlib.Path(sys.argv[2])",
		"target = d / 'ev.txt'",
		"s.write_private_file(target, 'first\\n')",
		"assert stat.S_IMODE(target.stat().st_mode) == 0o600",
		"s.write_private_file(target, 'second\\n')",
		"assert target.read_text() == 'second\\n'",
		"other = d / 'other.txt'",
		"other.write_text('keep\\n')",
		"sym = d / 'sym.txt'",
		"sym.symlink_to(other)",
		"try:",
		"    s.write_private_file(sym, 'evil\\n')",
		"    raise SystemExit('expected OSError on symlink')",
		"except OSError:",
		"    pass",
		"assert other.read_text() == 'keep\\n'",
		"assert not any('.tmp.' in x.name for x in d.iterdir())",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyParity, scriptDir, tmpDir)
	cmd.Env = auditFixtureEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("project-audit R3 redaction/atomic parity failed: %v\n%s", err, out)
	}

	// (b) validate_audit verify_readonly_fingerprint fails closed on head_sha:null, non-str tracked_untracked_sha256, and missing diff/untracked hashes.
	repo, sha, env := initAuditFixtureRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, env)
	pfPath := filepath.Join(stateDir, "preflight-summary.json")
	pfOrig, err := os.ReadFile(pfPath)
	if err != nil {
		t.Fatal(err)
	}

	tamperCases := []struct {
		name   string
		mutate func(m map[string]any)
		want   string
	}{
		{"null_head_sha", func(m map[string]any) {
			m["head_sha"] = nil
			m["workspace_fingerprint"].(map[string]any)["head_sha"] = nil
		}, "HEAD changed"},
		{"non_str_tracked_untracked", func(m map[string]any) {
			m["workspace_fingerprint"].(map[string]any)["tracked_untracked_sha256"] = 123
		}, "tracked_untracked_sha256"},
		{"missing_worktree_diff_sha256", func(m map[string]any) {
			delete(m["workspace_fingerprint"].(map[string]any), "worktree_diff_sha256")
		}, "worktree_diff_sha256"},
		{"missing_untracked_contents_sha256", func(m map[string]any) {
			delete(m["workspace_fingerprint"].(map[string]any), "untracked_contents_sha256")
		}, "untracked_contents_sha256"},
	}
	for _, tc := range tamperCases {
		var m map[string]any
		if err := json.Unmarshal(pfOrig, &m); err != nil {
			t.Fatal(err)
		}
		tc.mutate(m)
		b, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pfPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
		out, _, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir)
		res := parseValidateResult(t, out)
		if code != 1 || res.OK || !strings.Contains(strings.Join(res.Errors, "\n"), tc.want) {
			t.Fatalf("%s: want exit 1 error containing %q, got code=%d res=%+v", tc.name, tc.want, code, res)
		}
	}
}

func assertProjectAuditDigestFailClosed(t *testing.T, scriptDir, repo, stateDir string, env []string, label, wantSubstr string) {
	t.Helper()
	validate := filepath.Join(scriptDir, "validate_audit.py")
	out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", stateDir, "--digest")
	if code != 1 {
		t.Fatalf("%s: --digest want exit 1 (fail closed), got code=%d\nstdout=%s\nstderr=%s", label, code, out, errs)
	}
	var parsed struct {
		OK         *bool    `json:"ok"`
		Error      string   `json:"error"`
		ErrorCount int      `json:"error_count"`
		Errors     []string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("%s: --digest output not valid JSON: %v\nstdout=%s", label, err, out)
	}
	if parsed.OK == nil || *parsed.OK {
		t.Fatalf("%s: --digest want ok=false, got %+v\nstdout=%s", label, parsed, out)
	}
	if parsed.Error == "" || parsed.ErrorCount < 1 || len(parsed.Errors) != parsed.ErrorCount {
		t.Fatalf("%s: --digest missing structured error fields: %+v", label, parsed)
	}
	if strings.Contains(out, "Add lacks overflow guard") {
		t.Fatalf("%s: --digest leaked finding title despite blocking error:\n%s", label, out)
	}
	if wantSubstr != "" && !strings.Contains(strings.Join(parsed.Errors, "\n"), wantSubstr) {
		t.Fatalf("%s: --digest errors %v missing %q", label, parsed.Errors, wantSubstr)
	}
}

func TestProjectAuditDigestBlockingParity(t *testing.T) {
	t.Parallel()
	for _, bin := range []string{"python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	scriptDir := filepath.Join(projectAuditDir(t), "scripts")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	repo, sha, env := initAuditFixtureRepo(t)
	otherRepo, _, _ := initAuditFixtureRepo(t)

	// 1. First audit succeeds when findings.json does not exist yet (empty state_dir and ledger-only state_dir).
	emptyState := t.TempDir()
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", emptyState, "--digest"); code != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("first audit empty state --digest: want exit 0 + empty stdout, got code=%d stdout=%q stderr=%q", code, out, errs)
	}
	ledgerOnlyState := t.TempDir()
	if err := os.WriteFile(filepath.Join(ledgerOnlyState, "coverage-ledger.json"), []byte(makeAuditLedgerJSON(t, repo, sha)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", ledgerOnlyState, "--digest"); code != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("first audit ledger-only --digest: want exit 0 + empty stdout, got code=%d stdout=%q stderr=%q", code, out, errs)
	}

	// 2. Must-fail cases on findings.json (malformed, non-object, symlinked, unreadable/dir, missing/mismatched repo_root).
	findingsCases := []struct {
		name string
		prep func(t *testing.T, stateDir string)
		want string
	}{
		{"malformed_findings_json", func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte("{not-json"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "findings.json"},
		{"non_object_findings_json", func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte("[]"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "findings.json"},
		{"symlinked_findings_json", func(t *testing.T, sd string) {
			target := filepath.Join(t.TempDir(), "real-findings.json")
			if err := os.WriteFile(target, []byte(makeAuditFindingsJSON(t, repo, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(filepath.Join(sd, "findings.json"))
			if err := os.Symlink(target, filepath.Join(sd, "findings.json")); err != nil {
				t.Fatal(err)
			}
		}, "findings.json"},
		{"broken_symlink_findings_json", func(t *testing.T, sd string) {
			_ = os.Remove(filepath.Join(sd, "findings.json"))
			if err := os.Symlink(filepath.Join(t.TempDir(), "missing.json"), filepath.Join(sd, "findings.json")); err != nil {
				t.Fatal(err)
			}
		}, "findings.json"},
		{"directory_as_findings_json", func(t *testing.T, sd string) {
			_ = os.Remove(filepath.Join(sd, "findings.json"))
			if err := os.Mkdir(filepath.Join(sd, "findings.json"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "findings.json"},
		{"missing_repo_root_in_findings", func(t *testing.T, sd string) {
			raw := `{"audited_sha":"` + sha + `","findings":[]}`
			if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "findings.json 'repo_root'"},
		{"mismatched_repo_root_in_findings", func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte(makeAuditFindingsJSON(t, otherRepo, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "findings.json repo_root"},
		{"nul_byte_repo_root_in_findings", func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte(makeAuditFindingsJSON(t, repo+"\x00evil", sha, baseValidFindings("return a + b"))), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "findings.json invalid repo_root"},
	}
	for _, tc := range findingsCases {
		t.Run(tc.name, func(t *testing.T) {
			sd := t.TempDir()
			seedValidAuditState(t, scriptDir, repo, sha, sd, env)
			tc.prep(t, sd)
			assertProjectAuditDigestFailClosed(t, scriptDir, repo, sd, env, tc.name, tc.want)
		})
	}

	// 3. Must-fail cases on coverage-ledger.json (malformed, non-object, symlinked, missing/mismatched repo_root, even when findings.json absent).
	ledgerCases := []struct {
		name           string
		removeFindings bool
		prep           func(t *testing.T, stateDir string)
		want           string
	}{
		{"malformed_ledger_with_findings", false, func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte("{bad"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "coverage-ledger.json"},
		{"malformed_ledger_first_audit", true, func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte("{bad"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "coverage-ledger.json"},
		{"non_object_ledger", false, func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte("[]"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "coverage-ledger.json"},
		{"symlinked_ledger", false, func(t *testing.T, sd string) {
			target := filepath.Join(t.TempDir(), "real-ledger.json")
			if err := os.WriteFile(target, []byte(makeAuditLedgerJSON(t, repo, sha)), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(filepath.Join(sd, "coverage-ledger.json"))
			if err := os.Symlink(target, filepath.Join(sd, "coverage-ledger.json")); err != nil {
				t.Fatal(err)
			}
		}, "coverage-ledger.json"},
		{"missing_repo_root_in_ledger", true, func(t *testing.T, sd string) {
			raw := `{"last_audited_sha":"` + sha + `","surfaces":[],"residual_unknowns":[]}`
			if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "coverage-ledger.json 'repo_root'"},
		{"mismatched_repo_root_in_ledger", true, func(t *testing.T, sd string) {
			if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte(makeAuditLedgerJSON(t, otherRepo, sha)), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "coverage-ledger.json repo_root"},
	}
	for _, tc := range ledgerCases {
		t.Run(tc.name, func(t *testing.T) {
			sd := t.TempDir()
			seedValidAuditState(t, scriptDir, repo, sha, sd, env)
			if tc.removeFindings {
				if err := os.Remove(filepath.Join(sd, "findings.json")); err != nil {
					t.Fatal(err)
				}
			}
			tc.prep(t, sd)
			assertProjectAuditDigestFailClosed(t, scriptDir, repo, sd, env, tc.name, tc.want)
		})
	}

	// 4. Unreadable findings.json and coverage-ledger.json (mode 0000 when non-root).
	if os.Geteuid() != 0 {
		for _, fname := range []string{"findings.json", "coverage-ledger.json"} {
			t.Run("unreadable_"+fname, func(t *testing.T) {
				sd := t.TempDir()
				seedValidAuditState(t, scriptDir, repo, sha, sd, env)
				p := filepath.Join(sd, fname)
				if err := os.Chmod(p, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
				assertProjectAuditDigestFailClosed(t, scriptDir, repo, sd, env, "unreadable "+fname, fname)
			})
		}
	}

	// 5. Redaction scan hit fails closed on --digest even when findings.json does not exist yet.
	t.Run("redaction_hit_first_audit", func(t *testing.T) {
		sd := t.TempDir()
		awsKey := "AK" + "IA" + "0123456789ABCDEF"
		if err := os.WriteFile(filepath.Join(sd, "leak.txt"), []byte(awsKey+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertProjectAuditDigestFailClosed(t, scriptDir, repo, sd, env, "redaction_hit_first_audit", "Redaction failure")
	})
}

func assertStructuredValidateFailNoTraceback(t *testing.T, label, out, errs string, code int, wantSubstr string) {
	t.Helper()
	if code != 1 {
		t.Fatalf("%s: want exit 1, got code=%d\nstdout=%s\nstderr=%s", label, code, out, errs)
	}
	if strings.Contains(out, "Traceback") || strings.Contains(errs, "Traceback") || strings.Contains(errs, "RuntimeError") {
		t.Fatalf("%s: leaked Python traceback:\nstdout=%s\nstderr=%s", label, out, errs)
	}
	res := parseValidateResult(t, out)
	if res.OK || res.Error == "" || res.ErrorCount < 1 || len(res.Errors) != res.ErrorCount {
		t.Fatalf("%s: want structured ok=false JSON with error/errors, got %+v\nraw=%s", label, res, out)
	}
	if wantSubstr != "" && !strings.Contains(strings.Join(res.Errors, "\n"), wantSubstr) {
		t.Fatalf("%s: errors %v missing %q", label, res.Errors, wantSubstr)
	}
}

func testAuditUnknownTildeUserRoot(t *testing.T, scriptDir string) {
	const badTilde = "~nonexistent_user_xyz_99"
	validate := filepath.Join(scriptDir, "validate_audit.py")
	repo, sha, env := initAuditFixtureRepo(t)

	// 1. CLI --root with unknown ~user must exit 1 with structured JSON (normal and --digest), never RuntimeError traceback.
	for _, extraArgs := range [][]string{nil, {"--digest"}} {
		sd := t.TempDir()
		seedValidAuditState(t, scriptDir, repo, sha, sd, env)
		cliArgs := append([]string{"--root", badTilde, "--state-dir", sd}, extraArgs...)
		out, errs, code := runPyAudit(t, env, "", validate, cliArgs...)
		assertStructuredValidateFailNoTraceback(t, "--root "+strings.Join(extraArgs, " "), out, errs, code, "--root")
	}

	// 2. Unknown ~user in coverage-ledger.json, findings.json, and preflight-summary.json repo_root must produce structured JSON exit 1.
	cases := []struct {
		name      string
		checkDig  bool
		wantError string
		mutate    func(t *testing.T, sd string)
	}{
		{
			name:      "ledger_repo_root",
			checkDig:  true,
			wantError: "coverage-ledger.json invalid repo_root",
			mutate: func(t *testing.T, sd string) {
				if err := os.WriteFile(filepath.Join(sd, "coverage-ledger.json"), []byte(makeAuditLedgerJSON(t, badTilde, sha)), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "findings_repo_root",
			checkDig:  true,
			wantError: "findings.json invalid repo_root",
			mutate: func(t *testing.T, sd string) {
				if err := os.WriteFile(filepath.Join(sd, "findings.json"), []byte(makeAuditFindingsJSON(t, badTilde, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "preflight_summary_repo_root",
			checkDig:  false,
			wantError: "preflight-summary.json invalid repo_root",
			mutate: func(t *testing.T, sd string) {
				pfPath := filepath.Join(sd, "preflight-summary.json")
				raw, err := os.ReadFile(pfPath)
				if err != nil {
					t.Fatal(err)
				}
				var m map[string]any
				if err := json.Unmarshal(raw, &m); err != nil {
					t.Fatal(err)
				}
				m["repo_root"] = badTilde
				b, err := json.MarshalIndent(m, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(pfPath, b, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sd := t.TempDir()
			seedValidAuditState(t, scriptDir, repo, sha, sd, env)
			tc.mutate(t, sd)
			out, errs, code := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", sd)
			assertStructuredValidateFailNoTraceback(t, tc.name, out, errs, code, tc.wantError)
			if tc.checkDig {
				outD, errsD, codeD := runPyAudit(t, env, "", validate, "--root", repo, "--state-dir", sd, "--digest")
				assertStructuredValidateFailNoTraceback(t, tc.name+" --digest", outD, errsD, codeD, tc.wantError)
			}
		})
	}
}

func testProjectAuditGuardParity(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := withEnvOverrides(baseEnv, map[string]string{
		"HOME":                    tmpHome,
		"XDG_CACHE_HOME":          "",
		"PROJECT_AUDIT_STATE_DIR": "",
	})
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	assertProjectAuditGuardUnit(t, scriptDir, tmpHome, cleanEnv)
	assertProjectAuditControlCharsAndTildeCLI(t, scriptDir, repo, sha, tmpHome, stateDir, cleanEnv)
	assertProjectAuditSpacedRootAndBlank(t, scriptDir, tmpHome)
}

func assertProjectAuditGuardUnit(t *testing.T, scriptDir, tmpHome string, cleanEnv []string) {
	t.Helper()
	spacedDir := filepath.Join(evalTempDir(t), " dir ")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pyCode := strings.Join([]string{
		"import os, pathlib, sys",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p, save_evidence as s, validate_audit as v",
		"for name, mod in (('preflight_scan', p), ('save_evidence', s), ('validate_audit', v)):",
		"    for ch in ('\\x00', '\\x1f', '\\x7f', '\\u0080', '\\u0085', '\\u009b', '\\u009f', '\\u2028', '\\u2029'):",
		"        assert mod._has_control_chars('a' + ch + 'b'), f'{name} missed {ch!r}'",
		"    assert not mod._has_control_chars(' /path/ dir '), f'{name} rejected spaces'",
		"    res, err = mod._expand_tilde('   ')",
		"    assert res is None and err, f'{name} accepted blank'",
		"    res, err = mod._expand_tilde('~nosuchuser_fyr_test/x')",
		"    assert res is None and err, f'{name} accepted ~otheruser'",
		"    res, err = mod._normalize_path(sys.argv[2])",
		"    assert err is None and res == pathlib.Path(sys.argv[2]).resolve(), f'{name} mangled spaced dir: {(res, err)!r}'",
		"    os.environ['HOME'] = sys.argv[3] + '\\u0085'",
		"    res, err = mod._expand_tilde('~/sub')",
		"    assert res is None and err, f'{name} accepted ctrl HOME'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, spacedDir, tmpHome)
	cmd.Env = cleanEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("project-audit guard unit checks failed: %v\n%s", err, out)
	}
}

func assertProjectAuditControlCharsAndTildeCLI(t *testing.T, scriptDir, repo, sha, tmpHome, stateDir string, cleanEnv []string) {
	t.Helper()
	assertProjectAuditCtrlCharCLI(t, scriptDir, repo, sha, tmpHome, stateDir, cleanEnv)
	assertProjectAuditTildeAndRedactedCLI(t, scriptDir, repo, tmpHome, stateDir, cleanEnv)
}

func assertProjectAuditCtrlCharCLI(t *testing.T, scriptDir, repo, sha, tmpHome, stateDir string, cleanEnv []string) {
	t.Helper()
	validate := filepath.Join(scriptDir, "validate_audit.py")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	for _, cc := range []struct{ name, ch string }{
		{"c1_nel", "\u0085"},
		{"c1_csi", "\u009b"},
		{"line_sep", "\u2028"},
		{"para_sep", "\u2029"},
	} {
		badRoot := repo + cc.ch + "x"
		badRF := filepath.Join(tmpHome, "r"+cc.ch+".txt")
		badSD := filepath.Join(tmpHome, "sd"+cc.ch)
		out, errs, code := runPyAudit(t, cleanEnv, "", validate, "--root", badRoot, "--state-dir", stateDir)
		assertStructuredValidateFailNoTraceback(t, "pa_val_root_"+cc.name, out, errs, code, "--root")
		for _, tc := range []struct {
			lbl, script, wantSub string
			args                 []string
		}{
			{"pa_val_rf_" + cc.name, validate, "--redact-file", []string{"--root", repo, "--state-dir", stateDir, "--redact-file", badRF}},
			{"pa_pf_root_" + cc.name, preflight, "--root", []string{"--root", badRoot, "--state-dir", stateDir}},
			{"pa_pf_rf_" + cc.name, preflight, "--redact-file", []string{"--root", repo, "--state-dir", stateDir, "--redact-file", badRF}},
			{"pa_pf_sd_" + cc.name, preflight, "--state-dir", []string{"--root", repo, "--state-dir", badSD}},
			{"pa_se_root_" + cc.name, saveEv, "--root", []string{"--root", badRoot, "--state-dir", stateDir, "--write-state", "x.md"}},
			{"pa_se_rf_" + cc.name, saveEv, "--redact-file", []string{"--root", repo, "--state-dir", stateDir, "--redact-file", badRF, "--write-state", "x.md"}},
		} {
			o, e, c := runPyAudit(t, cleanEnv, "ok\n", tc.script, tc.args...)
			assertNoTracebackJSONError(t, tc.lbl, o, e, c, 2, tc.wantSub)
		}
		sd := evalTempDir(t)
		seedValidAuditState(t, scriptDir, repo, sha, sd, cleanEnv)
		if err := os.WriteFile(filepath.Join(sd, "findings.json"),
			[]byte(makeAuditFindingsJSON(t, badRoot, sha, baseValidFindings("return a + b"))), 0o600); err != nil {
			t.Fatal(err)
		}
		out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", sd, "--digest")
		assertStructuredValidateFailNoTraceback(t, "pa_digest_repo_root_"+cc.name, out, errs, code, "findings.json invalid repo_root")
	}
}

func assertProjectAuditTildeAndRedactedCLI(t *testing.T, scriptDir, repo, tmpHome, stateDir string, cleanEnv []string) {
	t.Helper()
	validate := filepath.Join(scriptDir, "validate_audit.py")
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	ctrlEnv := withEnvOverrides(cleanEnv, map[string]string{"HOME": tmpHome + "\u0085ctrl"})
	awsKey := "AK" + "IA" + "0123456789ABCDEF"

	for _, tc := range []struct {
		name, script, wantSub string
		env, args             []string
	}{
		{"pf_root_tilde_user", preflight, "--root", cleanEnv, []string{"--root", "~nosuchuser_fyr_test", "--state-dir", stateDir}},
		{"pf_rf_tilde_user", preflight, "--redact-file", cleanEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~nosuchuser_fyr_test/r.txt"}},
		{"pf_sd_tilde_user", preflight, "--state-dir", cleanEnv, []string{"--root", repo, "--state-dir", "~nosuchuser_fyr_test/sd"}},
		{"pf_default_cache_ctrl_home", preflight, "HOME", ctrlEnv, []string{"--root", repo, "--mode", "workflow"}},
		{"se_root_tilde_user", saveEv, "--root", cleanEnv, []string{"--root", "~nosuchuser_fyr_test", "--state-dir", stateDir, "--write-state", "x.md"}},
		{"se_rf_tilde_user", saveEv, "--redact-file", cleanEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~nosuchuser_fyr_test/r.txt", "--write-state", "x.md"}},
		{"se_sd_tilde_user", saveEv, "--state-dir", cleanEnv, []string{"--root", repo, "--state-dir", "~nosuchuser_fyr_test/sd", "--write-state", "x.md"}},
		{"se_ctrl_home_tilde_rf", saveEv, "--redact-file", ctrlEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~/r.txt", "--write-state", "x.md"}},
		{"val_ctrl_home_tilde_rf", validate, "--redact-file", ctrlEnv, []string{"--root", repo, "--state-dir", stateDir, "--redact-file", "~/r.txt"}},
	} {
		out, errs, code := runPyAudit(t, tc.env, "ok\n", tc.script, tc.args...)
		assertNoTracebackJSONError(t, tc.name, out, errs, code, 2, tc.wantSub)
	}
	for _, rc := range []struct {
		name, script string
		args         []string
		wantCode     int
	}{
		{"pa_pf_redacts_err", preflight, []string{"--root", "~nosuchuser/" + awsKey, "--state-dir", stateDir}, 2},
		{"pa_se_redacts_err", saveEv, []string{"--root", "~nosuchuser/" + awsKey, "--state-dir", stateDir, "--write-state", "x.md"}, 2},
		{"pa_val_redacts_err", validate, []string{"--root", "~nosuchuser/" + awsKey, "--state-dir", stateDir}, 1},
	} {
		out, errs, code := runPyAudit(t, cleanEnv, "ok\n", rc.script, rc.args...)
		assertNoTracebackJSONError(t, rc.name, out, errs, code, rc.wantCode, "[REDACTED]")
		if strings.Contains(out, awsKey) || strings.Contains(errs, awsKey) {
			t.Fatalf("%s: leaked secret in error output:\nstdout=%s\nstderr=%s", rc.name, out, errs)
		}
	}
}

func assertProjectAuditSpacedRootAndBlank(t *testing.T, scriptDir, tmpHome string) {
	t.Helper()
	parent := evalTempDir(t)
	spacedRepo := filepath.Join(parent, " dir ")
	sha, repoEnv := initAuditFixtureRepoAt(t, spacedRepo)
	env := withEnvOverrides(repoEnv, map[string]string{
		"HOME":                    tmpHome,
		"XDG_CACHE_HOME":          "",
		"PROJECT_AUDIT_STATE_DIR": "",
	})
	stateDir := evalTempDir(t)
	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")

	seedValidAuditState(t, scriptDir, spacedRepo, sha, stateDir, env)
	out, errs, code := runPyAudit(t, env, "", validate, "--root", spacedRepo, "--state-dir", stateDir)
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("project-audit spaced abs --root validate failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}
	out, errs, code = runProjectAuditPyInDir(t, parent, env, "", validate, "--root", " dir ", "--state-dir", stateDir)
	if code != 0 || !parseValidateResult(t, out).OK {
		t.Fatalf("project-audit spaced rel --root validate failed: code=%d stdout=%s stderr=%s", code, out, errs)
	}

	out, errs, code = runPyAudit(t, env, "", preflight, "--root", "   ", "--state-dir", stateDir)
	assertNoTracebackJSONError(t, "pa_pf_blank_root", out, errs, code, 2, "--root")
	out, errs, code = runPyAudit(t, env, "ok\n", saveEv, "--root", "   ", "--state-dir", stateDir, "--write-state", "x.md")
	assertNoTracebackJSONError(t, "pa_se_blank_root", out, errs, code, 2, "--root")
	out, errs, code = runPyAudit(t, env, "", validate, "--root", "   ", "--state-dir", stateDir)
	assertStructuredValidateFailNoTraceback(t, "pa_val_blank_root", out, errs, code, "--root")
}

func testProjectAuditToolRegexAndSymlinkHardening(t *testing.T, scriptDir string) {
	repo, sha, baseEnv := initAuditFixtureRepo(t)
	tmpHome := evalTempDir(t)
	stateDir := evalTempDir(t)
	cleanEnv := withEnvOverrides(baseEnv, map[string]string{
		"HOME":                    tmpHome,
		"XDG_CACHE_HOME":          "",
		"PROJECT_AUDIT_STATE_DIR": "",
	})
	seedValidAuditState(t, scriptDir, repo, sha, stateDir, cleanEnv)

	assertProjectAuditHostToolHardening(t, scriptDir, repo, tmpHome, cleanEnv)
	assertProjectAuditTrailingNewlineHardening(t, scriptDir, repo, sha, stateDir, cleanEnv)
	assertProjectAuditGitDirSymlinkEscape(t, scriptDir)
}

func assertProjectAuditHostToolHardening(t *testing.T, scriptDir, repo, tmpHome string, cleanEnv []string) {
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

	assertProjectAuditHostToolUnit(t, scriptDir, repo, callerDir, extDir, extBin, repoLinkToExt, extLinkToRepo, cleanEnv)

	relPathEnv := withEnvOverrides(cleanEnv, map[string]string{"PATH": "relbin"})
	out, _, code := runProjectAuditPyInDir(t, callerDir, relPathEnv, "",
		filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", evalTempDir(t), "--mode", "workflow")
	if code != 2 {
		t.Fatalf("relative PATH git attack: want exit 2, got %d\nstdout=%s", code, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preflight_scan.py executed repo-local git via relative PATH! marker=%s", marker)
	}
}

func assertProjectAuditHostToolUnit(t *testing.T, scriptDir, repo, callerDir, extDir, extBin, repoLinkToExt, extLinkToRepo string, cleanEnv []string) {
	t.Helper()
	pyCode := strings.Join([]string{
		"import os, pathlib, shutil, sys, unittest.mock as mock",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p, save_evidence as s, validate_audit as v",
		"repo, caller, ext_dir, ext_bin, r2e, e2r = pathlib.Path(sys.argv[2]), sys.argv[3], sys.argv[4], sys.argv[5], sys.argv[6], sys.argv[7]",
		"os.chdir(caller)",
		"for name, mod in (('preflight_scan', p), ('save_evidence', s), ('validate_audit', v)):",
		"    os.environ['PATH'] = 'relbin'",
		"    assert mod.resolve_host_tool('mytool', [repo]) is None, f'{name} accepted relative PATH'",
		"    os.environ['PATH'] = '~/bin'",
		"    assert mod.resolve_host_tool('mytool', [repo]) is None, f'{name} accepted tilde PATH'",
		"    for bad in ('rel/mytool', '~/bin/mytool', '~nosuch/bin/mytool', ext_bin + '\\n', ext_bin + '\\u0085', r2e, e2r):",
		"        with mock.patch.object(shutil, 'which', return_value=bad):",
		"            assert mod.resolve_host_tool('mytool', [repo]) is None, f'{name} accepted {bad!r}'",
		"    os.environ['PATH'] = os.path.join(ext_dir, 'sub', '..', 'bin')",
		"    got = mod.resolve_host_tool('mytool', [repo])",
		"    assert got == os.path.abspath(ext_bin), f'{name} expected norm abs {os.path.abspath(ext_bin)!r}, got {got!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo, callerDir, extDir, extBin, repoLinkToExt, extLinkToRepo)
	cmd.Env = cleanEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("project-audit resolve_host_tool hardening unit checks failed: %v\n%s", err, out)
	}
}

func assertProjectAuditTrailingNewlineHardening(t *testing.T, scriptDir, repo, sha, stateDir string, cleanEnv []string) {
	t.Helper()
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	validate := filepath.Join(scriptDir, "validate_audit.py")
	out, errs, code := runPyAudit(t, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--state-dir", stateDir, "--id", "ev-ok",
		"--authority", "static-tool", "--kind", "raw", "--command", "echo ok", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence valid --id: want exit 0, got %d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, _, code = runPyAudit(t, cleanEnv, "ok\n", saveEv,
		"--root", repo, "--state-dir", stateDir, "--id", "ev-nl\n",
		"--authority", "static-tool", "--kind", "raw", "--command", "echo ok", "--head-sha", sha)
	if code != 2 {
		t.Fatalf("save_evidence --id trailing newline: want exit 2, got %d\nstdout=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "evidence", "ev-nl\n.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("save_evidence wrote file for --id with trailing newline")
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
	out, errs, code = runPyAudit(t, cleanEnv, "", validate, "--root", repo, "--state-dir", sd)
	if code != 1 {
		t.Fatalf("validate trailing newline SHA/evidence_id: want exit 1, got %d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	joined := strings.Join(parseValidateResult(t, out).Errors, "\n")
	if !strings.Contains(joined, "invalid evidence_id") || !strings.Contains(joined, "last_audited_sha") || !strings.Contains(joined, "audited_sha") {
		t.Fatalf("expected invalid evidence_id, last_audited_sha, and audited_sha errors, got:\n%s", joined)
	}
	assertProjectAuditRegexTrailingNewlineUnit(t, scriptDir, repo, sha, cleanEnv)
}

func assertProjectAuditRegexTrailingNewlineUnit(t *testing.T, scriptDir, repo, sha string, cleanEnv []string) {
	t.Helper()
	unitStateDir := evalTempDir(t)
	pyCode := strings.Join([]string{
		"import contextlib, io, json, pathlib, re, sys",
		"from unittest import mock",
		"sys.dont_write_bytecode = True",
		"sys.path.insert(0, sys.argv[1])",
		"import preflight_scan as p, save_evidence as s, validate_audit as v",
		"repo, sha, state_dir = sys.argv[2], sys.argv[3], sys.argv[4]",
		"assert p.SHA_RE.match(sha) and not p.SHA_RE.match(sha + '\\n')",
		"assert p.SAFE_ID_RE.match('ev1') and not p.SAFE_ID_RE.match('ev1\\n')",
		"assert s.SAFE_ID_RE.match('ev1') and not s.SAFE_ID_RE.match('ev1\\n')",
		"assert v.SHA_RE.match(sha) and not v.SHA_RE.match(sha + '\\n')",
		"assert v.SAFE_EVIDENCE_ID_RE.match('ev1') and not v.SAFE_EVIDENCE_ID_RE.match('ev1\\n')",
		"assert s.validate_header_value('--id', 'ev1') is None",
		"for bad in ('ev-cr\\r', 'ev-lf\\n', 'ev-nul\\x00'):",
		"    herr = s.validate_header_value('--id', bad)",
		"    assert herr and '--id' in herr, f'validate_header_value missed {bad!r}: {herr!r}'",
		"def run_main(ev_id):",
		"    argv = ['save_evidence.py', '--root', repo, '--state-dir', state_dir,",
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
		"    assert rc == 2 and '--id' in err and 'CR/LF/NUL' in err, f'{bad!r}: rc={rc} out={out!r}'",
		"assert not (pathlib.Path(state_dir) / 'evidence').exists(), 'evidence dir created for rejected --id'",
		"rc, out = run_main('ev-clean')",
		"assert rc == 0 and (pathlib.Path(state_dir) / 'evidence' / 'ev-clean.txt').is_file(), f'valid --id failed: rc={rc} out={out!r}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo, sha, unitStateDir)
	cmd.Env = cleanEnv
	if pyOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("project-audit trailing-newline unit checks failed: %v\n%s", err, pyOut)
	}
}

func assertProjectAuditGitDirSymlinkEscape(t *testing.T, scriptDir string) {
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
		"files, _, err = p.enumerate_files(root, True)",
		"assert err is None, f'enumerate_files error: {err}'",
		"rels = {f.relative_to(root).as_posix() for f in files}",
		"assert 'keep.py' in rels and 'inner/target.txt' in rels, f'missing valid files: {rels}'",
		"assert 'sub/secret.txt' not in rels, f'escaped via symlink dir: {rels}'",
		"assert 'linkin/target.txt' not in rels, f'followed internal symlink dir: {rels}'",
	}, "\n")
	cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo)
	cmd.Env = env
	if pyOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("project-audit git dir symlink escape check failed: %v\n%s", err, pyOut)
	}
}

func testProjectAuditMarkdownCommentsAndSkillsTax(t *testing.T, scriptDir string) {
	assertProjectAuditMarkdownCommentsAndPlaceholders(t, scriptDir)
	assertProjectAuditTopLevelSkillsContextTax(t, scriptDir)
}

func assertProjectAuditMarkdownCommentsAndPlaceholders(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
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
	commitAuditFixtureChange(t, repo, env, "README.md", md, "add comment and placeholder cases")

	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", stateDir, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	assertAuditBrokenLinksMatchWS1(t, stateDir, "escapes_repo_root")
	assertAuditMarkdownUnitCases(t, scriptDir, env)
}

func assertProjectAuditTopLevelSkillsContextTax(t *testing.T, scriptDir string) {
	repo, _, env := initAuditFixtureRepo(t)
	stateDir := t.TempDir()
	seedTopLevelSkillFixture(t, repo, env)

	out, errs, code := runPyAudit(t, env, "", filepath.Join(scriptDir, "preflight_scan.py"),
		"--root", repo, "--state-dir", stateDir, "--mode", "full")
	if code != 0 {
		t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	assertAuditOnDemandSkillCount(t, stateDir, 2)
	assertAuditSkillsTaxDedupUnit(t, scriptDir, repo, env)
}

// TestProjectAuditVendoredExclusions verifies that project-audit's
// preflight_scan.py skips broken-link checks under skills/<name>/references/
// for regular symlink-free skills/VENDORED.md ## Forks rows, keeps SKILL.md
// checked, and refuses symlinked VENDORED.md.
func TestProjectAuditVendoredExclusions(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	scriptDir := filepath.Join(projectAuditDir(t), "scripts")
	script := filepath.Join(scriptDir, "preflight_scan.py")

	t.Run("vendored_forks_references_excluded_skill_md_checked", func(t *testing.T) {
		t.Parallel()
		repo, _, env := initAuditFixtureRepo(t)
		stateDir := evalTempDir(t)
		seedVendoredForkLinksFixture(t, repo, env)

		out, errs, code := runPyAudit(t, env, "", script,
			"--root", repo, "--state-dir", stateDir, "--mode", "full")
		if code != 0 {
			t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
		}
		broken := readBrokenMDLinks(t, stateDir)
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

		// Direct 3-arg check_markdown_links unit check without explicit cache arg.
		pyCode := strings.Join([]string{
			"import pathlib, sys",
			"sys.dont_write_bytecode = True",
			"sys.path.insert(0, sys.argv[1])",
			"import preflight_scan as p",
			"root = pathlib.Path(sys.argv[2])",
			"ref = root / 'skills/vendored-fork/references/README.md'",
			"assert p.check_markdown_links(root, ref, ref.read_text(encoding='utf-8')) == []",
			"sk = root / 'skills/vendored-fork/SKILL.md'",
			"assert len(p.check_markdown_links(root, sk, sk.read_text(encoding='utf-8'))) == 1",
		}, "\n")
		cmd := exec.Command("python3", "-B", "-c", pyCode, scriptDir, repo)
		cmd.Env = env
		if pyOut, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("direct check_markdown_links unit check failed: %v\n%s", err, pyOut)
		}
	})

	t.Run("symlinked_vendored_md_refused", func(t *testing.T) {
		t.Parallel()
		repo, _, env := initAuditFixtureRepo(t)
		stateDir := evalTempDir(t)
		seedVendoredForkLinksFixture(t, repo, env)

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

		out, errs, code := runPyAudit(t, env, "", script,
			"--root", repo, "--state-dir", stateDir, "--mode", "full")
		if code != 0 {
			t.Fatalf("preflight exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
		}
		broken := readBrokenMDLinks(t, stateDir)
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
}

func TestProjectAuditVendoredHeadingLinearAndTableHeader(t *testing.T) {
	t.Parallel()
	assertVendoredHeadingLinearAndTableHeader(t, filepath.Join(projectAuditDir(t), "scripts"))
}
