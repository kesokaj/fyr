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

  # 3. Live CLI flag secrets redact and stay idempotent (including CR/VT/FF/U+2028,
  #    tool-specific flags, multi-flag lines, and quoted placeholder trailing boundaries).
  for sample, leaks in (
      ("my" + "sql -u root -p SyntheticMysqlPass99", ("SyntheticMysqlPass99",)),
      ("ld" + "apsearch -x -w SyntheticLdapPass99", ("SyntheticLdapPass99",)),
      ("lf" + "tp -u alice,SyntheticLftpPass99 host.invalid", ("SyntheticLftpPass99",)),
      ("my" + "sql -u root\r-p SyntheticCrPass99", ("SyntheticCrPass99",)),
      ("ld" + "apsearch -x\x0b-w SyntheticVtPass99", ("SyntheticVtPass99",)),
      ("lf" + "tp\x0c-u alice,SyntheticFfPass99 host.invalid", ("SyntheticFfPass99",)),
      ("my" + "sql -u root\u2028-p SyntheticLsPass99", ("SyntheticLsPass99",)),
      ("redis-" + "cli -p 6379 -a SyntheticRedisPass99", ("SyntheticRedisPass99",)),
      ("my" + "sql -P 3306 -u root -p SyntheticMysqlPortPass99", ("SyntheticMysqlPortPass99",)),
      ("sql" + "cmd -S db -U sa -p -P SyntheticSqlcmdPass99", ("SyntheticSqlcmdPass99",)),
      ("lf" + "tp -u a,SyntheticLftp1 -u b,SyntheticLftp2 host.invalid", ("SyntheticLftp1", "SyntheticLftp2")),
      ("ld" + "apsearch -w SyntheticLdap1 -w SyntheticLdap2", ("SyntheticLdap1", "SyntheticLdap2")),
      ("my" + "sql -u root -p [REDACTED] -p SyntheticSecondMysql99", ("SyntheticSecondMysql99",)),
      ("my" + 'sql -p "[REDACTED]"SyntheticTrail1', ("SyntheticTrail1",)),
      ("my" + 'sql -p "[REDACTED]""SyntheticTrail2"', ("SyntheticTrail2",)),
      ("my" + """sql -p "[REDACTED]"'SyntheticTrail3'""", ("SyntheticTrail3",)),
      ("my" + "sql -p '[REDACTED]'SyntheticTrail4", ("SyntheticTrail4",)),
      ("ld" + 'apsearch -w "[REDACTED]"SyntheticTrail5', ("SyntheticTrail5",)),
      ("lf" + 'tp -u alice,"[REDACTED]"SyntheticTrail6 host.invalid', ("SyntheticTrail6",)),
      # Round 3b: passwords matching sibling tool_re keywords & punctuation smuggling after [REDACTED].
      ("my" + "sql -u root -p mysqlSyntheticPass99", ("mysqlSyntheticPass99",)),
      ("my" + 'sql -u root -p "mysqlSyntheticPass99"', ("mysqlSyntheticPass99",)),
      ("docker lo" + "gin -u admin -p mysqlSecretPass99 registry.invalid", ("mysqlSecretPass99",)),
      ("my" + "sql -u root -p mongo/Secret99", ("mongo/Secret99",)),
      ("my" + "sql -p [REDACTED] -p mysqlSecond99", ("mysqlSecond99",)),
      ("ld" + "apsearch -x -D cn=admin -w ldapSyntheticPass99", ("ldapSyntheticPass99",)),
      ("redis-" + "cli -a redis-cli", ("-a redis-cli",)),
      ("sql" + "cmd -S db -U sa -P sqlcmd", ("-P sqlcmd",)),
      ("lf" + "tp -u alice,lftp ftp.example.invalid", ("alice,lftp",)),
      ("my" + "sql -p [REDACTED],SecretAfterComma99", ("SecretAfterComma99",)),
      ("my" + "sql -p [REDACTED]]SecretAfterBracket99", ("SecretAfterBracket99",)),
      ("my" + "sql -p [REDACTED]}SecretAfterBrace99", ("SecretAfterBrace99",)),
      ("lf" + "tp -u alice,[REDACTED],SecretLftpComma99 ftp.example.invalid", ("SecretLftpComma99",)),
      ("my" + 'sql -p [REDACTED]";SecretAfterSemi99', ("SecretAfterSemi99",)),
      ("my" + "sql -p [REDACTED]',SecretAfterSqComma99", ("SecretAfterSqComma99",)),
  ):
    red = mod.redact_text(sample, pats)
    for leak in leaks:
      assert leak not in red and "[REDACTED]" in red, f"{name}: leaked {leak!r} in {red!r}"
    assert mod.redact_text(red, pats) == red, f"{name}: CLI redaction not idempotent: {red!r}"

  for cli_idem in (
      "my" + 'sql -p "[REDACTED]"',
      '{"cmd": "' + "my" + "sql -p '[REDACTED]'\"}",
      "my" + "sql -p [REDACTED]",
  ):
    assert mod.redact_text(cli_idem, pats) == cli_idem, f"{name}: CLI idempotency broken: {cli_idem!r}"

  # 4. Cookie JSON/HTTP/document.cookie idempotency and bypass regressions.
  for idem in (
      '{"cook' + 'ie": "[REDACTED]"}',
      '{"set-cook' + 'ie": "[REDACTED]", "x": 1}',
      '{"cook' + 'ie": ""}',
      '{"cook' + 'ie": null}',
      'Cook' + 'ie: [REDACTED]',
      'Set-Cook' + 'ie: [REDACTED];',
      'document.cook' + 'ie = "[REDACTED]";',
      'document.cook' + 'ie = "";',
  ):
    assert mod.redact_text(idem, pats) == idem, f"{name}: cookie not idempotent: {idem!r} -> {mod.redact_text(idem, pats)!r}"

  for sample, leak in (
      ('document.cook' + 'ie = "" + "sid=SyntheticDocConcat99";', "SyntheticDocConcat99"),
      ('document.cook' + 'ie = "[REDACTED]" + "; sid=SyntheticDocRedConcat99";', "SyntheticDocRedConcat99"),
      ('document.cook' + 'ie = [REDACTED] + "sid=SyntheticDocBareConcat99";', "SyntheticDocBareConcat99"),
      ('document.cook' + 'ie = "[REDACTED]; sid=SyntheticDocInnerSemi99"; console.log(1)', "SyntheticDocInnerSemi99"),
      ('Cook' + 'ie: [REDACTED]; sid=SyntheticHttpSemi99', "SyntheticHttpSemi99"),
      ('Set-Cook' + 'ie: null; sid=SyntheticHttpNull99', "SyntheticHttpNull99"),
      ('Cook' + 'ie: ""; sid=SyntheticHttpEmpty99', "SyntheticHttpEmpty99"),
      ('Cook' + 'ie: "[REDACTED]"; sid=SyntheticHttpQuoted99', "SyntheticHttpQuoted99"),
      ('Cook' + 'ie: [REDACTED], sid=SyntheticHttpComma99', "SyntheticHttpComma99"),
      ('header="Cook' + 'ie: [REDACTED]; sid=SyntheticQuotedHeader99"', "SyntheticQuotedHeader99"),
      ('{"cook' + 'ie": "[REDACTED]"; "x": "sid=SyntheticJsonSemi99"}', "SyntheticJsonSemi99"),
      ('{"cook' + 'ie": "[REDACTED]", "set-cook' + 'ie": "sid=SyntheticSecondCookie99"}', "SyntheticSecondCookie99"),
      # Round 3b: multiline unclosed quotes + backtick template literals.
      ('document.cook' + 'ie="sid=SyntheticUnclosedNoSpace99\nnextline', "SyntheticUnclosedNoSpace99"),
      ('document.cook' + 'ie = "sid=SyntheticUnclosedSpace99\nnextline', "SyntheticUnclosedSpace99"),
      ("document.cook" + "ie='sid=SyntheticUnclosedSq99\r\nnextline", "SyntheticUnclosedSq99"),
      ('document.cook' + 'ie = "a=1" + "; sid=SyntheticConcatUnclosed99\nnext', "SyntheticConcatUnclosed99"),
      ("document.cook" + "ie = \x60a=1; sid=SyntheticBacktick99\x60; console.log(1)", "SyntheticBacktick99"),
      ('document.cook' + 'ie = "sid=SyntheticTrailBsNl99\\\nnext', "SyntheticTrailBsNl99"),
      ("document.cook" + "ie = 'sid=SyntheticTrailBsSq99\\\nnext", "SyntheticTrailBsSq99"),
      ("document.cook" + "ie = \x60sid=SyntheticTrailBsBt99\\\nnext", "SyntheticTrailBsBt99"),
      ('document.cook' + 'ie = "sid=SyntheticTrailBsEof99\\', "SyntheticTrailBsEof99"),
  ):
    red = mod.redact_text(sample, pats)
    assert leak not in red and "[REDACTED]" in red, f"{name}: cookie bypass leaked {leak!r} in {red!r}"
  assert mod.redact_text("document.cook" + "ie = \x60[REDACTED]\x60;", pats) == "document.cook" + "ie = \x60[REDACTED]\x60;"
  for label, adv in (
      ("cookie_json_spaces", '{"cook' + 'ie": ' + " " * 50000 + '"[REDACTED]"}'),
      ("cookie_http_spaces", 'Cook' + 'ie: ' + " " * 50000 + '[REDACTED]'),
      ("doc_cookie_spaces", 'document.cook' + 'ie = ' + " " * 50000 + '"[REDACTED]";'),
      ("doc_cookie_unclosed", 'document.cook' + 'ie = "' + "a" * 50000),
  ):
    t0 = time.monotonic()
    _ = mod.redact_text(adv, pats)
    dt = time.monotonic() - t0
    assert dt < 0.6, f"{name}: cookie regex slowdown on {label}: {dt:.3f}s"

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
			cookieJSON := strings.Join([]string{
				`{"cook`, `ie": "sid=SyntheticCookieSecret99", "set-cook`, `ie": "a=b", "must-pa`, `ss": "verified", "est_tok`, `ens": "123456"}`,
			}, "")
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
				{"nul_escaped_key", "leak-nul-key.json", strings.Join([]string{`{"pa\u0000`, `ssword": "SyntheticSecret99"}`, "\n"}, "")},
				{"list_container", "leak-list.json", strings.Join([]string{`{"pa`, `ssword": ["SyntheticListSecret99"]}`, "\n"}, "")},
				{"auth_list_container", "leak-auth-list.json", strings.Join([]string{`{"Auth`, `orization": ["Basic dXNlcjpwYXNz"]}`, "\n"}, "")},
				{"shadowed_dup_unicode_key", "leak-dup.json", strings.Join([]string{`{"pa\u0073`, `sword": "SyntheticShadowed99", "pa`, `ssword": "[REDACTED]"}`, "\n"}, "")},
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

	t.Run("redos_auth_cli_and_compact_json_regressions", func(t *testing.T) {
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

for name, mod in mods:
  pats = mod.BUILTIN_REDACT_PATTERNS if hasattr(mod, "BUILTIN_REDACT_PATTERNS") else mod.BUILTIN_SECRET_PATTERNS

  # Defect #4: linear-time ReDoS timing checks for -u/--user and Teams webhook regexes.
  for label, adv in (
      ("user_comma_20k", ",-ua" * 5000),
      ("user_semi_20k", ";-ua" * 5000),
      ("teams_https_20k", "https://" * 2500),
  ):
    t0 = time.monotonic()
    assert mod.redact_text(adv, pats) == adv, f"{name}: altered benign {label}"
    dt = time.monotonic() - t0
    assert dt < 0.25, f"{name}: ReDoS slowdown on {label}: {dt:.3f}s"

  # Defect #5: unquoted Authorization header with trailing credentials after [REDACTED].
  for sample, leak in (
      ("Auth" + "orization: [REDACTED] tailCred99", "tailCred99"),
      ("Auth" + "orization: Bear" + "er [REDACTED] tailBearerCred99", "tailBearerCred99"),
      ("Auth" + "orization=Bear" + "er [REDACTED] tailEqCred99", "tailEqCred99"),
  ):
    red = mod.redact_text(sample, pats)
    assert leak not in red and "[REDACTED]" in red, f"{name}: auth leaked {leak!r} in {red!r}"
  for idem in (
      "Auth" + "orization: [REDACTED]",
      "Auth" + "orization: Bear" + "er [REDACTED]",
  ):
    assert mod.redact_text(idem, pats) == idem, f"{name}: auth idempotency broken: {idem!r} -> {mod.redact_text(idem, pats)!r}"

  # Defect #6: quoted multi-word CLI passwords must redact all words.
  for sample, leaks in (
      ("my" + 'sql -u root -p "multi word secret99"', ("multi", "word", "secret99")),
      ("ld" + "apsearch -x -w 'ldap multi word99'", ("ldap multi", "word99")),
      ("lf" + 'tp -u alice,"lftp multi word99" host.invalid', ("multi", "word99")),
      ("my" + 'sql -p "escaped \\"quote\\" secret99"', ("escaped", "quote", "secret99")),
  ):
    red = mod.redact_text(sample, pats)
    for leak in leaks:
      assert leak not in red and "[REDACTED]" in red, f"{name}: CLI quoted leaked {leak!r} in {red!r}"
    assert mod.redact_text(red, pats) == red, f"{name}: CLI quoted not idempotent: {red!r}"

  # Defect #7: compact/inline JSON benign literals keep closing } and ] untouched.
  for benign in (
      '{"pa' + 'ssword": null}',
      '{"pa' + 'ssword":null}',
      '{"require_pa' + 'ssword": false}',
      '{"has_sec' + 'ret": true}',
      '[{"pa' + 'ssword": null}]',
  ):
    red = mod.redact_text(benign, pats)
    assert red == benign, f"{name}: compact JSON benign altered: {benign!r} -> {red!r}"
    if hasattr(mod, "find_secret_matches"):
      assert mod.find_secret_matches(benign, pats) == [], f"{name}: compact JSON benign flagged: {benign!r}"

  # Round 2 defect: bare [REDACTED] assignments must stay idempotent and not trip leak gates,
  # while smuggling adjacent to [REDACTED] or closing brackets must still redact cleanly.
  for clean in (
      'pa' + 'ssword=[REDACTED]',
      'tok' + 'en=[REDACTED]',
      'api_' + 'key=[REDACTED]',
      'sec' + 'ret: [REDACTED]',
      '--pa' + 'ssword [REDACTED]',
      '{"pa' + 'ssword": [REDACTED]}',
      '[{"pa' + 'ssword": [REDACTED]}]',
      '{"pa' + 'ssword": [REDACTED], "ok": true}',
      'pa' + 'ssword=[REDACTED],',
      'pa' + 'ssword=[REDACTED];',
      'msg="pa' + 'ssword=[REDACTED]"',
      '[pa' + 'ssword=[REDACTED]]',
      '[sto' + 'rage_key=[REDACTED]]',
      '(sto' + 'rage_key=[REDACTED])',
      'acc' + 'ess_key=[REDACTED]}',
      'DefaultEndpointsProtocol=https; Acc' + 'ountKey=[REDACTED]; EndpointSuffix=core.windows.net',
  ):
    red = mod.redact_text(clean, pats)
    assert red == clean, f"{name}: bare [REDACTED] altered: {clean!r} -> {red!r}"
    if hasattr(mod, "find_secret_matches"):
      assert mod.find_secret_matches(clean, pats) == [], f"{name}: bare [REDACTED] flagged: {clean!r}"

  for sample, leak, suffix in (
      ('pa' + 'ssword=[REDACTED]unqLeak99', 'unqLeak99', ''),
      ('pa' + 'ssword=RealSecret99[REDACTED]', 'RealSecret99', ''),
      ('{"pa' + 'ssword": [REDACTED]leakTail99}', 'leakTail99', '}'),
      ('[{"pa' + 'ssword": realSecret99}]', 'realSecret99', '}]'),
      ('pa' + 'ssword=[REDACTED]secret99]', 'secret99', ']'),
      ('sto' + 'rage_key=[REDACTED]]realLeak99', 'realLeak99', ''),
      ('sto' + 'rage_key=[REDACTED]"leakSecret99"', 'leakSecret99', ''),
      ("sto" + "rage_key=[REDACTED]'leakSecret99'", 'leakSecret99', ''),
      ('sto' + 'rage_key=[REDACTED]"leakSecret99', 'leakSecret99', ''),
      ('sto' + 'rage_key=[REDACTED]]"leakSecret99"', 'leakSecret99', ''),
      ('sharedacc' + 'esskey=[REDACTED]"leakSecret99"', 'leakSecret99', ''),
      ('{"k": "sto' + 'rage_key=LiveSecret99", "next": "v"}', 'LiveSecret99', '", "next": "v"}'),
  ):
    red = mod.redact_text(sample, pats)
    assert leak not in red and "[REDACTED]" in red, f"{name}: bare-redact smuggling leaked {leak!r} in {red!r}"
    if suffix:
      assert red.endswith(suffix), f"{name}: closing delimiter {suffix!r} lost in {red!r}"
    assert mod.redact_text(red, pats) == red, f"{name}: redacted output not idempotent: {red!r}"
    if hasattr(mod, "find_secret_matches"):
      assert mod.find_secret_matches(sample, pats), f"{name}: find_secret_matches missed {sample!r}"
      assert mod.find_secret_matches(red, pats) == [], f"{name}: find_secret_matches flagged redacted {red!r}"

  # Linear O(k) trailing-delimiter scan (guards against O(k^2) slice regression).
  for label, adv in (
      ("cred_delim_50k", "pa" + "ssword=" + "]" * 50000),
      ("cred_brace_50k", "pa" + "ssword=" + "}" * 50000),
      ("storage_delim_50k", "sto" + "rage_key=[REDACTED]" + "]" * 50000 + "X"),
  ):
    t0 = time.monotonic()
    _ = mod.redact_text(adv, pats)
    dt = time.monotonic() - t0
    assert dt < 0.25, f"{name}: quadratic delimiter slowdown on {label}: {dt:.3f}s"
`
		out, errs, code := runPyAudit(t, nil, "", "-c", py, fyrAuditDir(t), projectAuditDir(t))
		if code != 0 {
			t.Fatalf("redos/auth/cli/json regressions failed: rc=%d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
		}
	})

	t.Run("blast_radius_smuggling_and_five_script_parity", func(t *testing.T) {
		t.Parallel()
		wfRedactPath, err := filepath.Abs(filepath.Join(filepath.Dir(filepath.Dir(fyrAuditDir(t))), "workflows", "fyr_workflow_lib.py"))
		if err != nil {
			t.Fatal(err)
		}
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
wf_path = Path(sys.argv[3])
mods = [
  ("fyr_guard", load_mod("fyr_guard", fyr_dir / "audit_guard.py")),
  ("proj_preflight", load_mod("proj_preflight", proj_dir / "preflight_scan.py")),
  ("proj_save", load_mod("proj_save", proj_dir / "save_evidence.py")),
  ("proj_val", load_mod("proj_val", proj_dir / "validate_audit.py")),
  ("wf_redact", load_mod("wf_redact", wf_path)),
]

def run_redact(name, mod, text):
  if name == "wf_redact":
    return mod.redact_text(text)
  pats = mod.BUILTIN_REDACT_PATTERNS if hasattr(mod, "BUILTIN_REDACT_PATTERNS") else mod.BUILTIN_SECRET_PATTERNS
  return mod.redact_text(text, pats)

def run_matches(name, mod, text):
  if not hasattr(mod, "find_secret_matches"):
    return None
  pats = mod.BUILTIN_REDACT_PATTERNS if hasattr(mod, "BUILTIN_REDACT_PATTERNS") else mod.BUILTIN_SECRET_PATTERNS
  return mod.find_secret_matches(text, pats)

for name, mod in mods:
  # Finding #1: quoted-value suffix smuggling & bare-branch quote smuggling across all 5 scripts.
  for sample, leak in (
      ('pa' + 'ssword="[REDACTED]"SyntheticSmug1', 'SyntheticSmug1'),
      ('pa' + 'ssword=""SyntheticSmug2', 'SyntheticSmug2'),
      ('--pa' + 'ssword ""SyntheticSmug3', 'SyntheticSmug3'),
      ('{"pa' + 'ssword": "[REDACTED]"SyntheticSmug4}', 'SyntheticSmug4'),
      ('est_tok' + 'ens="123"SyntheticSmug5', 'SyntheticSmug5'),
      ('{"must-pa' + 'ss": "verified"SyntheticSmug6}', 'SyntheticSmug6'),
      ('pa' + 'ssword="x"SyntheticSmug7', 'SyntheticSmug7'),
      ('pa' + 'ssword="\x00"SyntheticSmug8', 'SyntheticSmug8'),
      ('pa' + 'ssword=[REDACTED]" SyntheticBareQ9"', 'SyntheticBareQ9'),
      ("pa" + "ssword=[REDACTED]' SyntheticBareSq10'", 'SyntheticBareSq10'),
      ('pa' + 'ssword=[REDACTED]" SyntheticUnclosed11', 'SyntheticUnclosed11'),
      ('account' + 'key="[REDACTED]"SyntheticAcct12', 'SyntheticAcct12'),
      ('sto' + 'rage_key=""SyntheticStor13', 'SyntheticStor13'),
      ('sto' + 'rage_key="x"SyntheticStor14', 'SyntheticStor14'),
      ('Auth' + 'orization: "Bear' + 'er [REDACTED]"SyntheticAuth15', 'SyntheticAuth15'),
      ('Auth' + 'orization="Bear' + 'er [REDACTED]"SyntheticAuth16', 'SyntheticAuth16'),
      ('Auth' + 'orization: ""SyntheticAuth17', 'SyntheticAuth17'),
      ('Auth' + 'orization: "x"SyntheticAuth18', 'SyntheticAuth18'),
      ('sto' + 'rage_key=[REDACTED];SyntheticSemiSmug19', 'SyntheticSemiSmug19'),
      ('sto' + 'rage_key=[REDACTED],SyntheticCommaSmug20', 'SyntheticCommaSmug20'),
      # R2, S2, S3, S4, S5, S6(2): mid-token delimiters, unclosed/quoted Auth, base64 '=' sep, CLI quoted whitespace, NUL prefix, bare unclosed squote.
      ('sto' + 'rage_key=abc]SecretTail99', 'SecretTail99'),
      ('sto' + 'rage_key=abc,SecretTail99', 'SecretTail99'),
      ('sto' + 'rage_key=abc)SecretTail99', 'SecretTail99'),
      ('sto' + 'rage_key=abc}SecretTail99', 'SecretTail99'),
      ('sto' + 'rage_key=abc"SecretTail99"', 'SecretTail99'),
      ('Auth' + 'orization=abc]SecretTail99', 'SecretTail99'),
      ('Auth' + 'orization: [REDACTED]"SecretTail99"', 'SecretTail99'),
      ('Auth' + 'orization: Bear' + 'er [REDACTED]"SecretTail99"', 'SecretTail99'),
      ('Auth' + 'orization=Bear' + 'er [REDACTED]"SecretTail99"', 'SecretTail99'),
      ('Auth' + 'orization: "unclosed SecretTail99', 'SecretTail99'),
      ('Auth' + "orization: 'unclosed SecretTail99", 'SecretTail99'),
      ('Auth' + 'orization: "[REDACTED] unclosed SecretTail99', 'SecretTail99'),
      ('Auth' + 'orization: Bear' + 'er "LiveSecretToken99"', 'LiveSecretToken99'),
      ('Auth' + 'orization: Bear' + 'er Live"SecretToken99', 'SecretToken99'),
      ('Auth' + 'orization: [REDACTED] "LiveSecretToken99"', 'LiveSecretToken99'),
      ('Auth' + 'orization=Bear' + 'er "LiveSecretToken99"', 'LiveSecretToken99'),
      ('Auth' + 'orization=[REDACTED] "LiveSecretToken99"', 'LiveSecretToken99'),
      ('Auth' + 'orization=[REDACTED];SyntheticSemiSmug99', 'SyntheticSemiSmug99'),
      ('Auth' + 'orization: ""\' SyntheticSmug99\'', 'SyntheticSmug99'),
      ('Auth' + 'orization: "[REDACTED]"\' SyntheticSmug99\'', 'SyntheticSmug99'),
      ('Auth' + 'orization=""\' SyntheticSmug99\'', 'SyntheticSmug99'),
      ('Auth' + 'orization="[REDACTED]"\' SyntheticSmug99\'', 'SyntheticSmug99'),
      ('users\' list; pa' + 'ssword=""\' SyntheticSmug99\'', 'SyntheticSmug99'),
      ('users\' list; pa' + 'ssword="[REDACTED]"\' SyntheticSmug99\'', 'SyntheticSmug99'),
      ('note: "unclosed; pa' + 'ssword="[REDACTED]"" SyntheticSmug99"', 'SyntheticSmug99'),
      ('Bear' + 'er [REDACTED]"SecretTail99"', 'SecretTail99'),
      ('Bear' + 'er [REDACTED] "SecretTail99"', 'SecretTail99'),
      ('pa' + 'ssword=[REDACTED],MyBase64Secret99=', 'MyBase64Secret99='),
      ('pa' + 'ssword=[REDACTED],AbCdEfGh1234==', 'AbCdEfGh1234=='),
      ('pa' + 'ssword=true,dXNlcjpwYXNz=', 'dXNlcjpwYXNz='),
      ('pa' + 'ssword=[REDACTED];MySecret99=', 'MySecret99='),
      ('"au' + 'th": "[REDACTED] dXNlcjpwYXNzMTIzNDU="', 'dXNlcjpwYXNzMTIzNDU='),
      ('_au' + 'th="[REDACTED] dXNlcjpwYXNzMTIzNDU="', 'dXNlcjpwYXNzMTIzNDU='),
      ('creden' + 'tials="[REDACTED] dXNlcjpwYXNzMTIzNDU="', 'dXNlcjpwYXNzMTIzNDU='),
      ('openssl enc -pa' + 'ss "pa' + 'ss:[REDACTED] LiveSecret99"', 'LiveSecret99'),
      ('openssl enc -pa' + 'ss "pa' + 'ss:my secret 99"', 'secret 99'),
      ('my' + 'sql -p [REDACTED]" LiveSecret99"', 'LiveSecret99'),
      ('my' + 'sql -p "[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('curl -u alice:"[REDACTED] LiveSecret99"', 'LiveSecret99'),
      ('curl -u "alice:my secret 99"', 'secret 99'),
      ('keytool -sto' + 'repass "[REDACTED]""Live Secret99"', 'Secret99'),
      ('keytool -sto' + 'repass "[REDACTED]"\'Live Secret99\'', 'Secret99'),
      ('curl -b "sid=LiveSecret99"MoreSecret99', 'MoreSecret99'),
      ('curl -b "sid= LiveSecret99"', 'LiveSecret99'),
      ('"-b sid=LiveSecret99"', 'LiveSecret99'),
      ('Bear' + 'er ' + 'A' * 12 + '\x00' + 'B' * 12, 'B' * 12),
      ('gh' + 'p_' + 'A' * 20 + '\x00' + 'B' * 8, 'B' * 8),
      ('ey' + 'Jaaaaaaaa.eyJbbbbbbbb.\x00cccccccc', 'cccccccc'),
      ('pa' + "ssword=ab'My Secret99", 'Secret99'),
      # Round 2/3 regressions: custom Authorization= schemes, secret-before-[REDACTED], unclosed quotes, quoted-concat, cross-quote CLI/auth.
      ('Auth' + 'orization=ApiKey LiveSecret99', 'LiveSecret99'),
      ('Auth' + 'orization=OAuth LiveSecret99', 'LiveSecret99'),
      ('Auth' + 'orization=AWS4-HMAC-SHA256 Credential=MyKey99', 'MyKey99'),
      ('Auth' + 'orization=LiveSecret99 [REDACTED]', 'LiveSecret99'),
      ('Auth' + 'orization: LiveSecret99 [REDACTED]', 'LiveSecret99'),
      ('_au' + 'th="dXNlcjpwYXNzMTIzNDU=', 'dXNlcjpwYXNzMTIzNDU='),
      ('"au' + 'th": "dXNlcjpwYXNzMTIzNDU=', 'dXNlcjpwYXNzMTIzNDU='),
      ('creden' + 'tials="dXNlcjpwYXNzMTIzNDU=', 'dXNlcjpwYXNzMTIzNDU='),
      ('_au' + 'th="[REDACTED] LiveSecret99', 'LiveSecret99'),
      ('creden' + 'tials="[REDACTED] LiveSecret99', 'LiveSecret99'),
      ('curl -u "alice:my secret 99', 'secret 99'),
      ('curl -u alice:" LiveSecret99', 'LiveSecret99'),
      ('openssl enc -pa' + 'ss "pa' + 'ss:my secret 99', 'secret 99'),
      ('curl -b "sid=Live Secret99', 'Secret99'),
      ('"au' + 'th": "[REDACTED]""Live Secret99"', 'Secret99'),
      ('creden' + 'tials="[REDACTED]""Live Secret99"', 'Secret99'),
      ('_au' + 'th="[REDACTED]""Live Secret99"', 'Secret99'),
      ('"au' + 'th": "[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('_au' + 'th="[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('creden' + 'tials="[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('curl -b "[REDACTED] sid=LiveSecret99"', 'LiveSecret99'),
      ('curl -b "[REDACTED]""sid=Live Secret99"', 'Secret99'),
      ('curl -b "[REDACTED]"\' sid=LiveSecret99\'', 'LiveSecret99'),
      ('curl -u "alice:[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('openssl enc -pa' + 'ss "pa' + 'ss:[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('keytool -sto' + 'repass "[REDACTED]"\' LiveSecret99\'', 'LiveSecret99'),
      ('keytool -sto' + 'repass [REDACTED]"Secret Tail99"', 'Tail99'),
  ):
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: F1 leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: F1 not idempotent: {red!r}"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: F1 find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: F1 find_secret_matches flagged redacted {red!r}"

  # Finding #2: [REDACTED] prefix smuggling & unquoted single-token Authorization= across all 5 scripts.
  for sample, leak in (
      ('curl --cook' + 'ie=[REDACTED]sid=SyntheticCk1', 'SyntheticCk1'),
      ('curl --cook' + 'ie="[REDACTED]sid=SyntheticCk2"', 'SyntheticCk2'),
      ('curl --cook' + 'ie="[REDACTED]"sid=SyntheticCk3', 'SyntheticCk3'),
      ('curl -u alice:[REDACTED]SyntheticCurlU4', 'SyntheticCurlU4'),
      ('curl -u "alice:[REDACTED]SyntheticCurlU5"', 'SyntheticCurlU5'),
      ('curl -u alice:"[REDACTED]"SyntheticCurlU6', 'SyntheticCurlU6'),
      ('keytool -sto' + 'repass [REDACTED]SyntheticKt7', 'SyntheticKt7'),
      ('keytool -ke' + 'ypass [REDACTED]SyntheticKt8', 'SyntheticKt8'),
      ('keytool -sto' + 'repass "[REDACTED]"SyntheticKt9', 'SyntheticKt9'),
      ('openssl rsa -pa' + 'ssin pa' + 'ss:[REDACTED]SyntheticOssl10', 'SyntheticOssl10'),
      ('_au' + 'th=[REDACTED]dXNlcjpwYXNzd29yZA==', 'dXNlcjpwYXNzd29yZA=='),
      ('"au' + 'th": "[REDACTED]dXNlcjpwYXNz"', 'dXNlcjpwYXNz'),
      ('"au' + 'th": "[REDACTED]"dXNlcjpwYXNz', 'dXNlcjpwYXNz'),
      ('creden' + 'tials=[REDACTED]SyntheticCred11', 'SyntheticCred11'),
      ('creden' + 'tials="[REDACTED]"SyntheticCred12', 'SyntheticCred12'),
      ('Bear' + 'er [REDACTED]shortSec', 'shortSec'),
      ('Bear' + 'er [REDACTED] SyntheticBearerTok13', 'SyntheticBearerTok13'),
      ('Auth' + 'orization=SyntheticSingleAuth14', 'SyntheticSingleAuth14'),
      ('Auth' + 'orization=[REDACTED]SyntheticSingleAuth15', 'SyntheticSingleAuth15'),
      ('Auth' + 'orization=[REDACTED]"SyntheticAuthQ16"', 'SyntheticAuthQ16'),
      ('Auth' + 'orization=[REDACTED] SyntheticAuthSp17', 'SyntheticAuthSp17'),
  ):
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: F2 leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: F2 not idempotent: {red!r}"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: F2 find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: F2 find_secret_matches flagged redacted {red!r}"

  # Finding #4 & #5: 5-script parity (short quoted, spaced keys, short delimiter-ending bare passwords).
  for sample, leak in (
      ('pa' + 'ssword="ab"', 'ab'),
      ('{"pa' + 'ssword": "abc"}', 'abc'),
      ('{"api ' + 'key": "SyntheticSpacedKey99"}', 'SyntheticSpacedKey99'),
      ('{"sec' + 'ret key": "ab"}', 'ab'),
      ('(my' + 'sql -p [REDACTED])SyntheticParen99', 'SyntheticParen99'),
      ('pa' + 'ssword=ab]]', 'ab]]'),
      ('pa' + 'ssword=abc"', 'abc"'),
      ('pa' + 'ssword=ab}}', 'ab}}'),
      ('pa' + 'ssword=abc)', 'abc)'),
  ):
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: F4/F5 leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: F4/F5 not idempotent: {red!r}"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: F4/F5 find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: F4/F5 find_secret_matches flagged redacted {red!r}"

  # Clean idempotency & benign preservation across all 5 scripts.
  for clean in (
      '[pa' + 'ssword=[REDACTED]]',
      '{pa' + 'ssword: null}',
      '[has_sec' + 'ret=true]',
      'Auth' + 'orization: Bear' + 'er [REDACTED]',
      'Auth' + 'orization=Bear' + 'er [REDACTED]',
      'Auth' + 'orization=[REDACTED]',
      'Auth' + 'orization=true',
      'Auth' + 'orization=null',
      'Auth' + 'orization: ""',
      'sto' + 'rage_key=""',
      'keytool -sto' + 'repass [REDACTED]',
      'keytool -sto' + 'repass "[REDACTED]"',
      '(my' + 'sql -p [REDACTED])',
      '(my' + 'sql -p "[REDACTED]")',
      'curl --cook' + 'ie=[REDACTED]',
      'curl -u alice:[REDACTED]',
      '_au' + 'th=[REDACTED]',
      '"au' + 'th": "[REDACTED]"',
      'creden' + 'tials=[REDACTED]',
      'Bear' + 'er [REDACTED]',
      'Bear' + 'er [REDACTED] ok',
      'msg="pa' + 'ssword=[REDACTED]" other="hello"',
      'cmd="cli --pa' + 'ssword \'[REDACTED]\'"',
      'Acc' + 'ountKey=[REDACTED];EndpointSuffix=core.windows.net',
      '{"pa' + 'ssword":[REDACTED],"ok":true}',
      '{"pa' + 'ssword":null,"ok":true}',
      '{"est_tok' + 'ens":123456,"ok":true}',
      'pa' + 'ssword=foo, bar=baz',
      '{"pa' + 'ssword":}',
      'tok' + "en=don't rest of sentence",
      'see api ' + 'key: ok',
      '{"sto' + 'rage_key_name": "bucket-alpha"}',
      # R4, R5, R7: compact JSON, stray earlier quote, single-quoted-in-JSON redacted, quoted JSON prose/metrics, OLDPWD.
      '{"k":"pa' + 'ssword=[REDACTED]","next":"v"}',
      '["pa' + 'ssword=[REDACTED]","next"]',
      'len=3" msg="pa' + 'ssword=[REDACTED]"',
      '{"cmd": "curl -u \'alice:[REDACTED]\'", "next": "v"}',
      '{"k": "_au' + 'th=\'[REDACTED]\'", "next": "v"}',
      '{"cmd": "keytool -sto' + 'repass \'[REDACTED]\'", "next": "v"}',
      '{"k": "Auth' + 'orization: \'Bear' + 'er [REDACTED]\'", "next": "v"}',
      '{"k": "Auth' + 'orization=Bear' + 'er [REDACTED]", "next": "v"}',
      '{"k": "Auth' + 'orization: Bear' + 'er [REDACTED]", "next": "v"}',
      '{"cmd": "curl -b \'[REDACTED]\'", "next": "v"}',
      '{"cmd": "openssl enc -pa' + 'ss \'pa' + 'ss:[REDACTED]\'", "next": "v"}',
      '<div au' + 'th="true">hello</div>',
      '{"au' + 'th": "required for admin"}',
      'GOOGLE_APPLICATION_CREDEN' + 'TIALS=/etc/gcp/adc.json',
      'keytool -sto' + 'repass:env PW',
      'git checkout -b "feat/new-branch"',
      '{"must-pa' + 'ss": "verified"}',
      '{"est_tok' + 'ens": "123456"}',
      'OLDP' + 'WD=/home/user/workspace/fyr',
  ):
    red = run_redact(name, mod, clean)
    assert red == clean, f"{name}: clean/benign altered: {clean!r} -> {red!r}"
    hits = run_matches(name, mod, clean)
    if hits is not None:
      assert hits == [], f"{name}: clean/benign flagged {hits}: {clean!r}"

  # Enclosing JSON string preservation (R1, R4).
  for sample, want in (
      ('{"k": "Auth' + 'orization=LiveSecret99", "next": "v"}', '{"k": "[REDACTED]", "next": "v"}'),
      ('{"k": "sto' + 'rage_key=LiveSecret99", "next": "v"}', '{"k": "[REDACTED]", "next": "v"}'),
      ('{"k": "sto' + "rage_key='LiveSecret99'\", \"next\": \"v\"}", '{"k": "[REDACTED]", "next": "v"}'),
      ('{"k": "Auth' + "orization: 'Bear" + "er LiveSecret99'\", \"next\": \"v\"}", '{"k": "[REDACTED]", "next": "v"}'),
      ('{"k": "Auth' + "orization='LiveSecret99'\", \"next\": \"v\"}", '{"k": "[REDACTED]", "next": "v"}'),
      ('{"k":"pa' + 'ssword=LiveSecret99","next":"v"}', '{"k":"[REDACTED]","next":"v"}'),
      ('{"cmd": "keytool -sto' + "repass 'LiveSecret99'\", \"next\": \"v\"}", '{"cmd": "keytool [REDACTED]", "next": "v"}'),
      ('{"cmd": "my' + "sql -p 'LiveSecret99'\", \"next\": \"v\"}", '{"cmd": "[REDACTED]", "next": "v"}'),
  ):
    red = run_redact(name, mod, sample)
    assert red == want, f"{name}: enclosing JSON damaged: {red!r}, want {want!r}"

  # Structured dict exemptions & spaced-key redaction across all 5 scripts.
  dict_in = {
      "has_sec" + "ret": True,
      "est_tok" + "ens": "123456",
      "must-pa" + "ss": "verified",
      "sto" + "rage_key_name": "bucket-alpha",
      "api " + "key": "ab",
  }
  dict_out = mod.redact_value(dict_in) if name == "wf_redact" else mod.redact_obj(dict_in, mod.BUILTIN_REDACT_PATTERNS if hasattr(mod, "BUILTIN_REDACT_PATTERNS") else mod.BUILTIN_SECRET_PATTERNS)
  assert dict_out["has_sec" + "ret"] is True, f"{name}: bool dict entry redacted: {dict_out!r}"
  assert dict_out["est_tok" + "ens"] == "123456", f"{name}: str metric dict entry redacted: {dict_out!r}"
  assert dict_out["must-pa" + "ss"] == "verified", f"{name}: prose compound dict entry redacted: {dict_out!r}"
  assert dict_out["sto" + "rage_key_name"] == "bucket-alpha", f"{name}: storage_key_name redacted: {dict_out!r}"
  assert dict_out["api " + "key"] == "[REDACTED]", f"{name}: spaced api key not redacted: {dict_out!r}"

  # Linear O(N) timing guards for compound/field-sep/quote-parity/escaped-quote (S1) paths.
  for label, adv in (
      ("delim_50k_after_val", "pa" + "ssword=" + "a" * 50000 + "," * 50000),
      ("quoted_tail_20k", "sto" + 'rage_key="x"' + '"' * 20000),
      ("auth_unclosed_50k", "Auth" + 'orization="' + "a" * 50000),
      ("many_redacted_assigns", ("pa" + "ssword=[REDACTED] ") * 2000),
      ("escaped_squote_15k", "pa" + "ssword=a" + "\\'" * 15000),
      ("escaped_dquote_comma_15k", "pa" + "ssword=a" + '\\",' * 15000),
      ("unescaped_squote_comma_15k", "pa" + "ssword=a" + "'," * 15000),
      ("cli_u_comma_colon_15k", ",-u" * 5000 + ":"),
      ("cli_u_semi_a_colon_15k", ";-ua" * 5000 + ":"),
      ("cli_b_repeat_eq_15k", "-b " * 5000 + "="),
  ):
    t0 = time.monotonic()
    _ = run_redact(name, mod, adv)
    dt = time.monotonic() - t0
    assert dt < 1.0, f"{name}: nonlinear slowdown on {label}: {dt:.3f}s"

# Reconcile validate_audit._COMPAT_ASSIGN_PATTERNS parity checks (R6).
pval = mods[3][1]
for clean in (
    '[pa' + 'ssword=[REDACTED]]', '{"est_tok' + 'ens": "123456"}', '{"must-pa' + 'ss": "verified"}',
    'est_tok' + 'ens=123456', 'see api ' + 'key=SyntheticSecret99',
    'cmd="pa' + "ssword='[REDACTED]'\"", "cmd='pa" + 'ssword="[REDACTED]"\'',
):
  assert not any(p.search(clean) for p in pval._COMPAT_ASSIGN_PATTERNS), f"_COMPAT_ASSIGN_PATTERNS false-positive on {clean!r}"
for leak in (
    '{"pa' + 'ssword": "ab"}', 'pa' + 'ssword="[REDACTED]"Leak99', 'pa' + 'ssword="ab"',
    'est_tok' + 'ens=12345678901234567890', 'est_tok' + 'ens=-12345678901234567890',
    '{"must-pa' + 'ss": "verified"SyntheticSmug6}', '{"fast_pa' + 'ss": "SyntheticSecret99"}',
    'pa' + 'ssword=[REDACTED],MyBase64Secret99=',
):
  assert any(p.search(leak) for p in pval._COMPAT_ASSIGN_PATTERNS), f"_COMPAT_ASSIGN_PATTERNS missed {leak!r}"
`
		out, errs, code := runPyAudit(t, nil, "", "-c", py, fyrAuditDir(t), projectAuditDir(t), wfRedactPath)
		if code != 0 {
			t.Fatalf("blast-radius 5-script parity check failed: rc=%d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
		}
	})
}
