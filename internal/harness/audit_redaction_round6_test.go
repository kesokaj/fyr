package harness

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAuditRedactionRound6FindingsRegression pins all Round 6 release-gate
// redaction findings (#1-#8, #10-#12) across all 5 mirrored Python redactors,
// including },[REDACTED] pass-2 idempotency, iterative cookie-span scanning,
// and O(N) linear-time scaling for all three Round 6 DoS vectors (#2a/#2b/#2c).
func TestAuditRedactionRound6FindingsRegression(t *testing.T) {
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

b64_20 = "dXNlcjpwYXNz" + "MTIzNDU2"
cred_tok = "SyntheticCred" + "Secret123456"
live_tok = "LiveSecret" + "Token99"
live_99 = "LiveSec" + "ret99"
bearer_tok = "SECRET_TOKEN_" + "123456"

for name, mod in mods:
  # Must-redact regressions across Round 6 findings #1, #3, #4, #5, #6, #7, #8, #10.
  leaks = (
      # #1a: cleanly closed & unclosed outer-quote alternatives.
      ('echo "pa' + 'ssword="ab ' + live_99 + '" ok"', live_99),
      ('x="pa' + 'ssword="[REDACTED] ' + live_99 + '" ok"', live_99),
      ('note: "unclosed; tok' + 'en="ab ' + live_99 + '" ok', live_99),
      ('note: "unclosed; tok' + 'en="ab ' + live_99, live_99),
      ('note: "unclosed; Auth' + 'orization="null ' + live_99 + '" ok', live_99),
      ('echo "Bear' + 'er "a ' + bearer_tok + '" ok"', bearer_tok),
      ('note: "unclosed; creden' + 'tials="short ' + cred_tok, cred_tok),
      # #1b: alt_end == bare_end bare fallbacks.
      ('msg="x; pa' + 'ssword=""a"', '""a'),
      ('msg="x; tok' + 'en=""abc"', '""abc'),
      ('msg="x; Auth' + 'orization=""null"', '""null'),
      # #3a: direct [REDACTED] at q_end without '>'.
      ('creden' + 'tials="a"!creden' + 'tials="="[REDACTED],shortSec99', 'shortSec99'),
      ('au' + 'th="a"@au' + 'th="foo"[REDACTED],MyPass99', 'MyPass99'),
      ('au' + 'th="a"@au' + 'th="foo"\\"[REDACTED],MyPass99', 'MyPass99'),
      # #3b: vertical tab / form-feed before [REDACTED] in _starts_red_after_quotes.
      ('creden' + 'tials=\\"a creden' + 'tials=\\"\x0b[REDACTED] y', ' y'),
      ('creden' + 'tials=\\"a creden' + 'tials=\\"\x0c[REDACTED] y', ' y'),
      # #3c: _kv_safe_end off-by-one on \\n and multi-delimiter rewind.
      ('"au' + 'th":"a"@"au' + 'th":"x"\\nabcdefgh', 'abcdefgh'),
      ('"au' + 'th":"a"@"au' + 'th":"x"@@abcdefgh', 'abcdefgh'),
      ('"au' + 'th":"a"@"au' + 'th":"x"\\r\\nabcdefgh', 'abcdefgh'),
      # #5a: escaped \\t and unclosed-object \\n/\\r after cookie values.
      ('msg="\\"cook' + 'ie\\": \\"[REDACTED]\\"\\tsid=' + live_99 + '"', live_99),
      ('msg="\\"cook' + 'ie\\": [REDACTED]\\tsid=' + live_99 + '"', live_99),
      ("msg='\\'cook" + "ie\\': \\'[REDACTED]\\'\\tsid=" + live_99 + "'", live_99),
      ('msg="\\"cook' + 'ie\\": \\"[REDACTED]\\"\\nsid=' + live_99 + '"', live_99),
      ("msg='\\'cook" + "ie\\': \\'[REDACTED]\\'\\rsid=" + live_99 + "'", live_99),
      # #5b: unvalidated outer-quote delimiters & empty containers after cookie values.
      ('{"cook' + 'ie": "[REDACTED]"}",sid=' + live_99, live_99),
      ('{"cook' + 'ie": "[REDACTED]"},{}sid=' + live_99, live_99),
      ('{"cook' + 'ie": "[REDACTED]"},[]sid=' + live_99, live_99),
      ('{"cook' + 'ie": "[REDACTED]"},[{}]sid=' + live_99, live_99),
      ('msg="{\\"cook' + 'ie\\": \\"[REDACTED]\\"}",sid=' + live_99, live_99),
      # #6a: quoted-key JSON Authorization compound truncation.
      ('{"Auth' + 'orization": "[REDACTED]"x Basic ' + b64_20 + '}', b64_20),
      ('{"Auth' + 'orization": "[REDACTED]"Basic ' + b64_20 + '}', b64_20),
      # #6b: ,[REDACTED] followed by space + secret in JSON Authorization.
      ('{"Auth' + 'orization": [REDACTED],[REDACTED] ' + live_99 + '}', live_99),
      ('{"Auth' + 'orization": null,[REDACTED] ' + live_99 + '}', live_99),
      # #6c: glued Authorization= scheme tokens & quoted-key = follow-up.
      ('Auth' + 'orization="Basic"x ' + b64_20, b64_20),
      ('Auth' + 'orization=[REDACTED]Basic ' + b64_20, b64_20),
      ('"Auth' + 'orization"="[REDACTED]" Basic ' + b64_20, b64_20),
      # #7: unanchored & short-circuiting allow_arr_elem.
      ('["pa' + 'ssword=[REDACTED]","a","b"],' + live_tok, live_tok),
      ('["pa' + 'ssword=[REDACTED]","a","b"]' + live_tok, live_tok),
      ('["pa' + 'ssword=[REDACTED]","a","' + live_tok, live_tok),
      ('["pa' + 'ssword=[REDACTED]","a",{' + live_tok + '}]', live_tok),
      ('msg="pa' + 'ssword=[REDACTED]","a","' + live_tok + '"', live_tok),
      ('echo "pa' + 'ssword=","a","' + live_tok + '"', live_tok),
      # #8: escaped \\t inside outer quotes in _scan_compound_end (and kv bare \\t).
      ('msg="pa' + 'ssword=\\"[REDACTED]\\"\\t' + live_99 + '"', live_99),
      ('msg="Auth' + 'orization=\\"[REDACTED]\\"\\tBasic ' + b64_20 + '"', b64_20),
      ('msg="pa' + 'ssword=[REDACTED]\\t' + live_99 + '"', live_99),
      ('{"stdout": "creden' + 'tials=short\\t' + cred_tok + '"}', cred_tok),
      # #10: quoted-next-key escape parsing in _is_clean_close_end.
      ('msg="pa' + 'ssword=[REDACTED],\\"LiveSec999\\\\":1', 'LiveSec999'),
      ('pa' + 'ssword=[REDACTED],"LiveSec999\\":1', 'LiveSec999'),
  )
  for sample, leak in leaks:
    red = run_redact(name, mod, sample)
    assert leak not in red and "[REDACTED]" in red, f"{name}: leaked {leak!r} in {red!r} (from {sample!r})"
    assert run_redact(name, mod, red) == red, f"{name}: not idempotent: {red!r} (from {sample!r})"
    hits = run_matches(name, mod, sample)
    if hits is not None:
      assert hits, f"{name}: find_secret_matches missed {sample!r}"
      assert run_matches(name, mod, red) == [], f"{name}: find_secret_matches flagged redacted {red!r} (from {sample!r})"

  # #7: comma-space after unanchored array-like list still redacts the assignment (never skipped as clean).
  comma_sp = 'msg="pa' + 'ssword=[REDACTED]","a", "' + live_tok + '"'
  assert run_redact(name, mod, comma_sp) != comma_sp, f"{name}: comma-space array-like list not redacted: {comma_sp!r}"
  if run_matches(name, mod, comma_sp) is not None:
    assert run_matches(name, mod, comma_sp), f"{name}: find_secret_matches missed {comma_sp!r}"

  # #4, #5c, #10, #11: },[REDACTED] pass-2 idempotency and escaped-newline clean logs.
  for clean in (
      '[{"pa' + 'ssword":"[REDACTED]"},[REDACTED]]',
      '{"pa' + 'ssword":""},[REDACTED]',
      '[{"pa' + 'ssword":""},[REDACTED],{"ok":1}]',
      '{"Auth' + 'orization":"[REDACTED]"},[REDACTED]',
      '[{"cook' + 'ie":"[REDACTED]"},[REDACTED],{"ok":1}]',
      "msg='{\"cook" + "ie\":\"[REDACTED]\"},[REDACTED]'",
      'msg="{\\"pa' + 'ssword\\":\\"[REDACTED]\\"}\\nnext"',
      'msg="{\\"pa' + 'ssword\\":\\"[REDACTED]\\"}\\tnext"',
      'msg="{\\"pa' + 'ssword\\":\\"[REDACTED]\\",\\"k\\\\\\\\\\":\\"v\\"}"',
      '["pa' + 'ssword=[REDACTED]","a","b"]',
      '["pa' + 'ssword=[REDACTED]","a", "b"]',
      '{"log": "{\\"cook' + 'ie\\": \\"[REDACTED]\\"}", "ok": 1}',
  ):
    red = run_redact(name, mod, clean)
    assert red == clean, f"{name}: clean/idempotent altered: {clean!r} -> {red!r}"
    assert run_redact(name, mod, red) == red, f"{name}: pass-2 not idempotent: {red!r}"
    hits = run_matches(name, mod, clean)
    if hits is not None:
      assert hits == [], f"{name}: clean/idempotent flagged {hits}: {clean!r}"

  # #6c: glued Authorization= redacts glued value while preserving benign following kv/flag args.
  assert run_redact(name, mod, 'Auth' + 'orization="Basic"x Accept=application/json') == '[REDACTED] Accept=application/json'
  assert run_redact(name, mod, 'Auth' + 'orization="Basic"x -H "Accept: text/plain"') == '[REDACTED] -H "Accept: text/plain"'

  # #12: _is_field_sep wrapper folded away.
  assert not hasattr(mod, "_is_field_sep"), f"{name}: _is_field_sep wrapper should be removed"

  # #2a, #2b, #2c, #7: O(N) linear-time scaling tests for all 3 Round 6 DoS vectors + array chain.
  linear_probes = (
      ("r6_2a_hole_start_edq_2000", ("au" + "th='a'\\\"") * 2000 + " "),
      ("r6_2a_hole_start_esq_2000", ('au' + 'th="a"\\\'x\\\'') * 2000),
      ("r6_2b_boundary_4commas_2000", ('"au' + 'th":"abcd "efgh,,,,') * 2000),
      ("r6_2c_auth_eq_followup_2000", ('Auth' + 'orization="[REDACTED]" bar ') * 2000),
      ("r6_7_arr_elem_chain_2000", "[" + ",".join(['"pa' + 'ssword=[REDACTED]"'] * 2000) + "]"),
  )
  for label, adv in linear_probes:
    t0 = time.monotonic()
    _ = run_redact(name, mod, adv)
    dt = time.monotonic() - t0
    assert dt < 0.5, f"{name}: nonlinear slowdown on {label}: {dt:.3f}s"
`
	out, errs, code := runPyAudit(t, nil, "", "-c", py, fyrAuditDir(t), projectAuditDir(t), wfLibPath)
	if code != 0 {
		t.Fatalf("Round 6 redaction regression check failed: rc=%d\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}
