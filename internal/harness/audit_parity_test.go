package harness

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

// TestAuditSkillsPreflightParity catches drift between
// skills/project-audit/scripts/preflight_scan.py and
// skills/fyr-audit/scripts/preflight_scan.py by running both against the same
// fixture repo and comparing workspace fingerprints, schema fields, and
// secret-redaction behavior.
func TestAuditSkillsPreflightParity(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	projScript := filepath.Join(projectAuditDir(t), "scripts", "preflight_scan.py")
	fyrScript := filepath.Join(fyrAuditDir(t), "scripts", "preflight_scan.py")

	repo, _, baseEnv := initAuditFixtureRepo(t)
	synthGH := "gh" + "p_" + strings.Repeat("a1B2", 8)
	customNeedle := "PARITY-CUSTOM-LITERAL-73915"

	// Exercise dirty tracked diff, untracked file, ignored file, and broken link
	// containing both a built-in secret shape and a --redact-file custom literal.
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ignored.log"), []byte("ignored artifact\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "wip.go"), []byte("package wip\n\nfunc Wip() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(repo, "README.md"),
		[]byte("# Sample\n\nSee [leak](missing-"+synthGH+"-"+customNeedle+".md).\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	scratchBase := evalTempDir(t)
	redactFile := filepath.Join(scratchBase, "redact.txt")
	if err := os.WriteFile(redactFile, []byte(customNeedle+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchHome := filepath.Join(scratchBase, "home")
	if err := os.MkdirAll(scratchHome, 0o700); err != nil {
		t.Fatal(err)
	}
	projState := filepath.Join(scratchBase, "proj-state")
	fyrState := filepath.Join(scratchHome, StateDir, "audit", "parity-state")
	env := envWithKey(baseEnv, "HOME", scratchHome)

	projOut, projErr, projRC := runPyAuditInDir(
		t, scratchBase, env, "", projScript,
		"--root", repo, "--state-dir", projState, "--redact-file", redactFile,
	)
	if projRC != 0 {
		t.Fatalf("project-audit preflight_scan.py rc=%d\nstdout:\n%s\nstderr:\n%s", projRC, projOut, projErr)
	}
	fyrOut, fyrErr, fyrRC := runPyAuditInDir(
		t, scratchBase, env, "", fyrScript,
		"--root", repo, "--home", scratchHome, "--state-dir", fyrState, "--redact-file", redactFile,
	)
	if fyrRC != 0 {
		t.Fatalf("fyr-audit preflight_scan.py rc=%d\nstdout:\n%s\nstderr:\n%s", fyrRC, fyrOut, fyrErr)
	}

	projDigest := parseJSONMap(t, "project-audit digest", projOut)
	fyrDigest := parseJSONMap(t, "fyr-audit digest", fyrOut)

	projSummaryBytes, err := os.ReadFile(filepath.Join(projState, "preflight-summary.json"))
	if err != nil {
		t.Fatalf("read project-audit summary: %v", err)
	}
	fyrSummaryBytes, err := os.ReadFile(filepath.Join(fyrState, "preflight-summary.json"))
	if err != nil {
		t.Fatalf("read fyr-audit summary: %v", err)
	}
	projSummary := parseJSONMap(t, "project-audit summary", string(projSummaryBytes))
	fyrSummary := parseJSONMap(t, "fyr-audit summary", string(fyrSummaryBytes))

	assertFingerprintParity(t, projDigest, fyrDigest, projSummary, fyrSummary)
	assertPreflightSchemaParity(t, projDigest, fyrDigest, projSummary, fyrSummary)
	assertEndToEndRedactionParity(t, projOut, fyrOut, string(projSummaryBytes), string(fyrSummaryBytes), projSummary, fyrSummary, synthGH, customNeedle)

	t.Run("redaction_corpus_parity", func(t *testing.T) {
		t.Parallel()
		assertRedactionCorpusParity(t, projectAuditDir(t), fyrAuditDir(t), env)
	})
}

func parseJSONMap(t *testing.T, label, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal %s: %v\nraw:\n%s", label, err, raw)
	}
	return m
}

func assertFingerprintParity(t *testing.T, projDigest, fyrDigest, projSummary, fyrSummary map[string]any) {
	t.Helper()
	pFP, okP := projDigest["workspace_fingerprint"].(map[string]any)
	fFP, okF := fyrDigest["workspace_fingerprint"].(map[string]any)
	if !okP || !okF {
		t.Fatalf("missing workspace_fingerprint: proj=%T fyr=%T", projDigest["workspace_fingerprint"], fyrDigest["workspace_fingerprint"])
	}
	if !reflect.DeepEqual(pFP, fFP) {
		t.Errorf("workspace_fingerprint mismatch:\nproject-audit: %#v\nfyr-audit:     %#v", pFP, fFP)
	}
	if !reflect.DeepEqual(projSummary["workspace_fingerprint"], fyrSummary["workspace_fingerprint"]) {
		t.Errorf("summary workspace_fingerprint mismatch:\nproject-audit: %#v\nfyr-audit:     %#v", projSummary["workspace_fingerprint"], fyrSummary["workspace_fingerprint"])
	}
	for _, key := range []string{
		"is_git", "head_sha", "tracked_untracked_sha256", "tracked_untracked_count",
		"worktree_diff_sha256", "untracked_contents_sha256", "ignored_sha256", "ignored_count",
	} {
		v, ok := pFP[key]
		if !ok || v == nil || v == "" {
			t.Errorf("workspace_fingerprint[%q] missing or empty: %#v", key, pFP)
		}
	}
	if got, _ := pFP["ignored_count"].(float64); got < 1 {
		t.Errorf("workspace_fingerprint ignored_count = %v, want >= 1", pFP["ignored_count"])
	}
}

func assertPreflightSchemaParity(t *testing.T, projDigest, fyrDigest, projSummary, fyrSummary map[string]any) {
	t.Helper()
	assertKeySetParity(t, "digest", projDigest, fyrDigest, []string{"harness_pack_active"})
	assertKeySetParity(t, "preflight-summary", projSummary, fyrSummary, []string{"harness_pack_active"})

	for _, key := range []string{
		"mode", "head_sha", "dirty_count", "delta_error", "changed_since_last_audit_count",
		"always_on_est_tokens", "always_on_flags", "source_files", "source_lines",
		"recommended_adaptive_depth", "files_over_400_loc_count", "broken_md_links_count",
		"guardrails_counts", "native_tools_run", "native_tools_missing",
	} {
		if !reflect.DeepEqual(projDigest[key], fyrDigest[key]) {
			t.Errorf("digest[%q] drift:\nproject-audit: %#v\nfyr-audit:     %#v", key, projDigest[key], fyrDigest[key])
		}
	}
	if !reflect.DeepEqual(projSummary["skipped_files_count"], fyrSummary["skipped_files_count"]) {
		t.Errorf("summary[skipped_files_count] drift: project-audit=%v fyr-audit=%v", projSummary["skipped_files_count"], fyrSummary["skipped_files_count"])
	}
}

func assertKeySetParity(t *testing.T, label string, proj, fyr map[string]any, fyrOnlyAllowed []string) {
	t.Helper()
	projKeys := slices.Sorted(maps.Keys(proj))
	fyrCopy := maps.Clone(fyr)
	for _, k := range fyrOnlyAllowed {
		if _, ok := fyrCopy[k]; !ok {
			t.Errorf("%s: fyr-audit missing expected fyr-only key %q", label, k)
		}
		delete(fyrCopy, k)
	}
	fyrKeys := slices.Sorted(maps.Keys(fyrCopy))
	if !slices.Equal(projKeys, fyrKeys) {
		t.Errorf("%s top-level schema drift:\nproject-audit: %v\nfyr-audit (-%v): %v", label, projKeys, fyrOnlyAllowed, fyrKeys)
	}
}

func assertEndToEndRedactionParity(
	t *testing.T,
	projOut, fyrOut, projSumRaw, fyrSumRaw string,
	projSummary, fyrSummary map[string]any,
	secretToken, customNeedle string,
) {
	t.Helper()
	for label, body := range map[string]string{
		"project-audit stdout":  projOut,
		"fyr-audit stdout":      fyrOut,
		"project-audit summary": projSumRaw,
		"fyr-audit summary":     fyrSumRaw,
	} {
		for _, secret := range []string{secretToken, customNeedle} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaked secret %q", label, secret)
			}
		}
	}
	if !strings.Contains(projSumRaw, "[REDACTED]") || !strings.Contains(fyrSumRaw, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in both preflight summaries")
	}
	pCode, _ := projSummary["code_and_docs"].(map[string]any)
	fCode, _ := fyrSummary["code_and_docs"].(map[string]any)
	if !reflect.DeepEqual(pCode["broken_relative_md_links_sample"], fCode["broken_relative_md_links_sample"]) {
		t.Errorf("redacted broken_relative_md_links_sample drift:\nproject-audit: %#v\nfyr-audit:     %#v",
			pCode["broken_relative_md_links_sample"], fCode["broken_relative_md_links_sample"])
	}
}

