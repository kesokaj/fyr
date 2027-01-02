package fyr

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorkflowRedactPhase4Hardening(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found")
	}
	pyCheck := `
import importlib.util, os, sys, time
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", os.path.abspath(sys.argv[1]))
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

# Finding #3: separator-free secretkey and alphanumeric-prefixed pwd redact; bypass/compass/surpass stay benign.
for sample, leak in (
    ("sec" + "retkey=SyntheticSecretKey99", "SyntheticSecretKey99"),
    ("aws_sec" + "retkey=SyntheticAwsSecretKey99", "SyntheticAwsSecretKey99"),
    ('{"sec' + 'retkey": "SyntheticJsonSecretKey99"}', "SyntheticJsonSecretKey99"),
    ("dbp" + "wd=SyntheticDbPwd99", "SyntheticDbPwd99"),
    ("rootp" + "wd=SyntheticRootPwd99", "SyntheticRootPwd99"),
    ('{"dbp' + 'wd": "SyntheticJsonDbPwd99"}', "SyntheticJsonDbPwd99"),
):
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"leaked {leak!r} in {out!r}"

for benign in ("bypass=true", "compass=northstar", "surpass=targetvalue99"):
    assert mod.redact_text(benign) == benign, f"benign modified: {benign!r} -> {mod.redact_text(benign)!r}"

# Finding #6(a): digit suffixes and suffixed access/account/storage keys.
for sample, leak in (
    ("DB_PA" + "SS2=SyntheticPass2Val", "SyntheticPass2Val"),
    ("TOK" + "EN1=SyntheticTok1Val", "SyntheticTok1Val"),
    ("API_K" + "EY2=SyntheticApiKey2Val", "SyntheticApiKey2Val"),
    ("SEC" + "RET2=SyntheticSecret2Val", "SyntheticSecret2Val"),
    ("ACC" + "ESS_KEY_PROD=SyntheticAccessProd", "SyntheticAccessProd"),
    ("STO" + "RAGE_KEY_V2=SyntheticStorageV2", "SyntheticStorageV2"),
):
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"leaked {leak!r} in {out!r}"

# Finding #6(b): unquoted JSON secret values vs benign numeric token counts/literals.
for sample, leak in (
    ('{"db_pa' + 'ss": 123456}', "123456"),
    ('{"api_est_tok' + 'ens": 123456}', "123456"),
    ('{"tok' + 'en_count": 1234567890}', "1234567890"),
):
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"unquoted JSON leaked {leak!r} in {out!r}"

for benign in (
    '{"est_tok' + 'ens": 123456}',
    '{"always_on_est_tok' + 'ens": 123456}',
    '{"tok' + 'en_count": 42}',
    '{"db_pa' + 'ss": null}',
    '{"db_pa' + 'ss": true}',
):
    assert mod.redact_text(benign) == benign, f"benign JSON modified: {benign!r} -> {mod.redact_text(benign)!r}"

# Finding #6(c): \Z anchor on _SENSITIVE_KEY_RE and NUL/whitespace-padded dict keys.
assert mod._SENSITIVE_KEY_RE.match("pa" + "ssword\n") is None, "_SENSITIVE_KEY_RE matched trailing newline"
red_dict = mod.redact_value({
    "pa\x00ssword": "SyntheticNulDictVal",
    " pa" + "ssword ": "SyntheticPaddedDictVal",
    "sec" + "retkey": "SyntheticDictSecretKey",
    "dbp" + "wd": "SyntheticDictDbPwd",
    "est_tok" + "ens": 123456,
    "always_on_est_tok" + "ens": 234567,
})
for k, v in red_dict.items():
    if "tok" in k:
        assert isinstance(v, int), f"benign metric dict key modified: {k!r}={v!r}"
    else:
        assert v == "[REDACTED]", f"sensitive dict key not redacted: {k!r}={v!r}"

# Finding #4: cookie idempotency on JSON/HTTP/document.cookie and bypass regressions.
for idem in (
    '{"cook' + 'ie": "[REDACTED]"}',
    '{"set-cook' + 'ie": "[REDACTED]", "ok": true}',
    '{"cook' + 'ie": ""}',
    '{"cook' + 'ie": null}',
    'Cook' + 'ie: [REDACTED]',
    'Set-Cook' + 'ie: [REDACTED];',
    'document.cook' + 'ie = "[REDACTED]";',
    'document.cook' + 'ie = "";',
):
    assert mod.redact_text(idem) == idem, f"cookie not idempotent: {idem!r} -> {mod.redact_text(idem)!r}"

for sample, leak in (
    ('{"cook' + 'ie": "sid=SyntheticCookieVal99"}', "SyntheticCookieVal99"),
    ('Set-Cook' + 'ie: sid=SyntheticSetCookie99; HttpOnly', "SyntheticSetCookie99"),
    ('document.cook' + 'ie = "sid=SyntheticDocCookie99";', "SyntheticDocCookie99"),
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
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"cookie leaked {leak!r} in {out!r}"
assert mod.redact_text("document.cook" + "ie = \x60[REDACTED]\x60;") == "document.cook" + "ie = \x60[REDACTED]\x60;"
for label, adv in (
    ("cookie_json_spaces", '{"cook' + 'ie": ' + " " * 50000 + '"[REDACTED]"}'),
    ("cookie_http_spaces", 'Cook' + 'ie: ' + " " * 50000 + '[REDACTED]'),
    ("doc_cookie_spaces", 'document.cook' + 'ie = ' + " " * 50000 + '"[REDACTED]";'),
):
    t0 = time.monotonic()
    assert mod.redact_text(adv) == adv, f"cookie spaces altered {label}"
    dt = time.monotonic() - t0
    assert dt < 0.6, f"cookie regex ReDoS on {label}: {dt:.3f}s"

# Finding #2 (sibling): linear-time CLI-flag scanner (no quadratic ReDoS) + CR/VT/FF/U+2028,
# tool-specific flags, multi-flag lines, and quoted placeholder trailing boundaries.
for label, adv in (
    ("ldap_repeat", "ldapsearch " * 4000),
    ("mysql_repeat", "mysql " * 4000),
    ("lftp_repeat", "lftp " * 4000),
):
    t0 = time.monotonic()
    assert mod.redact_text(adv) == adv, f"benign CLI repeat altered: {label}"
    dt = time.monotonic() - t0
    assert dt < 0.5, f"CLI flag scanner too slow on {label}: {dt:.3f}s"

for sample, leaks in (
    ("my" + "sql -h db.internal -u root -p SyntheticMysqlPass99", ("SyntheticMysqlPass99",)),
    ("ld" + "apsearch -x -D cn=admin -w SyntheticLdapPass99", ("SyntheticLdapPass99",)),
    ("lf" + "tp -u alice,SyntheticLftpPass99 ftp.example.invalid", ("SyntheticLftpPass99",)),
    ("my" + "sql -u root\r-p SyntheticCrPass99", ("SyntheticCrPass99",)),
    ("ld" + "apsearch -x\x0b-w SyntheticVtPass99", ("SyntheticVtPass99",)),
    ("lf" + "tp\x0c-u alice,SyntheticFfPass99 ftp.example.invalid", ("SyntheticFfPass99",)),
    ("my" + "sql -u root\u2028-p SyntheticLsPass99", ("SyntheticLsPass99",)),
    ("redis-" + "cli -p 6379 -a SyntheticRedisPass99", ("SyntheticRedisPass99",)),
    ("my" + "sql -P 3306 -u root -p SyntheticMysqlPortPass99", ("SyntheticMysqlPortPass99",)),
    ("sql" + "cmd -S db -U sa -p -P SyntheticSqlcmdPass99", ("SyntheticSqlcmdPass99",)),
    ("lf" + "tp -u a,SyntheticLftp1 -u b,SyntheticLftp2 ftp.example.invalid", ("SyntheticLftp1", "SyntheticLftp2")),
    ("ld" + "apsearch -w SyntheticLdap1 -w SyntheticLdap2", ("SyntheticLdap1", "SyntheticLdap2")),
    ("my" + "sql -u root -p [REDACTED] -p SyntheticSecondMysql99", ("SyntheticSecondMysql99",)),
    ("my" + 'sql -p "[REDACTED]"SyntheticTrail1', ("SyntheticTrail1",)),
    ("my" + 'sql -p "[REDACTED]""SyntheticTrail2"', ("SyntheticTrail2",)),
    ("my" + """sql -p "[REDACTED]"'SyntheticTrail3'""", ("SyntheticTrail3",)),
    ("my" + "sql -p '[REDACTED]'SyntheticTrail4", ("SyntheticTrail4",)),
    ("ld" + 'apsearch -w "[REDACTED]"SyntheticTrail5', ("SyntheticTrail5",)),
    ("lf" + 'tp -u alice,"[REDACTED]"SyntheticTrail6 host.invalid', ("SyntheticTrail6",)),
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
    out = mod.redact_text(sample)
    for leak in leaks:
        assert leak not in out and "[REDACTED]" in out, f"CLI secret leaked {leak!r} in {out!r}"
    assert mod.redact_text(out) == out, f"CLI redaction not idempotent: {out!r}"

for cli_idem in (
    "my" + 'sql -p "[REDACTED]"',
    '{"cmd": "' + "my" + "sql -p '[REDACTED]'\"}",
    "my" + "sql -p [REDACTED]",
):
    assert mod.redact_text(cli_idem) == cli_idem, f"CLI idempotency broken: {cli_idem!r}"

# Defect #4: linear-time ReDoS timing checks for -u/--user and Teams webhook regexes.
import time
for label, adv in (
    ("user_comma_20k", ",-ua" * 5000),
    ("user_semi_20k", ";-ua" * 5000),
    ("teams_https_20k", "https://" * 2500),
):
    t0 = time.monotonic()
    assert mod.redact_text(adv) == adv, f"altered benign {label}"
    dt = time.monotonic() - t0
    assert dt < 0.25, f"ReDoS slowdown on {label}: {dt:.3f}s"

# Defect #5: unquoted Authorization header with trailing credentials after [REDACTED].
for sample, leak in (
    ("Auth" + "orization: [REDACTED] tailCred99", "tailCred99"),
    ("Auth" + "orization: Bear" + "er [REDACTED] tailBearerCred99", "tailBearerCred99"),
    ("Auth" + "orization=Bear" + "er [REDACTED] tailEqCred99", "tailEqCred99"),
):
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"auth leaked {leak!r} in {out!r}"
assert mod.redact_text("Auth" + "orization: [REDACTED]") == "Auth" + "orization: [REDACTED]"

# Defect #6: quoted multi-word CLI passwords must redact all words.
for sample, leaks in (
    ("my" + 'sql -u root -p "multi word secret99"', ("multi", "word", "secret99")),
    ("ld" + "apsearch -x -w 'ldap multi word99'", ("ldap multi", "word99")),
    ("lf" + 'tp -u alice,"lftp multi word99" host.invalid', ("multi", "word99")),
    ("my" + 'sql -p "escaped \\"quote\\" secret99"', ("escaped", "quote", "secret99")),
):
    out = mod.redact_text(sample)
    for leak in leaks:
        assert leak not in out and "[REDACTED]" in out, f"CLI quoted leaked {leak!r} in {out!r}"
    assert mod.redact_text(out) == out, f"CLI quoted not idempotent: {out!r}"
`
	if out, err := exec.Command(pyBin, "-B", "-c", pyCheck, filepath.Join("workflows", "fyr_workflow_lib.py")).CombinedOutput(); err != nil {
		t.Fatalf("fyr_wf_redact Phase 4 hardening check failed: %v\n%s", err, out)
	}
}

func TestWorkflowRedactSplitUnboundFailClosed(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not in PATH")
	}
	const pyCheck = `
import importlib.util, os, sys
mod_path = os.path.abspath(sys.argv[1])
spec = importlib.util.spec_from_file_location("fyr_wf_redact_unbound", mod_path)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
for fn_name in ("redact_text", "_redact_key_blocks"):
    try:
        getattr(mod, fn_name)("secret")
    except RuntimeError as exc:
        assert "_bind_deps" in str(exc), f"unexpected error: {exc!r}"
    else:
        raise AssertionError(f"{fn_name} did not fail closed before _bind_deps()")
`
	if out, err := exec.Command(pyBin, "-B", "-c", pyCheck, filepath.Join("workflows", "fyr_wf_redact.py")).CombinedOutput(); err != nil {
		t.Fatalf("fyr_wf_redact unbound fail-closed check failed: %v\n%s", err, out)
	}
}
