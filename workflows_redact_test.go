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
import importlib.util, sys, time
spec = importlib.util.spec_from_file_location("fyr_wf_redact", sys.argv[1])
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

# Finding #4: cookie idempotency on JSON/quoted [REDACTED], empty, and null; live cookies still redact.
for idem in (
    '{"cook' + 'ie": "[REDACTED]"}',
    '{"set-cook' + 'ie": "[REDACTED]", "ok": true}',
    '{"cook' + 'ie": ""}',
    '{"cook' + 'ie": null}',
    'document.cook' + 'ie = "[REDACTED]";',
):
    assert mod.redact_text(idem) == idem, f"cookie not idempotent: {idem!r} -> {mod.redact_text(idem)!r}"

for sample, leak in (
    ('{"cook' + 'ie": "sid=SyntheticCookieVal99"}', "SyntheticCookieVal99"),
    ('Set-Cook' + 'ie: sid=SyntheticSetCookie99; HttpOnly', "SyntheticSetCookie99"),
    ('document.cook' + 'ie = "sid=SyntheticDocCookie99";', "SyntheticDocCookie99"),
):
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"cookie leaked {leak!r} in {out!r}"

# Finding #2 (sibling): linear-time CLI-flag scanner (no quadratic ReDoS) + live CLI redaction.
for label, adv in (
    ("ldap_repeat", "ldapsearch " * 4000),
    ("mysql_repeat", "mysql " * 4000),
    ("lftp_repeat", "lftp " * 4000),
):
    t0 = time.monotonic()
    assert mod.redact_text(adv) == adv, f"benign CLI repeat altered: {label}"
    dt = time.monotonic() - t0
    assert dt < 0.5, f"CLI flag scanner too slow on {label}: {dt:.3f}s"

for sample, leak in (
    ("my" + "sql -h db.internal -u root -p SyntheticMysqlPass99", "SyntheticMysqlPass99"),
    ("ld" + "apsearch -x -D cn=admin -w SyntheticLdapPass99", "SyntheticLdapPass99"),
    ("lf" + "tp -u alice,SyntheticLftpPass99 ftp.example.invalid", "SyntheticLftpPass99"),
):
    out = mod.redact_text(sample)
    assert leak not in out and "[REDACTED]" in out, f"CLI secret leaked {leak!r} in {out!r}"
    assert mod.redact_text(out) == out, f"CLI redaction not idempotent: {out!r}"
`
	if out, err := exec.Command(pyBin, "-B", "-c", pyCheck, filepath.Join("workflows", "fyr_wf_redact.py")).CombinedOutput(); err != nil {
		t.Fatalf("fyr_wf_redact Phase 4 hardening check failed: %v\n%s", err, out)
	}
}
