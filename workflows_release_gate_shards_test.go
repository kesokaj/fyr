package fyr

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runPyInline(t *testing.T, script string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	cmd := exec.Command("python3", append([]string{"-B", "-c", script}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python3 check failed: %v\n%s", err, out)
	}
}

func runGitInDir(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = overrideEnv(os.Environ(), map[string]string{"GIT_DIR": "", "GIT_WORK_TREE": ""})
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func countFileLOC(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(raw) == 0 {
		return 0
	}
	n := strings.Count(string(raw), "\n")
	if raw[len(raw)-1] != '\n' {
		n++
	}
	return n
}

func TestReleaseGateSecurityWeightedShards(t *testing.T) {
	t.Parallel()
	t.Run("test_refactor_packs_security_into_at_most_2_shards", testSecurityWeightedPacking)
	t.Run("security_sensitive_tests_keep_full_weight", testSecuritySensitiveTestWeights)
	t.Run("out_of_shard_prompts_cite_3_bucket_triage", testOutOfShardThreeBucketWording)
	t.Run("delta_from_validates_fail_closed_and_metadata_only", testReleaseGateDeltaFrom)
	t.Run("fyr_wf_shards_unbound_deps_and_loc_budgets", testShardsModuleUnboundAndLOC)
}

func testSecurityWeightedPacking(t *testing.T) {
	t.Parallel()
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	const pyCheck = `
import importlib.util, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

# 1. Moderate test-refactor diff: 60 routine *_test.go (4 KiB each) + 4 non-test .go (2 KiB each).
routine_60 = [f"internal/pkg{d:02d}/f{i}_test.go" for d in range(10) for i in range(6)]
prod_4 = [f"internal/pkg00/p{i}.go" for i in range(4)]
files_64 = routine_60 + prod_4
diff_64 = {p: (4096 if p.endswith("_test.go") else 2048) for p in files_64}
rev_64 = wf.build_file_shards(files_64, diff_bytes=diff_64)
sec_64 = wf.build_security_shards(files_64, diff_bytes=diff_64)
assert len(rev_64) >= 3, f"expected reviewer full sharding (>=3), got {len(rev_64)}"
assert len(sec_64) <= 2, f"expected security <=2 shards, got {len(sec_64)}"
assert sorted(p for s in rev_64 for p in s["files"]) == sorted(files_64)
if sec_64:
    assert sorted(p for s in sec_64 for p in s["files"]) == sorted(files_64)

# 2. Massive test-refactor diff: 200 routine *_test.go (4 KiB raw -> 512 B cap = 100 KiB > 96 KiB) + 5 non-test.
routine_200 = [f"internal/p{d:02d}/t{i:02d}_test.go" for d in range(10) for i in range(20)]
prod_5 = [f"internal/p00/src{i}.go" for i in range(5)]
files_205 = routine_200 + prod_5
diff_205 = {p: (4096 if p.endswith("_test.go") else 2048) for p in files_205}
rev_205 = wf.build_file_shards(files_205, diff_bytes=diff_205)
sec_205 = wf.build_security_shards(files_205, diff_bytes=diff_205)
assert len(rev_205) == wf.MAX_RELEASE_SHARDS, f"reviewer shards = {len(rev_205)}, want {wf.MAX_RELEASE_SHARDS}"
assert 1 <= len(sec_205) <= 2, f"security shards = {len(sec_205)}, want 1..2"
assert sorted(p for s in sec_205 for p in s["files"]) == sorted(files_205), "security shards missed files"
`
	runPyInline(t, pyCheck, absLib)

	// End-to-end release_gate.py on a git repo with 45 routine *_test.go + 3 non-test files.
	var files []string
	for d := 0; d < 9; d++ {
		for i := 0; i < 5; i++ {
			files = append(files, fmt.Sprintf("internal/p%d/f%d_test.go", d, i))
		}
	}
	files = append(files, "internal/p0/core.go", "workflows/helper.py", "skills/demo/SKILL.md")
	repo := initTestGitRange(t, files)
	bigPayload := strings.Repeat("// routine test line\n", 200)
	for _, rel := range files {
		if strings.HasSuffix(rel, "_test.go") {
			if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(rel)), []byte(bigPayload), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	runGitInDir(t, repo, "add", ".")
	runGitInDir(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "grow routine tests")

	res := runWorkflowScriptWithOpts(t, "workflows/release_gate.py", map[string]any{
		"base_ref": "v1.0.0", "run_reviewer": true, "run_security": true, "run_verifier": false,
	}, workflowExecOpts{workDir: repo, homeDir: t.TempDir()})
	if res.Output["gate_verdict"] != "SHIP" {
		t.Fatalf("gate_verdict = %v, want SHIP", res.Output["gate_verdict"])
	}
	var revCalls, secCalls []workflowAgentCall
	for _, c := range res.Calls {
		switch c.TypeName {
		case "reviewer":
			revCalls = append(revCalls, c)
		case "security":
			secCalls = append(secCalls, c)
		}
	}
	if len(revCalls) < 3 {
		t.Fatalf("reviewer calls = %d, want >= 3 (full sharding)", len(revCalls))
	}
	if len(secCalls) < 1 || len(secCalls) > 2 {
		t.Fatalf("security calls = %d, want 1..2 (security-weighted packing)", len(secCalls))
	}
	// Verify every file appears in reviewer shards; if security is sharded, verify 100% file coverage.
	var revAll, secAll strings.Builder
	for _, c := range revCalls {
		revAll.WriteString(c.Prompt)
	}
	for _, c := range secCalls {
		secAll.WriteString(c.Prompt)
	}
	for _, p := range files {
		if !strings.Contains(revAll.String(), p) {
			t.Errorf("reviewer shards missing file %q", p)
		}
		if len(secCalls) > 1 && !strings.Contains(secAll.String(), p) {
			t.Errorf("security shards missing file %q", p)
		}
	}
}

func testSecuritySensitiveTestWeights(t *testing.T) {
	t.Parallel()
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	const pyCheck = `
import importlib.util, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

assert wf.SECURITY_ROUTINE_TEST_CAP == 512, f"cap={wf.SECURITY_ROUTINE_TEST_CAP!r}"
sensitive = [
    "internal/redact/block_test.go",
    "internal/hooks/guard/bash_test.go",
    "internal/isolate/worker_test.go",
    "internal/creds/load_test.go",
    "internal/auth/oidc_test.go",
    "internal/secret/scan_test.go",
    "internal/state/archive_security_test.go",
    "internal/pkg/confinement_test.go",
    "internal/isolate/landlock_linux_test.go",
    "internal/isolate/seatbelt_darwin_test.go",
]
for p in sensitive:
    assert wf.is_security_sensitive_test(p), f"missed security-sensitive test: {p}"
    assert wf.security_file_byte_weight(p, diff_bytes={p: 30000}) == 30000, f"truncated sensitive test weight: {p}"

non_test = [
    "internal/gate/verify.go",
    "workflows/release_gate.py",
    "skills/fyr-release/SKILL.md",
    ".agents/trail.jsonl",
    "README.md",
]
for p in non_test:
    assert wf.security_file_byte_weight(p, diff_bytes={p: 25000}) == 25000, f"truncated non-test weight: {p}"

routine = ["internal/metrics/foo_test.go", "internal/search/bar_test.go", "web/app.test.ts", "scripts/test_helper.py"]
for p in routine:
    assert not wf.is_security_sensitive_test(p), f"false positive sensitive test: {p}"
    assert wf.security_file_byte_weight(p, diff_bytes={p: 15000}) == 512, f"routine test not capped at 512: {p}"
    assert wf.security_file_byte_weight(p, diff_bytes={p: 200}) == 200, f"small routine test inflated: {p}"
    assert wf.security_file_byte_weight(p, diff_bytes={p: 0}) == 0, f"zero routine test inflated: {p}"

# 30 security-sensitive test files (6 KiB each = 180 KiB) keep full weight and shard fully (>= 2 shards).
sec_heavy = [f"internal/redact/r{i:02d}_test.go" for i in range(15)] + [f"internal/auth/a{i:02d}_test.go" for i in range(15)]
sec_diff = {p: 6144 for p in sec_heavy}
shards = wf.build_security_shards(sec_heavy, diff_bytes=sec_diff)
assert len(shards) >= 2, f"security-sensitive tests collapsed to {len(shards)} shards"
assert sorted(p for s in shards for p in s["files"]) == sorted(sec_heavy)
`
	runPyInline(t, pyCheck, absLib)
}

func testOutOfShardThreeBucketWording(t *testing.T) {
	t.Parallel()
	absGate, err := filepath.Abs("workflows/release_gate.py")
	if err != nil {
		t.Fatal(err)
	}
	const pyCheck = `
import ast, sys
sys.dont_write_bytecode = True
src = open(sys.argv[1], encoding="utf-8").read()
tree = ast.parse(src, sys.argv[1])
keep = {"STAGE_SCHEMA", "_VALID_STATUSES", "_VALID_VERDICTS", "_ROLE_PREAMBLES"}
body = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef))
    or (isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id in keep for t in n.targets))
]
ns = {"__file__": sys.argv[1]}
exec(compile(ast.Module(body=body, type_ignores=[]), sys.argv[1], "exec"), ns)
ns["_wf"] = ns["_load_workflow_lib"]()

shard = {"index": 1, "total": 2, "label": "internal/gate", "files": ["internal/gate/verify.go"]}
want = "explicitly triaged per 3-bucket review policy (never auto-queued to TODO.md for low nits)"
rev = ns["_reviewer_spec"]("Commits v1.0.0..HEAD", "v1.1.0", "2026-12-30", shard=shard)
sec = ns["_security_spec"]("Commits v1.0.0..HEAD", "v1.1.0", "2026-12-30", shard=shard)
for label, spec in (("reviewer", rev), ("security", sec)):
    for key in ("prompt", "headless_prompt"):
        txt = spec[key]
        assert want in txt, f"{label}.{key} missing 3-bucket triage wording:\n{txt}"
        assert "routed to" not in txt.lower(), f"{label}.{key} still has TODO.md auto-dump wording:\n{txt}"
assert "exceeding 400 lines" in sec["prompt"] and "Read EVERY non-test" in sec["prompt"]
`
	runPyInline(t, pyCheck, absGate)
}

func testReleaseGateDeltaFrom(t *testing.T) {
	t.Parallel()
	// Build repo with v1.0.0 -> commit1 (alpha.go, tag v1.1.0) -> commit2 (beta.go).
	repo := initTestGitRange(t, []string{"internal/a/alpha.go"})
	runGitInDir(t, repo, "-c", "tag.gpgSign=false", "tag", "v1.1.0")
	beta := filepath.Join(repo, "internal", "b", "beta.go")
	if err := os.MkdirAll(filepath.Dir(beta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(beta, []byte("// beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitInDir(t, repo, "add", ".")
	runGitInDir(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "add beta")

	// Must-pass: omitted delta_from echoes "".
	resEmpty := runWorkflowScriptWithOpts(t, "workflows/release_gate.py", map[string]any{
		"base_ref": "v1.0.0", "run_reviewer": true, "run_security": false, "run_verifier": false,
	}, workflowExecOpts{workDir: repo, homeDir: t.TempDir()})
	if got, ok := resEmpty.Output["delta_from"]; !ok || got != "" {
		t.Fatalf("omitted delta_from output = %#v (present=%v), want empty string", got, ok)
	}

	// Must-pass: valid delta_from echoes metadata-only while base_ref remains sole diff base.
	// Add 21 files between v1.0.0 and v1.1.0 so sharding proves alpha01.go (before v1.1.0) is still in base_ref..HEAD.
	for i := 1; i <= 21; i++ {
		p := filepath.Join(repo, "internal", "a", fmt.Sprintf("pre%02d.go", i))
		if err := os.WriteFile(p, []byte("// pre\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitInDir(t, repo, "add", ".")
	runGitInDir(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "pre-delta files")
	runGitInDir(t, repo, "-c", "tag.gpgSign=false", "tag", "v1.2.0")
	if err := os.WriteFile(filepath.Join(repo, "internal", "b", "post.go"), []byte("// post\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitInDir(t, repo, "add", ".")
	runGitInDir(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "post-delta file")

	resMeta := runWorkflowScriptWithOpts(t, "workflows/release_gate.py", map[string]any{
		"base_ref": "v1.0.0", "head_ref": "HEAD", "delta_from": "v1.2.0",
		"run_reviewer": true, "run_security": false, "run_verifier": false,
	}, workflowExecOpts{workDir: repo, homeDir: t.TempDir()})
	if resMeta.Output["gate_verdict"] != "SHIP" {
		t.Fatalf("delta_from run verdict = %v, want SHIP", resMeta.Output["gate_verdict"])
	}
	if resMeta.Output["delta_from"] != "v1.2.0" {
		t.Fatalf("delta_from output = %#v, want %q", resMeta.Output["delta_from"], "v1.2.0")
	}
	var allPrompts strings.Builder
	for _, c := range resMeta.Calls {
		allPrompts.WriteString(c.Prompt)
	}
	if !strings.Contains(allPrompts.String(), "internal/a/pre01.go") || !strings.Contains(allPrompts.String(), "internal/b/post.go") {
		t.Fatalf("delta_from altered diff base instead of staying metadata-only (base_ref=v1.0.0 files missing)")
	}

	// Must-fail: invalid delta_from values fail closed with ValueError mentioning delta_from.
	for _, bad := range []any{"--output=pwn", "v1.0.0..HEAD", "v1.0.0 HEAD", "v1.0.0\n", "v1.0.0\x7f", 123} {
		errOut := runWorkflowScriptExpectErrorInDir(t, "workflows/release_gate.py", map[string]any{
			"base_ref": "v1.0.0", "delta_from": bad, "run_reviewer": true, "run_security": false,
		}, repo)
		if !strings.Contains(errOut, "delta_from") {
			t.Fatalf("bad delta_from %#v did not fail closed naming delta_from:\n%s", bad, errOut)
		}
	}
}

func testShardsModuleUnboundAndLOC(t *testing.T) {
	t.Parallel()
	absShards, err := filepath.Abs("workflows/fyr_wf_shards.py")
	if err != nil {
		t.Fatal(err)
	}
	const pyUnbound = `
import importlib.util, sys
sys.dont_write_bytecode = True
sp = importlib.util.spec_from_file_location("unbound_fyr_wf_shards", sys.argv[1])
um = importlib.util.module_from_spec(sp)
sp.loader.exec_module(um)
for fn_name, fn_args in (
    ("_has_control_chars", ("abc",)),
    ("resolve_bin", ("git",)),
    ("headless_env", ()),
    ("diff_byte_weights", ("v1.0.0", "HEAD", ["README.md"])),
    ("is_safe_changed_path", ("README.md",)),
):
    try:
        getattr(um, fn_name)(*fn_args)
    except RuntimeError as exc:
        assert "_bind_deps" in str(exc), f"{fn_name} RuntimeError missing _bind_deps hint: {exc}"
    else:
        raise AssertionError(f"fyr_wf_shards.{fn_name} failed open before _bind_deps()")
`
	runPyInline(t, pyUnbound, absShards)

	if loc := countFileLOC(t, "workflows/fyr_wf_shards.py"); loc > 300 {
		t.Errorf("workflows/fyr_wf_shards.py has %d LOC, want <= 300", loc)
	}
	if loc := countFileLOC(t, "workflows/release_gate.py"); loc >= 1175 {
		t.Errorf("workflows/release_gate.py has %d LOC, want strictly < 1175", loc)
	}

	// Symlink-parent traversal (sub/linkdir/../secret.txt) and absolute paths must fail closed.
	tmp := t.TempDir()
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	const pyConfinement = `
import importlib.util, os, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

root = sys.argv[2]
outside = os.path.join(root, "outside")
repo = os.path.join(root, "repo")
os.makedirs(os.path.join(outside, "inner"))
os.makedirs(os.path.join(repo, "sub"))
secret = os.path.join(outside, "secret.txt")
with open(secret, "w", encoding="utf-8") as fh:
    fh.write("line\n" * 10)
os.symlink(os.path.join(outside, "inner"), os.path.join(repo, "sub", "linkdir"))
good = os.path.join(repo, "sub", "ok.txt")
with open(good, "w", encoding="utf-8") as fh:
    fh.write("line\n" * 5)

os.chdir(repo)
assert wf.safe_regular_file_stat("sub/ok.txt") is not None
assert wf.file_lines_exceed("sub/ok.txt", 3) is True
for bad in ("sub/linkdir/../secret.txt", secret, good, "../outside/secret.txt"):
    assert wf.safe_regular_file_stat(bad) is None, f"safe_regular_file_stat escaped on {bad!r}"
    assert wf.file_lines_exceed(bad, 1) is False, f"file_lines_exceed escaped on {bad!r}"
flags = wf.git_safe_flags()
for req in ("diff.relative=false", "log.showSignature=false", "gpg.program=", "gpg.ssh.program="):
    assert req in flags, f"git_safe_flags missing {req}"
`
	runPyInline(t, pyConfinement, absLib, tmp)

	absGate, err := filepath.Abs("workflows/release_gate.py")
	if err != nil {
		t.Fatal(err)
	}
	const pyLabel = `
import ast, importlib.util, re, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
with open(sys.argv[2], "r", encoding="utf-8") as fh:
    tree = ast.parse(fh.read(), filename=sys.argv[2])
fn = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "_safe_shard_label")
ns = {"re": re, "_wf": wf}
exec(compile(ast.Module(body=[fn], type_ignores=[]), sys.argv[2], "exec"), ns)
safe_label = ns["_safe_shard_label"]
assert safe_label("internal/gate + 2 dirs") == "internal/gate + 2 dirs"
dirty = safe_label("foo\nbar\x1b[31m\x60rm -rf\x60\t" + "x" * 120)
assert len(dirty) <= 80 and "\n" not in dirty and "\x1b" not in dirty and "\x60" not in dirty
assert safe_label("   ") == "shard" and safe_label("!!!") == "___"
fake_tok = "gh" + "p_" + "A" * 36
assert fake_tok not in safe_label(fake_tok)
`
	runPyInline(t, pyLabel, absLib, absGate)
}
