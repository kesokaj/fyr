package harness

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAuditRedactionRound4FindingsRegression pins all Round 4 release-gate
// redaction findings (#1-#7, #10-#15) across all 5 mirrored Python redactors:
//   - skills/fyr-audit/scripts/audit_guard.py
//   - skills/project-audit/scripts/{preflight_scan,save_evidence,validate_audit}.py
//   - workflows/fyr_wf_redact.py (loaded via workflows/fyr_workflow_lib.py)
func TestAuditRedactionRound4FindingsRegression(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	wfLibPath, err := filepath.Abs(filepath.Join(filepath.Dir(filepath.Dir(fyrAuditDir(t))), "workflows", "fyr_workflow_lib.py"))
	if err != nil {
		t.Fatal(err)
	}

	py := `
import importlib.util, sys, time
from pathlib import Path

def load_mod(name, path):
  spec = importlib.util.spec_from_file_location(name, str(path))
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

b64_tok = "dXNlcjpwYXNz" + "MTIzNDU="
b64_pad2 = "dXNlcjpwYXNz" + "MTIzNA=="
b64_24 = "dXNlcjpwYXNz" + "MTIzNDU2Nzg5"
b64_16 = "dXNlcjpw" + "YXNzMTIz"
cred_tok = "SyntheticCred" + "Secret123456"
live_tok = "LiveSecret" + "Token99"
pem_b64 = "MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQC"
pem_end = "-----E" + "ND PRIV" + "ATE KEY-----"
ntlm_tok = "TlRMTVNTUAABAAAAB4IIog="

for name, mod in mods:
  # Must-redact regressions across Findings #1-#7, #10-#15.
  leaks = (
      # #1: mid-value [REDACTED] smuggling in _is_kv_auth_secret.
      ('creden' + 'tials="x [REDACTED]Secret99"', 'Secret99'),
      ('_au' + 'th="foo [REDACTED]Secret123"', 'Secret123'),
      ('creden' + 'tials=foo[REDACTED]secret123', 'secret123'),
      ('au' + 'th=x"[REDACTED]secret123', 'secret123'),
      ('creden' + 'tials="x"y[REDACTED]secret123', 'secret123'),
      ('creden' + 'tials="x",[REDACTED]shortSec99', 'shortSec99'),
      ('creden' + 'tials="foo [REDACTED]]Secret99"', 'Secret99'),
      # #2: bad_end quote-state/mode/single/prefix & quote-hyphen & bare \n.
      ('creden' + 'tials="a"!x"creden' + "tials='\" " + cred_tok, cred_tok),
      ('_au' + 'th="a"!x"_au' + "th='\" " + b64_tok, b64_tok),
      ('"creden' + "tials='a\"'!'creden" + "tials='b\" " + cred_tok, cred_tok),
      ('creden' + 'tials="a"!x"creden' + 'tials=b" ' + cred_tok, cred_tok),
      ('creden' + 'tials="a"!\\"creden' + 'tials=b\\" ' + cred_tok, cred_tok),
      ('"au' + 'th":"a"!"au' + 'th":"abcde"fghij', 'fghij'),
      ('"au' + 'th": "hello "au' + 'th": "abcdefgh', 'abcdefgh'),
      ('"au' + 'th": "x \\"au' + 'th\\": \\"abcdefghij', 'abcdefghij'),
      ("au" + 'th="x au' + "th='[REDACTED] Secret99", 'Secret99'),
      ('creden' + 'tials="foo [REDACTED] creden' + "tials='[REDACTED] shortSec99", 'shortSec99'),
      ('_au' + 'th="' + b64_16 + '"-z', b64_16),
      ('_au' + 'th="dXNlcjpw"YXNzMTIzNDU2Nzg5-z', 'YXNzMTIzNDU2Nzg5'),
      ('_au' + 'th="' + b64_pad2 + '"x', b64_pad2),
      ('au' + 'th=' + b64_24 + '"-tail', b64_24),
      ('{"stdout": "_au' + 'th=' + b64_24 + '\\nemail=a@b.com"}', b64_24),
      ('{"stdout": "creden' + 'tials=' + cred_tok + '\\nnext"}', cred_tok),
      # #3: cookie ", " smuggling & [REDACTED]-tail smuggling.
      ('{"cook' + 'ie": "[REDACTED]", sid=' + live_tok + '}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\", sid=' + live_tok + '}"}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED]tail}', 'tail'),
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED],,' + live_tok + '}', live_tok),
      ('pa' + 'ssword=[REDACTED],[REDACTED]tail', 'tail'),
      ('pa' + 'ssword=[REDACTED],[REDACTED],,' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],[REDACTED],[REDACTED]tail', 'tail'),
      ('[{"pa' + 'ssword":"[REDACTED]",[REDACTED]},{' + live_tok + '}]', live_tok),
      # #4: quoted Authorization= follow-ups (schemes, short schemes, base64 =/==, user:pass, -token).
      ('Auth' + 'orization="Bear' + 'er" ' + live_tok, live_tok),
      ('Auth' + 'orization="Bear' + 'er" "' + live_tok + '"', live_tok),
      ('Auth' + 'orization="Basic" ' + b64_tok, b64_tok),
      ("Auth" + "orization='Bear" + "er' " + b64_pad2, b64_pad2),
      ('Auth' + 'orization="[REDACTED]" Basic ' + b64_tok, b64_tok),
      ('Auth' + 'orization="" Basic ' + b64_tok, b64_tok),
      ('Auth' + 'orization="[REDACTED]" Tok' + 'en ' + live_tok, live_tok),
      ('Auth' + 'orization="[REDACTED]" NTLM ' + ntlm_tok, ntlm_tok),
      ('{"msg": "Auth' + 'orization=\\"[REDACTED]\\" Basic ' + b64_tok + '"}', b64_tok),
      ('Auth' + 'orization="[REDACTED]" ' + b64_tok, b64_tok),
      ('Auth' + 'orization="" ' + b64_tok, b64_tok),
      ('Auth' + 'orization="Bear' + 'er [REDACTED]" ' + b64_tok, b64_tok),
      ('Auth' + 'orization="[REDACTED]" ' + b64_pad2, b64_pad2),
      ('Auth' + 'orization="[REDACTED]" admin:' + live_tok, live_tok),
      ('Auth' + 'orization="[REDACTED]" -' + live_tok, live_tok),
      # #5: outer-quote shell-concatenated kv-auth & Bearer.
      ('echo "creden' + 'tials="' + cred_tok, cred_tok),
      ("echo 'creden" + "tials='" + cred_tok, cred_tok),
      ('echo "_au' + 'th="' + b64_tok, b64_tok),
      ('echo "Bear' + 'er "' + live_tok, live_tok),
      ("printf 'Bear" + "er '" + live_tok, live_tok),
      ('msg="Bear' + 'er "' + live_tok + '"', live_tok),
      ('x="Bear' + 'er "' + live_tok + '""', live_tok),
      # #6: in_dq=False \" & unguarded ,;)]} breaks in _scan_compound_end.
      ('my' + 'sql -p \\"my secret ' + live_tok + '\\"', live_tok),
      ('curl -u \\"alice:my secret ' + live_tok + '\\"', live_tok),
      ('lf' + 'tp -u \\"user,my secret ' + live_tok + '\\" host.invalid', live_tok),
      ('openssl enc -pa' + 'ss \\"pa' + 'ss:my secret ' + live_tok + '\\"', live_tok),
      ('keytool -sto' + 'repass \\"my secret ' + live_tok + '\\"', live_tok),
      ('level="error" my' + 'sql -p \\"my secret ' + live_tok + '\\"', live_tok),
      ('pa' + 'ssword=\\"a ' + live_tok + '\\"', live_tok),
      ('pa' + 'ssword=\\"a ' + live_tok, live_tok),
      ('{"msg": "pa' + 'ssword=[REDACTED]\\",SyntheticSecret99"}', 'SyntheticSecret99'),
      ('{"msg": "pa' + 'ssword=ab\\",SyntheticSecret99"}', 'SyntheticSecret99'),
      ('{"msg": "pa' + 'ssword=[REDACTED]\\"}SyntheticSecret99"}', 'SyntheticSecret99'),
      ('{"msg": "au' + 'th=[REDACTED]\\",SyntheticSecret99"}', 'SyntheticSecret99'),
      ('{"msg": "Bear' + 'er [REDACTED]\\",SyntheticSecret99"}', 'SyntheticSecret99'),
      ('{"msg": "my' + 'sql -p [REDACTED]\\",SyntheticSecret99"}', 'SyntheticSecret99'),
      ('{"cmd": "curl -u alice:[REDACTED]\\",SyntheticSecret99"}', 'SyntheticSecret99'),
      ('msg="pa' + "ssword=[REDACTED]'\",SyntheticSecret99", 'SyntheticSecret99'),
      ('msg="pa' + 'ssword=[REDACTED]",SyntheticSecret99', 'SyntheticSecret99'),
      # #7: zero-width _CRED_ASSIGN_RE boundary for chained flags & post-rejected assigns.
      ('cmd --pa' + 'ssword --tok' + 'en ' + live_tok, live_tok),
      ('cmd --sec' + 'ret --pa' + 'ssword ' + live_tok, live_tok),
      ('cmd --tok' + 'en-file --pa' + 'ssword ' + live_tok, live_tok),
      ('must-pa' + 'ss:pa' + 'ssword=' + live_tok, live_tok),
      ('must-pa' + 'ss:api_' + 'key=' + live_tok, live_tok),
      ('pa' + 'ssword==tok' + 'en=' + live_tok, live_tok),
      ('--pa' + 'ssword-file=tok' + 'en=' + live_tok, live_tok),
      # #10: real-newline & same-line prefixed orphan PEM.
      ('err: ' + pem_b64 + '\n' + pem_b64 + '\n' + pem_end, pem_b64),
      ('key="' + pem_b64 + '\nAAAA\n' + pem_end + '"', pem_b64),
      ('err: DEK-Info: AES-128-CBC,0123456789ABCDEF0123456789ABCDEF\n\n' + pem_b64 + '\n' + pem_end, 'DEK-Info'),
      ('pem: ' + pem_b64 + ' ' + pem_end, pem_b64),
      # #11a: escaped single quotes \'...\'.
      ("msg='{\\'creden" + "tials\\': \\'" + cred_tok + "\\'}'", cred_tok),
      ("msg='{\\'au" + "th\\': \\'" + b64_tok + "\\'}'", b64_tok),
      ("msg='{\\'cook" + "ie\\': \\'sid=" + live_tok + "\\'}'", live_tok),
      ("msg='{\\'pa" + "ssword\\': \\'a b " + live_tok + "\\'}'", live_tok),
      ("msg='{\\'tok" + "en\\': \\'my " + live_tok + "\\'}'", live_tok),
      ("msg='Bear" + "er \\'my synth " + live_tok + "\\''", live_tok),
      ("msg='my" + "sql -p \\'my secret " + live_tok + "\\''", live_tok),
      ("msg='curl -u \\'alice:my secret " + live_tok + "\\''", live_tok),
      ("msg='openssl enc -pa" + "ss \\'pa" + "ss:my secret " + live_tok + "\\''", live_tok),
      # #12: short unclosed quotes, unclosed prose-compound quotes, Bearer prose-dot outer quote.
      ('pa' + 'ssword="ab', 'ab'),
      ('tok' + 'en="abc', 'abc'),
      ("pa" + "ssword='ab", 'ab'),
      ('{"msg": "pa' + 'ssword=\\"ab"}', 'ab'),
      ('must-pa' + 'ss: "SyntheticQuotedMustPass99', 'SyntheticQuotedMustPass99'),
      ('msg="Bear' + "er '[REDACTED]'." + '"' + live_tok, live_tok),
      ('{"k": "Bear' + "er '[REDACTED]'." + '"' + live_tok + '"}', live_tok),
      # #13: bare kv-auth ., :, =, (, [.
      ('au' + 'th=v1.' + b64_pad2, b64_pad2),
      ('au' + 'th=user:' + b64_pad2, b64_pad2),
      ('creden' + 'tials=user:' + cred_tok, cred_tok),
      ('_au' + 'th=user:' + b64_tok, b64_tok),
      ('_au' + 'th=foo=' + b64_pad2, b64_pad2),
      ('_au' + 'th=a=b=' + b64_tok, b64_tok),
      ('_au' + 'th=foo.' + b64_tok, b64_tok),
      ('creden' + 'tials=[' + cred_tok + ']', cred_tok),
      ('au' + 'th=(' + b64_pad2 + ')', b64_pad2),
      # #15c & #15d: compound Bearer [REDACTED].Bearer & smuggled unquoted JSON Authorization.
      ('Bear' + 'er [REDACTED].Bear' + 'er ' + live_tok, live_tok),
      ('Bear' + 'er "[REDACTED]".Bear' + 'er ' + live_tok, live_tok),
      ('{"Auth' + 'orization": [REDACTED],,' + live_tok + '}', live_tok),
  )
  for sample, leak in leaks:
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: not idempotent: {red!r} (from {sample!r})"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: find_secret_matches flagged redacted {red!r} (from {sample!r})"

  # #3: Compact multi-field pass-1 -> pass-2 idempotency & zero false-positive leak-gate hits.
  compact_pairs = (
      ('{"pa' + 'ssword":"","tok' + 'en":"' + live_tok + '"}', '{"pa' + 'ssword":"",[REDACTED]}'),
      ('{"cook' + 'ie":null,"tok' + 'en":"' + live_tok + '"}', '{"cook' + 'ie":null,[REDACTED]}'),
      ('{"cook' + 'ie":"[REDACTED]","tok' + 'en":"' + live_tok + '"}', '{"cook' + 'ie":"[REDACTED]",[REDACTED]}'),
      ('[{"cook' + 'ie":"[REDACTED]"},{"tok' + 'en":"' + live_tok + '"}]', '[{"cook' + 'ie":"[REDACTED]"},{[REDACTED]}]'),
      ('{"log":"{\\"cook' + 'ie\\":\\"[REDACTED]\\",\\"tok' + 'en\\":\\"' + live_tok + '\\"}"}', '{"log":"{\\"cook' + 'ie\\":\\"[REDACTED]\\",\\"tok' + 'en\\":\\"' + live_tok + '\\"}"}'),
      ('{"Auth' + 'orization":"","tok' + 'en":"' + live_tok + '"}', '{"Auth' + 'orization":"",[REDACTED]}'),
      ('{"has_sec' + 'ret":false,"tok' + 'en":"' + live_tok + '"}', '{"has_sec' + 'ret":false,[REDACTED]}'),
      ('[{"pa' + 'ssword":"[REDACTED]"},{"tok' + 'en":"' + live_tok + '"}]', '[{"pa' + 'ssword":"[REDACTED]"},{[REDACTED]}]'),
      ('[{"pa' + 'ssword":"","tok' + 'en":"' + live_tok + '"},{"tok' + 'en":"' + live_tok + '"},{"tok' + 'en":"' + live_tok + '"}]', '[{"pa' + 'ssword":"",[REDACTED]},{[REDACTED]},{[REDACTED]}]'),
      ('pa' + 'ssword=[REDACTED],tok' + 'en=' + live_tok, 'pa' + 'ssword=[REDACTED],[REDACTED]'),
      ('Account' + 'Key=[REDACTED];tok' + 'en=' + live_tok, 'Account' + 'Key=[REDACTED];[REDACTED]'),
  )
  for raw_in, want_r1 in compact_pairs:
    r1 = run_redact(name, mod, raw_in)
    assert live_tok not in r1 and "[REDACTED]" in r1, f"{name}: compact leaked in {r1!r}"
    if want_r1 != raw_in:
      assert r1 == want_r1, f"{name}: compact shape mismatch: got {r1!r}, want {want_r1!r}"
    r2 = run_redact(name, mod, r1)
    assert r2 == r1, f"{name}: compact pass-2 not idempotent: r1={r1!r} -> r2={r2!r}"
    hits = run_matches(name, mod, r1)
    if hits is not None:
      assert hits == [], f"{name}: compact pass-1 tripped leak gate {hits}: {r1!r}"

  # Clean/benign preservation & exact structural preservation (#1, #2c, #3, #4, #5, #10, #11, #12, #13, #14, #15).
  assert run_redact(name, mod, '{"stdout": "_au' + 'th=' + b64_24 + '\\nemail=a@b.com"}') == '{"stdout": "[REDACTED]\\nemail=a@b.com"}'
  assert run_redact(name, mod, '{"stdout": "creden' + 'tials=' + cred_tok + '\\nnext"}') == '{"stdout": "[REDACTED]\\nnext"}'
  assert run_redact(name, mod, '{"msg": "{\\"pa' + 'ssword\\":\\"a\\\\\\\\\\",\\"ok\\":\\"yes\\"}"}') == '{"msg": "{[REDACTED],\\"ok\\":\\"yes\\"}"}'
  assert run_redact(name, mod, 'lf' + 'tp -u a,' + live_tok + ' -u "b" ; lf' + 'tp -u "[REDACTED]"') == '[REDACTED] -u "b" ; lf' + 'tp -u "[REDACTED]"'
  assert run_redact(name, mod, 'err: ' + pem_b64 + '\n' + pem_b64 + '\n' + pem_end) == 'err: [REDACTED]'

  for clean in (
      '{"au' + 'th":"a"x,[REDACTED]}',
      '{"au' + 'th":"note: [REDACTED]"}',
      '{"au' + 'th":"a [REDACTED]"}',
      '{"au' + 'th":"[REDACTED], [REDACTED]"}',
      '{"au' + 'th":"required [REDACTED]"}',
      '{"au' + 'th":"not-required"}',
      'creden' + 'tials="user=bob,pa' + 'ssword=[REDACTED]"',
      '{"cook' + 'ie":"[REDACTED]",[REDACTED],[REDACTED]}',
      '{"log":"{\\"cook' + 'ie\\":\\"[REDACTED]\\", [REDACTED]}"}',
      'Auth' + 'orization="[REDACTED]" Accept=application/json',
      'Auth' + 'orization="" Accept=application/json',
      'Auth' + 'orization="[REDACTED]" -H "Accept: text/plain"',
      'Auth' + 'orization="[REDACTED]" --header foo',
      'Auth' + 'orization="[REDACTED]" Accept: text/plain',
      'Auth' + 'orization="[REDACTED]" Bear' + 'er [REDACTED]',
      '{"k": "Bear' + 'er "}',
      '{"k": "creden' + 'tials="}',
      'msg = "Bear' + 'er " + tok',
      "msg='{\\'pa" + "ssword\\': \\'[REDACTED]\\'}'",
      "msg='{\\'cook" + "ie\\': \\'[REDACTED]\\'}'",
      "msg='my" + "sql -p \\'[REDACTED]\\''",
      "msg='curl -u \\'alice:[REDACTED]\\''",
      "msg='openssl enc -pa" + "ss \\'pa" + "ss:[REDACTED]\\''",
      '{"msg": "{\\"must-pa' + 'ss\\":\\"C:\\\\\\\\",\\"ok\\":\\"yes\\"}"}',
      'msg="Bear' + "er '[REDACTED]'." + '"',
      '{"k": "Bear' + "er '[REDACTED]'." + '"}',
      'pa' + 'ssword="',
      '{"msg": "pa' + 'ssword="}',
      'au' + 'th=https://example.com/auth/documentation',
      'au' + 'th=v1.short,id=' + b64_tok,
      'creden' + 'tials=file.txt:123',
      '{"creden' + 'tials": []}',
      '{"stdout": "pa' + 'ssword=[REDACTED]\\nnext"}',
      '{"stdout": "tok' + 'en=[REDACTED]\\r\\nnext"}',
      '{"Auth' + 'orization": [REDACTED], "ok": true}',
      '{"Auth' + 'orization": [REDACTED],[REDACTED]}',
      '{"Auth' + 'orization": null, "ok": true}',
  ):
    red = run_redact(name, mod, clean)
    assert red == clean, f"{name}: clean/benign altered: {clean!r} -> {red!r}"
    hits = run_matches(name, mod, clean)
    if hits is not None:
      assert hits == [], f"{name}: clean/benign flagged {hits}: {clean!r}"

  # #2b & #13 & #3: Unicode & bare/compound linear-time O(N) probes.
  for label, adv in (
      ("unicode_cred_ae_2000", ("creden" + "tials=a\u00e9") * 2000),
      ("unicode_cred_e_2000", ("creden" + "tials=\u00e9") * 2000),
      ("unicode_auth_ae_2000", ("au" + "th=a\u00e9") * 2000),
      ("mid_quote_cred_tail_2000", ('creden' + 'tials=a"x"') * 2000 + " tail"),
      ("quoted_cred_bang_tail_2000", ('creden' + 'tials="a"!') * 2000 + " tail"),
      ("bare_cred_colon_2000", ("creden" + "tials=a:") * 2000),
      ("bare_auth_dot_2000", ("au" + "th=a.") * 2000),
      ("json_auth_unclosed_2000", ('"au' + 'th": "a ') * 2000),
      ("stacked_redacted_comma_3000", "pa" + "ssword=[REDACTED]" + ",[REDACTED]" * 3000),
  ):
    t0 = time.monotonic()
    _ = run_redact(name, mod, adv)
    dt = time.monotonic() - t0
    assert dt < 0.5, f"{name}: nonlinear slowdown on {label}: {dt:.3f}s"

# validate_audit _COMPAT_ASSIGN_PATTERNS compact multi-field parity (#3).
pval = mods[3][1]
for clean in (
    '{"pa' + 'ssword":"",[REDACTED]}',
    '[{"pa' + 'ssword":"[REDACTED]"},{[REDACTED]}]',
    'pa' + 'ssword=[REDACTED],[REDACTED]',
):
  assert not any(p.search(clean) for p in pval._COMPAT_ASSIGN_PATTERNS), f"_COMPAT_ASSIGN_PATTERNS false-positive: {clean!r}"

# 4-script exact AST parity check across audit_guard, preflight_scan, save_evidence, validate_audit.
import ast as _ast
def _load_ast_map(p):
  t = _ast.parse(p.read_text(encoding="utf-8"), filename=str(p))
  fns, cs = {}, {}
  for n in t.body:
    if isinstance(n, _ast.FunctionDef): fns[n.name] = _ast.dump(n, include_attributes=False)
    elif isinstance(n, _ast.Assign) and len(n.targets) == 1 and isinstance(n.targets[0], _ast.Name): cs[n.targets[0].id] = _ast.dump(n.value, include_attributes=False)
    elif isinstance(n, _ast.AnnAssign) and isinstance(n.target, _ast.Name) and n.value is not None: cs[n.target.id] = _ast.dump(n.value, include_attributes=False)
  return fns, cs
_shared_4_fns = (
    "_is_json_metric_number", "_is_numeric_token_metric_key", "_scan_quoted_value",
    "_is_open_quote_pos", "_advance_quote_state", "_advance_cred_state", "_scan_to_line_or_quote_end",
    "_trim_val_end", "_skip_closers", "_is_field_sep", "_is_clean_close_end", "_is_quoted_val_end", "_outer_quote_alt_end", "_scan_compound_end",
    "_eval_cred_assign_match", "_find_cred_assign_spans", "_is_clean_auth_redacted", "_scan_auth_eq_followup",
    "_is_auth_hdr_done", "_is_json_auth_val_end", "_find_auth_spans", "_is_kv_auth_secret", "_dequote_kv_forms", "_starts_red_after_quotes", "_kv_boundary_head", "_kv_safe_end",
    "_kv_in_hole", "_kv_cache_hit", "_kv_cache_put", "_scan_kv_bare_prefix", "_kv_outer_quote_alt_end", "_find_kv_auth_spans",
    "_scan_bearer_followup", "_find_bearer_spans", "_is_cli_flag_secret", "_find_cli_flag_secret_spans",
    "_prefixed_pem_line_start", "_orphan_pem_prev_start", "_orphan_pem_escaped_nl_start", "_orphan_pem_span_start",
)
_shared_4_consts = (
    "_AUTH_ASSIGN_RE", "_AUTH_SCHEMES", "_AUTH_SCHEME_RE", "_KV_AUTH_RE", "_KV_SPLIT_RE",
    "_KV_EQ_SEG_RE", "_B64_SEG_SPLIT_RE", "_B64_AUTH8_RE", "_B64_AUTH16_RE", "_CRED_VAL16_RE",
    "_WS_CHARS", "_CK_RED", "_CK_ITEM", "_CK_JSON_PAT", "_CK_EDQ_END", "_CK_EDQ_RED", "_CK_EDQ_ITEM", "_CK_EDQ_PAT",
    "_CK_ESQ_END", "_CK_ESQ_RED", "_CK_ESQ_ITEM", "_CK_ESQ_PAT",
    "_BEARER_RE", "_BEARER_TOK_RE", "_USER_CRED_VAL_RE", "_BUILTIN_PAT_SPECS", "_CLI_FLAG_SPECS",
)
_base_fn, _base_cs = _load_ast_map(fyr_dir / "audit_guard.py")
for _p in (proj_dir / "preflight_scan.py", proj_dir / "save_evidence.py", proj_dir / "validate_audit.py"):
  _fn, _cs = _load_ast_map(_p)
  for _k in _shared_4_fns:
    assert _fn.get(_k) == _base_fn.get(_k), f"4-script func AST drift in {_p.name}:{_k}"
  for _k in _shared_4_consts:
    assert _cs.get(_k) == _base_cs.get(_k), f"4-script const AST drift in {_p.name}:{_k}"
`
	out, errs, code := runPyAudit(t, nil, "", "-c", py, fyrAuditDir(t), projectAuditDir(t), wfLibPath)
	if code != 0 {
		t.Fatalf("Round 4 redaction regression check failed: rc=%d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}