func assertRedactionCorpusParity(t *testing.T, projDir, fyrDir string, env []string) {
	t.Helper()
	py := `
import importlib.util, json, sys
from pathlib import Path

def load_mod(name, path):
  spec = importlib.util.spec_from_file_location(name, path)
  mod = importlib.util.module_from_spec(spec)
  spec.loader.exec_module(mod)
  return mod

proj = load_mod("proj_preflight", Path(sys.argv[1]) / "scripts" / "preflight_scan.py")
fyr = load_mod("fyr_audit_guard", Path(sys.argv[2]) / "scripts" / "audit_guard.py")

gh = "gh" + "p_" + "a1B2" * 8
aws = "AK" + "IA" + "1234567890ABCDEF"
gcp = "AI" + "za" + "SyA1234567890abcdefghijklmnopQRSTUV"
goc = "GOC" + "SPX-" + "AbCdEfGhIjKlMnOpQr"
gref = "1/" + "/0" + "AbCdEfGhIjKlMnOpQrStUvWx"
jwt = "ey" + "JhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0." + "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
pem = "-----BEG" + "IN RSA PRIV" + "ATE KEY-----\nMIIEowIBAAKCAQEAtestbody\n-----E" + "ND RSA PRIV" + "ATE KEY-----"
pem_lower = "-----beg" + "in rsa priv" + "ate key-----\nMIIEowIBAAKCAQEAlowerbody99\n-----e" + "nd rsa priv" + "ate key-----"
pem_orphan_body = "MIIEowIBAAKCAQEA7v8k9mN2pQ4rS6tU8vW0xY2zA4bC6dE8fG0hI2jK4lM6nO8p"
pem_orphan = "clean before\n" + pem_orphan_body + "\n-----E" + "ND RSA PRIV" + "ATE KEY-----\nclean after"
auth_hdr = "Auth" + "orization: " + "Bear" + "er " + "topsecretbearertoken12345"
url_cred = "https:" + "//" + "alice" + ":" + "SuperSecretPass99" + "@example.invalid/db"
stripe_tok = "sk_" + "live_" + "verysecretvalue999"
stripe_wh = "wh" + "sec_" + "1234567890abcdef1234"
pypi_tok = "py" + "pi-" + "AgEIcHlwaS5vcmc1234567890"
slack_tok = "xap" + "p-1-" + "A0123456789-abcdef1234"
discord_wh = "https:" + "//disc" + "ord.com/api/web" + "hooks/123456789/SecretWebhookTok99"
teams_wh = "https:" + "//contoso.web" + "hook.office.com/web" + "hookb2/abcdef123456"
npm_tok = "npm" + "_" + "1234567890abcdefghijklmnop"
hf_tok = "hf" + "_" + "1234567890abcdefghijklmnop"
age_tok = "AGE-" + "SECRET-KEY-1" + "QQQQQQQQQQQQQQQQ"
do_tok = "do" + "p_v1_" + "1234567890abcdef1234"
dckr_tok = "dckr" + "_pat_" + "1234567890ab"
sg_tok = "S" + "G." + "1234567890abcdef" + "." + "fedcba0987654321"
vault_tok = "hv" + "s." + "1234567890abcdefghij"
tf_tok = "abc123.at" + "lasv1." + "zzzzzzzzzzzzz"
nul_gh = "gh" + "p_\x00" + "a1B2" * 8
nul_assign = "pa" + "ss\x00word=NulSplitSecret99"
db_p_assign = "db_pa" + "ss=DbPassSecret99"
prod_p_assign = "PA" + "SS_PROD=ProdPassSecret99"
v2_tok_assign = "TOK" + "EN_V2=TokV2Secret99"
kv_assign = "api_" + "key" + "=" + stripe_tok
json_kv = '{"client_' + 'sec' + 'ret": "' + 'verysecretjsonvalue123"}'
benign = "normal log line: status=ok count=42 path=/repo/main.go"
benign_near_misses = [
  benign,
  "always_on_est_tok" + "ens: 123456",
  "est_tok" + "ens: 123456",
  "must-pa" + "ss: verified",
  "task_test_helper",
  "bypass=true",
  "evidence_authority: fixture-test",
]

corpus = {
  "texts": [
    gh, aws, gcp, goc, gref, jwt, pem, pem_lower, pem_orphan, auth_hdr, url_cred,
    stripe_tok, stripe_wh, pypi_tok, slack_tok, discord_wh, teams_wh, npm_tok, hf_tok,
    age_tok, do_tok, dckr_tok, sg_tok, vault_tok, tf_tok,
    nul_gh, nul_assign, db_p_assign, prod_p_assign, v2_tok_assign,
    kv_assign, json_kv, *benign_near_misses,
  ],
  "obj": {
    "api_" + "tok" + "en": "raw-object-" + "tok" + "en-value",
    "PA" + "SS_PROD": "raw-prod-pass-value",
    "TOK" + "EN_V2": "raw-tok-v2-value",
    "evidence_authority": "fixture-test",
    "always_on_est_tok" + "ens": 123456,
    "safe_field": benign,
    "nested": [gh, aws, url_cred, stripe_wh, pypi_tok],
  },
}

p_pats, p_err = proj.load_redact_patterns(None)
assert not p_err, p_err
f_pats, _, f_err = fyr.load_redact_patterns(None)
assert not f_err, f_err

out = {
  "proj_texts": [proj.redact_text(s, p_pats) for s in corpus["texts"]],
  "fyr_texts": [fyr.redact_text(s, f_pats) for s in corpus["texts"]],
  "proj_obj": proj.redact_obj(corpus["obj"], p_pats),
  "fyr_obj": fyr.redact_obj(corpus["obj"], f_pats),
  "benign_near_misses": benign_near_misses,
  "raw_secrets": [
    gh, aws, gcp, goc, gref, jwt, "MIIEowIBAAKCAQEAtestbody", "MIIEowIBAAKCAQEAlowerbody99",
    pem_orphan_body, "topsecretbearertoken12345", "SuperSecretPass99", stripe_tok, stripe_wh,
    pypi_tok, slack_tok, "SecretWebhookTok99", "abcdef123456", npm_tok, hf_tok, age_tok,
    do_tok, dckr_tok, sg_tok, vault_tok, tf_tok, "a1B2" * 8, "NulSplitSecret99",
    "DbPassSecret99", "ProdPassSecret99", "TokV2Secret99", "verysecretjsonvalue123",
    "raw-object-token-value", "raw-prod-pass-value", "raw-tok-v2-value",
  ],
}
print(json.dumps(out))
`
	cmd := exec.Command("python3", "-B", "-c", py, projDir, fyrDir)
	cmd.Env = env
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 redaction corpus parity failed: %v\n%s", err, string(raw))
	}
	res := parseJSONMap(t, "redaction corpus", string(raw))
	if !reflect.DeepEqual(res["proj_texts"], res["fyr_texts"]) {
		t.Errorf("redact_text corpus parity drift:\nproject-audit: %#v\nfyr-audit:     %#v", res["proj_texts"], res["fyr_texts"])
	}
	if !reflect.DeepEqual(res["proj_obj"], res["fyr_obj"]) {
		t.Errorf("redact_obj corpus parity drift:\nproject-audit: %#v\nfyr-audit:     %#v", res["proj_obj"], res["fyr_obj"])
	}
	projTexts, _ := res["proj_texts"].([]any)
	fyrTexts, _ := res["fyr_texts"].([]any)
	benignList, _ := res["benign_near_misses"].([]any)
	if len(benignList) == 0 || len(projTexts) < len(benignList) || len(fyrTexts) < len(benignList) {
		t.Fatalf("unexpected corpus lengths: proj=%d fyr=%d benign=%d", len(projTexts), len(fyrTexts), len(benignList))
	}
	for i, want := range benignList {
		pGot := projTexts[len(projTexts)-len(benignList)+i]
		fGot := fyrTexts[len(fyrTexts)-len(benignList)+i]
		if pGot != want {
			t.Errorf("project-audit benign near-miss[%d] altered: got %#v, want %#v", i, pGot, want)
		}
		if fGot != want {
			t.Errorf("fyr-audit benign near-miss[%d] altered: got %#v, want %#v", i, fGot, want)
		}
	}
	rawSecrets, ok := res["raw_secrets"].([]any)
	if !ok || len(rawSecrets) == 0 {
		t.Fatalf("missing or empty raw_secrets in redaction corpus output: %#v", res["raw_secrets"])
	}
	dumps := map[string]any{
		"project-audit": map[string]any{"t": res["proj_texts"], "o": res["proj_obj"]},
		"fyr-audit":     map[string]any{"t": res["fyr_texts"], "o": res["fyr_obj"]},
	}
	for label, payload := range dumps {
		redactedDump, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s redacted dump: %v", label, err)
		}
		for _, s := range rawSecrets {
			if sec, _ := s.(string); sec != "" && strings.Contains(string(redactedDump), sec) {
				t.Errorf("%s redaction corpus leaked raw secret %q in %s", label, sec, string(redactedDump))
			}
		}
	}
}

