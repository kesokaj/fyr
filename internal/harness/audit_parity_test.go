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
jwt = "ey" + "JhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0." + "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
pem = "-----BEG" + "IN RSA PRIV" + "ATE KEY-----\nMIIEowIBAAKCAQEAtestbody\n-----E" + "ND RSA PRIV" + "ATE KEY-----"
auth_hdr = "Auth" + "orization: " + "Bear" + "er " + "topsecretbearertoken12345"
url_cred = "https:" + "//" + "alice" + ":" + "SuperSecretPass99" + "@example.invalid/db"
stripe_tok = "sk_" + "live_" + "verysecretvalue999"
kv_assign = "api_" + "key" + "=" + stripe_tok
json_kv = '{"client_' + 'sec' + 'ret": "' + 'verysecretjsonvalue123"}'
benign = "normal log line: status=ok count=42 path=/repo/main.go"

corpus = {
  "texts": [gh, aws, gcp, jwt, pem, auth_hdr, url_cred, kv_assign, json_kv, benign],
  "obj": {
    "api_" + "tok" + "en": "raw-object-" + "tok" + "en-value",
    "safe_field": benign,
    "nested": [gh, aws, url_cred],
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
  "benign": benign,
  "raw_secrets": [gh, aws, gcp, jwt, "MIIEowIBAAKCAQEAtestbody", "topsecretbearertoken12345", "SuperSecretPass99", stripe_tok, "verysecretjsonvalue123", "raw-object-token-value"],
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
	benign, _ := res["benign"].(string)
	if len(projTexts) == 0 {
		t.Errorf("project-audit proj_texts empty; want benign tail %q", benign)
	} else if projTexts[len(projTexts)-1] != benign {
		t.Errorf("project-audit benign near-miss altered: got %#v, want %q", projTexts[len(projTexts)-1], benign)
	}
	if len(fyrTexts) == 0 {
		t.Errorf("fyr-audit fyr_texts empty; want benign tail %q", benign)
	} else if fyrTexts[len(fyrTexts)-1] != benign {
		t.Errorf("fyr-audit benign near-miss altered: got %#v, want %q", fyrTexts[len(fyrTexts)-1], benign)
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
