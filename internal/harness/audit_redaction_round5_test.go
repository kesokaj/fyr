package harness

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAuditRedactionRound5FindingsRegression pins all Round 5 release-gate
// redaction findings (#1-#7, #9-#12, #14) across all 5 mirrored Python
// redactors, including multi-[REDACTED]-chain validation, >=3-item compact JSON
// array pass-2 idempotency, and O(N) linear-time untracked-interval / ext_bare
// scaling checks.
func TestAuditRedactionRound5FindingsRegression(t *testing.T) {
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
b64_pad2 = "dXNlcjpwYXNz" + "d29yZDEyMw=="
b64_20 = "dXNlcjpwYXNz" + "MTIzNDU2"
b64_admin = "YWRtaW46c3Vw" + "ZXJzZWNyZXQ="
cred_tok = "SyntheticCred" + "Secret123456"
live_tok = "LiveSecret" + "Token99"
bearer_tok = "SECRET_TOKEN_" + "123456"
hex_sig = "9f86d081884c7d65"
aws_id = "AK" + "IAIOSFODNN7EXAMPLE"

for name, mod in mods:
  # Must-redact regressions across Round 5 findings #1, #3, #4, #5, #6, #7, #9, #10, #11a.
  leaks = (
      # #1a: multi-[REDACTED] chain terminators must validate to the end.
      ('pa' + 'ssword=[REDACTED],[REDACTED],[REDACTED],' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],[REDACTED],[REDACTED],,' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],[REDACTED],[REDACTED]}' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],[REDACTED],[REDACTED],[REDACTED]' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]",[REDACTED],[REDACTED],' + live_tok, live_tok),
      ('msg="pa' + 'ssword=[REDACTED],[REDACTED],[REDACTED]"' + live_tok, live_tok),
      ('[{"pa' + 'ssword":"[REDACTED]",[REDACTED]},{[REDACTED]},{[REDACTED]},[REDACTED]' + live_tok + ']', live_tok),
      ('[{"pa' + 'ssword":"[REDACTED]"},{[REDACTED]},{[REDACTED]},{[REDACTED]},{[REDACTED]}' + live_tok + ']', live_tok),
      ('{"Auth' + 'orization": [REDACTED],[REDACTED],[REDACTED],,' + live_tok + '}', live_tok),
      ('Bear' + 'er [REDACTED],[REDACTED],[REDACTED],,' + live_tok, live_tok),
      # #1c: unscoped quoted string-array element branch outside outer quotes.
      ('pa' + 'ssword="","a","' + live_tok + '"', live_tok),
      ('pa' + 'ssword=[REDACTED],"a","' + live_tok + '"', live_tok),
      ('pa' + 'ssword=[REDACTED],"a"],' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED],"a","' + live_tok + '"', live_tok),
      ('{"pa' + 'ssword":"[REDACTED]","a","' + live_tok + '"}', live_tok),
      ('pa' + 'ssword=true,"a","' + live_tok + '"', live_tok),
      ('["pa' + 'ssword=[REDACTED]","a"],' + live_tok, live_tok),
      # #3a: opposite-quote untracked omission in _scan_compound_end.
      ('"creden' + "tials='a'!'creden" + "tials=b' " + cred_tok + '"', cred_tok),
      ("'au" + 'th="a"+"x au' + 'th=b" y ' + cred_tok + "'", cred_tok),
      ('"creden' + "tials=[a]'x creden" + "tials='b' " + cred_tok + '"', cred_tok),
      # #3b: quote re-pairing outer-quote interaction.
      ('au' + 'th="x","au' + 'th="a" ' + b64_20 + '"', b64_20),
      ('au' + 'th="x","au' + 'th="-"a"b ' + hex_sig + '"', hex_sig),
      ('au' + 'th="x","au' + 'th="-"a"b ' + hex_sig, hex_sig),
      ('au' + 'th="x","au' + 'th="a"b" ' + hex_sig + '"', hex_sig),
      ('au' + 'th="x","au' + 'th=""a"b ' + hex_sig + '"', hex_sig),
      ('x="au' + 'th="foo bar ' + hex_sig + '" ok', hex_sig),
      # #3c: EOL untracked discard on kind==2 single-token JSON "auth" and >[REDACTED].
      ('"au' + 'th":"a"x"foo \\"au' + 'th\\":\\"abcdefgh\\" bar"', 'abcdefgh'),
      ('"au' + 'th":"x"y\\"a \\"au' + 'th\\":\\"abcdefgh\\" b\\"', 'abcdefgh'),
      ('au' + 'th="a"!au' + 'th="">[REDACTED]' + live_tok, live_tok),
      ('au' + 'th="a"x"foo au' + 'th="">[REDACTED]' + live_tok + '"', live_tok),
      # #3d: q_strip whitespace-trimming merge mismatch.
      ('_au' + 'th="a"!_au' + 'th="dXNlcjpw   "YXNzMTIz', 'YXNzMTIz'),
      ('creden' + 'tials="a"!creden' + 'tials="   1234567890   "abcdef', 'abcdef'),
      ('"au' + 'th":"a"x,"au' + 'th":"abcd "efgh1,z', 'efgh1'),
      ('"_au' + 'th=\\"a\\"!_au' + 'th=\\"dXNlcjpw   \\"YXNzMTIz"', 'YXNzMTIz'),
      # #3e: unclosed-quote ws_p bypass misses quote-prefixed [REDACTED].
      ("creden" + "tials=\\'a creden" + 'tials=\\"\'\'[REDACTED] y', ' y'),
      # #4: quoted JSON Authorization whitespace smuggling.
      ('{"Auth' + 'orization": [REDACTED] ' + live_tok + '}', live_tok),
      ('{"Auth' + 'orization": [REDACTED] Basic ' + b64_20 + '}', b64_20),
      ('{"Auth' + 'orization": null ' + live_tok + '}', live_tok),
      ('{"Auth' + 'orization": null Basic ' + b64_20 + '}', b64_20),
      ('{"Auth' + 'orization": "[REDACTED]" Basic ' + b64_20 + '}', b64_20),
      ('{"Auth' + 'orization": "" Basic ' + b64_20 + '}', b64_20),
      ('"{\\"Auth' + 'orization\\": \\"[REDACTED]\\" Basic ' + b64_20 + '}"', b64_20),
      ("'{\\'Auth" + "orization\\': \\'[REDACTED]\\' Basic " + b64_20 + "}'", b64_20),
      # #5: cookie [REDACTED] lookahead smuggling across plain, escaped-dq, escaped-sq JSON.
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED], sid=' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED] sid=' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED];sid=' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED]},sid=' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]"},[REDACTED],sid=' + live_tok, live_tok),
      ('{"cook' + 'ie": "[REDACTED]"},{[REDACTED]},sid=' + live_tok, live_tok),
      ('{"cook' + 'ie": "[REDACTED]", [REDACTED],' + live_tok + '}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\", [REDACTED], sid=' + live_tok + '}"}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\", [REDACTED] sid=' + live_tok + '}"}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\", [REDACTED];sid=' + live_tok + '}"}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\", [REDACTED]},sid=' + live_tok + '}"}', live_tok),
      ("msg='{\\'cook" + "ie\\': \\'[REDACTED]\\', [REDACTED], sid=" + live_tok + "}'", live_tok),
      ("msg='{\\'cook" + "ie\\': \\'[REDACTED]\\', [REDACTED] sid=" + live_tok + "}'", live_tok),
      ("msg='{\\'cook" + "ie\\': \\'[REDACTED]\\', [REDACTED];sid=" + live_tok + "}'", live_tok),
      ("msg='{\\'cook" + "ie\\': \\'[REDACTED]\\', [REDACTED]},sid=" + live_tok + "}'", live_tok),
      # #6: outer-quote check before _scan_quoted_value (POSIX concatenation).
      ('echo "pa' + 'ssword=""a ' + live_tok + '"', live_tok),
      ("echo 'pa" + "ssword=''a " + live_tok + "'", live_tok),
      ('echo "creden' + 'tials="a" ' + cred_tok + '"', cred_tok),
      ("echo 'creden" + "tials='a' " + cred_tok + "'", cred_tok),
      ('echo "_au' + 'th="x" ' + b64_admin + '"', b64_admin),
      ('"creden' + 'tials="[REDACTED]" ' + cred_tok + '"', cred_tok),
      ('"pa' + 'ssword="[REDACTED]" ' + live_tok + '"', live_tok),
      ('"Auth' + 'orization="[REDACTED]" ' + live_tok + '"', live_tok),
      ('note: "unclosed; creden' + 'tials="[REDACTED]"" ' + cred_tok + '"', cred_tok),
      ('note: "unclosed; Bear' + 'er "[REDACTED]"" ' + bearer_tok + '"', bearer_tok),
      ('x="pa' + 'ssword=""[REDACTED]" ' + live_tok + '"', live_tok),
      ('x="pa' + 'ssword=""a" ' + live_tok + '"', live_tok),
      ('x="creden' + 'tials=""[REDACTED]" ' + cred_tok + '"', cred_tok),
      ('x="creden' + 'tials=""a" ' + cred_tok + '"', cred_tok),
      ('x="Auth' + 'orization=""a" ' + live_tok + '"', live_tok),
      ('x="Bear' + 'er ""a" ' + bearer_tok + '"', bearer_tok),
      # #7a & #7b: _is_kv_auth_secret left-boundary & stacked-closer smuggling.
      ('{"au' + 'th": "mysecret[REDACTED]"}', 'mysecret'),
      ('creden' + 'tials="mySecret99[REDACTED]"', 'mySecret99'),
      ('_au' + 'th="shortSec99[REDACTED]"', 'shortSec99'),
      ('creden' + 'tials="foo[[REDACTED]]"', 'foo'),
      ('creden' + 'tials="foo [REDACTED]]]Secret99"', 'Secret99'),
      ('creden' + 'tials="foo [REDACTED])Secret99"', 'Secret99'),
      ('creden' + 'tials="foo [REDACTED]}Secret99"', 'Secret99'),
      ('creden' + 'tials="[[[REDACTED]]]Secret99"', 'Secret99'),
      # #9: bare -/_ trigger in _find_kv_auth_spans.
      ('_au' + 'th=foo-' + b64_pad2, b64_pad2),
      ('_au' + 'th=v1_' + b64_20, b64_20),
      ('_au' + 'th=-' + b64_pad2, b64_pad2),
      ('_au' + 'th=_' + b64_pad2, b64_pad2),
      ('au' + 'th=a-b"' + b64_20 + '"', b64_20),
      ('dockerconfig' + 'json=cfg-' + b64_20, b64_20),
      # #10: quoted HTTP auth scheme key=val follow-ups.
      ('Auth' + 'orization="Digest" username="admin", response="' + hex_sig + '"', hex_sig),
      ('Auth' + 'orization="OAuth" oauth_signature="' + live_tok + '"', live_tok),
      ('Auth' + 'orization="AWS4-HMAC-SHA256" Credential=' + aws_id + '/aws4_request, Signature=' + hex_sig, hex_sig),
      # #11a: outer-quote Bearer [REDACTED] follow-up & adjacent quoted tokens.
      ('x="Bear' + 'er "[REDACTED] ' + bearer_tok, bearer_tok),
      ("x='Bear" + "er '[REDACTED] " + bearer_tok, bearer_tok),
      ('"Bear' + 'er ""' + bearer_tok + '"', bearer_tok),
      ('"Bear' + 'er ""[REDACTED]" ' + bearer_tok, bearer_tok),
  )
  for sample, leak in leaks:
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: not idempotent: {red!r} (from {sample!r})"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: find_secret_matches flagged redacted {red!r} (from {sample!r})"

  # #1c: comma-quoted token before space still redacts the assignment itself (no longer skipped as clean).
  comma_sp = 'pa' + 'ssword=[REDACTED],"a", ' + live_tok
  assert run_redact(name, mod, comma_sp) == '[REDACTED], ' + live_tok, f"{name}: comma-quoted space case not redacted: {run_redact(name, mod, comma_sp)!r}"
  if run_matches(name, mod, comma_sp) is not None:
    assert run_matches(name, mod, comma_sp), f"{name}: find_secret_matches missed {comma_sp!r}"

  # #1b & #5: >=3-item compact JSON array pass-1 -> pass-2 idempotency & zero leak-gate hits.
  compact_arrays = (
      '[{"pa' + 'ssword":"",[REDACTED]},{[REDACTED]},{[REDACTED]},{"ok":1}]',
      '[{"pa' + 'ssword":"[REDACTED]"},{[REDACTED]},{[REDACTED]},{[REDACTED]},{"ok":1}]',
      '[{"Auth' + 'orization":"[REDACTED]"},{[REDACTED]},{[REDACTED]},{"ok":1}]',
      '[{"cook' + 'ie":"[REDACTED]"},{[REDACTED]},{[REDACTED]},{"ok":1}]',
      '{"log":"[{\\"cook' + 'ie\\":\\"[REDACTED]\\"},{[REDACTED]},{[REDACTED]},{\\"ok\\":1}]"}',
      '[{"pa' + 'ssword":"",[REDACTED]},{"ok":1}]',
  )
  for clean_arr in compact_arrays:
    r1 = run_redact(name, mod, clean_arr)
    assert r1 == clean_arr, f"{name}: compact array altered: {clean_arr!r} -> {r1!r}"
    assert run_redact(name, mod, r1) == r1, f"{name}: compact array pass-2 not idempotent: {r1!r}"
    hits = run_matches(name, mod, r1)
    if hits is not None:
      assert hits == [], f"{name}: compact array tripped leak gate {hits}: {r1!r}"

  # Clean/benign & idempotency preservation (#1c, #4, #5, #6, #7a/b, #9, #10, #12a).
  for clean in (
      '["pa' + 'ssword=[REDACTED]","next"]',
      '["pa' + 'ssword=[REDACTED]","next","third"]',
      '{"Auth' + 'orization": [REDACTED] , "ok": true}',
      '{"Auth' + 'orization": [REDACTED] }',
      '{"Auth' + 'orization": "[REDACTED]" , "ok": true}',
      '{"Auth' + 'orization": null , "ok": true}',
      "msg='{\"cook" + "ie\":\"[REDACTED]\",[REDACTED]}'",
      '{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\"}\\nnext"}',
      "msg='{\\'cook" + "ie\\': \\'[REDACTED]\\'}\\nnext'",
      '{"a": "pa' + 'ssword=", "b": "ok"}',
      '{"a": "creden' + 'tials=", "b": "ok"}',
      '{"a": "Auth' + 'orization=", "b": "ok"}',
      'au' + 'th="x","au' + 'th="-"a"b ok',
      '{"creden' + 'tials": "[[REDACTED]]\\nfoo"}',
      'creden' + 'tials="x"[REDACTED]',
      'creden' + 'tials="a"!x"[REDACTED]"',
      '_au' + 'th=not-required',
      '_au' + 'th=read_only',
      'Auth' + 'orization="[REDACTED]" Accept=application/json',
      "msg='pa" + "ssword=[REDACTED]\\nnext'",
      "msg='tok" + "en=[REDACTED]\\r\\nnext'",
  ):
    red = run_redact(name, mod, clean)
    assert red == clean, f"{name}: clean/benign altered: {clean!r} -> {red!r}"
    hits = run_matches(name, mod, clean)
    if hits is not None:
      assert hits == [], f"{name}: clean/benign flagged {hits}: {clean!r}"

  # #2a, #2b, #2c, #1a, #5, #11b: O(N) linear-time scaling probes.
  linear_probes = (
      ("r5_2a_edq_nested_auth_2000", 'au' + 'th="a"\\"' + ("au" + "th='a'x,") * 2000 + '\\", tail'),
      ("r5_2a_dq_bracket_auth_2000", 'au' + 'th=a"' + ("au" + "th=[,") * 2000 + ' " x'),
      ("r5_2a_dq_bracket_cred_2000", 'creden' + 'tials=a"' + ("creden" + "tials=[b") * 2000 + ' " tail'),
      ("r5_2a_edq_bracket_auth_2000", 'au' + 'th=a\\"' + ("au" + "th=[,") * 2000 + ' \\" x'),
      ("r5_2b_pingpong_edq_1000", ('au' + 'th=a\\"au' + 'th=b[c\\"') * 1000 + ' \\" '),
      ("r5_2b_pingpong_dq_1000", ('au' + 'th=a"au' + 'th=b[c"') * 1000 + ' " '),
      ("r5_2b_pingpong_sq_1000", ("au" + "th=a'au" + "th=b[c'") * 1000 + " ' "),
      ("r5_2b_pingpong_esq_1000", ("au" + "th=a\\'au" + "th=b[c\\'") * 1000 + " \\' "),
      ("r5_2c_ext_bare_cred_dq_4000", ("creden" + "tials=a:") * 4000 + 'x"y"'),
      ("r5_2c_ext_bare_auth_dot_4000", ("au" + "th=a.") * 4000 + '"'),
      ("r5_2c_ext_bare_cred_br_4000", ("creden" + "tials=a:") * 4000 + '[x]'),
      ("r5_2c_ext_bare_auth_dash_4000", ("au" + "th=a-") * 4000 + '"'),
      ("r5_3d_qstrip_json_auth_2000", ('"au' + 'th":"abcd "efgh,') * 2000),
      ("r5_1a_redacted_chain_3000", "pa" + "ssword=[REDACTED]" + ",[REDACTED]" * 3000 + "," + live_tok),
      ("r5_5_cookie_chain_3000", '{"cook' + 'ie":"[REDACTED]"}' + ",{[REDACTED]}" * 3000 + live_tok),
      ("r5_11b_bearer_chain_2000", "Bear" + "er " + ("[REDACTED].Bear" + "er ") * 2000 + bearer_tok),
      ("r5_3b_outer_alt_nested_2000", 'au' + 'th="x"' + (',"au' + 'th="-"a"b') * 2000 + ' ok'),
  )
  for label, adv in linear_probes:
    t0 = time.monotonic()
    _ = run_redact(name, mod, adv)
    dt = time.monotonic() - t0
    assert dt < 0.5, f"{name}: nonlinear slowdown on {label}: {dt:.3f}s"
`
	out, errs, code := runPyAudit(t, nil, "", "-c", py, fyrAuditDir(t), projectAuditDir(t), wfLibPath)
	if code != 0 {
		t.Fatalf("Round 5 redaction regression check failed: rc=%d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}