// TestAuditParityTestHasNoSecretLiterals pins that audit_parity_test.go
// constructs every synthetic redaction probe at runtime so no source line trips
// internal/redact (which fyr gate's secrets scan uses on added diff lines).
func TestAuditParityTestHasNoSecretLiterals(t *testing.T) {
	t.Parallel()
	// Must-fail self-check: confirm redact.FirstNeedle detects a runtime-assembled secret.
	probe := "gh" + "p_" + strings.Repeat("a1B2", 8)
	if _, ok := redact.FirstNeedle(probe); !ok {
		t.Fatal("redact.FirstNeedle self-check failed to detect synthetic github token")
	}

	raw, err := os.ReadFile("audit_parity_test.go")
	if err != nil {
		t.Fatalf("read audit_parity_test.go: %v", err)
	}
	src := string(raw)
	for i, line := range strings.Split(src, "\n") {
		if cls, ok := redact.FirstNeedle(line); ok {
			t.Errorf("audit_parity_test.go:%d matched secret pattern (%s)", i+1, cls)
		}
	}
	if redacted := redact.Redact(src); redacted != src {
		t.Errorf("redact.Redact modified audit_parity_test.go (secret pattern present)")
	}
}

var sharedPreflightPureHelpers = []string{
	"load_vendored_fork_skills",
	"_normalize_atx_heading_title",
	"_parse_vendored_fork_skills",
	"_find_closing_backticks",
	"_strip_md_comments_and_code",
	"_is_placeholder_md_target",
	"extract_inline_md_targets",
	"_is_vendored_fork_reference",
	"check_markdown_links",
	"compute_workspace_fingerprint",
}

