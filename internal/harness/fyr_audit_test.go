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
	packPath := filepath.Join(dir, "references", "harness-pack.md")
	packData, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatalf("read harness-pack.md: %v", err)
	}
	if !strings.Contains(string(packData), "go test ./cmd/fyr -run TestHarnessMap") {
		t.Errorf("skills/fyr-audit/references/harness-pack.md must retain exact command `go test ./cmd/fyr -run TestHarnessMap`")
	}
}

func TestFyrAuditScriptsASTAndHygiene(t *testing.T) {
	t.Parallel()
	dir := fyrAuditDir(t)
	assertFyrAuditSkillMeta(t, dir)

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
	cleanEnv := envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR")

	linkTarget := evalTempDir(t)
	linkPath := filepath.Join(evalTempDir(t), "sym-state")
	if err := os.Symlink(linkTarget, linkPath); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name          string
		stateDir      string
		checkPath     string
		existedBefore bool
	}{
		{"inside_root", filepath.Join(repo, "nested-state"), filepath.Join(repo, "nested-state"), false},
		{"symlink_state_dir", linkPath, linkTarget, true},
		{"fyr_config_direct", filepath.Join(tmpHome, StateDir), filepath.Join(tmpHome, StateDir), false},
		{"agy_config_direct", filepath.Join(tmpHome, AgyRoot), filepath.Join(tmpHome, AgyRoot), false},
	}

	preflight := filepath.Join(scriptDir, "preflight_scan.py")
	saveEv := filepath.Join(scriptDir, "save_evidence.py")
	for _, tc := range cases {
		out, _, code := runPyAudit(t, cleanEnv, "", preflight,
			"--root", repo, "--home", tmpHome, "--state-dir", tc.stateDir, "--mode", "full")
		assertJSONError(t, "preflight/"+tc.name, out, code)
		assertDirUntouched(t, "preflight/"+tc.name, tc.checkPath, tc.existedBefore)

		out, _, code = runPyAudit(t, cleanEnv, "payload\n", saveEv,
			"--root", repo, "--home", tmpHome, "--state-dir", tc.stateDir,
			"--write-state", "findings.json")
		assertJSONError(t, "save_evidence/"+tc.name, out, code)
		assertDirUntouched(t, "save_evidence/"+tc.name, tc.checkPath, tc.existedBefore)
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
