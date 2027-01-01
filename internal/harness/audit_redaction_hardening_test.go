package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditPhase4SecurityAndRedactionHardening pins Round 1 security fixes
// across fyr-audit and project-audit:
//   - Hardened git ls-files instructions (no bare git -C <repo_root> ls-files)
//   - Linear O(N) CLI-flag secret scanner across all 4 audit scripts
//   - Cookie/set-cookie JSON round-trip idempotency (save_evidence -> validate_audit)
//   - Deeply nested JSON RecursionError safety (fail-closed, zero traceback)
//   - NUL-escaped keys, sensitive containers, shadowed duplicate JSON keys,
//     quoted benign exemptions, and SENSITIVE_KEY_RE \Z anchor
func TestAuditPhase4SecurityAndRedactionHardening(t *testing.T) {
	t.Parallel()
	for _, bin := range []string{"python3", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}

	t.Run("hardened_git_ls_files_instructions", func(t *testing.T) {
		t.Parallel()
		for _, p := range []string{
			filepath.Join(fyrAuditDir(t), "SKILL.md"),
			filepath.Join(projectAuditDir(t), "references", "subagent-fanout.md"),
		} {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			text := string(raw)
			if strings.Contains(text, "`git -C <repo_root> ls-files`") {
				t.Errorf("%s still instructs bare git -C <repo_root> ls-files", p)
			}
			for _, want := range []string{"GIT_CONFIG_GLOBAL=/dev/null", "core.fsmonitor=false", "core.hooksPath=/dev/null"} {
				if !strings.Contains(text, want) {
					t.Errorf("%s missing hardened git guard %q", p, want)
				}
			}
		}
	})

	t.Run("linear_cli_scanner_and_redaction_edges_all_scripts", func(t *testing.T) {
		t.Parallel()
		py := `
import importlib.util, sys, time
from pathlib import Path

def load_mod(name, path):
  spec = importlib.util.spec_from_file_location(name, path)
  mod = importlib.util.module_from_spec(spec)
  spec.loader.exec_module(mod)
  return mod

fyr_dir = Path(sys.argv[1]) / "scripts"
proj_dir = Path(sys.argv[2]) / "scripts"
mods = [
  ("fyr_guard", load_mod("fyr_guard", fyr_dir / "audit_guard.py")),
  ("proj_preflight", load_mod("proj_preflight", proj_dir / "preflight_scan.py")),
  ("proj_save", load_mod("proj_save", proj_dir / "save_evidence.py")),
  ("proj_val", load_mod("proj_val", proj_dir / "validate_audit.py")),
]

deep_list = []
cur = deep_list
for _ in range(1500):
  nxt = []
  cur.append(nxt)
  cur = nxt
cur.append("gh" + "p_" + "a1B2" * 8)

for name, mod in mods:
  pats = mod.BUILTIN_REDACT_PATTERNS if hasattr(mod, "BUILTIN_REDACT_PATTERNS") else mod.BUILTIN_SECRET_PATTERNS
  # 1. SENSITIVE_KEY_RE \Z anchor (must reject trailing newline).
  assert mod.SENSITIVE_KEY_RE.match("pa" + "ssword\n") is None, f"{name}: SENSITIVE_KEY_RE matched trailing newline"

  # 2. Linear O(N) CLI-flag scanner on adversarial 44KB+ inputs.
  for label, adv in (
      ("ldap_repeat", "ldapsearch " * 4000),
      ("mysql_repeat", "mysql " * 4000),
      ("lftp_repeat", "lftp " * 4000),
  ):
    t0 = time.monotonic()
    assert mod.redact_text(adv, pats) == adv, f"{name}: altered benign {label}"
    dt = time.monotonic() - t0
    assert dt < 0.5, f"{name}: quadratic slowdown on {label}: {dt:.3f}s"

  # 3. Live CLI flag secrets redact and stay idempotent.
  for sample, leak in (
      ("my" + "sql -u root -p SyntheticMysqlPass99", "SyntheticMysqlPass99"),
      ("ld" + "apsearch -x -w SyntheticLdapPass99", "SyntheticLdapPass99"),
      ("lf" + "tp -u alice,SyntheticLftpPass99 host.invalid", "SyntheticLftpPass99"),
  ):
    red = mod.redact_text(sample, pats)
    assert leak not in red and "[REDACTED]" in red, f"{name}: leaked {leak!r} in {red!r}"
    assert mod.redact_text(red, pats) == red, f"{name}: CLI redaction not idempotent: {red!r}"

  # 4. Cookie JSON idempotency.
  for idem in (
      '{"cook' + 'ie": "[REDACTED]"}',
      '{"set-cook' + 'ie": "[REDACTED]", "x": 1}',
      '{"cook' + 'ie": ""}',
      '{"cook' + 'ie": null}',
      'document.cook' + 'ie = "[REDACTED]";',
  ):
    assert mod.redact_text(idem, pats) == idem, f"{name}: cookie not idempotent: {idem!r} -> {mod.redact_text(idem, pats)!r}"

  # 5. Quoted benign exemptions in _eval_cred_assign_match.
  for benign in ('{"must-pa' + 'ss": "verified"}', '{"est_tok' + 'ens": "123456"}'):
    assert mod.redact_text(benign, pats) == benign, f"{name}: benign quoted modified: {benign!r}"

  # 6. NUL-escaped sensitive keys and list/dict containers under sensitive keys.
  obj_red = mod.redact_obj({
      "pa\x00ssword": "SyntheticNulKeyVal",
      "pa" + "ssword": ["SyntheticListPass"],
      "Auth" + "orization": ["Basic dXNlcjpwYXNz"],
      "creden" + "tials": {"u": "a", "p": "b"},
      "empty_pa" + "ssword": {},
      "empty_tok" + "en": [],
  }, pats)
  assert obj_red["pa\x00ssword"] == "[REDACTED]", f"{name}: NUL key leaked: {obj_red!r}"
  assert obj_red["pa" + "ssword"] == "[REDACTED]", f"{name}: list container leaked: {obj_red!r}"
  assert obj_red["Auth" + "orization"] == "[REDACTED]", f"{name}: auth list leaked: {obj_red!r}"
  assert obj_red["creden" + "tials"] == "[REDACTED]", f"{name}: cred dict leaked: {obj_red!r}"
  assert obj_red["empty_pa" + "ssword"] == {} and obj_red["empty_tok" + "en"] == [], f"{name}: empty container altered: {obj_red!r}"

  # 7. Iterative redact_obj survives 1500-deep nesting without RecursionError.
  red_deep = mod.redact_obj(deep_list, pats)
  node = red_deep
  for _ in range(1500):
    node = node[0]
  assert node[0] == "[REDACTED]", f"{name}: deep secret not redacted: {node!r}"

# 8. validate_audit._find_file_secret_hits fails closed (hit 0) when json.loads raises RecursionError.
fyr_val = load_mod("fyr_val", fyr_dir / "validate_audit.py")
proj_val = mods[3][1]
for vname, vmod in (("fyr_val", fyr_val), ("proj_val", proj_val)):
  orig_loads = vmod.json.loads
  try:
    def _boom(*_a, **_kw):
      raise RecursionError("simulated depth limit")
    vmod.json.loads = _boom
    hits = vmod._find_file_secret_hits("{}", ".json", vmod.audit_guard.BUILTIN_REDACT_PATTERNS if hasattr(vmod, "audit_guard") else vmod.BUILTIN_REDACT_PATTERNS)
    assert 0 in hits, f"{vname}: expected fail-closed hit 0 on RecursionError, got {hits!r}"
  finally:
    vmod.json.loads = orig_loads
`
		cmd := exec.Command("python3", "-B", "-c", py, fyrAuditDir(t), projectAuditDir(t))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("audit redaction hardening script check failed: %v\n%s", err, string(out))
		}
	})

	t.Run("end_to_end_save_and_validate_hardening", func(t *testing.T) {
		t.Parallel()
		repo, sha, baseEnv := initAuditFixtureRepo(t)
		tmpHome := evalTempDir(t)
		env := envWithKey(envWithoutKey(baseEnv, "FYR_AUDIT_STATE_DIR"), "HOME", tmpHome)

		for _, pair := range []struct {
			label     string
			scriptDir string
			extra     []string
		}{
			{"project-audit", filepath.Join(projectAuditDir(t), "scripts"), nil},
			{"fyr-audit", filepath.Join(fyrAuditDir(t), "scripts"), []string{"--home", tmpHome}},
		} {
			stateDir := evalTempDir(t)
			seedValidAuditState(t, pair.scriptDir, repo, sha, stateDir, env)
			save := filepath.Join(pair.scriptDir, "save_evidence.py")
			validate := filepath.Join(pair.scriptDir, "validate_audit.py")
			base := append([]string{"--root", repo, "--state-dir", stateDir}, pair.extra...)

			// Round-trip cookie JSON + quoted benign fields via save_evidence -> validate_audit MUST PASS.
			cookieJSON := `{"cook` + `ie": "sid=SyntheticCookieSecret99", "set-cook` + `ie": "a=b", "must-pa` + `ss": "verified", "est_tok` + `ens": "123456"}`
			out, errs, code := runPyAudit(t, env, cookieJSON, save, append(append([]string{}, base...), "--write-state", "cookies.json")...)
			if code != 0 || strings.Contains(errs, "Traceback") {
				t.Fatalf("%s save cookies.json failed: rc=%d out=%q err=%q", pair.label, code, out, errs)
			}
			out, errs, code = runPyAudit(t, env, "", validate, base...)
			res := parseValidateResult(t, out)
			if code != 0 || !res.OK || strings.Contains(errs, "Traceback") {
				t.Errorf("%s validate after cookie round-trip failed: rc=%d res=%+v err=%q", pair.label, code, res, errs)
			}
			_ = os.Remove(filepath.Join(stateDir, "cookies.json"))

			// Deeply nested JSON (1500 levels) in save_evidence must not traceback (catches json.dumps RecursionError),
			// and iterative validate_audit handles benign 1500-deep JSON without RecursionError.
			deepBenignJSON := strings.Repeat("[", 1500) + strings.Repeat("]", 1500)
			out, errs, code = runPyAudit(t, env, deepBenignJSON, save, append(append([]string{}, base...), "--write-state", "deep.json")...)
			if code != 0 || strings.Contains(errs, "Traceback") {
				t.Errorf("%s save deep.json failed/tracebacked: rc=%d out=%q err=%q", pair.label, code, out, errs)
			}
			out, errs, code = runPyAudit(t, env, "", validate, base...)
			res = parseValidateResult(t, out)
			if code != 0 || !res.OK || strings.Contains(errs, "Traceback") {
				t.Errorf("%s validate benign 1500-deep deep.json should pass without traceback: rc=%d res=%+v err=%q", pair.label, code, res, errs)
			}
			_ = os.Remove(filepath.Join(stateDir, "deep.json"))

			// Deeply nested JSON array containing a NUL-escaped secret at depth 1500 must be caught iteratively without RecursionError.
			deepArrSecret := strings.Repeat("[", 1500) + `{"pa\u0000ssword":"DeepSecret99"}` + strings.Repeat("]", 1500)
			if err := os.WriteFile(filepath.Join(stateDir, "deep-arr.json"), []byte(deepArrSecret), 0o600); err != nil {
				t.Fatal(err)
			}
			out, errs, code = runPyAudit(t, env, "", validate, base...)
			res = parseValidateResult(t, out)
			if code != 1 || res.OK || strings.Contains(errs, "Traceback") || !strings.Contains(strings.Join(res.Errors, "\n"), "deep-arr.json") {
				t.Errorf("%s validate deep-arr.json missed deep secret or tracebacked: rc=%d res=%+v err=%q", pair.label, code, res, errs)
			}
			_ = os.Remove(filepath.Join(stateDir, "deep-arr.json"))

			// Leak cases: NUL-escaped key, list/dict sensitive containers, shadowed unicode duplicate key.
			leaks := []struct {
				name string
				file string
				body string
			}{
				{"nul_escaped_key", "leak-nul-key.json", `{"pa\u0000ssword": "SyntheticSecret99"}` + "\n"},
				{"list_container", "leak-list.json", `{"pa` + `ssword": ["SyntheticListSecret99"]}` + "\n"},
				{"auth_list_container", "leak-auth-list.json", `{"Auth` + `orization": ["Basic dXNlcjpwYXNz"]}` + "\n"},
				{"shadowed_dup_unicode_key", "leak-dup.json", `{"pa\u0073sword": "SyntheticShadowed99", "pa` + `ssword": "[REDACTED]"}` + "\n"},
			}
			for _, tc := range leaks {
				p := filepath.Join(stateDir, tc.file)
				if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
				out, errs, code = runPyAudit(t, env, "", validate, base...)
				res = parseValidateResult(t, out)
				if code != 1 || res.OK || strings.Contains(errs, "Traceback") || !strings.Contains(strings.Join(res.Errors, "\n"), tc.file) {
					t.Errorf("%s validate missed %s: rc=%d res=%+v err=%q", pair.label, tc.name, code, res, errs)
				}
				_ = os.Remove(p)
			}
		}
	})
}