const preflightHelperASTParityPy = `
import ast, copy, json, sys
from pathlib import Path

def dump(node):
  return ast.dump(node, include_attributes=False)

def parse_loop_body(src):
  indented = "\n".join("  " + ln if ln else "" for ln in src.strip().splitlines())
  return ast.parse("for _ in ():\n" + indented + "\n").body[0].body

def load_funcs(path):
  tree = ast.parse(Path(path).read_text(encoding="utf-8"), filename=path)
  return {
      n.name: n
      for n in tree.body
      if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef))
  }

FYR_LINK_CONFINEMENT = [dump(s) for s in parse_loop_body("""
raw_dest = (root / clean.lstrip("/")) if clean.startswith("/") else (path.parent / clean)
lexical = Path(os.path.normpath(str(raw_dest)))
try:
  lexical.relative_to(root_resolved)
except ValueError:
  broken.append({"doc": rel, "line": lineno, "target": target, "reason": "outside_repo"})
  continue
try:
  resolved = raw_dest.resolve()
except (OSError, ValueError):
  broken.append({"doc": rel, "line": lineno, "target": target, "reason": "invalid_target"})
  continue
try:
  resolved.relative_to(root_resolved)
except ValueError:
  broken.append({"doc": rel, "line": lineno, "target": target, "reason": "outside_repo"})
  continue
try:
  if resolved.exists():
    continue
except (OSError, ValueError):
  broken.append({"doc": rel, "line": lineno, "target": target, "reason": "invalid_target"})
  continue
""")]

PROJ_LINK_CONFINEMENT = [dump(s) for s in parse_loop_body("""
root_resolved = root.resolve()
if clean.startswith("/"):
  candidate = Path(os.path.normpath(str(root_resolved / clean.lstrip("/"))))
else:
  candidate = Path(os.path.normpath(str(path.parent / clean)))
if not _is_within(candidate, root_resolved):
  broken.append({"doc": rel, "line": lineno, "target": target, "reason": "escapes_repo_root"})
  continue
try:
  resolved = candidate.resolve()
  if not _is_within(resolved, root_resolved):
    broken.append({"doc": rel, "line": lineno, "target": target, "reason": "escapes_repo_root"})
    continue
  if resolved.exists():
    continue
except (OSError, ValueError):
  broken.append({"doc": rel, "line": lineno, "target": target, "reason": "invalid_target"})
  continue
""")]

HOISTED_ROOT_RESOLVED = dump(ast.parse("root_resolved = root.resolve()").body[0])

def normalize_fingerprint(f_fn, p_fn):
  f_copy = copy.deepcopy(f_fn)
  stripped = 0
  for node in ast.walk(f_copy):
    if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id == "git_cmd":
      kept = []
      for kw in node.keywords:
        if kw.arg == "git_top" and isinstance(kw.value, ast.Name) and kw.value.id == "git_top":
          stripped += 1
        else:
          kept.append(kw)
      node.keywords = kept
  if stripped != 2:
    return f_fn, p_fn
  return f_copy, p_fn

def find_inner_for(fn):
  outer = [s for s in fn.body if isinstance(s, ast.For)]
  if len(outer) != 1:
    return None
  inner = [s for s in outer[0].body if isinstance(s, ast.For)]
  return inner[0] if len(inner) == 1 else None

def normalize_check_markdown_links(f_fn, p_fn):
  f_copy, p_copy = copy.deepcopy(f_fn), copy.deepcopy(p_fn)
  if len(f_copy.body) < 2 or dump(f_copy.body[1]) != HOISTED_ROOT_RESOLVED:
    return f_fn, p_fn
  f_copy.body.pop(1)
  f_in, p_in = find_inner_for(f_copy), find_inner_for(p_copy)
  if f_in is None or p_in is None:
    return f_fn, p_fn
  if [dump(s) for s in f_in.body[6:12]] != FYR_LINK_CONFINEMENT:
    return f_fn, p_fn
  if [dump(s) for s in p_in.body[6:10]] != PROJ_LINK_CONFINEMENT:
    return f_fn, p_fn
  marker = ast.Expr(value=ast.Constant(value="__CONFINEMENT_SEAM__"))
  f_in.body[6:12] = [marker]
  p_in.body[6:10] = [copy.deepcopy(marker)]
  return f_copy, p_copy

NORMALIZERS = {
    "compute_workspace_fingerprint": normalize_fingerprint,
    "check_markdown_links": normalize_check_markdown_links,
}

fyr_fns = load_funcs(sys.argv[1])
proj_fns = load_funcs(sys.argv[2])
helpers = sys.argv[3:]
failures = []
for name in helpers:
  f_fn = fyr_fns.get(name)
  p_fn = proj_fns.get(name)
  if f_fn is None or p_fn is None:
    missing = [lbl for lbl, fn in (("fyr-audit", f_fn), ("project-audit", p_fn)) if fn is None]
    failures.append(f"{name}: missing in {', '.join(missing)}")
    continue
  if dump(f_fn) == dump(p_fn):
    continue
  norm = NORMALIZERS.get(name)
  if norm is not None:
    f_norm, p_norm = norm(f_fn, p_fn)
    if dump(f_norm) == dump(p_norm):
      continue
  failures.append(f"{name}: AST drift between fyr-audit and project-audit")

print(json.dumps({"checked": helpers, "failures": failures}))
sys.exit(1 if failures else 0)
`

