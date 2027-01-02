package harness

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAuditRedactionRound3FindingsRegression pins all Round 3 release-gate
// redaction findings (#1-#8, #11-#13) across all 5 mirrored Python redactors:
//   - skills/fyr-audit/scripts/audit_guard.py
//   - skills/project-audit/scripts/{preflight_scan,save_evidence,validate_audit}.py
//   - workflows/fyr_wf_redact.py (loaded via workflows/fyr_workflow_lib.py)
func TestAuditRedactionRound3FindingsRegression(t *testing.T) {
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
b64_short = "dXNlcjpw" + "YXNz"
cred_tok = "SyntheticCred" + "Secret123456"
live_tok = "LiveSecret" + "Token99"

for name, mod in mods:
  # Finding #1: unclosed non-space/tab whitespace must never raise IndexError.
  for ws_case in (
      "creden" + 'tials="\x0c',
      "au" + 'th="\x0b',
      "creden" + 'tials="\u00a0',
      "au" + "th='\x0c   ",
  ):
    assert run_redact(name, mod, ws_case) == ws_case, f"{name}: altered whitespace-only {ws_case!r}"
    hits = run_matches(name, mod, ws_case)
    if hits is not None:
      assert hits == [], f"{name}: false hit on whitespace-only {ws_case!r}: {hits}"

  # Findings #1-#8, #11-#12: must-redact cases (leaks + idempotency + validate leak gate).
  leaks = (
      # #1: leading whitespace & compound-tail whitespace in kv-auth.
      ('"au' + 'th": " ' + b64_tok + '"', b64_tok),
      ('_au' + 'th=" ' + b64_tok + '"', b64_tok),
      ('creden' + 'tials=" ' + b64_tok + '"', b64_tok),
      ('creden' + 'tials=" [REDACTED] ' + live_tok + '"', live_tok),
      ('creden' + 'tials=" [REDACTED] ' + live_tok, live_tok),
      ('creden' + 'tials=" [REDACTED]"' + live_tok, live_tok),
      ('creden' + 'tials="' + b64_tok + ' extra"', b64_tok),
      ('_au' + 'th="foo ' + b64_tok, b64_tok),
      # #2: rejected kv-auth cursor advance, enclosing-quote unclosed, compound short-quote & '>' suffix, escaped unclosed.
      ('https://api.example.invalid/v1?au' + 'th=basic&creden' + 'tials=' + cred_tok, cred_tok),
      ('au' + 'th=disabled;creden' + 'tials=' + cred_tok, cred_tok),
      ('au' + 'th=required,creden' + 'tials=' + cred_tok, cred_tok),
      ('au' + 'th=oauth2&_au' + 'th=' + b64_tok, b64_tok),
      ('au' + 'th=foo:creden' + 'tials=' + cred_tok, cred_tok),
      ('au' + 'th: "failed to parse .dockerconfig' + 'json: ' + b64_tok + '"', b64_tok),
      ('creden' + 'tials="see creden' + 'tials=' + cred_tok + '"', cred_tok),
      ('au' + 'th="foo _au' + 'th=' + b64_tok, b64_tok),
      ('{"msg": "note: au' + "th='unclosed\", \"creden" + 'tials": "' + cred_tok + '"}', cred_tok),
      ('msg = "check au' + 'th=" ; creden' + 'tials=' + cred_tok, cred_tok),
      ('{"k": "creden' + "tials='" + b64_tok + '", "next": "v"}', b64_tok),
      ('{"k": "_au' + "th='" + b64_tok + '", "next": "v"}', b64_tok),
      ('{"k": "creden' + "tials='" + b64_tok + ' ", "next": "v"}', b64_tok),
      ('creden' + 'tials="x"' + cred_tok, cred_tok),
      ('_au' + 'th="a"' + b64_tok, b64_tok),
      ('"au' + 'th": "a"' + b64_short, b64_short),
      ('dockerconfig' + 'json="x"' + b64_tok, b64_tok),
      ('creden' + 'tials="">' + cred_tok, cred_tok),
      ('_au' + 'th="">' + b64_tok, b64_tok),
      ('"au' + 'th": "a\\" ' + b64_short, b64_short),
      ('creden' + 'tials="a\\" ' + cred_tok, cred_tok),
      ('creden' + 'tials="a ' + cred_tok, cred_tok),
      # #3: _is_field_sep ,,/;;/,] smuggling, numeric-sep gating, CLI split_kv=False, _USER_CRED_VAL_RE, cookie JSON.
      ('pa' + 'ssword=[REDACTED],,' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED];;' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],)' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],]' + live_tok, live_tok),
      ('pa' + 'ssword=[REDACTED],}' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]",,' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]";;' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]",]' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]"]' + live_tok, live_tok),
      ('sto' + 'rage_key=[REDACTED],,' + live_tok, live_tok),
      ('sto' + 'rage_key=[REDACTED];]' + live_tok, live_tok),
      ('tok' + 'en=true,,' + live_tok, live_tok),
      ('pa' + 'ssword=null,,' + live_tok, live_tok),
      ('pa' + 'ssword=true;]' + live_tok, live_tok),
      ('pa' + 'ssword=123,,' + live_tok, live_tok),
      ('pa' + 'ssword=123,x=' + live_tok, live_tok),
      ('api_' + 'key=123,,' + live_tok, live_tok),
      ('est_tok' + 'ens=123,]' + live_tok, live_tok),
      ('Auth' + 'orization=[REDACTED],,' + live_tok, live_tok),
      ('_au' + 'th=[REDACTED],,' + live_tok, live_tok),
      ('creden' + 'tials=[REDACTED],,' + live_tok, live_tok),
      ('{"cook' + 'ie": [REDACTED],,' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]",, ' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": [REDACTED],]' + live_tok + '}', live_tok),
      ('my' + 'sql -p [REDACTED],,' + live_tok, live_tok),
      ('ssh' + 'pass -p [REDACTED],,' + live_tok, live_tok),
      ('keytool -sto' + 'repass [REDACTED],,' + live_tok, live_tok),
      ('redis-' + 'cli -a [REDACTED],,' + live_tok, live_tok),
      ('lf' + 'tp -u alice,[REDACTED],,' + live_tok + ' host.invalid', live_tok),
      ('curl -b [REDACTED];sid=' + live_tok, live_tok),
      ('curl --cook' + 'ie=[REDACTED];sid=' + live_tok, live_tok),
      ('curl --cook' + 'ie=123;sid=' + live_tok, live_tok),
      ('curl -b true;sid=' + live_tok, live_tok),
      ('curl -b 1,sid=' + live_tok, live_tok),
      ('curl -b null,sid=' + live_tok, live_tok),
      ('curl -b [REDACTED],sid=' + live_tok, live_tok),
      ('curl -b [REDACTED],,sid=' + live_tok, live_tok),
      ('my' + 'sql -p [REDACTED];a=' + live_tok, live_tok),
      ('my' + 'sql -p [REDACTED],a=' + live_tok, live_tok),
      ('keytool -sto' + 'repass [REDACTED];a=' + live_tok, live_tok),
      ('curl -u "":' + live_tok, live_tok),
      ("curl -u '':" + live_tok, live_tok),
      ('curl -u "":"' + live_tok + '"', live_tok),
      ('curl -u ""alice:' + live_tok, live_tok),
      ("curl -u ''alice:" + live_tok, live_tok),
      ('curl -u "[REDACTED]:' + live_tok + '"', live_tok),
      ('curl -u [REDACTED]:' + live_tok, live_tok),
      ('curl -u "my note -u admin:' + live_tok + '"', live_tok),
      ('curl -u "unclosed -u admin:' + live_tok, live_tok),
      # #4: escaped quotes outside quotes must not desync quote state.
      ('{\\"k\\":\\"v\\"} pa' + "ssword=''\" " + live_tok + '"', live_tok),
      ('{\\"k\\":\\"v\\"} pa' + 'ssword="unclosed ' + live_tok, live_tok),
      ('{\\"k\\":\\"v\\"} pa' + 'ssword=[REDACTED]" ' + live_tok + '"', live_tok),
      ('{\\"k\\":\\"v\\"} Auth' + 'orization: Bear' + 'er [REDACTED]" ' + live_tok + '"', live_tok),
      ("echo \\' pa" + 'ssword=""\' ' + live_tok + "'", live_tok),
      # #6: standalone Bearer linear scanner.
      ('Bear' + 'er "' + live_tok + '"', live_tok),
      ("Bear" + "er '" + live_tok + "'", live_tok),
      ('Bear' + 'er [REDACTED],' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED];' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED]]' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED])' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED]}' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED].' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED]\x60' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED] "[REDACTED]"' + live_tok, live_tok),
      ("Bear" + "er [REDACTED] '[REDACTED]'" + live_tok, live_tok),
      ('Bear' + 'er [REDACTED] ""' + live_tok, live_tok),
      ('Bear' + 'er ""' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED] "a\\" ' + live_tok + '"', live_tok),
      ('Bear' + 'er [REDACTED] "a\\" ' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED]a"' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED]"\' ' + live_tok + "'", live_tok),
      ('Bear' + "er [REDACTED]'\" " + live_tok + '"', live_tok),
      # #7: mismatched key quotes without spaces in key.
      ('msg="tok' + "en': " + live_tok + '"', live_tok),
      ('{"k": "pa' + "ssword'=" + live_tok + '"}', live_tok),
      ("'sec" + 'ret"=' + live_tok + "'", live_tok),
      ('"pa' + "ssword'=" + live_tok, live_tok),
      ("'pa" + 'ssword"=' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]"],' + live_tok, live_tok),
      ('pa' + 'ssword="[REDACTED]"},{' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]"},{' + live_tok + '}', live_tok),
      ('{"cook' + 'ie": "[REDACTED]"},,{"a":1}', '{"a":1}'),
      # #8: _find_auth_spans closing-delimiter lookahead & unquoted HTTP Authorization: quoted prefix.
      ('note: "open; Auth' + 'orization=[REDACTED] "' + live_tok + '"', live_tok),
      ('note="open; Auth' + 'orization=[REDACTED] "' + live_tok + '"', live_tok),
      ('Auth' + 'orization: "[REDACTED]" ' + live_tok, live_tok),
      ('Auth' + 'orization: "Bear' + 'er [REDACTED]" ' + live_tok, live_tok),
      ('Auth' + 'orization: "" ' + live_tok, live_tok),
      ('Auth' + 'orization: "Bear' + 'er" ' + live_tok, live_tok),
      ("Auth" + "orization: 'Bear" + "er' " + live_tok, live_tok),
      # #11: excess closing parens/brackets/braces on short pass still redact.
      ('(pa' + 'ss=abc))', 'abc))'),
      ('msg="(" pa' + 'ss=abc)', 'abc)'),
      # #12: unclosed alnum+space quote, JSON-escaped quoted values, quoted lftp, repeated CLI flags.
      ('pa' + "ssword=ab' " + live_tok, live_tok),
      ('pa' + 'ssword=ab" ' + live_tok, live_tok),
      ('{"msg": "pa' + 'ssword=\\"[REDACTED] ' + live_tok + '\\""}', live_tok),
      ('{"msg": "pa' + 'ssword=\\"a ' + live_tok + '\\""}', live_tok),
      ('{"msg": "tok' + 'en=\\"ab ' + live_tok + '\\""}', live_tok),
      ('{"cmd": "my' + 'sql -p \\"my secret ' + live_tok + '\\""}', live_tok),
      ('{"cmd": "curl -u \\"alice:my secret ' + live_tok + '\\""}', live_tok),
      ('{"cmd": "openssl enc -pa' + 'ss \\"pa' + 'ss:my secret ' + live_tok + '\\""}', live_tok),
      ('lf' + 'tp -u "user,my secret ' + live_tok + '" host.invalid', live_tok),
      ('{"cmd": "lf' + 'tp -u \\"user,my secret ' + live_tok + '\\" host.invalid"}', live_tok),
      ('my' + 'sql -p -p ' + live_tok, live_tok),
      ('redis-' + 'cli -a -a ' + live_tok, live_tok),
      ('ld' + 'apsearch -w -w ' + live_tok, live_tok),
      ('keytool -sto' + 'repass -sto' + 'repass ' + live_tok, live_tok),
      ('curl -u -u alice:' + live_tok, live_tok),
      # #13: unquoted-key/quoted-value parity across all 5 Python scripts & Go (must redact).
      ('est_tok' + 'ens="123456"', '123456'),
      ('tok' + 'ens_in="245000"', '245000'),
      ('must-pa' + 'ss: "SyntheticQuotedMustPass99"', 'SyntheticQuotedMustPass99'),
      # R3-fix reviewer+security sweep: kv-auth smuggling, cookie nested/mismatched/escaped, doubly-escaped keys, bearer/auth follow-ups, --flag -", CLI -u shapes.
      ('creden' + 'tials="">"' + cred_tok + '"', cred_tok),
      ('creden' + 'tials="a">"' + cred_tok + '"', cred_tok),
      ('"au' + 'th": "">"' + b64_tok + '"', b64_tok),
      ('creden' + 'tials="a",' + cred_tok, cred_tok),
      ('creden' + 'tials="a";' + cred_tok, cred_tok),
      ('creden' + 'tials="a":' + cred_tok, cred_tok),
      ('_au' + 'th="a",' + b64_tok, b64_tok),
      ('creden' + 'tials=a"' + cred_tok + '"', cred_tok),
      ('_au' + 'th=a"' + b64_tok + '"', b64_tok),
      ('creden' + 'tials=a[' + cred_tok + ']', cred_tok),
      ('creden' + 'tials=\\"' + cred_tok + '\\"', cred_tok),
      ('_au' + 'th=\\"' + b64_tok + '\\"', b64_tok),
      ('{"cook' + 'ie": "[REDACTED]"},[{' + live_tok + '}]', live_tok),
      ('{"cook' + 'ie": "[REDACTED]"},[[' + live_tok + ']]', live_tok),
      ('{"cook' + 'ie": "[REDACTED]","' + live_tok + '\':1}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"sid=' + live_tok + '\\"}"}', live_tok),
      ('{"msg": "{\\"au' + 'th\\": \\"' + b64_short + '\\"}"}', b64_short),
      ('{"msg": "{\\"creden' + 'tials\\": \\"' + cred_tok + '\\"}"}', cred_tok),
      ('{"msg": "{\\"pa' + 'ssword\\":\\"' + live_tok + '\\"}"}', live_tok),
      ('{"msg": "{\\"Auth' + 'orization\\": \\"Bear' + 'er ' + live_tok + '\\"}"}', live_tok),
      ('Bear' + 'er "[REDACTED]" ' + live_tok, live_tok),
      ('Bear' + 'er "[REDACTED]" "' + live_tok + '"', live_tok),
      ('Bear' + 'er [REDACTED] "[REDACTED]" ' + live_tok, live_tok),
      ('Auth' + 'orization="[REDACTED]" ' + live_tok, live_tok),
      ('Auth' + 'orization="[REDACTED]" "' + live_tok + '"', live_tok),
      ('--tok' + 'en -" ' + live_tok + '"', live_tok),
      ('curl -u "a""b":' + live_tok, live_tok),
      ('curl -u "alice smith:' + live_tok + '"', live_tok),
      ('curl -u -alice:' + live_tok, live_tok),
      ('curl -u ' + ('a' * 70) + ':' + live_tok, live_tok),
      # R3-fix pass 2: _KV_SPLIT_RE/_KV_EQ_SEG_RE with bad_end, escaped cookie bare \", bearer/auth empty-quote & mid-quote follow-ups.
      ('https://host/p?creden' + 'tials="a"?creden' + 'tials="x"' + cred_tok + '?v=1', cred_tok),
      ('creden' + 'tials="a"?creden' + 'tials=x"' + cred_tok + '"?v=1', cred_tok),
      ('au' + 'th="foo!au' + 'th="' + b64_tok + '!x=1', b64_tok),
      ('{"a":"x","au' + 'th":"a"?au' + 'th="x"' + b64_short + '?v=1}', b64_short),
      ('_au' + 'th="a"' + b64_tok + 'x=1', b64_tok),
      ('au' + 'th="a"!_au' + 'th="dXNlcjpw"YXNzMTIzNDU=x=1', 'YXNzMTIzNDU='),
      ('creden' + 'tials="a"!' + cred_tok + '!', cred_tok),
      ('creden' + 'tials="a"|' + cred_tok, cred_tok),
      ('_au' + 'th="a".' + b64_tok, b64_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\"\\"sid=' + live_tok + '\\"}"}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"\\"\\"sid=' + live_tok + '\\"}"}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\"}""' + live_tok + '"}', live_tok),
      ('{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\"}\\"' + live_tok + '"}', live_tok),
      ('Bear' + 'er [REDACTED] a"' + live_tok + '"', live_tok),
      ('Bear' + 'er "[REDACTED]" a"' + live_tok + '"', live_tok),
      ('Bear' + 'er "" ' + live_tok, live_tok),
      ('Bear' + 'er [REDACTED] "" ' + live_tok, live_tok),
      ('Auth' + 'orization="" "' + live_tok + '"', live_tok),
      ('Auth' + 'orization="" ' + live_tok, live_tok),
  )
  for sample, leak in leaks:
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: not idempotent: {red!r} (from {sample!r})"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: find_secret_matches flagged redacted {red!r}"

  # Clean idempotency & benign preservation (Findings #6, #11, #12, #13).
  for clean in (
      # #6: clean Bearer in Markdown / prose.
      'Saw \x60Bear' + 'er [REDACTED]\x60 in log',
      'Redacted to Bear' + 'er [REDACTED].',
      'Bear' + 'er [REDACTED]!',
      'Bear' + 'er [REDACTED]?',
      '{"k": "Bear' + 'er [REDACTED]", "next": "v"}',
      '{"k": "Bear' + 'er \\"[REDACTED]\\"", "next": "v"}',
      # #11: balanced delimiters around short (< 4) pass values.
      '(pa' + 'ss=abc)',
      'fn(pa' + 'ss=abc)',
      '[pa' + 'ss=abc]',
      '{pa' + 'ss: abc}',
      '(pa' + 'ssword=abc)',
      # #12: JSON-escaped redacted values & lftp redacted.
      '{"msg": "pa' + 'ssword=\\"[REDACTED]\\""}',
      '{"msg": "pa' + 'ssword=\\"\\""}',
      '{"cmd": "curl -u \\"alice:[REDACTED]\\""}',
      '{"cmd": "my' + 'sql -p \\"[REDACTED]\\""}',
      '{"cmd": "openssl enc -pa' + 'ss \\"pa' + 'ss:[REDACTED]\\""}',
      '{"msg": "Auth' + 'orization: \\"Bear' + 'er [REDACTED]\\""}',
      'curl -u "[REDACTED]:[REDACTED]"',
      'curl -u [REDACTED]:[REDACTED]',
      'lf' + 'tp -u alice,[REDACTED] host.invalid',
      'lf' + 'tp -u "alice,[REDACTED]" host.invalid',
      'lf' + 'tp -u alice host.invalid',
      # #13: quoted-JSON-key/quoted-value benign parity across all 5 scripts.
      '{"est_tok' + 'ens": "123456"}',
      '{"must-pa' + 'ss": "verified"}',
      # Compact JSON array of objects with redacted values.
      '[{"pa' + 'ssword":"[REDACTED]"},{"ok":true}]',
      '{"cook' + 'ie": "[REDACTED]"}, {"a": 1}',
      '{"cook' + 'ie": "[REDACTED]"},{"a":1}',
      '{"cook' + 'ie": "[REDACTED]"},[{"a": 1}]',
      '{"cook' + 'ie": "[REDACTED]"},[]',
      '{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\""}',
      '{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\",\\"a\\":\\"1\\"}"}',
      '{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\"},[{\\"a\\":1}]"}',
      'Auth' + 'orization="" Accept=application/json',
      'Bear' + 'er ""',
      '{"msg": "{\\"pa' + 'ssword\\":\\"[REDACTED]\\""}',
      '{"msg": "{\\"pa' + 'ssword\\":\\"[REDACTED]\\",\\"a\\":1}"}',
      '{"msg": "{\\"au' + 'th\\": \\"[REDACTED]\\""}',
      '{"msg": "{\\"Auth' + 'orization\\": \\"Bear' + 'er [REDACTED]\\""}',
      'Saw Bear' + 'er "[REDACTED]" in log',
      'Auth' + 'orization="[REDACTED]" Accept=application/json',
      'creden' + 'tials: "/etc/gcp/application_default_credentials.json"',
  ):
    red = run_redact(name, mod, clean)
    assert red == clean, f"{name}: clean/benign altered: {clean!r} -> {red!r}"
    hits = run_matches(name, mod, clean)
    if hits is not None:
      assert hits == [], f"{name}: clean/benign flagged {hits}: {clean!r}"

  # Enclosing JSON preservation on unclosed single-quoted kv-auth (#2) & balanced paren excess (#11).
  assert run_redact(name, mod, '{"k": "creden' + "tials='" + b64_tok + '", "next": "v"}') == '{"k": "[REDACTED]", "next": "v"}'
  assert run_redact(name, mod, '(pa' + 'ss=abc))') == '([REDACTED])'

  # Finding #5 & #2/#3 linear-time O(N) regression probes.
  for label, adv in (
      ("prose_compound_22k", (",must-pa" + "ss:") * 2000),
      ("kv_auth_repeat_20k", ("au" + "th=a") * 3000),
      ("kv_cred_slash_20k", ("creden" + "tials=/a") * 2000),
      ("kv_cred_bang_20k", ("creden" + "tials=!a") * 2000),
      ("bearer_repeat_20k", ("Bear" + "er ") * 3000),
      ("cookie_brackets_50k", '{"cook' + 'ie": [REDACTED]' + "]" * 50000 + "X"),
      ("cli_u_semi_repeat_20k", ";-u=a" * 3000 + ":"),
      ("kv_quoted_auth_a_2000", ('au' + 'th="a"') * 2000),
      ("kv_quoted_cred_bang_2000", ('creden' + 'tials="a"!') * 2000),
      ("kv_escaped_cred_2000", 'creden' + 'tials="' + ('creden' + 'tials=\\"') * 2000),
      ("kv_mid_quote_cred_2000", ('creden' + 'tials=a"x"') * 2000),
      ("bearer_chained_redacted_2000", 'Bear' + 'er ' + '"[REDACTED]" ' * 2000),
      ("kv_eq_flood_5000", 'au' + 'th="' + "=" * 5000 + '"'),
  ):
    t0 = time.monotonic()
    _ = run_redact(name, mod, adv)
    dt = time.monotonic() - t0
    assert dt < 0.6, f"{name}: quadratic slowdown on {label}: {dt:.3f}s"

# validate_audit _COMPAT_ASSIGN_PATTERNS parity (R3-fix reviewer #4).
pval = mods[3][1]
for clean in (
    '[{"pa' + 'ssword":"[REDACTED]"},{"ok":true}]',
    '{"pa' + 'ssword": "[REDACTED]"}, {"ok": true}',
    '{"k": "Bear' + 'er [REDACTED]", "next": "v"}',
):
  assert not any(p.search(clean) for p in pval._COMPAT_ASSIGN_PATTERNS), f"_COMPAT_ASSIGN_PATTERNS false-positive: {clean!r}"
assert any(p.search('est_tok' + 'ens="123456"') for p in pval._COMPAT_ASSIGN_PATTERNS), "_COMPAT_ASSIGN_PATTERNS missed quoted est_tokens"
`
	out, errs, code := runPyAudit(t, nil, "", "-c", py, fyrAuditDir(t), projectAuditDir(t), wfLibPath)
	if code != 0 {
		t.Fatalf("Round 3 redaction regression check failed: rc=%d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}
