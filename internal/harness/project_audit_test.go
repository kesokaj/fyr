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

	"github.com/kesokaj/fyr/internal/redact"
)

type validateAuditResult struct {
	OK         bool           `json:"ok"`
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
	cmdArgs := append([]string{"-B", script}, args...)
	cmd := exec.Command("python3", cmdArgs...)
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
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}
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
	return repo, runGit("rev-parse", "HEAD"), env
}

func makeAuditLedgerJSON(t *testing.T, repo, sha string) string {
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
	doc := map[string]any{
		"repo_root":   repo,
		"audited_sha": sha,
		"findings":    findings,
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
		"--state-dir", stateDir, "--id", "probe-sample", "--authority", "fixture-test",
		"--kind", "raw", "--command", "go test ./...", "--head-sha", sha)
	if code != 0 {
		t.Fatalf("save_evidence.py (--id) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, env, makeAuditLedgerJSON(t, repo, sha), filepath.Join(scriptDir, "save_evidence.py"),
		"--state-dir", stateDir, "--write-state", "coverage-ledger.json")
	if code != 0 {
		t.Fatalf("save_evidence.py (ledger) exit=%d\nstdout=%s\nstderr=%s", code, out, errs)
	}
	out, errs, code = runPyAudit(t, env, makeAuditFindingsJSON(t, repo, sha, baseValidFindings("return a + b")),
		filepath.Join(scriptDir, "save_evidence.py"), "--state-dir", stateDir, "--write-state", "findings.json")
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
	if fileCount != 16 {
		t.Errorf("skills/project-audit file count = %d, want 16", fileCount)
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
		"--state-dir", stateDir, "--id", "probe-redact", "--authority", "static-tool",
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
		"--state-dir", stateDir, "--write-state", "findings.json")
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
		"--state-dir", stateDir, "--write-state", "findings.json")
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