type preflightASTParityResult struct {
	Checked  []string `json:"checked"`
	Failures []string `json:"failures"`
}

func runPreflightHelperASTParity(t *testing.T, fyrScript, projScript string, helpers []string) (preflightASTParityResult, error) {
	t.Helper()
	args := append([]string{"-B", "-c", preflightHelperASTParityPy, fyrScript, projScript}, helpers...)
	cmd := exec.Command("python3", args...)
	raw, runErr := cmd.CombinedOutput()
	var res preflightASTParityResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("parse python3 AST parity JSON (runErr=%v): %v\nraw:\n%s", runErr, err, string(raw))
	}
	return res, runErr
}

func writeMutatedCopy(t *testing.T, srcPath, oldSubstr, newSubstr string) string {
	t.Helper()
	data, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read %s: %v", srcPath, err)
	}
	src := string(data)
	if n := strings.Count(src, oldSubstr); n != 1 {
		t.Fatalf("%s matched mutation anchor %q %d times, want 1", srcPath, oldSubstr, n)
	}
	dst := filepath.Join(t.TempDir(), "preflight_scan.py")
	if err := os.WriteFile(dst, []byte(strings.Replace(src, oldSubstr, newSubstr, 1)), 0o600); err != nil {
		t.Fatalf("write mutated copy: %v", err)
	}
	return dst
}

// TestAuditPreflightSharedHelperASTParity pins AST parity across the shared
// pure helpers duplicated between skills/fyr-audit/scripts/preflight_scan.py
// and skills/project-audit/scripts/preflight_scan.py while preserving
// project-audit's standalone portability.
func TestAuditPreflightSharedHelperASTParity(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	fyrScript := filepath.Join(fyrAuditDir(t), "scripts", "preflight_scan.py")
	projScript := filepath.Join(projectAuditDir(t), "scripts", "preflight_scan.py")

	res, err := runPreflightHelperASTParity(t, fyrScript, projScript, sharedPreflightPureHelpers)
	if err != nil || len(res.Failures) > 0 {
		t.Fatalf("shared preflight helper AST parity failed (err=%v):\n%s", err, strings.Join(res.Failures, "\n"))
	}
	if !slices.Equal(res.Checked, sharedPreflightPureHelpers) {
		t.Fatalf("checked helpers = %v, want %v", res.Checked, sharedPreflightPureHelpers)
	}
	assertPreflightHelperASTParityNegativeControls(t, fyrScript, projScript)
}

func assertPreflightHelperASTParityNegativeControls(t *testing.T, fyrScript, projScript string) {
	t.Helper()
	cases := []struct {
		name       string
		mutateFyr  bool
		oldSubstr  string
		newSubstr  string
		wantHelper string
		wantDetail string
	}{
		{"mutated_verbatim_helper", false, "depth += 1", "depth += 2", "extract_inline_md_targets", "AST drift"},
		{"mutated_confinement_seam", false, "if not _is_within(candidate, root_resolved):", "if not _is_within(candidate, root):", "check_markdown_links", "AST drift"},
		{"mutated_fingerprint_git_top_seam", true, `["status", "--porcelain", "-uall", "--ignored", "-z"], root, git_top=git_top`, `["status", "--porcelain", "-uall", "--ignored", "-z"], root, git_top=None`, "compute_workspace_fingerprint", "AST drift"},
		{"missing_helper_definition", false, "def load_vendored_fork_skills(", "def renamed_vendored_fork_skills(", "load_vendored_fork_skills", "missing in project-audit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fPath, pPath := fyrScript, projScript
			if tc.mutateFyr {
				fPath = writeMutatedCopy(t, fyrScript, tc.oldSubstr, tc.newSubstr)
			} else {
				pPath = writeMutatedCopy(t, projScript, tc.oldSubstr, tc.newSubstr)
			}
			got, runErr := runPreflightHelperASTParity(t, fPath, pPath, sharedPreflightPureHelpers)
			if runErr == nil || len(got.Failures) == 0 {
				t.Fatalf("expected AST parity failure for %s, got err=%v failures=%v", tc.wantHelper, runErr, got.Failures)
			}
			joined := strings.Join(got.Failures, "\n")
			if !strings.Contains(joined, tc.wantHelper) || !strings.Contains(joined, tc.wantDetail) {
				t.Errorf("failures = %q, want %q and %q", joined, tc.wantHelper, tc.wantDetail)
			}
		})
	}
}
