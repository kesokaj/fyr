#!/usr/bin/env python3
"""Zero-dependency mechanical validator for project-audit ledgers and findings.

Enforces:
- Malformed-JSON safety (returns structured errors, never tracebacks)
- repo_root & audited_sha parity across ledger, findings, and --root
- Strict anchor verification (file inside --root, real int line within file bounds,
  optional +-2 line snippet match)
- Strict verdict exclusivity:
  * confirmed: priority (P0/P1/P2/Skip), finite confidence 80..100, valid
    evidence_authority, required safe evidence_id for non-static-read authority,
    and full metadata (effort/blast_radius/concrete_fix for P0-P2; rationale for Skip)
  * needs_validation: priority and severity MUST be absent/null, unresolved_question required
  * rejected: disproved_reason required
  * resolved: resolved_sha required
- Mechanical read-only workspace fingerprint check against preflight-summary.json
- Secret/denylist redaction scan across <state_dir>
- Optional --digest output for low-token repeat runs
"""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import argparse
import bisect
import hashlib
import json
import math
import os
import re
import shutil
import stat
import subprocess
from pathlib import Path
from typing import Any

VALID_GRADES = {"A", "B", "C", "D", "F", "N/A"}
VALID_STATUSES = {"planned", "covered", "blocked", "deferred", "disabled"}
VALID_VERDICTS = {"confirmed", "needs_validation", "rejected", "resolved"}
VALID_PRIORITIES = {"P0", "P1", "P2", "Skip"}
VALID_EFFORTS = {"S", "M", "L"}
VALID_AUTHORITIES = {
    "static-read",
    "static-tool",
    "fixture-test",
    "live-runtime",
    "live-data",
}
VALID_VERIFIED_BY = {"hunter", "disprover"}
VALID_MODES = {"full", "diff", "workflow"}
SHA_RE = re.compile(r"^[0-9a-fA-F]{7,64}\Z")
SAFE_EVIDENCE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
GIT_SAFE_FLAGS = [
    "--no-optional-locks",
    "-c", "core.fsmonitor=false",
    "-c", "core.pager=cat",
    "-c", "diff.external=",
    "-c", "core.hooksPath=/dev/null",
    "-c", "log.showSignature=false",
    "-c", "status.submoduleSummary=false",
    "-c", "diff.ignoreSubmodules=all",
]
GIT_FILTER_KEY_RE = r"^filter\..*\.(clean|smudge|process)$"
MAX_REDACT_FILE_BYTES = 64 * 1024
MAX_REDACT_LINES = 200
MAX_REDACT_LINE_LEN = 512

_PEM_BEG, _PEM_END, _PEM_DASHES = "-----BEG" + "IN", "-----E" + "ND", "-----"
_PRIV_KEY_RE, _PRIV_KEY_LABEL = r"PRIV" + r"ATE ?KEY", "PRIV" + "ATE KEY"
KEY_BLOCK_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY_RE + r"(?: ?BLOCK)?-----", re.IGNORECASE)
KEY_BLOCK_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY_RE + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_ASSIGN_KEY = (
    r"(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63}[_-])?(?:pa" + r"ss|p" + r"wd)(?:[_-][A-Za-z0-9_-]{0,63}|[0-9][A-Za-z0-9_-]{0,63})?"
    + r"|(?!oldp" + r"wd\b)(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:pa" + r"ss(?:word|wd|phrase)|p" + r"wd|(?:api|sec" + r"ret)[_ -]?key|(?:acc" + r"ess|acc" + r"ount|sto" + r"rage)[_ -]?key(?![_ -]name\b)|tok" + r"en|sec" + r"ret)[A-Za-z0-9_-]{0,63}"
)
_ASSIGN_KEY_BARE = (
    r"(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63}[_-])?(?:pa" + r"ss|p" + r"wd)(?:[_-][A-Za-z0-9_-]{0,63}|[0-9][A-Za-z0-9_-]{0,63})?"
    + r"|(?!oldp" + r"wd\b)(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:pa" + r"ss(?:word|wd|phrase)|p" + r"wd|(?:api|sec" + r"ret)[_-]?key|(?:acc" + r"ess|acc" + r"ount|sto" + r"rage)[_-]?key(?![_-]name\b)|tok" + r"en|sec" + r"ret)[A-Za-z0-9_-]{0,63}"
)
SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:" + _ASSIGN_KEY + r"|(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:auth" + r"(?:orization)?|priv" + r"ate[_ -]?key|(?:set[_-]?)?cook" + r"ie|creden" + r"tials?|bear" + r"er)(?:[_ -][A-Za-z0-9_-]{1,63})?)\Z"
)
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_CRED_ASSIGN_RE = re.compile(r"(?i)" + _TOK_BOUNDARY + r"(?P<flag>--)?(?P<qopen>\\?[\"'])?(?P<key>" + _ASSIGN_KEY + r")(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=]|[ \t])[ \t]*")
_AUTH_ASSIGN_RE = re.compile(r"(?i)(?:(?P<qopen>\\?[\"'])(?P<qkey>(?:[A-Za-z0-9_.-]{0,63}[_.-])?auth" + r"orization)(?P=qopen)|" + _WORD_BOUNDARY + r"(?P<key>auth" + r"orization)(?P<qclose>\\?[\"'])?)[ \t]*(?P<sep>[:=])[ \t]*")
_COOKIE_ASSIGN_RE = re.compile(r"(?i)(?:(?P<qopen>\\?[\"'])(?P<qkey>(?:[A-Za-z0-9_.-]{0,63}[_.-])?(?:set[_-]?)?cook" + r"ie)(?P=qopen)|(?P<key>(?:set-)?cook" + r"ie)(?P<qclose>\\?[\"'])?)[ \t]*:[ \t]*")
_AUTH_SCHEMES = frozenset({"bear" + "er", "basic", "tok" + "en", "digest", "ntlm", "oauth", "aws4-hmac-sha256"})
_AUTH_SCHEME_RE = re.compile(r"^[A-Za-z0-9._\-]{1,64}\Z")
_KV_AUTH_RE = re.compile(r"(?i)(?P<qopen>\\?[\"'])?(?P<key>_?au" + r"th|\.?dockerconfig" + r"json|creden" + r"tials?)(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_KV_SPLIT_RE = re.compile(r"(?:\\[nrt]|[\s,;:\[\]{}()><&?!|@#$%^*~`])+")
_KV_EQ_SEG_RE = re.compile(r"[^=]+={0,2}")
_B64_SEG_SPLIT_RE = re.compile(r"[._\-\\]+")
_B64_AUTH8_RE = re.compile(r"^[A-Za-z0-9+/=]{8,}\Z")
_B64_AUTH16_RE = re.compile(r"^[A-Za-z0-9+/]{16,}={0,2}\Z")
_CRED_VAL16_RE = re.compile(r"^[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}\Z")
_WS_CHARS = frozenset(" \t\n\f\r")


_BEARER_RE = re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er[ \t]+")
_BEARER_TOK_RE = re.compile(r"^[A-Za-z0-9._\-~+/]{12,}=*\Z")
_USER_CRED_VAL_RE = re.compile(
    r'^(?:\\)?(?:'
    r'(?P<q>["\'])(?:\[REDACTED\]|[A-Za-z0-9_.\-][^\r\n:%"\']{0,255})?[:%]'
    r'|(?:[A-Za-z0-9_.\-][^\s:%"\'\[]{0,255})?(?:(?:"[^"\r\n:%]{0,64}"|\'[^\'\r\n:%]{0,64}\'|\[REDACTED\])[^\s:%"\'\[]{0,255}){0,8}["\']?[:%]'
    r')(?P<rest>.*)\Z'
)
_BUILTIN_PAT_SPECS: list[tuple[re.Pattern[str], tuple[str, ...], bool]] = [
    (re.compile(_TOK_BOUNDARY + r"AI" + r"za[0-9A-Za-z\-_]{30,50}\b"), ("AI" + "za",), False),
    (re.compile(_TOK_BOUNDARY + r"ya" + r"29\.[0-9A-Za-z\-_.]{10,}"), ("ya" + "29.",), False),
    (re.compile(_TOK_BOUNDARY + r"GOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b"), ("GOC" + "SPX-",), False),
    (re.compile(_TOK_BOUNDARY + r"1/" + r"/0[A-Za-z0-9_\-]{20,}"), ("1/" + "/0",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:gh" + r"[pousr]_|github_" + r"pat_)[A-Za-z0-9_]{20,}\b"), ("gh", "github_" + "pat_"), False),
    (re.compile(_TOK_BOUNDARY + r"gl" + r"(?:pat|dt|rt|ptt)-[A-Za-z0-9_\-]{12,}\b"), ("gl",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:xo" + r"x(?:[baprs]|e-[0-9])|xap" + r"p-[0-9])-[A-Za-z0-9\-]{10,}"), ("xo", "xap"), False),
    (re.compile(_TOK_BOUNDARY + r"sk" + r"-(?:(?:ant|proj|svcacct|admin|None)-[A-Za-z0-9_\-]{8,}|[A-Za-z0-9\-_]{20,})\b"), ("sk" + "-",), False),
    (re.compile(_TOK_BOUNDARY + r"[sr]k" + r"_(?:live|test)_[A-Za-z0-9]{16,}\b"), ("k_",), False),
    (re.compile(_TOK_BOUNDARY + r"wh" + r"sec_[A-Za-z0-9]{16,}\b"), ("wh" + "sec_",), False),
    (re.compile(_TOK_BOUNDARY + r"py" + r"pi-[A-Za-z0-9\-_]{15,}\b"), ("py" + "pi-",), False),
    (re.compile(_TOK_BOUNDARY + r"AGE-" + r"SECRET-KEY-(?:PQ-)?1[0-9A-Z]{9,}\b"), ("AGE-",), False),
    (re.compile(_TOK_BOUNDARY + r"do" + r"[por]_v1_[A-Za-z0-9]{16,}\b"), ("_v1_",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:npm|hf)" + r"_[A-Za-z0-9]{20,}\b"), ("npm" + "_", "hf" + "_"), False),
    (re.compile(_TOK_BOUNDARY + r"dckr" + r"_(?:pat|oat)_[A-Za-z0-9_\-]{8,}"), ("dckr" + "_",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"), ("AK" + "IA", "AS" + "IA"), False),
    (re.compile(_TOK_BOUNDARY + r"S" + r"G\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}\b"), ("S" + "G.",), False),
    (re.compile(_TOK_BOUNDARY + r"hv" + r"[sbr]\.[A-Za-z0-9_\-]{20,}\b"), ("hv",), False),
    (re.compile(_TOK_BOUNDARY + r"[A-Za-z0-9]{6,}\.at" + r"lasv1\.[A-Za-z0-9_=\-]{13,}"), (".at" + "lasv1.",), False),
    (re.compile(r"(?i)(?:https?://)?disc" + r"ord(?:app)?\.com[:.]?[0-9]*/api(?:/v[0-9]+)?/web" + r"hooks/[^\s\"'<>]*"), ("disc" + "ord",), True),
    (re.compile(r"(?i)(?:https?://[^:\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"), ("web" + "hook.office.com/", "/web" + "hookb2/"), True),
    (re.compile(r"(?i)[?&]si" + r"g=[A-Za-z0-9%_\-]{16,}"), ("si" + "g=",), True),
    (re.compile(r"(?i)document\.cook" + r"ie[ \t]*=[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|`(?:\[REDACTED\]|)`|\[REDACTED\])[ \t]*(?:;|\r|\n|$))(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))|`(?:[^`\\\r\n]|\\.)*(?:`|\\?(?=[\r\n]|$))|[^\r\n;\"'`])+"), ("cook" + "ie",), True),
    (re.compile(_TOK_BOUNDARY + r"ey" + r"J[A-Za-z0-9_\-]{8,}\.(?:[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*|[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]{8,})"), ("ey" + "J",), False),
    (re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?:[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@|(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@)"), ("://",), False),
    (re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"), ("ht" + "passwd",), True),
]
BUILTIN_REDACT_PATTERNS: list[re.Pattern[str]] = [spec[0] for spec in _BUILTIN_PAT_SPECS]
_PAT_PREFILTER = {spec[0]: (spec[1], spec[2]) for spec in _BUILTIN_PAT_SPECS}
# Compatibility export for callers inspecting regex-only BUILTIN_SECRET_PATTERNS;
# validate_audit itself uses BUILTIN_REDACT_PATTERNS + _find_pem_spans,
# _find_cred_assign_spans, _find_auth_spans, _find_cookie_spans, _find_kv_auth_spans,
# _find_bearer_spans, and _find_cli_flag_secret_spans.
_DQ_TAIL = r"(?:(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|(?=[\r\n]|$))|'(?![\s,;)\]}]|$)(?:[^'\\\r\n]|\\.)*(?:'|(?=[\r\n]|$))|[^\s,;)\"'\]}])+)"
_SQ_TAIL = r"(?:(?:\"(?![\s,;)\]}]|$)(?:[^\"\\\r\n]|\\.)*(?:\"|(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|(?=[\r\n]|$))|[^\s,;)\"'\]}])+)"
_COMPAT_BARE_METRIC_SKIP = r"(?!(?:(?:est|always_on_est|input|output|max|min|total|actual|cache(?:_?read|_?write)?|cached|prompt|completion|context|budget|used|limit|num|count|window|last_?actual|turn|peak)[_-]?tok" + r"ens|(?:mean[_-])?tok" + r"en[_-]efficiency|tok" + r"ens[_-](?:in|out)|tok" + r"en[_-](?:count|budget|limit))[ \t]*=[ \t]*(?:0|[1-9][0-9]{0,8}|-?(?:0|[1-9][0-9]{0,15})(?:\.[0-9]{1,16}(?:[eE][+-]?[0-9]{1,4})?|[eE][+-]?[0-9]{1,4}))(?=$|[\s,;)\"'\]}]))"
_COMPAT_METRIC_SKIP = r"(?!(?:(?:est|always_on_est|input|output|max|min|total|actual|cache(?:_?read|_?write)?|cached|prompt|completion|context|budget|used|limit|num|count|window|last_?actual|turn|peak)[_-]?tok" + r"ens|(?:mean[_-])?tok" + r"en[_-]efficiency|tok" + r"ens[_-](?:in|out)|tok" + r"en[_-](?:count|budget|limit))[\"']?[ \t]*:[ \t]*(?:\"(?:0|[1-9][0-9]{0,8}|-?(?:0|[1-9][0-9]{0,15})(?:\.[0-9]{1,16}(?:[eE][+-]?[0-9]{1,4})?|[eE][+-]?[0-9]{1,4}))\"(?=$|[\s,;)\]}]|'(?:$|[\s,;)\]}]))|'(?:0|[1-9][0-9]{0,8}|-?(?:0|[1-9][0-9]{0,15})(?:\.[0-9]{1,16}(?:[eE][+-]?[0-9]{1,4})?|[eE][+-]?[0-9]{1,4}))'(?=$|[\s,;)\]}]|\"(?:$|[\s,;)\]}]))|(?:0|[1-9][0-9]{0,8}|-?(?:0|[1-9][0-9]{0,15})(?:\.[0-9]{1,16}(?:[eE][+-]?[0-9]{1,4})?|[eE][+-]?[0-9]{1,4}))(?=$|[\s,;)\"'\]}])))"
_COMPAT_PROSE_SKIP = r"(?!(?:must[_-]pa" + r"ss|(?:fast|smoke|first|second|single|multi)-pa" + r"ss)[\"']?[ \t]*:[ \t]*(?:\"(?:[^\"\\\r\n]|\\.)*\"(?=$|[\s,;)\]}]|'(?:$|[\s,;)\]}]))|'(?:[^'\\\r\n]|\\.)*'(?=$|[\s,;)\]}]|\"(?:$|[\s,;)\]}]))))"
_COMPAT_NEXT_KEY = r"(?:\"[^\"\r\n]+\"|'[^'\r\n]+')[ \t]*:"
_COMPAT_RED = r"\[REDACTED\](?=$|[\s,;)\]}])"
_COMPAT_ITEM = r"(?:" + _COMPAT_NEXT_KEY + r"|" + _COMPAT_RED + r")"
_COMPAT_SEP_END = r"(?=$|\s|[)\]}]+(?=$|\s|[\"'](?=$|\s)|,(?:$|[ \t\r\n]|" + _COMPAT_ITEM + r"|\{[ \t]*(?:\}|" + _COMPAT_ITEM + r")|\[[ \t]*(?:\]|" + _COMPAT_RED + r"|\{[ \t]*(?:\}|" + _COMPAT_ITEM + r"))))|[\"'](?=$|\s|[,;](?:$|\s|" + _COMPAT_ITEM + r"))|[,;](?:$|\s|[)\]}]+(?=$|\s)|" + _COMPAT_ITEM + r"|[A-Za-z_][A-Za-z0-9_.-]{0,63}=[^=\s,;)\]}\"']))"
_COMPAT_ASSIGN_PATTERNS: list[re.Pattern[str]] = [
    re.compile(r"(?i)(?<![A-Za-z0-9_])" + _COMPAT_BARE_METRIC_SKIP + r"(?:" + _ASSIGN_KEY_BARE + r")\s*(?<![=!<>])=(?!=)\s*(?!\"(?:\[REDACTED\]|)\"" + _COMPAT_SEP_END + r"|'(?:\[REDACTED\]|)'" + _COMPAT_SEP_END + r"|\[REDACTED\]" + _COMPAT_SEP_END + r")(?:\"(?:[^\"\\\r\n]|\\.)*\"" + _DQ_TAIL + r"?|'(?:[^'\\\r\n]|\\.)*'" + _SQ_TAIL + r"?|(?:\[REDACTED\])?(?!(?:true|false|null|none)" + _COMPAT_SEP_END + r")[A-Za-z0-9._\-+/@,=;]{4,})"),
    re.compile(r"(?i)(?<![A-Za-z0-9_])[\"']" + _COMPAT_METRIC_SKIP + _COMPAT_PROSE_SKIP + r"(?:" + _ASSIGN_KEY + r")[\"']\s*:\s*(?!\"(?:\[REDACTED\]|)\"" + _COMPAT_SEP_END + r"|'(?:\[REDACTED\]|)'" + _COMPAT_SEP_END + r")(?:\"(?:[^\"\\\r\n]|\\.)*\"" + _DQ_TAIL + r"?|'(?:[^'\\\r\n]|\\.)*'" + _SQ_TAIL + r"?)"),
    re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er[ \t]+(?:\[REDACTED\](?!$|[\s`.!?]|\\?[\"'](?=$|[\s`.!?]|[,;](?:$|\s|" + _COMPAT_NEXT_KEY + r")|[)\]}]+(?:$|\s|,))|[,;](?:$|\s)|[)\]}]+(?:$|\s|,))[^\s]+|[A-Za-z0-9._\-~+/]{12,}=*)"),
]
BUILTIN_SECRET_PATTERNS = [
    *BUILTIN_REDACT_PATTERNS, *_COMPAT_ASSIGN_PATTERNS,
]

_MAX_ORPHAN_PEM_LOOKBACK_LINES = 128
_ORPHAN_PEM_CLOSE_SUFFIXES = ("KEY", "KEY BLOCK", "CERTIFICATE", "CERTIFICATE REQUEST", "PGP MESSAGE", "PGP SIGNATURE", "PKCS7", "X509 CRL", "CSR")
_PEM_HEADER_KEYS = frozenset({"proc-type", "dek-info", "content-domain", "key-info", "mic-info", "originator-id-asymmetric", "originator-id-symmetric", "originator-certificate", "issuer-certificate", "version", "comment", "messageid", "hash", "charset", "encryption"})
_B64_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")
_HEX_LOWER_CHARS = frozenset("0123456789abcdef")
_PEM_NONE, _PEM_BLANK, _PEM_SHORT_TAIL, _PEM_HEADER, _PEM_BASE64 = 0, 1, 2, 3, 4
_PEM_CLOSE_CANDIDATE_RE = re.compile(_PEM_END + r"[^-\r\n]{1,64}(?:-----)?|(?:[\u2013\u2014\u2212]{1,5}[ \t]{0,4}|(?<![A-Za-z0-9]))E" + r"ND[A-Za-z0-9 ]{1,48}" + _PRIV_KEY_RE + r"(?: ?BLOCK)?(?:[ \t]{0,4}[\u2013\u2014\u2212]{1,5})?", re.IGNORECASE)
_NUMERIC_COUNT_PREFIXES = frozenset({"est", "always_on_est", "input", "output", "max", "min", "total", "actual", "cache", "cache_read", "cacheread", "cache_write", "cachewrite", "cached", "prompt", "completion", "context", "budget", "used", "limit", "num", "count", "window", "last_actual", "lastactual", "turn", "peak"})
_PROSE_COMPOUND_KEYS = frozenset({"must-pa" + "ss", "must_pa" + "ss", "fast-pa" + "ss", "smoke-pa" + "ss", "first-pa" + "ss", "second-pa" + "ss", "single-pa" + "ss", "multi-pa" + "ss"})
_NUMERIC_TOK_METRIC_KEYS = frozenset({"mean_tok" + "en_efficiency", "tok" + "en_efficiency", "tok" + "ens_in", "tok" + "ens_out", "tok" + "en_count", "tok" + "en_budget", "tok" + "en_limit"})
_CLI_FLAG_SPECS: tuple[tuple[tuple[str, ...], re.Pattern[str] | None, re.Pattern[str], str], ...] = (
    (
        ("ssh" + "pass", "my" + "sql", "maria" + "db", "lo" + "gin", "mon" + "go"),
        re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|docker[^\S\n]+lo" + r"gin|podman[^\S\n]+lo" + r"gin|mon" + r"go(?:sh)?)\b"),
        re.compile(r"[^\S\n]-p[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("redis-",),
        re.compile(r"(?i)\bredis-" + r"cli\b"),
        re.compile(r"[^\S\n]-a[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("sql" + "cmd",),
        re.compile(r"(?i)\bsql" + r"cmd\b"),
        re.compile(r"[^\S\n]-P[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("ld" + "ap",),
        re.compile(r"(?i)\bld" + r"ap\w+\b"),
        re.compile(r"[^\S\n]-w[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("lf" + "tp",),
        re.compile(r"(?i)\blf" + r"tp\b"),
        re.compile(r"(?i)[^\S\n]-u[^\S\n]*(?=\S)"),
        "lftp",
    ),
    (
        ("sto" + "repa" + "ss", "ke" + "ypa" + "ss"),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss[^\S\n]+(?=\S)"),
        "",
    ),
    (
        ("-b", "--cook" + "ie"),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-b|--cook" + r"ie)(?:[^\S\n]+|=)(?=\S)"),
        "cookie",
    ),
    (
        ("pa" + "ss:",),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-pa" + r"ss(?:in|out|word)?[^\S\n]+(?=\\?[\"']?pa" + r"ss:)"),
        "openssl",
    ),
    (
        ("-u", "--us" + "er"),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-u(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"']))?|--us" + r"er(?:name)?(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"'])))(?=[\\\"'A-Za-z0-9_.:\-%\[])"),
        "userpass",
    ),
)
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})


def _has_control_chars(value: str) -> bool:
  return any(
      ord(ch) < 0x20
      or ord(ch) == 0x7F
      or 0x80 <= ord(ch) <= 0x9F
      or ch in ("\u2028", "\u2029")
      for ch in value
  )


def _valid_env_home() -> tuple[str | None, str | None]:
  env_home = os.environ.get("HOME", "")
  if _has_control_chars(env_home):
    return None, "Invalid HOME environment variable"
  if not env_home.strip():
    return None, "HOME is unset or empty"
  if env_home.strip().startswith(("-", "~")):
    return None, f"Invalid HOME {env_home!r}"
  return env_home, None


def _expand_tilde(raw_path: str) -> tuple[Path | None, str | None]:
  """Expand '~' or '~/...' using validated HOME; reject ~otheruser and control chars."""
  if _has_control_chars(raw_path):
    return None, "contains control character"
  if raw_path.strip() == "":
    return None, "path is empty"
  if raw_path.startswith("~"):
    if raw_path != "~" and not raw_path.startswith(("~/", "~" + os.sep)):
      return None, "~user expansion is disallowed"
    env_home, err = _valid_env_home()
    if err or env_home is None:
      return None, err or "HOME is unset or empty"
    rest = raw_path[2:].lstrip("/" + os.sep) if len(raw_path) > 1 else ""
    return (Path(env_home) / rest if rest else Path(env_home)), None
  return Path(raw_path), None


def _normalize_path(
    raw_path: str, *, reject_leading_dash: bool = False
) -> tuple[Path | None, str | None]:
  cand, err = _expand_tilde(raw_path)
  if err or cand is None:
    return None, err or "invalid path"
  if reject_leading_dash and raw_path.lstrip().startswith("-"):
    return None, "must not start with '-'"
  try:
    return cand.resolve(), None
  except (OSError, ValueError, RuntimeError) as exc:
    return None, str(exc)


def _is_json_metric_number(s: str) -> bool:
  if not s or len(s) > 24: return False
  if "." not in s and "e" not in s and "E" not in s: return len(s) <= 9 and s.isascii() and s.isdigit() and (len(s) == 1 or s[0] != "0")
  return bool(_JSON_FLOAT_RE.match(s))

def _is_numeric_token_metric_key(key: str) -> bool:
  norm = key.replace("-", "_")
  if norm in _NUMERIC_TOK_METRIC_KEYS: return True
  suffix = "tok" + "ens"
  return norm.endswith(suffix) and norm[:-len(suffix)].rstrip("_") in _NUMERIC_COUNT_PREFIXES

def _scan_quoted_value(s: str, val_start: int, in_dq: bool = False, in_sq: bool = False) -> tuple[str | None, int]:
  n = len(s)
  if val_start >= n:
    return None, -1
  if s[val_start:val_start + 2] in ('\\"', "\\'"):
    eq = s[val_start + 1]
    stop_outer, i = (eq == '"' and in_dq) or (eq == "'" and in_sq), val_start + 2
    while i < n and s[i] not in ("\n", "\r") and not (stop_outer and s[i] == eq):
      if s[i] == "\\" and i + 1 < n:
        if s[i + 1] == eq:
          return s[val_start + 2:i], i + 2
        if i + 3 < n and s[i + 1] == "\\" and s[i + 2] == "\\" and s[i + 3] in ("\\", eq):
          i += 4
          continue
        if s[i + 1] not in ("\n", "\r"):
          i += 2
          continue
      i += 1
    return None, -1
  if s[val_start] not in ('"', "'"):
    return None, -1
  q, i = s[val_start], val_start + 1
  while i < n and s[i] not in ("\n", "\r"):
    if s[i] == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
      i += 2
      continue
    if s[i] == q:
      return s[val_start + 1:i], i + 1
    i += 1
  return None, -1


def _is_open_quote_pos(s: str, pos: int) -> bool:
  return pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum()))


def _advance_cred_state(s: str, pos: int, target: int, in_dq: bool, in_sq: bool, p_depth: int, b_depth: int, c_depth: int) -> tuple[int, bool, bool, int, int, int]:
  n = len(s)
  if target < pos:
    pos, in_dq, in_sq, p_depth, b_depth, c_depth = max(s.rfind("\n", 0, target), s.rfind("\r", 0, target)) + 1, False, False, 0, 0, 0
  while pos < target:
    ch = s[pos]
    if ch in ("\n", "\r"):
      in_dq = in_sq = False
      p_depth = b_depth = c_depth = 0
    elif ch == "\\":
      if pos + 1 < target and s[pos + 1] not in ("\n", "\r") and (in_dq or in_sq or s[pos + 1] in ("\\", '"', "'")):
        pos += 2
        continue
      if pos + 1 == target and target < n and s[target] not in ("\n", "\r") and (in_dq or in_sq or s[target] in ("\\", '"', "'")):
        break
    elif ch == '"' and not in_sq and (in_dq or _is_open_quote_pos(s, pos)):
      in_dq = not in_dq
    elif ch == "'" and not in_dq and (in_sq or _is_open_quote_pos(s, pos)):
      in_sq = not in_sq
    elif not in_dq and not in_sq and ch in "()[]{}":
      p_depth = p_depth + 1 if ch == "(" else (max(0, p_depth - 1) if ch == ")" else p_depth)
      b_depth = b_depth + 1 if ch == "[" else (max(0, b_depth - 1) if ch == "]" else b_depth)
      c_depth = c_depth + 1 if ch == "{" else (max(0, c_depth - 1) if ch == "}" else c_depth)
    pos += 1
  return pos, in_dq, in_sq, p_depth, b_depth, c_depth


def _advance_quote_state(s: str, pos: int, target: int, in_dq: bool, in_sq: bool) -> tuple[int, bool, bool]:
  p, dq, sq, _, _, _ = _advance_cred_state(s, pos, target, in_dq, in_sq, 0, 0, 0)
  return p, dq, sq


def _scan_to_line_or_quote_end(s: str, start: int, in_dq: bool, in_sq: bool, strict_ws: bool = False) -> int:
  end, n = start, len(s)
  while end < n and s[end] not in ("\n", "\r"):
    if s[end] == "\\" and end + 1 < n and s[end + 1] not in ("\n", "\r"):
      end += 2
      continue
    if ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and _is_clean_close_end(s, end + 1, False if s[end] == '"' else in_dq, False if s[end] == "'" else in_sq, not strict_ws, strict_ws):
      break
    end += 1
  return end


def _trim_val_end(s: str, start: int, end: int, in_dq: bool, in_sq: bool) -> int:
  while end > start:
    ch = s[end - 1]
    if ch == "]" and s.endswith("[REDACTED]", start, end):
      break
    if ch in ",;)]}":
      end -= 1
    elif (ch == '"' and in_dq) or (ch == "'" and in_sq):
      bs, k = 0, end - 2
      while k >= start and s[k] == "\\":
        bs, k = bs + 1, k - 1
      if bs % 2 == 1:
        break
      end -= 1
    else:
      break
  return end


def _skip_closers(s: str, k: int) -> int:
  n = len(s)
  while k < n and s[k] in (")", "]", "}"):
    k += 1
  return k


def _is_clean_close_end(s: str, idx: int, in_dq: bool, in_sq: bool, allow_arr_elem: bool = False, strict_ws: bool = False) -> bool:
  n, carry_closer, in_arr_chain, arr_steps = len(s), False, False, 0
  while True:
    if strict_ws or in_arr_chain:
      while idx < n and s[idx] in (" ", "\t"):
        idx += 1
      if in_arr_chain and idx < n and s[idx] == "]":
        in_arr_chain, allow_arr_elem = False, False
      elif not in_arr_chain and (idx >= n or s[idx] in ("\n", "\r")):
        return True
    elif idx >= n or s[idx] in _WS_CHARS:
      return True
    if not in_arr_chain and not strict_ws and (in_dq or in_sq) and s[idx:idx + 2] in ("\\n", "\\r"):
      return True
    after_closer = False
    if not in_arr_chain and idx < n and s[idx] in (")", "]", "}"):
      idx, after_closer, allow_arr_elem, carry_closer = _skip_closers(s, idx), True, False, False
      if idx >= n or (s[idx] in (" ", "\t", "\n", "\r") if strict_ws else s[idx] in _WS_CHARS) or ((in_dq or in_sq) and s[idx:idx + 2] in ("\\n", "\\r", "\\t")):
        return True
      if (s[idx] == '"' and in_dq) or (s[idx] == "'" and in_sq):
        in_dq, in_sq, idx, allow_arr_elem = in_dq and s[idx] != '"', in_sq and s[idx] != "'", idx + 1, not strict_ws
        if idx >= n or (s[idx] in (" ", "\t", "\n", "\r") if strict_ws else s[idx] in _WS_CHARS):
          return True
        continue
    if not after_closer:
      after_closer = carry_closer
    carry_closer = False
    if idx >= n or (s[idx] != "," and (strict_ws or in_arr_chain or s[idx] != ";")):
      return False
    j = idx + 1
    if strict_ws or in_arr_chain:
      while j < n and s[j] in (" ", "\t"):
        j += 1
      if not in_arr_chain and (j >= n or s[j] in ("\n", "\r") or ((in_dq or in_sq) and s[j:j + 2] in ("\\n", "\\r"))):
        return True
      if j >= n:
        return False
    elif j >= n or s[j] in _WS_CHARS or ((in_dq or in_sq) and s[j:j + 2] in ("\\n", "\\r")):
      return True
    if s[j] in (",", ";"):
      return False
    in_container = False
    if after_closer and not in_arr_chain and s[j] in ("{", "[") and not s.startswith("[REDACTED]", j):
      in_container = True
      j += 2 if (s[j] == "[" and j + 1 < n and s[j + 1] == "{") else 1
      while j < n and s[j] in (" ", "\t"):
        j += 1
      if j >= n or s[j] in ("\n", "\r"):
        return True
    if s.startswith("[REDACTED]", j):
      idx = j + 10
      stepped = idx < n and ((s[idx] == '"' and in_dq) or (s[idx] == "'" and in_sq))
      if stepped:
        in_dq, in_sq, idx = in_dq and s[idx] != '"', in_sq and s[idx] != "'", idx + 1
        allow_arr_elem, carry_closer, in_arr_chain = not strict_ws, False, False
        if idx >= n or (s[idx] in (" ", "\t", "\n", "\r") if strict_ws else s[idx] in _WS_CHARS):
          return True
      else:
        if in_arr_chain:
          if arr_steps >= 16:
            return False
          arr_steps += 1
        carry_closer = after_closer and not in_container
        if not in_arr_chain:
          allow_arr_elem = allow_arr_elem and not after_closer and not in_container
      continue
    if not in_arr_chain and s[j] in (")", "]", "}"):
      idx, allow_arr_elem, carry_closer = j, False, False
      continue
    limit = min(n, j + 64)
    if s[j] in ('"', "'") or (not in_arr_chain and ((strict_ws and s[j:j + 2] in ('\\"', "\\'")) or (in_dq and s[j:j + 2] == '\\"') or (in_sq and s[j:j + 2] == "\\'"))):
      esc = s[j] == "\\"
      q, k, closed = (s[j + 1], j + 2, False) if esc else (s[j], j + 1, False)
      while k < limit and s[k] not in ("\n", "\r"):
        if esc:
          if s[k] == q:
            break
          if s[k] == "\\" and k + 1 < n:
            if s[k + 1] == q:
              k, closed = k + 2, True
              break
            if k + 3 < n and s[k + 1] == "\\" and s[k + 2] == "\\" and s[k + 3] in ("\\", q):
              k += 4
              continue
            if s[k + 1] not in ("\n", "\r"):
              k += 2
              continue
        else:
          if s[k] == "\\" and k + 1 < n and s[k + 1] not in ("\n", "\r"):
            k += 2
            continue
          if s[k] == q:
            k, closed = k + 1, True
            break
        k += 1
      if not closed:
        return False
      while k < n and s[k] in (" ", "\t"):
        k += 1
      if k >= n:
        return False
      if not in_arr_chain and s[k] == ":":
        return True
      if (allow_arr_elem or in_arr_chain) and not esc and not in_container and not strict_ws:
        if s[k] == "]":
          idx, allow_arr_elem, in_arr_chain = k, False, False
          continue
        if s[k] == "," and arr_steps < 16:
          idx, allow_arr_elem, in_arr_chain, arr_steps = k, True, True, arr_steps + 1
          continue
      return False
    if not in_container and not strict_ws and not in_arr_chain and ((s[j].isascii() and s[j].isalpha()) or s[j] == "_"):
      k = j + 1
      while k < limit and ((s[k].isascii() and s[k].isalnum()) or s[k] in "_.-"):
        k += 1
      return k < n and s[k] == "=" and k + 1 < n and s[k + 1] not in "= \t\n\r,;)]}\"'"
    return False


def _is_quoted_val_end(s: str, idx: int, val_q: str, in_dq: bool, in_sq: bool) -> bool:
  if _is_clean_close_end(s, idx, in_dq, in_sq):
    return True
  return ((val_q != '"' and s[idx] == '"' and in_dq) or (val_q != "'" and s[idx] == "'" and in_sq)) and _is_clean_close_end(s, idx + 1, False if s[idx] == '"' else in_dq, False if s[idx] == "'" else in_sq, True)


def _outer_quote_alt_end(s: str, orig_vs: int, orig_dq: bool, orig_sq: bool, mode: str = "cred", sep: str = "", followup_fn: Any = None) -> int:
  quoted, q_end = _scan_quoted_value(s, orig_vs, orig_dq, orig_sq)
  if q_end < 0 or quoted is None:
    end = _scan_to_line_or_quote_end(s, orig_vs + 1, False, False)
    raw_inner = s[orig_vs + 1:end].rstrip(" \t")
    if mode == "auth":
      return (orig_vs + 1 + len(raw_inner)) if not _is_clean_auth_redacted(raw_inner) else -1
    inner = raw_inner.strip()
    return end if (inner and inner != "[REDACTED]") else -1
  val_q = s[orig_vs]
  c_dq, c_sq = orig_dq and val_q != '"', orig_sq and val_q != "'"
  if _is_quoted_val_end(s, q_end, val_q, orig_dq, orig_sq):
    if mode == "cred":
      return q_end if (quoted and quoted != "[REDACTED]") else -1
    if mode == "auth":
      if sep == "=":
        f_end, _ = _scan_auth_eq_followup(s, q_end, quoted, c_dq, c_sq)
        if f_end >= 0:
          return f_end
      elif sep == ":" and not _is_auth_hdr_done(s, q_end, val_q, orig_dq, orig_sq):
        end = _scan_to_line_or_quote_end(s, orig_vs + 1, False, False)
        rest = s[orig_vs + 1:end].rstrip(" \t")
        return (orig_vs + 1 + len(rest)) if not _is_clean_auth_redacted(rest) else -1
      return q_end if not _is_clean_auth_redacted(quoted) else -1
    qs = quoted.strip()
    if qs and qs != "[REDACTED]":
      return q_end
    if followup_fn is not None:
      hit, end_pos = followup_fn(s, q_end, c_dq, c_sq)
      if hit:
        return end_pos
    return -1
  if mode == "auth" and sep == ":":
    end = _scan_to_line_or_quote_end(s, orig_vs + 1, False, False)
    return orig_vs + 1 + len(s[orig_vs + 1:end].rstrip(" \t"))
  comp_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
  if mode == "auth" and sep == "=":
    f_end, _ = _scan_auth_eq_followup(s, comp_end, quoted + s[q_end:comp_end], c_dq, c_sq)
    if f_end >= 0:
      return max(f_end, comp_end)
  return comp_end


def _scan_compound_end(s: str, start: int, in_dq: bool, in_sq: bool, from_quoted: bool = False, split_kv: bool = True, allow_metric_sep: bool = False, untracked: list[tuple[int, int]] | None = None) -> int:
  i, n = start, len(s)
  while i < n and s[i] not in _WS_CHARS:
    ch = s[i]
    if s[i:i + 2] in ('\\"', "\\'"):
      _, qe = _scan_quoted_value(s, i, in_dq, in_sq)
      if qe >= 0:
        if untracked is not None:
          untracked.append((i, qe))
        i = qe
        continue
      if i > start and (i + 2 >= n or (s[i + 2] not in (" ", "\t", "\f") and _is_quoted_val_end(s, i + 2, "", in_dq, in_sq))):
        break
      return _scan_to_line_or_quote_end(s, i, in_dq, in_sq)
    if (in_dq or in_sq) and ch == "\\" and i + 1 < n and s[i + 1] in ("n", "r"):
      break
    if ch == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
      i += 2
      continue
    if ((ch == '"' and in_dq) or (ch == "'" and in_sq)) and _is_clean_close_end(s, i + 1, False if ch == '"' else in_dq, False if ch == "'" else in_sq, True):
      break
    if split_kv and not from_quoted and ch in (",", ";") and 0 < i - start <= 24:
      pref = s[start:i]
      if (pref == "[REDACTED]" or pref.lower() in _BENIGN_BARE_LITERALS or (allow_metric_sep and _is_json_metric_number(pref))) and _is_clean_close_end(s, i, in_dq, in_sq):
        break
    if (ch == '"' and not in_dq) or (ch == "'" and not in_sq):
      _, qe = _scan_quoted_value(s, i, False, False)
      if qe >= 0:
        if untracked is not None:
          untracked.append((i, qe))
        i = qe
        continue
      if ((ch == "'" and in_dq and i + 1 < n and s[i + 1] == '"') or (ch == '"' and in_sq and i + 1 < n and s[i + 1] == "'")) and _is_clean_close_end(s, i + 2, False if s[i + 1] == '"' else in_dq, False if s[i + 1] == "'" else in_sq, True):
        break
      contr = False
      if ch == "'" and i > start and s[i - 1].islower():
        k = i + 1
        while k < min(n, i + 4) and s[k].islower():
          k += 1
        contr = s[i + 1:k] in ("t", "s", "m", "d", "re", "ve", "ll") and (k >= n or not s[k].isalnum())
      if not contr:
        return _scan_to_line_or_quote_end(s, i, in_dq, in_sq)
    i += 1
  return i


def _eval_cred_assign_match(s: str, m: re.Match[str], in_dq: bool = False, in_sq: bool = False, p_depth: int = 0, b_depth: int = 0, c_depth: int = 0) -> tuple[tuple[int, int] | None, int]:
  sep_start, sep_end = m.start("sep"), m.end("sep")
  sep, flag = s[sep_start:sep_end].strip(), m.group("flag") or ""
  if not sep and not flag:
    return None, sep_end
  if sep == "=":
    if sep_start > 0 and s[sep_start - 1] in "=!<>":
      return None, sep_end
    if sep_end < len(s) and s[sep_end] == "=":
      return None, sep_end + 1
  qopen, qclose = m.group("qopen"), m.group("qclose")
  key = m.group("key").lower()
  if " " in key and not (qopen and qopen == qclose):
    return None, sep_end
  if flag and key.endswith(("-file", "_file")):
    return None, sep_end
  span_start = m.start("flag") if flag else (m.start("qopen") if qopen and qopen == qclose else m.start("key"))
  val_start, alt_end = m.end(), -1
  if val_start < len(s) and ((s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq)):
    c_dq, c_sq = False if s[val_start] == '"' else in_dq, False if s[val_start] == "'" else in_sq
    if _is_clean_close_end(s, val_start + 1, c_dq, c_sq, True):
      return None, sep_end
    alt_end = _outer_quote_alt_end(s, val_start, in_dq, in_sq)
    val_start, in_dq, in_sq = val_start + 1, c_dq, c_sq
  quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
  if q_end >= 0 and quoted is not None:
    val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
    if _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
      if not quoted or quoted == "[REDACTED]":
        return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
      if qopen and qopen == qclose and sep == ":" and not flag and (key in _PROSE_COMPOUND_KEYS or ("api" not in key and _is_numeric_token_metric_key(key) and _is_json_metric_number(quoted))):
        return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
      end_pos = max(q_end, alt_end)
      return (span_start, end_pos), end_pos
    c_dq, c_sq = in_dq and val_q != '"', in_sq and val_q != "'"
    trim_end = max(_trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq), alt_end)
    return (span_start, trim_end), trim_end
  if val_start < len(s) and (s[val_start] in ('"', "'") or s[val_start:val_start + 2] in ('\\"', "\\'")):
    step = 2 if s[val_start] == "\\" else 1
    end = _scan_to_line_or_quote_end(s, val_start + step, in_dq, in_sq)
    inner = s[val_start + step:end].strip()
    if not inner or inner == "[REDACTED]":
      return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
    if qopen and qopen == qclose and sep == ":" and not flag and (key in _PROSE_COMPOUND_KEYS or ("api" not in key and _is_numeric_token_metric_key(key) and _is_json_metric_number(inner))):
      return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
    end_pos = max(end, alt_end)
    return (span_start, end_pos), end_pos
  if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS:
    return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
  allow_metric = not flag and "api" not in key and _is_numeric_token_metric_key(key)
  end = _scan_compound_end(s, val_start, in_dq, in_sq, False, True, allow_metric)
  bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
  if alt_end > 0:
    end_pos = max(bare_end, alt_end)
    return (span_start, end_pos), end_pos
  v = s[val_start:bare_end]
  if not v or v == "[REDACTED]" or v.lower() in _BENIGN_BARE_LITERALS or (flag and not sep and v.startswith("-") and not any(c in v for c in ('"', "'", " ", "\t"))):
    return None, sep_end
  if key.endswith(("account" + "key", "sharedaccess" + "key", "storage_" + "key", "access_" + "key")):
    return (span_start, bare_end), bare_end
  if ("pa" + "ss") in key or ("p" + "wd") in key or ("sec" + "ret") in key:
    if len(v) >= 4:
      return (span_start, bare_end), bare_end
    raw_end, p_rem, b_rem, c_rem = end, p_depth, b_depth, c_depth
    while raw_end > val_start:
      ch = s[raw_end - 1]
      if ch in ",;" or (ch == '"' and in_dq) or (ch == "'" and in_sq):
        raw_end -= 1
      elif ch == ")" and p_rem > 0:
        p_rem -= 1
        raw_end -= 1
      elif ch == "]" and b_rem > 0 and not s.endswith("[REDACTED]", val_start, raw_end):
        b_rem -= 1
        raw_end -= 1
      elif ch == "}" and c_rem > 0:
        c_rem -= 1
        raw_end -= 1
      else:
        break
    return ((span_start, raw_end), raw_end) if (raw_end - val_start) >= 4 else (None, sep_end)
  if allow_metric and _is_json_metric_number(v):
    return None, sep_end
  if len(v) >= 8 or (len(v) >= 6 and any("0" <= c <= "9" for c in v)):
    return (span_start, bare_end), bare_end
  return None, sep_end


def _find_cred_assign_spans(s: str) -> list[tuple[int, int]]:
  if ":" not in s and "=" not in s and "--" not in s:
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq, p_depth, b_depth, c_depth = 0, len(s), 0, False, False, 0, 0, 0
  while off < n:
    m = _CRED_ASSIGN_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq, p_depth, b_depth, c_depth = _advance_cred_state(s, qpos, m.start("key"), in_dq, in_sq, p_depth, b_depth, c_depth)
    kp, kb, kc = p_depth, b_depth, c_depth
    qpos, in_dq, in_sq, p_depth, b_depth, c_depth = _advance_cred_state(s, qpos, m.end(), in_dq, in_sq, p_depth, b_depth, c_depth)
    span, next_off = _eval_cred_assign_match(s, m, in_dq, in_sq, kp, kb, kc)
    if span is not None:
      spans.append(span)
    off = next_off if next_off > off else max(m.end(), off + 1)
  return spans


def _is_clean_auth_redacted(val: str) -> bool:
  v = val.strip()
  parts = v.split(None, 1)
  return not v or v == "[REDACTED]" or (len(parts) == 2 and parts[0].lower() in _AUTH_SCHEMES and parts[1].strip() == "[REDACTED]")


def _scan_auth_eq_followup(s: str, q_end: int, quoted: str, in_dq: bool, in_sq: bool) -> tuple[int, int]:
  n, ws = len(s), q_end
  while ws < n and s[ws] in (" ", "\t"):
    ws += 1
  closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq, True)
  if not (ws > q_end and ws < n and s[ws] not in ("\n", "\r") and not closing_outer):
    return -1, -1
  if s[ws] in ('"', "'") or s[ws:ws + 2] in ('\\"', "\\'"):
    eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
    return ws + len(s[ws:eol].rstrip(" \t")), eol
  tok2 = s[ws:_trim_val_end(s, ws, _scan_compound_end(s, ws, in_dq, in_sq, False), in_dq, in_sq)]
  if not tok2 or tok2.endswith(":") or ("://" in tok2 and "@" not in tok2):
    return -1, -1
  qs_low, tok2_s = quoted.strip().lower(), tok2.rstrip("=")
  allow_eq = qs_low in ("digest", "oauth", "aws4-hmac-sha256")
  if tok2.startswith("--") or (tok2.startswith("-") and len(tok2) <= 5 and tok2[1:].isalpha()) or not tok2_s or (not allow_eq and "=" in tok2_s):
    return -1, -1
  if not (qs_low in _AUTH_SCHEMES or tok2.lower() in _AUTH_SCHEMES or len(tok2) >= 6 or tok2.startswith("[REDACTED]") or ":" in tok2):
    return -1, -1
  eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
  rest = s[ws:eol].rstrip(" \t")
  if not _is_clean_auth_redacted(rest):
    return ws + len(rest), eol
  return -1, -1


def _is_auth_hdr_done(s: str, q_end: int, val_q: str, in_dq: bool, in_sq: bool) -> bool:
  n, ws = len(s), q_end
  while ws < n and s[ws] in (" ", "\t"):
    ws += 1
  if ws >= n or s[ws] in ("\n", "\r"):
    return True
  if (val_q != '"' and s[ws] == '"' and in_dq) or (val_q != "'" and s[ws] == "'" and in_sq):
    return _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq, True)
  if s[q_end] not in (")", "]", "}"):
    return False
  k = _skip_closers(s, q_end)
  if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
    return _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq, True)
  while k < n and s[k] in (" ", "\t"):
    k += 1
  return k >= n or s[k] in ("\n", "\r")


def _is_json_auth_val_end(s: str, pos: int, val_q: str, in_dq: bool, in_sq: bool) -> bool:
  n = len(s)
  while pos < n and s[pos] in (" ", "\t"):
    pos += 1
  if pos >= n or s[pos] in ("\n", "\r"):
    return True
  if _is_clean_close_end(s, pos, in_dq, in_sq, False, True):
    return True
  if (val_q != '"' and s[pos] == '"' and in_dq) or (val_q != "'" and s[pos] == "'" and in_sq):
    c_dq, c_sq = (False if s[pos] == '"' else in_dq), (False if s[pos] == "'" else in_sq)
    return pos + 1 >= n or s[pos + 1] in (" ", "\t", "\n", "\r") or _is_clean_close_end(s, pos + 1, c_dq, c_sq, True, True)
  return False


def _find_cookie_spans(s: str) -> list[tuple[int, int]]:
  if "cook" + "ie" not in s.lower():
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _COOKIE_ASSIGN_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    qopen, qclose, val_start = m.group("qopen"), m.group("qclose"), m.end()
    is_qkey = bool(qopen or qclose)
    span_start = m.start("qopen") if qopen else (m.end() if qclose else m.start("key"))
    if val_start >= n or s[val_start] in ("\n", "\r"):
      off = val_start + 1
      continue
    if (s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq):
      c_dq, c_sq = False if s[val_start] == '"' else in_dq, False if s[val_start] == "'" else in_sq
      if _is_clean_close_end(s, val_start + 1, c_dq, c_sq, True):
        off = val_start + 1
        continue
      end = _scan_to_line_or_quote_end(s, val_start + 1, False, False)
      spans.append((span_start, end))
      off = max(end, val_start + 1)
      continue
    if is_qkey:
      quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
      if q_end >= 0 and quoted is not None:
        val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
        key_q = qopen or qclose
        q_ok = (val_q == key_q) if key_q.startswith("\\") else (val_q in ('"', "'"))
        if q_ok and _is_json_auth_val_end(s, q_end, val_q, in_dq, in_sq):
          if quoted not in ("", "[REDACTED]"):
            spans.append((span_start, q_end))
          off = q_end
          continue
      else:
        v_end = val_start + 10 if s.startswith("[REDACTED]", val_start) else (val_start + 4 if s[val_start:val_start + 4].lower() == "null" else -1)
        if v_end > 0 and _is_json_auth_val_end(s, v_end, "", in_dq, in_sq):
          off = v_end
          continue
      end = _scan_to_line_or_quote_end(s, val_start, in_dq, in_sq, True)
      spans.append((span_start, end))
      off = max(end, val_start + 1)
      continue
    v_end = -1
    if s.startswith("[REDACTED]", val_start):
      v_end = val_start + 10
    elif s[val_start:val_start + 4].lower() == "null":
      v_end = val_start + 4
    elif s[val_start] in ('"', "'"):
      quoted, q_end = _scan_quoted_value(s, val_start, False, False)
      if q_end >= 0 and quoted in ("", "[REDACTED]"):
        v_end = q_end
    if v_end > 0:
      k = v_end
      while k < n and s[k] in (" ", "\t"):
        k += 1
      if k < n and s[k] == ";":
        k += 1
        while k < n and s[k] in (" ", "\t"):
          k += 1
      if k >= n or s[k] in ("\n", "\r") or (((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)) and _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq, True)):
        off = k
        continue
    end = _scan_to_line_or_quote_end(s, val_start, in_dq, in_sq)
    spans.append((span_start, end))
    off = max(end, val_start + 1)
  return spans


def _find_auth_spans(s: str) -> list[tuple[int, int]]:
  if "auth" not in s.lower():
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _AUTH_ASSIGN_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    sep, val_start = m.group("sep"), m.end()
    qopen, qclose = m.group("qopen"), m.group("qclose")
    span_start = m.start("qopen") if qopen else (m.end() if qclose else m.start("key"))
    if val_start >= n or s[val_start] in ("\n", "\r"):
      off = val_start + 1
      continue
    alt_end = -1
    if (s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq):
      c_dq, c_sq = False if s[val_start] == '"' else in_dq, False if s[val_start] == "'" else in_sq
      if _is_clean_close_end(s, val_start + 1, c_dq, c_sq, True):
        off = val_start + 1
        continue
      alt_end = _outer_quote_alt_end(s, val_start, in_dq, in_sq, "auth", sep)
      val_start, in_dq, in_sq = val_start + 1, c_dq, c_sq
    is_qkey = bool(qopen or qclose)
    quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
    if q_end >= 0 and quoted is not None:
      val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
      if sep == ":" and not is_qkey:
        if _is_auth_hdr_done(s, q_end, val_q, in_dq, in_sq):
          end_pos = max(q_end, alt_end)
          if alt_end > 0 or not _is_clean_auth_redacted(quoted):
            spans.append((span_start, end_pos))
          off = end_pos
          continue
      elif sep == ":" and is_qkey:
        if _is_json_auth_val_end(s, q_end, val_q, in_dq, in_sq):
          end_pos = max(q_end, alt_end)
          if alt_end > 0 or not _is_clean_auth_redacted(quoted):
            spans.append((span_start, end_pos))
          off = end_pos
          continue
      elif _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
        if sep == "=":
          f_end, eol = _scan_auth_eq_followup(s, q_end, quoted, in_dq, in_sq)
          if f_end >= 0:
            end_pos = max(f_end, alt_end)
            spans.append((span_start, end_pos))
            off = max(eol, end_pos)
            continue
        end_pos = max(q_end, alt_end)
        if alt_end > 0 or not _is_clean_auth_redacted(quoted):
          spans.append((span_start, end_pos))
        off = end_pos
        continue
      else:
        c_dq, c_sq = in_dq and val_q != '"', in_sq and val_q != "'"
        comp_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
        f_end, eol = _scan_auth_eq_followup(s, comp_end, quoted + s[q_end:comp_end], c_dq, c_sq)
        end_pos = max(f_end if f_end >= 0 else comp_end, alt_end)
        spans.append((span_start, end_pos))
        off = max(eol if f_end >= 0 else comp_end, end_pos)
        continue
    if sep == ":":
      if alt_end <= 0 and is_qkey and s[val_start] not in ('"', "'") and s[val_start:val_start + 2] not in ('\\"', "\\'"):
        bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
        bv = s[val_start:bare_end]
        if (bv == "[REDACTED]" or bv.lower() in _BENIGN_BARE_LITERALS) and _is_json_auth_val_end(s, bare_end, "", in_dq, in_sq):
          off = bare_end
          continue
      end = _scan_to_line_or_quote_end(s, val_start, in_dq, in_sq, is_qkey)
      v = s[val_start:end].rstrip(" \t")
      if alt_end > 0 or not _is_clean_auth_redacted(v):
        end_pos = max(val_start + len(v), alt_end)
        spans.append((span_start, end_pos))
        off = max(end, end_pos)
      else:
        off = end
      continue
    end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
    first_tok, ws = s[val_start:end], end
    while ws < n and s[ws] in (" ", "\t"):
      ws += 1
    is_scheme = bool(_AUTH_SCHEME_RE.match(first_tok)) and first_tok.lower() not in _BENIGN_BARE_LITERALS
    closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq, True)
    if ws > end and ws < n and s[ws] not in ("\n", "\r") and (first_tok == "[REDACTED]" or is_scheme) and not closing_outer:
      eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
      rest = s[ws:eol].rstrip(" \t")
      if alt_end > 0 or not (first_tok.lower() in _AUTH_SCHEMES and rest == "[REDACTED]"):
        end_pos = max(ws + len(rest), alt_end)
        spans.append((span_start, end_pos))
        off = max(eol, end_pos)
      else:
        off = eol
      continue
    if ws > end and ws < n and s[ws] not in ("\n", "\r") and not closing_outer:
      f_end, eol = _scan_auth_eq_followup(s, end, first_tok, in_dq, in_sq)
      if f_end >= 0:
        end_pos = max(f_end, alt_end)
        spans.append((span_start, end_pos))
        off = max(eol, end_pos)
        continue
    bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
    v = s[val_start:bare_end]
    if (v and v != "[REDACTED]" and v.lower() not in _BENIGN_BARE_LITERALS) or alt_end > 0:
      span_end = max(bare_end, alt_end)
      spans.append((span_start, span_end))
      off = max(span_end, m.end())
    else:
      off = max(bare_end, m.end())
  return spans


def _is_kv_auth_secret(key: str, qopen: str | None, qclose: str | None, sep: str, val_q: str, val: str, check_prev: bool = True) -> bool:
  v = val.strip()
  if not v or v == "[REDACTED]":
    return False
  had_redacted = False
  if "[REDACTED]" in v:
    starts_red, chunks, pos, nv = v.startswith("[REDACTED]"), [], 0, len(v)
    while (idx := v.find("[REDACTED]", pos)) >= 0:
      p, end = idx, idx + 10
      while p > 0 and v[p - 1] in "([{":
        p -= 1
      prev_ok = (not check_prev) or p == 0 or v[p - 1] in " \t\n\r\f\v,;:=!><&?|@#$%^*~`" or (p >= 2 and v[p - 2:p] in ("\\n", "\\r", "\\t"))
      k = _skip_closers(v, end)
      next_ok = k == nv or v[k] in " \t\n\r\f\v,;:" or v[k:k + 2] in ("\\n", "\\r", "\\t")
      if not prev_ok or not next_ok:
        return True
      had_redacted = True
      chunks.extend((v[pos:idx], " "))
      pos = end
    chunks.append(v[pos:])
    parts = [p for p in _KV_SPLIT_RE.split("".join(chunks).strip()) if p]
    if starts_red:
      return bool(parts)
  else:
    parts = [p for p in _KV_SPLIT_RE.split(v) if p]
  if not parts:
    return False
  is_json_auth = key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')
  is_cred, single_part = key.startswith("creden"), len(parts) == 1 and not had_redacted
  for tok in parts:
    cands = (tok,) if "=" not in tok else (tok, *(sm.group(0) for sm in _KV_EQ_SEG_RE.finditer(tok)))
    for cand in cands:
      segs = _B64_SEG_SPLIT_RE.split(cand) if (not is_cred and any(ch in cand for ch in "._-\\")) else (cand,)
      single = single_part and len(cands) == 1 and len(segs) == 1
      for seg in segs:
        if not seg:
          continue
        if is_cred and _CRED_VAL16_RE.match(seg):
          return True
        if not is_cred and (_B64_AUTH16_RE.match(seg) or (is_json_auth and _B64_AUTH8_RE.match(seg) and (single or any(c in "0123456789+/=" for c in seg) or any(c.isupper() for c in seg[1:])))):
          return True
  return False


def _dequote_kv_forms(raw: str) -> tuple[str, str]:
  return (raw.replace('\\"', "").replace("\\'", "").replace('"', "").replace("'", ""), raw.replace('\\"', " ").replace("\\'", " ").replace('"', " ").replace("'", " "))


def _starts_red_after_quotes(s: str, pos: int) -> bool:
  n = len(s)
  while pos < n:
    if s[pos] in ('"', "'") or (s[pos].isspace() and s[pos] not in ("\n", "\r")):
      pos += 1
    elif s[pos:pos + 2] in ('\\"', "\\'"):
      pos += 2
    else:
      break
  return s.startswith("[REDACTED]", pos)


def _kv_boundary_head(s: str, q_end: int, is_cred: bool, kind: int) -> str:
  n, k, out = len(s), q_end, []
  while k < n and len(out) < 16:
    ch = s[k]
    if ch in ('"', "'"):
      k += 1
    elif s[k:k + 2] in ('\\"', "\\'"):
      k += 2
    elif ch in _WS_CHARS or s[k:k + 2] in ("\\n", "\\r", "\\t") or _KV_SPLIT_RE.match(ch) or (not is_cred and ch in "._-\\"):
      break
    else:
      out.append(ch)
      k += 1
  head = "".join(out)
  return (head + " x") if kind == 2 else head


def _kv_safe_end(s: str, scan_start: int, raw_end: int, kind: int) -> int:
  if kind != 2:
    return raw_end
  k = raw_end - 1
  while k >= scan_start:
    if k > scan_start and s[k - 1] == "\\" and s[k] in ("n", "r", "t"):
      k -= 2
    elif s[k] in ('"', "'", "\\") or _KV_SPLIT_RE.match(s[k]):
      k -= 1
    else:
      break
  found_sep = False
  while k >= scan_start:
    if k > scan_start and s[k - 1] == "\\" and s[k] in ("n", "r", "t"):
      k, found_sep = k - 2, True
      break
    if s[k] in ('"', "'") or (s[k] == "\\" and k + 1 < raw_end and s[k + 1] in ('"', "'")):
      k -= 1
      continue
    if _KV_SPLIT_RE.match(s[k]):
      k, found_sep = k - 1, True
      break
    k -= 1
  if not found_sep:
    return scan_start
  while k >= scan_start:
    if k > scan_start and s[k - 1] == "\\" and s[k] in ("n", "r", "t"):
      k -= 2
    elif s[k] in ('"', "'") or (s[k] == "\\" and k + 1 < raw_end and s[k + 1] in ('"', "'")) or _KV_SPLIT_RE.match(s[k]):
      k -= 1
    else:
      break
  return k + 1


def _kv_in_hole(holes: list[tuple[int, int]], ptr: int, pos: int) -> bool:
  if ptr >= len(holes) or pos <= holes[ptr][0]:
    return False
  if pos < holes[ptr][1]:
    return True
  idx = bisect.bisect_left(holes, (pos, 0), lo=ptr) - 1
  return idx >= ptr and holes[idx][0] < pos < holes[idx][1]


def _kv_cache_hit(bad_end: dict[tuple[int, int, bool, bool], list[Any]], key: tuple[int, int, bool, bool], val_start: int, pos: int) -> bool:
  frames = bad_end.get(key)
  if not frames:
    return False
  live, hit = [], False
  for fr in frames:
    if fr[1] <= val_start:
      continue
    live.append(fr)
    if hit or not (fr[0] <= pos < fr[1]):
      continue
    holes, ptr = fr[2], fr[3]
    while ptr < len(holes) and holes[ptr][1] <= val_start:
      ptr += 1
    fr[3] = ptr
    if not _kv_in_hole(holes, ptr, pos):
      hit = True
  bad_end[key] = live
  return hit


def _kv_cache_put(bad_end: dict[tuple[int, int, bool, bool], list[Any]], key: tuple[int, int, bool, bool], val_start: int, s: str, scan_start: int, raw_end: int, kind: int, untracked: list[tuple[int, int]] | None = None) -> None:
  safe = _kv_safe_end(s, scan_start, raw_end, kind)
  if safe <= scan_start:
    return
  holes = [(a, min(b, safe)) for a, b in (untracked or ()) if a < safe]
  cur = [fr for fr in bad_end.get(key, ()) if fr[1] > val_start]
  if not holes and any(not f[2] and f[0] <= scan_start and f[1] >= safe for f in cur):
    bad_end[key] = cur
    return
  cur.append([scan_start, safe, holes, 0])
  seen, out = set(), []
  for fr in cur:
    hl, ptr = fr[2], fr[3]
    while ptr < len(hl) and hl[ptr][1] <= val_start:
      ptr += 1
    fr[3] = ptr
    sig = (max(fr[0], val_start), fr[1], hl[ptr] if ptr < len(hl) else None)
    if sig not in seen:
      seen.add(sig)
      out.append(fr)
  bad_end[key] = out


def _scan_kv_bare_prefix(s: str, val_start: int, is_cred: bool) -> int:
  n, i = len(s), val_start
  if s[val_start] in "[(":
    return val_start
  if is_cred:
    while i < n and ((s[i].isascii() and s[i].isalnum()) or s[i] in "+/=_.-"):
      i += 1
    return i
  eq_seen = 0
  while i < n:
    c = s[i]
    if c == "=" and eq_seen < 2:
      eq_seen += 1
    elif eq_seen > 0 or not ((c.isascii() and c.isalnum()) or c in "+/"):
      break
    i += 1
  return i


def _kv_outer_quote_alt_end(s: str, orig_vs: int, orig_dq: bool, orig_sq: bool, key: str, qopen: str | None, qclose: str | None, sep: str, is_cred: bool, bad_end: dict[tuple[int, int, bool, bool], list[Any]]) -> int:
  val_q = s[orig_vs]
  kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
  quoted, q_end = _scan_quoted_value(s, orig_vs, orig_dq, orig_sq)
  if q_end < 0 or quoted is None:
    ckey = (kind, 1, False, False)
    if not _starts_red_after_quotes(s, orig_vs + 1) and _kv_cache_hit(bad_end, ckey, orig_vs, orig_vs):
      return -1
    end = _scan_to_line_or_quote_end(s, orig_vs + 1, False, False)
    d_strip, d_split = _dequote_kv_forms(s[orig_vs + 1:end])
    if _is_kv_auth_secret(key, qopen, qclose, sep, val_q, d_strip, False) or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, d_split, True):
      return end
    _kv_cache_put(bad_end, ckey, orig_vs, s, orig_vs + 1, end, kind)
    return -1
  if _is_quoted_val_end(s, q_end, val_q, orig_dq, orig_sq):
    return q_end if _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted) else -1
  q_strip, c_dq, c_sq = quoted.strip(), orig_dq and val_q != '"', orig_sq and val_q != "'"
  if q_strip.startswith("[REDACTED]") or s[q_end:q_end + 1] in ('"', "'") or (not q_strip and s[q_end:q_end + 1] != ">") or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted):
    return _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
  ckey = (kind, 0, c_dq, c_sq)
  red_suf = _starts_red_after_quotes(s, q_end + (1 if s[q_end:q_end + 1] == ">" else 0))
  if not red_suf and _kv_cache_hit(bad_end, ckey, orig_vs, q_end):
    if quoted == q_strip or not q_strip or not _is_kv_auth_secret(key, qopen, qclose, sep, val_q, q_strip + _kv_boundary_head(s, q_end, is_cred, kind), False):
      return -1
  untracked: list[tuple[int, int]] = []
  raw_end = _scan_compound_end(s, q_end, c_dq, c_sq, True, untracked=untracked)
  trim_end = _trim_val_end(s, q_end, raw_end, c_dq, c_sq)
  suffix = s[q_end:trim_end]
  d_strip, d_split = _dequote_kv_forms(suffix[1:] if suffix.startswith(">") else suffix)
  cands = ((d_strip, False), (d_split, True)) if suffix.startswith(">") else ((d_strip, False), (d_split, True), (q_strip + d_strip, False), (q_strip + " " + d_split, True))
  if any(_is_kv_auth_secret(key, qopen, qclose, sep, val_q, c, cp) for c, cp in cands):
    return trim_end
  _kv_cache_put(bad_end, ckey, orig_vs, s, q_end, raw_end, kind, untracked)
  return -1


def _find_kv_auth_spans(s: str) -> list[tuple[int, int]]:
  low = s.lower()
  if "au" + "th" not in low and "dockerconfig" + "json" not in low and "creden" + "tial" not in low:
    return []
  spans: list[tuple[int, int]] = []
  bad_end: dict[tuple[int, int, bool, bool], list[Any]] = {}
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _KV_AUTH_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    qopen, qclose, key, sep, sep_end, val_start = m.group("qopen"), m.group("qclose"), m.group("key").lower(), m.group("sep"), m.end("sep"), m.end()
    span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
    if val_start >= n or s[val_start] in ("\n", "\r"):
      off = val_start + 1
      continue
    is_cred, alt_end = key.startswith("creden"), -1
    if (s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq):
      c_dq, c_sq = False if s[val_start] == '"' else in_dq, False if s[val_start] == "'" else in_sq
      if _is_clean_close_end(s, val_start + 1, c_dq, c_sq, True):
        off = sep_end
        continue
      alt_end = _kv_outer_quote_alt_end(s, val_start, in_dq, in_sq, key, qopen, qclose, sep, is_cred, bad_end)
      val_start, in_dq, in_sq = val_start + 1, c_dq, c_sq
    quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
    if q_end >= 0 and quoted is not None:
      val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
      kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
      if _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
        hit = _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted)
        if hit or alt_end > 0:
          end_pos = max(q_end if hit else 0, alt_end)
          spans.append((span_start, end_pos))
          off = end_pos
        else:
          off = sep_end
        continue
      q_strip, c_dq, c_sq = quoted.strip(), in_dq and val_q != '"', in_sq and val_q != "'"
      if q_strip.startswith("[REDACTED]") or s[q_end:q_end + 1] in ('"', "'") or (not q_strip and s[q_end:q_end + 1] != ">") or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted):
        off = max(_trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq), alt_end)
        spans.append((span_start, off))
        continue
      ckey = (kind, 0, c_dq, c_sq)
      red_suf = _starts_red_after_quotes(s, q_end + (1 if s[q_end:q_end + 1] == ">" else 0))
      if not red_suf and _kv_cache_hit(bad_end, ckey, val_start, q_end):
        if quoted == q_strip or not q_strip or not _is_kv_auth_secret(key, qopen, qclose, sep, val_q, q_strip + _kv_boundary_head(s, q_end, is_cred, kind), False):
          if alt_end > 0:
            spans.append((span_start, alt_end))
            off = alt_end
          else:
            off = sep_end
          continue
      untracked: list[tuple[int, int]] = []
      raw_end = _scan_compound_end(s, q_end, c_dq, c_sq, True, untracked=untracked)
      trim_end = _trim_val_end(s, q_end, raw_end, c_dq, c_sq)
      suffix = s[q_end:trim_end]
      d_strip, d_split = _dequote_kv_forms(suffix[1:] if suffix.startswith(">") else suffix)
      cands = ((d_strip, False), (d_split, True)) if suffix.startswith(">") else ((d_strip, False), (d_split, True), (q_strip + d_strip, False), (q_strip + " " + d_split, True))
      hit = any(_is_kv_auth_secret(key, qopen, qclose, sep, val_q, c, cp) for c, cp in cands)
      if hit or alt_end > 0:
        end_pos = max(trim_end if hit else 0, alt_end)
        spans.append((span_start, end_pos))
        off = end_pos
      else:
        _kv_cache_put(bad_end, ckey, val_start, s, q_end, raw_end, kind, untracked)
        off = sep_end
      continue
    if s[val_start] in ('"', "'") or s[val_start:val_start + 2] in ('\\"', "\\'"):
      step = 2 if s[val_start] == "\\" else 1
      val_q = s[val_start:val_start + 2] if step == 2 else s[val_start]
      kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
      ckey = (kind, 1, in_dq, in_sq)
      if not _starts_red_after_quotes(s, val_start + step) and _kv_cache_hit(bad_end, ckey, val_start, val_start):
        if alt_end > 0:
          spans.append((span_start, alt_end))
          off = alt_end
        else:
          off = sep_end
        continue
      end = _scan_to_line_or_quote_end(s, val_start + step, in_dq, in_sq)
      d_strip, d_split = _dequote_kv_forms(s[val_start + step:end])
      hit = _is_kv_auth_secret(key, qopen, qclose, sep, val_q, d_strip, False) or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, d_split, True)
      if hit or alt_end > 0:
        end_pos = max(end if hit else 0, alt_end)
        spans.append((span_start, end_pos))
        off = end_pos
      else:
        _kv_cache_put(bad_end, ckey, val_start, s, val_start + step, end, kind)
        off = sep_end
      continue
    if s.startswith("[REDACTED]", val_start):
      bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
      hit = alt_end > 0 or _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end])
      span_end = max(bare_end, alt_end) if hit else bare_end
      if hit:
        spans.append((span_start, span_end))
      off = span_end if hit else sep_end
      continue
    ch0, kind = s[val_start], 1 if is_cred else 0
    if not ((ch0.isascii() and ch0.isalnum()) or ch0 in ("+=_-[(" if is_cred else "+/_-[(")):
      if alt_end > 0:
        spans.append((span_start, alt_end))
        off = alt_end
      else:
        off = sep_end
      continue
    i = _scan_kv_bare_prefix(s, val_start, is_cred)
    if s[val_start:i].lower() in ("http", "https") and s[i:i + 3] == "://":
      if alt_end > 0:
        spans.append((span_start, alt_end))
        off = alt_end
      else:
        off = sep_end
      continue
    ext_bare = i < n and ch0 not in "[(" and (s[i] in (".", ":", "=", "-", "_") or (i > val_start and s[i - 1] == "=" and ((s[i].isascii() and s[i].isalnum()) or s[i] in "+/")))
    if ext_bare:
      if _kv_cache_hit(bad_end, (kind, 2, in_dq, in_sq), val_start, val_start):
        if alt_end > 0:
          spans.append((span_start, alt_end))
          off = alt_end
        else:
          off = sep_end
        continue
      while i < n and ((s[i].isascii() and s[i].isalnum()) or s[i] in "+/=_.:-"):
        i += 1
    if ch0 in "[(" or (i < n and s[i] in ('"', "'", "[", "(", "\\") and s[i:i + 2] not in ("\\n", "\\r")):
      ckey = (kind, 0, in_dq, in_sq)
      if _kv_cache_hit(bad_end, ckey, val_start, val_start):
        if alt_end > 0:
          spans.append((span_start, alt_end))
          off = alt_end
        else:
          off = sep_end
        continue
      untracked = []
      raw_end = _scan_compound_end(s, val_start, in_dq, in_sq, False, untracked=untracked)
      bare_end = _trim_val_end(s, val_start, raw_end, in_dq, in_sq)
      if (ch0 == "[" and bare_end < raw_end and s[bare_end] == "]") or (ch0 == "(" and bare_end < raw_end and s[bare_end] == ")"):
        bare_end += 1
      d_strip, d_split = _dequote_kv_forms(s[val_start:bare_end])
      cands = ((s[val_start:i], True), (d_strip, False), (d_split, True)) if i > val_start else ((d_strip, False), (d_split, True))
      hit = any(_is_kv_auth_secret(key, qopen, qclose, sep, "", c, cp) for c, cp in cands)
      if hit or alt_end > 0:
        end_pos = max(bare_end if hit else 0, alt_end)
        spans.append((span_start, end_pos))
        off = end_pos
      else:
        _kv_cache_put(bad_end, ckey, val_start, s, val_start, raw_end, kind, untracked)
        if ext_bare:
          _kv_cache_put(bad_end, (kind, 2, in_dq, in_sq), val_start, s, val_start, i, kind)
        off = sep_end
      continue
    bare_end = _trim_val_end(s, val_start, i, in_dq, in_sq)
    hit = _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end])
    if hit or alt_end > 0:
      end_pos = max(bare_end if hit else 0, alt_end)
      spans.append((span_start, end_pos))
      off = end_pos
    else:
      if ext_bare:
        _kv_cache_put(bad_end, (kind, 2, in_dq, in_sq), val_start, s, val_start, i, kind)
      off = sep_end
  return spans


def _scan_bearer_followup(s: str, cur_end: int, in_dq: bool, in_sq: bool) -> tuple[bool, int]:
  n = len(s)
  while True:
    ws = cur_end
    while ws < n and s[ws] in (" ", "\t"):
      ws += 1
    closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq, True)
    if not (ws > cur_end and ws < n and s[ws] not in ("\n", "\r") and not closing_outer):
      return False, cur_end
    if s[ws] in ('"', "'") or s[ws:ws + 2] in ('\\"', "\\'"):
      q2, q2_end = _scan_quoted_value(s, ws, in_dq, in_sq)
      if q2_end >= 0 and q2 is not None:
        q2_q = s[ws:ws + 2] if s[ws] == "\\" else s[ws]
        if _is_quoted_val_end(s, q2_end, q2_q, in_dq, in_sq):
          q2s = q2.strip()
          if not q2s or q2s == "[REDACTED]":
            cur_end = q2_end
            continue
          return True, q2_end
        c_dq, c_sq = in_dq and q2_q != '"', in_sq and q2_q != "'"
        return True, _trim_val_end(s, q2_end, _scan_compound_end(s, q2_end, c_dq, c_sq, True), c_dq, c_sq)
      return True, _scan_to_line_or_quote_end(s, ws + (2 if s[ws] == "\\" else 1), in_dq, in_sq)
    end2 = _scan_compound_end(s, ws, in_dq, in_sq, False)
    bare2 = _trim_val_end(s, ws, end2, in_dq, in_sq)
    tok2 = s[ws:bare2]
    if tok2 == "[REDACTED]":
      cur_end = end2
      continue
    if _BEARER_TOK_RE.match(tok2) or (tok2.startswith("[REDACTED]") and tok2 != "[REDACTED]") or (len(tok2) >= 12 and ('"' in tok2 or "'" in tok2)):
      return True, bare2
    return False, cur_end


def _find_bearer_spans(s: str) -> list[tuple[int, int]]:
  if "bear" + "er" not in s.lower():
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _BEARER_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    span_start, val_start = m.start(), m.end()
    if val_start >= n or s[val_start] in ("\n", "\r"):
      off = val_start + 1
      continue
    alt_end = -1
    if (s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq):
      c_dq, c_sq = False if s[val_start] == '"' else in_dq, False if s[val_start] == "'" else in_sq
      if _is_clean_close_end(s, val_start + 1, c_dq, c_sq, True):
        off = val_start + 1
        continue
      alt_end = _outer_quote_alt_end(s, val_start, in_dq, in_sq, "bearer", "", _scan_bearer_followup)
      val_start, in_dq, in_sq = val_start + 1, c_dq, c_sq
    if s[val_start] in ('"', "'") or s[val_start:val_start + 2] in ('\\"', "\\'"):
      quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
      if q_end >= 0 and quoted is not None:
        val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
        prose_stop = False
        clean_end = _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq)
        if not clean_end and q_end < n and s[q_end] in ("`", ".", "!", "?"):
          clean_end = _is_quoted_val_end(s, q_end + 1, val_q, in_dq, in_sq)
          prose_stop = clean_end
        if clean_end:
          qs = quoted.strip()
          if (not qs or qs == "[REDACTED]") and not prose_stop:
            hit, end_pos = _scan_bearer_followup(s, q_end, in_dq, in_sq)
            if hit or alt_end > 0:
              end_pos = max(end_pos if hit else 0, alt_end)
              spans.append((span_start, end_pos))
            off = end_pos
            continue
          end_pos = max(q_end, alt_end)
          if (qs and qs != "[REDACTED]") or alt_end > 0:
            spans.append((span_start, end_pos))
          off = end_pos
          continue
        c_dq, c_sq = in_dq and val_q != '"', in_sq and val_q != "'"
        trim_end = max(_trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq), alt_end)
        while trim_end - val_start >= 6 and s[trim_end - 6:trim_end].lower() == "bear" + "er":
          hit, end_pos = _scan_bearer_followup(s, trim_end, c_dq, c_sq)
          if not hit or end_pos <= trim_end:
            break
          trim_end = end_pos
        spans.append((span_start, trim_end))
        off = trim_end
        continue
      step = 2 if s[val_start] == "\\" else 1
      end = _scan_to_line_or_quote_end(s, val_start + step, in_dq, in_sq)
      inner = s[val_start + step:end].strip()
      if (inner and inner != "[REDACTED]") or alt_end > 0:
        end_pos = max(end, alt_end)
        spans.append((span_start, end_pos))
        off = end_pos
      else:
        off = val_start + 1
      continue
    end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
    bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
    if alt_end > 0:
      end_pos = max(bare_end, alt_end)
      while end_pos - val_start >= 6 and s[end_pos - 6:end_pos].lower() == "bear" + "er":
        hit, nxt_end = _scan_bearer_followup(s, end_pos, in_dq, in_sq)
        if not hit or nxt_end <= end_pos:
          break
        end_pos = nxt_end
      spans.append((span_start, end_pos))
      off = end_pos
      continue
    prose_end = bare_end - 1 if (bare_end > val_start and s[bare_end - 1] in ("`", ".", "!", "?") and (bare_end == end or s[bare_end] in (",", ";", ")", "]", "}", '"', "'"))) else bare_end
    v = s[val_start:prose_end]
    if v == "[REDACTED]":
      if prose_end == end:
        hit, end_pos = _scan_bearer_followup(s, end, in_dq, in_sq)
        if hit:
          spans.append((span_start, end_pos))
        off = end_pos
        continue
      off = end
      continue
    if (v.startswith("[REDACTED]") and v != "[REDACTED]") or _BEARER_TOK_RE.match(v) or (len(v) >= 12 and ('"' in v or "'" in v)):
      while bare_end - val_start >= 6 and s[bare_end - 6:bare_end].lower() == "bear" + "er":
        hit, end_pos = _scan_bearer_followup(s, bare_end, in_dq, in_sq)
        if not hit or end_pos <= bare_end:
          break
        bare_end = end_pos
      spans.append((span_start, bare_end))
      off = bare_end
      continue
    off = m.end()
  return spans


def _is_cli_flag_secret(line: str, val_start: int, val_end: int, in_dq: bool, in_sq: bool, mode: str) -> bool:
  val = line[val_start:_trim_val_end(line, val_start, val_end, in_dq, in_sq)]
  red_vals = ("[REDACTED]", '"[REDACTED]"', "'[REDACTED]'", '\\"[REDACTED]\\"', "\\'[REDACTED]\\'")
  if not val or val in red_vals:
    return False
  if not mode:
    return True
  inner = val[2:-2] if len(val) >= 4 and val[:2] in ('\\"', "\\'") and val[-2:] == val[:2] else (val[1:-1] if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'") else val)
  if mode == "lftp":
    if "," not in inner:
      return False
    _, pw = inner.split(",", 1)
    return bool(pw) and pw not in red_vals
  if mode == "cookie":
    if "[REDACTED]" in val:
      return True
    parts = val.split("=")
    return len(parts) > 1 and any(parts[i].strip("\"'\\ \t") and parts[i + 1].strip("\"'\\ \t") for i in range(len(parts) - 1))
  if mode == "openssl":
    if inner[:5].lower() == "pa" + "ss:":
      return inner[5:] != "[REDACTED]"
    return val[:6].lower() in ('"pa' + "ss:", "'pa" + "ss:") or val[:7].lower() in ('\\"pa' + "ss:", "\\'pa" + "ss:")
  m = _USER_CRED_VAL_RE.match(val)
  if m is None:
    return False
  q, rest = m.group("q"), m.group("rest")
  if not rest:
    return False
  if q:
    return rest not in (q, "\\" + q, "[REDACTED]" + q, "[REDACTED]\\" + q)
  return rest not in red_vals


def _find_cli_flag_secret_spans(s: str) -> list[tuple[int, int]]:
  spans: list[tuple[int, int]] = []
  off = 0
  for line in s.split("\n"):
    low = line.lower()
    for needles, tool_re, flag_re, mode in _CLI_FLAG_SPECS:
      if not any(nd in low for nd in needles):
        continue
      if mode == "cookie" and "=" not in line and "[REDACTED]" not in line:
        continue
      if mode == "userpass" and ":" not in line and "%" not in line:
        continue
      if mode == "lftp" and "," not in line:
        continue
      pos, qpos, in_dq, in_sq = 0, 0, False, False
      if tool_re is None:
        while pos < len(line):
          cand = flag_re.search(line, pos)
          if cand is None:
            break
          if cand.end() < len(line) and line[cand.end()] == "-" and flag_re.match(line, cand.end()) is not None:
            pos = cand.end()
            continue
          if mode == "userpass" and _USER_CRED_VAL_RE.match(line[cand.end():cand.end() + 300]) is None:
            pos = cand.end()
            continue
          qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
          v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False, False, False)
          if _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode):
            end = _trim_val_end(line, cand.end(), v_end, in_dq, in_sq) if mode else v_end
            spans.append((off + cand.start(), off + end))
            pos = max(end, cand.end() + 1)
          else:
            pos = cand.end() if (mode == "userpass" or (mode == "cookie" and cand.end() < len(line) and line[cand.end()] == "-" and "=" not in line[cand.end():v_end])) else max(v_end, cand.end() + 1)
        continue
      while pos < len(line):
        tm = tool_re.search(line, pos)
        if tm is None:
          break
        fpos, fm, fm_end = tm.end(), None, -1
        while fpos < len(line):
          cand = flag_re.search(line, fpos)
          if cand is None:
            break
          if cand.end() > 0 and line[cand.end() - 1].isspace() and flag_re.match(line, cand.end() - 1) is not None:
            fpos = cand.end() - 1
            continue
          qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
          v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False, False, False)
          if not _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode):
            fpos = max(v_end, cand.end() + 1)
            continue
          fm, fm_end = cand, v_end
          break
        if fm is None:
          break
        cur_tm = tm
        while True:
          ntm = tool_re.search(line, cur_tm.end(), fm.start())
          if ntm is None:
            break
          cur_tm = ntm
        span_start, span_end, span_q, fpos = cur_tm.start(), fm_end, (qpos, in_dq, in_sq), fm_end
        while fpos < len(line):
          nfm = flag_re.search(line, fpos)
          if nfm is None or tool_re.search(line, fpos, nfm.start()) is not None:
            break
          if nfm.end() > 0 and line[nfm.end() - 1].isspace() and flag_re.match(line, nfm.end() - 1) is not None:
            fpos = nfm.end() - 1
            continue
          qpos, in_dq, in_sq = _advance_quote_state(line, qpos, nfm.end(), in_dq, in_sq)
          nv_end = _scan_compound_end(line, nfm.end(), in_dq, in_sq, False, False, False)
          if _is_cli_flag_secret(line, nfm.end(), nv_end, in_dq, in_sq, mode):
            span_end, span_q = nv_end, (qpos, in_dq, in_sq)
          fpos = max(nv_end, nfm.end() + 1)
        spans.append((off + span_start, off + span_end))
        qpos, in_dq, in_sq = span_q
        pos = span_end
    off += len(line) + 1
  return spans


def _is_orphan_pem_close_match(s: str, start: int, end: int) -> bool:
  m = s[start:end]
  if KEY_BLOCK_CLOSE_RE.fullmatch(m): return True
  up = m.upper()
  bounded = up.startswith(_PEM_DASHES) and up.endswith(_PEM_DASHES)
  inner = up[len(_PEM_DASHES):-len(_PEM_DASHES)] if bounded else up.lstrip("-\u2013\u2014\u2212 \t").rstrip("-\u2013\u2014\u2212 \t")
  if not bounded and not up.startswith(_PEM_DASHES) and start > 0 and s[start - 1].isalnum() and m[0] not in "\u2013\u2014\u2212": return False
  if not inner.startswith("E" + "ND "): return False
  label = inner[4:].strip()
  if not label or not all((c.isascii() and c.isalnum()) or c == " " for c in label): return False
  if any(label == suf or label.endswith(" " + suf) for suf in (_PRIV_KEY_LABEL, _PRIV_KEY_LABEL + " BLOCK")): return True
  return bounded and any(label == suf or label.endswith(" " + suf) for suf in _ORPHAN_PEM_CLOSE_SUFFIXES)

def _find_orphan_close_matches(s: str, region_start: int, region_end: int) -> list[tuple[int, int]]:
  matches: list[tuple[int, int]] = []
  off = region_start
  while off < region_end:
    m = _PEM_CLOSE_CANDIDATE_RE.search(s, off, region_end)
    if m is None: break
    if _is_orphan_pem_close_match(s, m.start(), m.end()): matches.append((m.start(), m.end())); off = m.end()
    else: off = m.start() + 3
  return matches

def _is_pgp_checksum(s: str) -> bool: return len(s) == 5 and s[0] == "=" and all(c in _B64_CHARS for c in s[1:])

def _is_valid_b64(s: str) -> bool:
  stripped = s.rstrip("=")
  return len(s) - len(stripped) <= 2 and bool(stripped) and all(c in _B64_CHARS for c in stripped)

def _scan_b64_flags(s: str) -> tuple[bool, bool, bool, bool, bool, bool, bool, bool, bool, bool]:
  up = lo = in_up = mid_up = adj_up = dig = plus = slash = eq = up_after = prev_up = False
  for i, c in enumerate(s):
    is_up = "A" <= c <= "Z"
    if is_up:
      up, in_up = True, in_up or i > 0
      mid_up = mid_up or (i > 0 and s[i - 1] not in "/+")
      adj_up = adj_up or prev_up
      up_after = up_after or (i > 0 and ("a" <= s[i - 1] <= "z" or "0" <= s[i - 1] <= "9"))
    elif "a" <= c <= "z": lo = True
    elif "0" <= c <= "9": dig = True
    elif c == "+": plus = True
    elif c == "/": slash = True
    elif c == "=": eq = True
    prev_up = is_up
  return (up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after)

def _is_strong_pem_b64(s: str) -> bool:
  if _is_pgp_checksum(s): return True
  n = len(s)
  if n < 4 or not _is_valid_b64(s): return False
  up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after = _scan_b64_flags(s)
  has_l = up or lo
  if s[0] == "/": return bool(up and lo and dig and (n >= 16 if eq else (n >= 48 and (plus or up_after))))
  if eq: return (n >= 16 and has_l) or (n >= 8 and up and lo and dig) or (not slash and not plus and (has_l or dig))
  if slash or plus: return bool(up and lo and (adj_up or mid_up) and (n >= 24 or (n >= 16 and n % 4 == 0 and dig)))
  if all(c in _HEX_LOWER_CHARS for c in s): return False
  if n >= 32: return has_l
  if n >= 16: return (up and lo) or (dig and has_l)
  if n >= 8: return (in_up and lo) or (dig and has_l)
  return n % 4 == 0 and up and lo and dig

def _classify_pem_line(raw: str) -> int:
  s = raw.replace("\x00", "").strip()
  if not s: return _PEM_BLANK
  if ":" in s:
    k, v = s.split(":", 1)
    if v.strip() and k.strip().lower() in _PEM_HEADER_KEYS: return _PEM_HEADER
  if _is_strong_pem_b64(s): return _PEM_BASE64
  if 4 <= len(s) <= 76 and _is_valid_b64(s):
    up, lo, _, _, _, dig, plus, slash, eq, up_after = _scan_b64_flags(s)
    has_l = up or lo
    if s[0] == "/":
      if eq and (has_l or dig): return _PEM_SHORT_TAIL
      if up and lo and dig and (s.count("/") == 1 or plus or (len(s) >= 16 and up_after)): return _PEM_SHORT_TAIL
    elif not (slash and (not has_l or (not up and s.count("/") >= 2))): return _PEM_SHORT_TAIL
  return _PEM_NONE

def _scan_orphan_pem_tail_idx(prev_lines: list[tuple[int, str]]) -> int:
  n, start, k = len(prev_lines), len(prev_lines), len(prev_lines) - 1
  while k >= 0:
    kind = _classify_pem_line(prev_lines[k][1])
    if kind == _PEM_BASE64: start, k = k, k - 1; continue
    at_tail = k == n - 1 or (k == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
    if kind == _PEM_SHORT_TAIL and at_tail and k > 0 and _classify_pem_line(prev_lines[k - 1][1]) in (_PEM_BASE64, _PEM_HEADER): start, k = k, k - 1; continue
    break
  if k > 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_BLANK and _classify_pem_line(prev_lines[k - 1][1]) == _PEM_HEADER: start, k = k, k - 1
  while k >= 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_HEADER: start, k = k, k - 1
  return start

def _has_matching_non_private_pem_open(s: str, c_start: int, c_end: int, min_offset: int) -> bool:
  tok = s[c_start:c_end]
  if KEY_BLOCK_CLOSE_RE.fullmatch(tok): return False
  up = tok.upper()
  if not up.startswith(_PEM_END.upper()) or not up.endswith(_PEM_DASHES) or c_start <= min_offset: return False
  label = up[len(_PEM_END):-len(_PEM_DASHES)].strip()
  return bool(label and _PRIV_KEY_LABEL not in label and (_PEM_BEG + " " + label + _PEM_DASHES).upper() in s[max(0, min_offset):c_start].upper())

def _prefixed_pem_line_start(seg: str) -> tuple[int, int]:
  eq_end = len(seg.rstrip(" \t\r\x00").rstrip("="))
  for delim in ('"', "'", ":", "="):
    idx = seg.rfind(delim, 0, eq_end if delim == "=" else len(seg))
    if idx >= 0:
      rest = seg[idx + 1:]
      kind = _classify_pem_line(rest)
      if kind in (_PEM_BASE64, _PEM_HEADER): return idx + 1 + (len(rest) - len(rest.lstrip(" \t\r\x00"))), kind
  last_non_ws = len(seg.rstrip(" \t\r\x00")) - 1
  cur = seg.rfind(":") if last_non_ws >= 0 else -1
  while cur > 0:
    prev = seg.rfind(":", 0, cur)
    if prev < 0: break
    if cur < last_non_ws and seg[prev + 1:cur].replace("\x00", "").strip().lower() in _PEM_HEADER_KEYS:
      cand = seg[prev + 1:cur]
      return prev + 1 + (len(cand) - len(cand.lstrip(" \t\r\x00"))), _PEM_HEADER
    cur = prev
  return -1, _PEM_NONE

def _orphan_pem_prev_start(prev_lines: list[tuple[int, str]], m_start: int) -> int:
  n, tail_idx = len(prev_lines), _scan_orphan_pem_tail_idx(prev_lines)
  start_off = prev_lines[tail_idx][0] if tail_idx < n else m_start
  if tail_idx > 0:
    b_off, b_seg = prev_lines[tail_idx - 1]
    p_idx, p_kind = _prefixed_pem_line_start(b_seg)
    if p_kind in (_PEM_BASE64, _PEM_HEADER):
      return b_off + p_idx
    if tail_idx > 1:
      b_kind = _classify_pem_line(b_seg)
      at_tail = tail_idx - 1 == n - 1 or (tail_idx - 1 == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
      if (b_kind == _PEM_SHORT_TAIL and at_tail) or (b_kind == _PEM_BLANK and tail_idx < n):
        p_off, p_seg = prev_lines[tail_idx - 2]
        p_idx, p_kind = _prefixed_pem_line_start(p_seg)
        if p_kind == _PEM_HEADER or (b_kind == _PEM_SHORT_TAIL and p_kind == _PEM_BASE64):
          return p_off + p_idx
  return start_off


def _orphan_pem_escaped_nl_start(s: str, m_start: int, min_offset: int) -> int:
  parts = s[min_offset:m_start].split("\\n")
  if len(parts) <= 1:
    return m_start
  prev_lines: list[tuple[int, str]] = []
  off = min_offset
  for seg in parts[:-1]:
    prev_lines.append((off, seg[:-2] if seg.endswith("\\r") else seg))
    off += len(seg) + 2
  prev_lines = prev_lines[-_MAX_ORPHAN_PEM_LOOKBACK_LINES:]
  start_off = _orphan_pem_prev_start(prev_lines, m_start)
  if start_off < m_start:
    return start_off
  last_raw = parts[-1]
  last_clean = last_raw[:-2] if last_raw.endswith("\\r") else last_raw
  if _classify_pem_line(last_clean) == _PEM_BASE64:
    stripped = last_raw.lstrip(" \t\r\x00")
    return m_start - len(stripped) if stripped else off
  p_idx, p_kind = _prefixed_pem_line_start(last_clean)
  return off + p_idx if p_kind == _PEM_BASE64 else m_start


def _orphan_pem_span_start(s: str, m_start: int, min_offset: int) -> int:
  nl = s.rfind("\n", min_offset, m_start)
  line_start = min_offset if nl < 0 else nl + 1
  prev_lines: list[tuple[int, str]] = []
  end = line_start
  while end > min_offset and len(prev_lines) < _MAX_ORPHAN_PEM_LOOKBACK_LINES:
    pnl = s.rfind("\n", min_offset, end - 1)
    start = min_offset if pnl < 0 else pnl + 1
    raw = s[start:end - 1]
    prev_lines.append((start, raw[:-1] if raw.endswith("\r") else raw))
    end = start
  prev_lines.reverse()
  start_off = _orphan_pem_prev_start(prev_lines, m_start)
  if start_off < m_start:
    return start_off
  esc_start = _orphan_pem_escaped_nl_start(s, m_start, line_start)
  if esc_start < m_start:
    return esc_start
  prefix = s[line_start:m_start]
  if _classify_pem_line(prefix) == _PEM_BASE64:
    stripped = prefix.lstrip(" \t\r\x00")
    return m_start - len(stripped) if stripped else line_start
  p_idx, p_kind = _prefixed_pem_line_start(prefix)
  return line_start + p_idx if p_kind == _PEM_BASE64 else m_start


def _find_pem_spans(s: str) -> list[tuple[int, int]]:
  if _PEM_DASHES not in s and "key" not in s.lower(): return []
  spans: list[tuple[int, int]] = []
  pos, n = 0, len(s)
  while pos < n:
    m_open = KEY_BLOCK_OPEN_RE.search(s, pos)
    orphan_min = pos
    for c_start, c_end in _find_orphan_close_matches(s, pos, m_open.start() if m_open is not None else n):
      if not _has_matching_non_private_pem_open(s, c_start, c_end, orphan_min): spans.append((_orphan_pem_span_start(s, c_start, orphan_min), c_end))
      orphan_min = c_end
    if m_open is None: break
    m_close = KEY_BLOCK_CLOSE_RE.search(s, m_open.end())
    end = m_close.end() if m_close is not None else n
    spans.append((m_open.start(), end))
    pos = end
  return spans

def _apply_redaction_spans(s: str, spans: list[tuple[int, int]]) -> str:
  if not spans: return s
  merged: list[tuple[int, int]] = []
  for start, end in sorted(spans):
    if merged and start <= merged[-1][1]: merged[-1] = (merged[-1][0], max(merged[-1][1], end))
    else: merged.append((start, end))
  out: list[str] = []
  pos = 0
  for start, end in merged: out.extend((s[pos:start], "[REDACTED]")); pos = end
  out.append(s[pos:])
  return "".join(out)

def _pat_may_match(pat: re.Pattern[str], text: str, low_cache: list[str | None]) -> bool:
  spec = _PAT_PREFILTER.get(pat)
  if spec is None: return True
  needles, ci = spec
  if not ci: return any(n in text for n in needles)
  if low_cache[0] is None: low_cache[0] = text.lower()
  return any(n in low_cache[0] for n in needles)

def _find_secret_spans(s: str, patterns: list[re.Pattern[str]]) -> list[tuple[int, int]]:
  spans = _find_pem_spans(s) + _find_cred_assign_spans(s) + _find_auth_spans(s) + _find_cookie_spans(s) + _find_kv_auth_spans(s) + _find_bearer_spans(s) + _find_cli_flag_secret_spans(s)
  low_cache: list[str | None] = [None]
  for pat in patterns:
    if _pat_may_match(pat, s, low_cache):
      spans.extend((m.start(), m.end()) for m in pat.finditer(s) if m.start() < m.end())
  return spans

def redact_key_blocks(text: str) -> str:
  """Linear state-machine redactor for PEM/PGP key blocks and orphan PEM tails."""
  spans = _find_pem_spans(text)
  return _apply_redaction_spans(text, spans) if spans else text

def redact_text(text: str, patterns: list[re.Pattern[str]]) -> str:
  out = redact_key_blocks(text)
  spans = _find_cred_assign_spans(out) + _find_auth_spans(out) + _find_cookie_spans(out) + _find_kv_auth_spans(out) + _find_bearer_spans(out) + _find_cli_flag_secret_spans(out)
  low_cache: list[str | None] = [None]
  for pat in patterns:
    if _pat_may_match(pat, out, low_cache):
      spans.extend((m.start(), m.end()) for m in pat.finditer(out) if m.start() < m.end())
  if "\x00" in out:
    idx_map = [i for i, ch in enumerate(out) if ch != "\x00"]
    nul_stripped = "".join(out[i] for i in idx_map)
    spans.extend((idx_map[s], idx_map[e - 1] + 1) for s, e in _find_secret_spans(nul_stripped, patterns) if s < e <= len(idx_map))
    spans.extend(_find_secret_spans(out.replace("\x00", " "), patterns))
  return _apply_redaction_spans(out, spans) if spans else out

def is_sensitive_unredacted_pair(key: Any, val: Any) -> bool:
  if not isinstance(key, str) or val is None or isinstance(val, bool) or val in ("", "[REDACTED]", [], (), {}):
    return False
  cands = (key, key.strip(), key.replace("\x00", ""), key.replace("\x00", "").strip(), key.replace("\x00", " ").strip()) if ("\x00" in key or key != key.strip()) else (key,)
  low = next((c.lower() for c in cands if c and SENSITIVE_KEY_RE.match(c)), "")
  if not low or low in _PROSE_COMPOUND_KEYS:
    return False
  if isinstance(val, str):
    return not ("api" not in low and _is_numeric_token_metric_key(low) and _is_json_metric_number(val))
  if isinstance(val, (int, float)):
    return not ("api" not in low and _is_numeric_token_metric_key(low) and _is_json_metric_number(str(val)))
  return True

def redact_obj(obj: Any, patterns: list[re.Pattern[str]]) -> Any:
  if isinstance(obj, str):
    return redact_text(obj, patterns)
  if not isinstance(obj, (list, tuple, dict)):
    return obj
  root_box: list[Any] = [None]
  stack: list[tuple[Any, Any, Any, bool, bool]] = [(root_box, 0, obj, False, False)]
  while stack:
    parent, slot, val, is_dict, raw_done = stack.pop()
    if raw_done:
      res: Any = val
    elif isinstance(val, str):
      res = redact_text(val, patterns)
    elif isinstance(val, (list, tuple)):
      res = [None] * len(val)
      for idx in range(len(val) - 1, -1, -1):
        stack.append((res, idx, val[idx], False, False))
    elif isinstance(val, dict):
      res = {}
      for k, v in reversed(list(val.items())):
        rk = redact_text(k, patterns) if isinstance(k, str) else k
        if is_sensitive_unredacted_pair(k, v):
          stack.append((res, rk, "[REDACTED]", True, True))
        else:
          stack.append((res, rk, v, True, False))
    else:
      res = val
    if is_dict:
      if slot in parent and type(parent[slot]) is int and type(res) is int:
        parent[slot] = parent[slot] + res
      else:
        parent[slot] = res
    else:
      parent[slot] = res
  return root_box[0]

def find_secret_matches(text: str, patterns: list[re.Pattern[str]]) -> list[int]:
  variants = [text, text.replace("\x00", ""), text.replace("\x00", " ")] if "\x00" in text else [text]
  hits: list[int] = []
  if any(_find_pem_spans(v) for v in variants): hits.append(1)
  if any(_find_cred_assign_spans(v) or _find_auth_spans(v) or _find_cookie_spans(v) or _find_kv_auth_spans(v) or _find_bearer_spans(v) or _find_cli_flag_secret_spans(v) for v in variants): hits.append(2)
  low_caches: list[list[str | None]] = [[None] for _ in variants]
  for idx, pat in enumerate(patterns, start=3):
    if any(_pat_may_match(pat, v, lc) and pat.search(v) for v, lc in zip(variants, low_caches)): hits.append(idx)
  return hits


def _error_envelope(
    errors: list[str],
    warnings: list[str] | None = None,
    counts: dict[str, int] | None = None,
) -> dict[str, Any]:
  return {
      "ok": False,
      "error": errors[0] if errors else "Validation failed",
      "error_count": len(errors),
      "errors": errors,
      "warnings": [] if warnings is None else warnings,
      "counts": {} if counts is None else counts,
  }


def _emit_json(
    payload: dict[str, Any],
    patterns: list[re.Pattern[str]],
    *,
    indent: int | None = None,
) -> None:
  print(json.dumps(redact_obj(payload, patterns), indent=indent))


def sanitized_git_env() -> dict[str, str]:
  env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
  env["GIT_CONFIG_GLOBAL"] = "/dev/null"
  env["GIT_CONFIG_NOSYSTEM"] = "1"
  env["GIT_TERMINAL_PROMPT"] = "0"
  env["GIT_NO_LAZY_FETCH"] = "1"
  return env


def _is_within(path: Path, base: Path) -> bool:
  try:
    path.relative_to(base)
    return True
  except ValueError:
    return False


def _git_forbidden_bases(cwd: Path, extra_bases: list[Path] | None = None) -> list[Path]:
  bases: list[Path] = []
  resolved = cwd.resolve()
  bases.append(resolved)
  cur = resolved
  for _ in range(64):
    if (cur / ".git").exists():
      if cur not in bases:
        bases.append(cur)
      break
    if cur.parent == cur:
      break
    cur = cur.parent
  if extra_bases:
    for b in extra_bases:
      rb = b.resolve()
      if rb not in bases:
        bases.append(rb)
  return bases


def resolve_host_tool(name: str, forbidden_bases: list[Path]) -> str | None:
  found = shutil.which(name)
  if (
      not found
      or _has_control_chars(found)
      or found.startswith("~")
      or not os.path.isabs(found)
  ):
    return None
  norm_abs = os.path.abspath(found)
  raw_abs = Path(norm_abs)
  try:
    resolved = Path(found).resolve()
    resolved_norm = raw_abs.resolve()
  except (OSError, ValueError, RuntimeError):
    return None
  candidates = (resolved, raw_abs, resolved_norm)
  for base in forbidden_bases:
    try:
      resolved_base = base.resolve()
    except (OSError, ValueError, RuntimeError):
      return None
    base_abs = Path(os.path.abspath(str(base)))
    if any(
        _is_within(cand, b)
        for cand in candidates
        for b in (resolved_base, base_abs)
    ):
      return None
  return norm_abs


def discover_git_filter_overrides(
    git_bin: str, cwd: Path, env: dict[str, str], timeout: int = 15
) -> tuple[list[str], str | None]:
  try:
    proc = subprocess.run(
        [
            git_bin,
            "--no-optional-locks",
            "config",
            "--includes",
            "--name-only",
            "-z",
            "--get-regexp",
            GIT_FILTER_KEY_RE,
        ],
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=env,
    )
  except (OSError, subprocess.TimeoutExpired) as exc:
    return [], f"git filter config discovery failed: {exc}"
  if proc.returncode == 1:
    return [], None
  if proc.returncode != 0:
    return [], f"git filter config discovery failed (rc={proc.returncode}): {proc.stderr.strip()}"
  overrides: list[str] = []
  seen_prefixes: set[str] = set()
  for key in sorted(set(k.strip() for k in proc.stdout.split("\x00") if k.strip())):
    if "=" in key or "\n" in key or "\r" in key:
      return [], f"Refusing unsafe git filter config key: {key!r}"
    overrides.extend(["-c", f"{key}="])
    prefix = key.rsplit(".", 1)[0]
    if prefix not in seen_prefixes:
      seen_prefixes.add(prefix)
      overrides.extend(["-c", f"{prefix}.required=false"])
  return overrides, None


def git_run(args: list[str], cwd: Path, timeout: int = 20) -> tuple[int, str]:
  git_bin = resolve_host_tool("git", _git_forbidden_bases(cwd))
  if not git_bin:
    return 127, ""
  env = sanitized_git_env()
  extra_flags: list[str] = []
  if args and args[0] in {"status", "diff"}:
    extra_flags, ferr = discover_git_filter_overrides(
        git_bin, cwd, env, timeout=min(timeout, 15)
    )
    if ferr:
      return 128, ""
  try:
    proc = subprocess.run(
        [git_bin, *GIT_SAFE_FLAGS, *extra_flags, *args],
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=env,
    )
    return proc.returncode, proc.stdout
  except (OSError, subprocess.TimeoutExpired):
    return 127, ""


def detect_git_top(root: Path) -> Path | None:
  rc, out = git_run(["rev-parse", "--show-toplevel"], root, timeout=15)
  top = out.rstrip("\r\n")
  if rc == 0 and top:
    return Path(top).resolve()
  return None


def _collect_homes() -> list[Path]:
  homes: list[Path] = []
  candidates: list[Path] = []
  env_home = os.environ.get("HOME", "")
  if not _has_control_chars(env_home):
    try:
      candidates.append(Path.home())
    except (OSError, ValueError, RuntimeError):
      pass
  try:
    import pwd
    candidates.append(Path(pwd.getpwuid(os.getuid()).pw_dir))
  except Exception:
    pass
  for cand in candidates:
    try:
      resolved = cand.expanduser().resolve()
      if resolved not in homes:
        homes.append(resolved)
    except (OSError, ValueError, RuntimeError):
      pass
  return homes


def _os_ancestor_symlinks() -> set[Path]:
  """Collect OS-owned root symlink prefixes (e.g. /var -> /private/var on macOS)."""
  allowed: set[Path] = set()
  if sys.platform == "darwin":
    try:
      for entry in Path("/").iterdir():
        if entry.is_symlink() and os.readlink(entry).lstrip("/").startswith("private/"):
          allowed.add(entry)
    except OSError:
      pass
  return allowed


def _find_symlink_component(raw_path: Path) -> Path | None:
  os_allowed = _os_ancestor_symlinks()
  full = raw_path if raw_path.is_absolute() else (Path(os.getcwd()) / raw_path)
  parts = full.parts
  if not parts:
    return raw_path
  cur = Path(parts[0])
  for idx, part in enumerate(parts[1:], start=1):
    is_leaf = idx == len(parts) - 1
    if part == ".":
      continue
    if part == "..":
      cur = cur.parent
      continue
    cur = cur / part
    if cur.is_symlink() and (is_leaf or cur not in os_allowed):
      return cur
  norm = Path(os.path.abspath(str(full)))
  if norm.is_symlink():
    return norm
  for anc in norm.parents:
    if anc == anc.parent:
      break
    if anc.is_symlink() and anc not in os_allowed:
      return anc
  return None


def _check_home_state_dir(state_dir: Path, h: Path) -> str | None:
  if _is_within(h, state_dir):
    return f"Refusing --state-dir equal to or ancestor of home directory: {state_dir}"
  gemini_raw = h / ".gemini"
  for gd in (gemini_raw, gemini_raw.resolve()):
    if _is_within(state_dir, gd) or _is_within(gd, state_dir):
      return f"Refusing --state-dir inside sensitive Gemini directory: {state_dir}"
  old_raw = h / ".config" / "sh-agent"
  for oc in (old_raw, old_raw.resolve()):
    if _is_within(state_dir, oc) or _is_within(oc, state_dir):
      return f"Refusing --state-dir inside sensitive config directory: {state_dir}"
  fyr_raw = h / ".config" / "fyr"
  fyr_dir = fyr_raw.resolve()
  if _is_within(fyr_raw, state_dir) or _is_within(fyr_dir, state_dir):
    return f"Refusing --state-dir equal to or ancestor of fyr config directory: {state_dir}"
  if not (_is_within(state_dir, fyr_dir) or _is_within(state_dir, fyr_raw)):
    return None
  if _find_symlink_component(fyr_raw) is not None:
    return f"Refusing --state-dir inside symlinked fyr config directory: {state_dir}"
  raw_audit = fyr_dir / "audit"
  if raw_audit.is_symlink():
    return (
        f"Refusing --state-dir inside fyr config directory while "
        f"{raw_audit} is a symlink: {state_dir}"
    )
  try:
    rel = state_dir.relative_to(raw_audit)
  except ValueError:
    return (
        f"Refusing --state-dir inside protected fyr config directory "
        f"(only direct audit/<subdir> under {raw_audit} is permitted): {state_dir}"
    )
  if len(rel.parts) != 1:
    return (
        f"Refusing --state-dir inside protected fyr config directory "
        f"(exact depth audit/<subdir> required under {raw_audit}): {state_dir}"
    )
  return None


def validate_state_dir(
    raw_state_dir: str,
    root: Path,
    git_top: Path | None = None,
) -> tuple[Path | None, str | None]:
  raw_path, exp_err = _expand_tilde(raw_state_dir)
  if exp_err or raw_path is None:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exp_err}"
  try:
    bad_sym = _find_symlink_component(raw_path)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"
  if bad_sym is not None:
    return None, f"Refusing symlinked --state-dir or ancestor: {bad_sym}"

  try:
    state_dir = Path(os.path.abspath(str(raw_path))).resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"
  if state_dir == state_dir.parent:
    return None, f"Refusing filesystem root as --state-dir: {state_dir}"

  repo_bases = _git_forbidden_bases(root)
  if root.is_dir():
    resolved_top = git_top if git_top is not None else detect_git_top(root)
    if resolved_top is not None and resolved_top not in repo_bases:
      repo_bases.append(resolved_top)

  for base in repo_bases:
    if _is_within(state_dir, base):
      return None, (
          f"Refusing --state-dir inside audited repository: "
          f"{state_dir} is inside {base}"
      )
    if _is_within(base, state_dir):
      return None, (
          f"Refusing --state-dir equal to or ancestor of audited repository: "
          f"{state_dir} contains {base}"
      )

  for h in _collect_homes():
    err = _check_home_state_dir(state_dir, h)
    if err:
      return None, err
  return state_dir, None


def _read_regular_file_nofollow(
    raw_file: str,
    flag_name: str,
    max_bytes: int | None = None,
) -> tuple[bytes | None, Path | None, str | None]:
  rp, exp_err = _expand_tilde(raw_file)
  if exp_err or rp is None:
    return None, None, f"Invalid {flag_name} {raw_file!r}: {exp_err}"
  try:
    bad_sym = _find_symlink_component(rp)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid {flag_name} {raw_file!r}: {exc}"
  if bad_sym is not None:
    return None, None, f"Refusing symlinked {flag_name} or ancestor: {bad_sym}"
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(rp), flags)
  except OSError as exc:
    return None, None, f"Cannot read {flag_name} {raw_file!r}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, None, f"{flag_name} is not a regular file: {raw_file!r}"
    if max_bytes is not None and st.st_size > max_bytes:
      return None, None, f"{flag_name} exceeds {max_bytes} byte limit ({st.st_size} bytes)"
    chunks: list[bytes] = []
    total = 0
    while True:
      chunk = os.read(fd, 8192)
      if not chunk:
        break
      total += len(chunk)
      if max_bytes is not None and total > max_bytes:
        return None, None, f"{flag_name} exceeds {max_bytes} byte limit"
      chunks.append(chunk)
    return b"".join(chunks), rp.resolve(), None
  except OSError as exc:
    return None, None, f"Cannot read {flag_name} {raw_file!r}: {exc}"
  finally:
    os.close(fd)


def load_redact_patterns(
    redact_file: str | None,
) -> tuple[list[re.Pattern[str]], Path | None, str | None]:
  patterns = list(BUILTIN_REDACT_PATTERNS)
  if redact_file is None:
    return patterns, None, None
  raw_bytes, resolved, read_err = _read_regular_file_nofollow(
      redact_file, "--redact-file", max_bytes=MAX_REDACT_FILE_BYTES
  )
  if read_err or raw_bytes is None:
    return [], None, read_err or f"Cannot read --redact-file {redact_file!r}"
  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return [], None, f"--redact-file exceeds {MAX_REDACT_LINES} line limit ({len(lines)} lines)"
  for idx, raw_line in enumerate(lines, start=1):
    if len(raw_line) > MAX_REDACT_LINE_LEN:
      return [], None, f"--redact-file line {idx} exceeds {MAX_REDACT_LINE_LEN} char limit"
    line = raw_line.strip()
    if not line or line.startswith("#"):
      continue
    patterns.append(re.compile(re.escape(line)))
  return patterns, resolved, None


def load_json_dict(path: Path, label: str) -> tuple[dict[str, Any] | None, str | None]:
  if path.is_symlink():
    return None, f"Refusing symlinked {label}: {path}"
  if not path.is_file():
    return None, f"Missing {label}: {path}"
  try:
    raw = path.read_text(encoding="utf-8", errors="replace")
    data = json.loads(raw)
  except (OSError, ValueError, RecursionError) as exc:
    return None, f"Invalid JSON in {label}: {exc}"
  if not isinstance(data, dict):
    return None, f"{label} root must be a JSON object, got {type(data).__name__}"
  return data, None


def is_strict_int(val: Any) -> bool:
  return type(val) is int  # excludes bool (subclass of int)


def is_strict_number(val: Any) -> bool:
  return type(val) in (int, float) and math.isfinite(val)


def check_file_anchor(root: Path, anchor: Any) -> str | None:
  if not isinstance(anchor, dict):
    return f"anchor must be an object, got {type(anchor).__name__}"
  rel_path = anchor.get("file")
  if not isinstance(rel_path, str) or not rel_path.strip():
    return "missing or non-string anchor 'file'"
  if "\x00" in rel_path:
    return f"invalid anchor 'file' containing NUL byte: {rel_path!r}"
  line = anchor.get("line")
  if not is_strict_int(line) or line < 1:
    return f"anchor 'line' must be a positive integer for {rel_path}, got {line!r}"

  try:
    resolved_root = root.resolve()
    full = (root / rel_path).resolve()
    try:
      full.relative_to(resolved_root)
    except ValueError:
      return f"path escapes repo root: {rel_path}"
    if not full.exists():
      return f"file does not exist: {rel_path}"
    if not full.is_file():
      return f"anchor path is not a regular file: {rel_path}"
  except (OSError, ValueError) as exc:
    return f"invalid anchor path {rel_path!r}: {exc}"

  try:
    lines = full.read_text(encoding="utf-8", errors="replace").splitlines()
  except OSError as exc:
    return f"cannot read {rel_path}: {exc}"
  total = len(lines)
  if total == 0:
    return f"cannot anchor line {line} in empty file: {rel_path}"
  if line > total:
    return f"line {line} exceeds {rel_path} length ({total} lines)"

  snippet = anchor.get("snippet")
  if snippet is not None:
    if not isinstance(snippet, str) or not snippet.strip():
      return f"anchor 'snippet' must be a non-empty string for {rel_path}:{line}"
    lo = max(0, line - 3)
    hi = min(total, line + 2)
    window = "\n".join(lines[lo:hi])
    if snippet.strip() not in window:
      return f"snippet {snippet.strip()[:60]!r} not found within +-2 lines of {rel_path}:{line}"
  return None


def check_evidence_id(state_dir: Path, ev_id: Any) -> tuple[str | None, str | None]:
  """Return (error, evidence_kind)."""
  if not isinstance(ev_id, str) or not SAFE_EVIDENCE_ID_RE.match(ev_id) or ".." in ev_id:
    return (
        f"invalid evidence_id {ev_id!r} (must match ^[A-Za-z0-9][A-Za-z0-9._-]{{0,127}}$ with no '..')",
        None,
    )
  raw_ev_dir = state_dir / "evidence"
  if raw_ev_dir.is_symlink():
    return f"Refusing symlinked evidence directory: {raw_ev_dir}", None
  ev_dir = raw_ev_dir.resolve()
  raw_ev_file = ev_dir / f"{ev_id}.txt"
  if raw_ev_file.is_symlink():
    return f"Refusing symlinked evidence file: {ev_id!r}", None
  ev_file = raw_ev_file.resolve()
  try:
    ev_file.relative_to(ev_dir)
  except ValueError:
    return f"evidence_id escapes evidence directory: {ev_id!r}", None
  if not ev_file.is_file():
    return f"evidence_id {ev_id!r} not found at {ev_file}", None
  ev_kind = None
  try:
    for line in ev_file.read_text(encoding="utf-8", errors="replace").splitlines()[:10]:
      if line == "---":
        break
      if line.startswith("evidence_kind:"):
        ev_kind = line.split(":", 1)[1].strip()
  except OSError as exc:
    return f"cannot read evidence_id {ev_id!r}: {exc}", None
  return None, ev_kind


def _check_repo_root(label: str, raw_root: Any, root: Path) -> str | None:
  if not isinstance(raw_root, str) or not raw_root.strip():
    return f"{label} 'repo_root' must be a non-empty string"
  parsed, err = _normalize_path(raw_root)
  if err or parsed is None:
    return f"{label} invalid repo_root={raw_root!r}: {err}"
  try:
    expected = root.resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return f"{label} invalid repo_root={raw_root!r}: {exc}"
  if parsed != expected:
    return f"{label} repo_root={raw_root!r} does not match --root={str(root)!r}"
  return None


def validate_ledger(
    root: Path, ledger_path: Path
) -> tuple[list[str], set[str], str | None]:
  errors: list[str] = []
  surface_ids: set[str] = set()
  data, err = load_json_dict(ledger_path, "coverage-ledger.json")
  if err or data is None:
    return [err or "unreadable ledger"], surface_ids, None

  for key in ("repo_root", "last_audited_sha", "surfaces", "residual_unknowns"):
    if key not in data:
      errors.append(f"coverage-ledger.json missing required top-level key '{key}'")

  if root_err := _check_repo_root("coverage-ledger.json", data.get("repo_root"), root):
    errors.append(root_err)

  ledger_sha = data.get("last_audited_sha")
  if ledger_sha is not None and (not isinstance(ledger_sha, str) or not ledger_sha.strip()):
    errors.append("coverage-ledger.json 'last_audited_sha' must be a non-empty string or null")

  surfaces = data.get("surfaces")
  if not isinstance(surfaces, list) or not surfaces:
    errors.append("coverage-ledger.json 'surfaces' must be a non-empty list")
  else:
    for idx, s in enumerate(surfaces):
      if not isinstance(s, dict):
        errors.append(f"surface[{idx}] must be an object, got {type(s).__name__}")
        continue
      sid = s.get("id")
      if not isinstance(sid, str) or not sid.strip():
        errors.append(f"surface[{idx}] missing non-empty string 'id'")
        sid = f"index[{idx}]"
      else:
        surface_ids.add(sid)
      st = s.get("status")
      gr = s.get("quality_grade")
      if st not in VALID_STATUSES:
        errors.append(f"surface {sid}: invalid status {st!r}")
      if gr not in VALID_GRADES:
        errors.append(f"surface {sid}: invalid quality_grade {gr!r}")
      if st == "covered" and gr == "N/A":
        errors.append(f"surface {sid}: covered surface cannot have quality_grade 'N/A'")

  unknowns = data.get("residual_unknowns")
  if not isinstance(unknowns, list) or len(unknowns) == 0 or not all(
      isinstance(u, str) and u.strip() for u in unknowns
  ):
    errors.append(
        "coverage-ledger.json 'residual_unknowns' must be a non-empty list of non-empty strings"
    )

  return errors, surface_ids, ledger_sha if isinstance(ledger_sha, str) else None


def _preflight_head_sha(state_dir: Path) -> tuple[str | None, bool | None]:
  """Return (head_sha, is_git) from preflight-summary.json if readable."""
  pf_path = state_dir / "preflight-summary.json"
  if pf_path.is_symlink() or not pf_path.is_file():
    return None, None
  pf, err = load_json_dict(pf_path, "preflight-summary.json")
  if err or not pf:
    return None, None
  fp = pf.get("workspace_fingerprint")
  is_git = (
      fp.get("is_git")
      if isinstance(fp, dict) and isinstance(fp.get("is_git"), bool)
      else None
  )
  git_info = pf.get("git")
  for cand in (
      pf.get("head_sha"),
      fp.get("head_sha") if isinstance(fp, dict) else None,
      git_info.get("head_sha") if isinstance(git_info, dict) else None,
  ):
    if isinstance(cand, str) and cand.strip():
      return cand.strip(), is_git
  return None, is_git


def _validate_full_mode_sha(
    f_sha: Any,
    ledger_sha: str | None,
    pf_head_sha: str | None,
) -> list[str]:
  if pf_head_sha:
    errs: list[str] = []
    if not isinstance(ledger_sha, str) or not SHA_RE.match(ledger_sha):
      errs.append(
          f"coverage-ledger.json 'last_audited_sha' must be a valid SHA in full mode for a git repo, got {ledger_sha!r}"
      )
    if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
      errs.append(
          f"findings.json 'audited_sha' must be a valid SHA in full mode for a git repo, got {f_sha!r}"
      )
    if errs:
      return errs
    if f_sha != ledger_sha:
      errs.append(
          f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
      )
    if ledger_sha != pf_head_sha:
      errs.append(
          f"SHA mismatch (full mode): ledger last_audited_sha={ledger_sha!r} != preflight head_sha={pf_head_sha!r}"
      )
    if f_sha != pf_head_sha:
      errs.append(
          f"SHA mismatch (full mode): findings.json audited_sha={f_sha!r} != preflight head_sha={pf_head_sha!r}"
      )
    return errs
  if ledger_sha and f_sha != ledger_sha:
    return [
        f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
    ]
  if not ledger_sha and f_sha is not None:
    if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
      return [
          f"findings.json 'audited_sha' must be null or a valid SHA in full mode, got {f_sha!r}"
      ]
    return [
        f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
    ]
  return []


def _validate_audited_sha(
    data: dict[str, Any], state_dir: Path, ledger_sha: str | None
) -> list[str]:
  raw_mode = data.get("mode")
  if raw_mode is None:
    mode = "full"
  elif isinstance(raw_mode, str) and raw_mode in VALID_MODES:
    mode = raw_mode
  else:
    return [
        f"findings.json 'mode' must be one of {sorted(VALID_MODES)}, got {raw_mode!r}"
    ]

  f_sha = data.get("audited_sha")
  pf_head_sha, pf_is_git = _preflight_head_sha(state_dir)
  if mode == "full":
    return _validate_full_mode_sha(f_sha, ledger_sha, pf_head_sha)

  if pf_head_sha:
    if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
      return [
          f"findings.json 'audited_sha' must be a valid SHA in {mode} mode, got {f_sha!r}"
      ]
    if f_sha != pf_head_sha:
      return [
          f"SHA mismatch ({mode} mode): findings.json audited_sha={f_sha!r} != preflight head_sha={pf_head_sha!r}"
      ]
    return []

  if pf_is_git is False:
    if f_sha is not None and (not isinstance(f_sha, str) or not SHA_RE.match(f_sha)):
      return [
          f"findings.json 'audited_sha' must be null or a valid SHA in {mode} mode, got {f_sha!r}"
      ]
    return []

  if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
    return [
        f"findings.json 'audited_sha' must be a non-empty valid SHA in {mode} mode, got {f_sha!r}"
    ]
  return []


def validate_findings(
    root: Path,
    state_dir: Path,
    findings_path: Path,
    surface_ids: set[str],
    ledger_sha: str | None,
) -> tuple[list[str], list[str], dict[str, int], dict[str, Any] | None]:
  errors: list[str] = []
  warnings: list[str] = []
  counts = {
      "confirmed": 0,
      "needs_validation": 0,
      "rejected": 0,
      "resolved": 0,
      "P0": 0,
      "P1": 0,
      "P2": 0,
      "Skip": 0,
  }
  data, err = load_json_dict(findings_path, "findings.json")
  if err or data is None:
    return [err or "unreadable findings"], warnings, counts, None

  if root_err := _check_repo_root("findings.json", data.get("repo_root"), root):
    errors.append(root_err)

  errors.extend(_validate_audited_sha(data, state_dir, ledger_sha))

  items = data.get("findings")
  if not isinstance(items, list):
    return errors + ["findings.json 'findings' must be a list"], warnings, counts, data

  seen_ids: set[str] = set()
  for idx, f in enumerate(items):
    if not isinstance(f, dict):
      errors.append(f"findings[{idx}] must be an object, got {type(f).__name__}")
      continue

    fid = f.get("id")
    if not isinstance(fid, str) or not fid.strip():
      errors.append(f"findings[{idx}] missing non-empty string 'id'")
      fid = f"index[{idx}]"
    else:
      if fid in seen_ids:
        errors.append(f"Duplicate finding id: {fid}")
      seen_ids.add(fid)

    surf = f.get("surface")
    if surface_ids and (not isinstance(surf, str) or surf not in surface_ids):
      errors.append(f"{fid}: surface {surf!r} not declared in coverage-ledger.json")

    verdict = f.get("verdict")
    if verdict not in VALID_VERDICTS:
      errors.append(f"{fid}: invalid verdict {verdict!r}")
      continue
    counts[verdict] += 1

    if verdict == "confirmed":
      priority = f.get("priority")
      if priority not in VALID_PRIORITIES:
        errors.append(f"{fid}: confirmed finding has invalid priority {priority!r}")
      else:
        counts[priority] += 1

      conf = f.get("confidence")
      if not is_strict_number(conf) or conf < 80 or conf > 100:
        errors.append(
            f"{fid}: confirmed finding must have finite confidence 80..100, got {conf!r}"
        )

      auth = f.get("evidence_authority")
      if auth not in VALID_AUTHORITIES:
        errors.append(f"{fid}: invalid evidence_authority {auth!r}")

      if not isinstance(f.get("title"), str) or not f["title"].strip():
        errors.append(f"{fid}: confirmed finding missing non-empty 'title'")

      vby = f.get("verified_by")
      if vby is not None and vby not in VALID_VERIFIED_BY:
        errors.append(f"{fid}: invalid verified_by {vby!r}")

      if priority == "Skip":
        rationale = f.get("rationale") or f.get("evidence_summary")
        if not isinstance(rationale, str) or not rationale.strip():
          errors.append(f"{fid}: Skip finding requires 'rationale' or 'evidence_summary'")
        if f.get("effort") is not None and f.get("effort") not in VALID_EFFORTS:
          errors.append(f"{fid}: invalid effort {f.get('effort')!r}")
        anchors = f.get("anchors")
        if anchors is not None:
          if not isinstance(anchors, list):
            errors.append(f"{fid}: anchors must be a list when present")
          else:
            for a in anchors:
              aerr = check_file_anchor(root, a)
              if aerr:
                errors.append(f"{fid}: anchor error: {aerr}")
      else:
        if f.get("effort") not in VALID_EFFORTS:
          errors.append(f"{fid}: invalid effort {f.get('effort')!r}")
        for req_str in ("evidence_summary", "blast_radius", "concrete_fix"):
          val = f.get(req_str)
          if not isinstance(val, str) or not val.strip():
            errors.append(f"{fid}: confirmed {priority} finding missing '{req_str}'")

        ev_id = f.get("evidence_id")
        if auth in VALID_AUTHORITIES and auth != "static-read":
          if not ev_id:
            errors.append(
                f"{fid}: authority {auth!r} requires a retained 'evidence_id' handle"
            )
          else:
            eerr, ev_kind = check_evidence_id(state_dir, ev_id)
            if eerr:
              errors.append(f"{fid}: {eerr}")
            elif ev_kind == "summary" and priority in {"P0", "P1"}:
              warnings.append(
                  f"{fid}: {priority} finding uses summary-only evidence handle {ev_id!r}; prefer raw stdout + exact command/SQL"
              )
        elif ev_id is not None:
          eerr, _ = check_evidence_id(state_dir, ev_id)
          if eerr:
            errors.append(f"{fid}: {eerr}")

        anchors = f.get("anchors")
        if not isinstance(anchors, list) or not anchors:
          errors.append(f"{fid}: confirmed {priority} finding requires at least one anchor")
        else:
          for a in anchors:
            aerr = check_file_anchor(root, a)
            if aerr:
              errors.append(f"{fid}: anchor error: {aerr}")

    elif verdict == "needs_validation":
      if f.get("priority") is not None or f.get("severity") is not None:
        errors.append(f"{fid}: needs_validation MUST NOT carry priority or severity")
      uq = f.get("unresolved_question")
      if not isinstance(uq, str) or not uq.strip():
        errors.append(f"{fid}: needs_validation requires non-empty 'unresolved_question'")

    elif verdict == "rejected":
      dr = f.get("disproved_reason")
      if not isinstance(dr, str) or not dr.strip():
        errors.append(f"{fid}: rejected finding requires non-empty 'disproved_reason'")

    elif verdict == "resolved":
      rsha = f.get("resolved_sha")
      if not isinstance(rsha, str) or not rsha.strip():
        errors.append(f"{fid}: resolved finding requires non-empty 'resolved_sha'")

  return errors, warnings, counts, data


def verify_readonly_fingerprint(
    root: Path, state_dir: Path, ledger_path: Path, git_top: Path | None = None
) -> tuple[list[str], list[str]]:
  errors: list[str] = []
  warnings: list[str] = []
  preflight_path = state_dir / "preflight-summary.json"
  if preflight_path.is_symlink():
    errors.append(f"Refusing symlinked preflight-summary.json: {preflight_path}")
    return errors, warnings
  if not preflight_path.is_file():
    errors.append(
        "Missing preflight-summary.json (run preflight_scan.py first or pass --skip-fingerprint)"
    )
    return errors, warnings
  pf, err = load_json_dict(preflight_path, "preflight-summary.json")
  if err or not pf:
    errors.append(f"Corrupt or unreadable preflight-summary.json: {err}")
    return errors, warnings

  if root_err := _check_repo_root("preflight-summary.json", pf.get("repo_root"), root):
    errors.append(root_err)
    return errors, warnings

  fp = pf.get("workspace_fingerprint")
  if not isinstance(fp, dict) or not isinstance(fp.get("is_git"), bool):
    errors.append("Corrupt preflight-summary.json: missing valid workspace_fingerprint")
    return errors, warnings
  if not fp.get("is_git"):
    if (root / ".git").exists() or detect_git_top(root) is not None:
      errors.append(
          "Read-only fingerprint mismatch: repository is a git checkout but preflight recorded is_git=false"
      )
    return errors, warnings
  if fp.get("error"):
    errors.append(f"Preflight workspace fingerprint failed: {fp.get('error')}")
    return errors, warnings
  if not isinstance(fp.get("tracked_untracked_sha256"), str) or not fp.get("tracked_untracked_sha256"):
    errors.append("Corrupt preflight-summary.json: missing tracked_untracked_sha256")
    return errors, warnings
  if not isinstance(fp.get("untracked_contents_sha256"), str) or not fp.get("untracked_contents_sha256"):
    errors.append("Corrupt preflight-summary.json: missing untracked_contents_sha256")
    return errors, warnings

  rc_sha, cur_sha_raw = git_run(["rev-parse", "HEAD"], root)
  cur_sha = cur_sha_raw.strip() if rc_sha == 0 else None
  if fp.get("head_sha") and rc_sha != 0:
    errors.append("Read-only fingerprint check failed: git rev-parse HEAD failed")
    return errors, warnings
  if cur_sha != fp.get("head_sha"):
    errors.append(
        f"Read-only violation: HEAD changed during audit ({fp.get('head_sha')} -> {cur_sha})"
    )

  rc_st, out = git_run(["status", "--porcelain", "-uall", "--ignored", "-z"], root)
  if rc_st != 0:
    errors.append("Read-only fingerprint check failed: could not recompute git status")
    return errors, warnings

  tu = [e for e in out.split("\0") if e and not e.startswith("!! ")]
  ut_paths = [e[3:] for e in tu if e.startswith("?? ")]
  ig = [e for e in out.split("\0") if e and e.startswith("!! ")]
  cur_tu = hashlib.sha256("\0".join(sorted(tu)).encode("utf-8")).hexdigest()
  cur_ig = hashlib.sha256("\0".join(sorted(ig)).encode("utf-8")).hexdigest()

  if cur_tu != fp.get("tracked_untracked_sha256"):
    errors.append(
        "Read-only violation: tracked or untracked workspace file list changed since preflight scan"
    )

  if fp.get("head_sha"):
    if not isinstance(fp.get("worktree_diff_sha256"), str) or not fp.get("worktree_diff_sha256"):
      errors.append("Corrupt preflight-summary.json: missing worktree_diff_sha256")
    else:
      rc_diff, diff_out = git_run(["diff", "--no-ext-diff", "--no-textconv", "HEAD"], root)
      if rc_diff != 0:
        errors.append("Read-only fingerprint check failed: git diff HEAD failed")
      else:
        cur_diff = hashlib.sha256(diff_out.encode("utf-8", errors="replace")).hexdigest()
        if cur_diff != fp.get("worktree_diff_sha256"):
          errors.append(
              "Read-only violation: working-tree diff contents changed since preflight scan (edit inside dirty tracked file)"
          )

  untracked_base = git_top or detect_git_top(root) or root
  ut_hasher = hashlib.sha256()
  for rel in sorted(ut_paths):
    p = untracked_base / rel
    ut_hasher.update(rel.encode("utf-8", errors="replace") + b"\0")
    if p.is_file() and not p.is_symlink():
      try:
        ut_hasher.update(p.read_bytes())
      except OSError:
        ut_hasher.update(b"<unreadable>")
    ut_hasher.update(b"\0")
  if ut_hasher.hexdigest() != fp.get("untracked_contents_sha256"):
    errors.append(
        "Read-only violation: untracked WIP file contents changed since preflight scan"
    )

  if fp.get("ignored_sha256") and cur_ig != fp.get("ignored_sha256"):
    warnings.append(
        "Ignored files inside the repository changed since preflight scan (verify no tool wrote caches/binaries)"
    )

  dirty_count = (pf.get("git") or {}).get("dirty_count", 0)
  if isinstance(dirty_count, int) and dirty_count > 0:
    ldata, _ = load_json_dict(ledger_path, "coverage-ledger.json")
    if ldata and "worktree_dirty_count" not in ldata:
      warnings.append(
          f"Repository had {dirty_count} uncommitted file(s) at preflight; record 'worktree_dirty_count': {dirty_count} in coverage-ledger.json"
      )
  return errors, warnings


CORE_AUDIT_EXTS = {".json", ".md", ".txt", ".log"}


def _is_core_audit_file(rel: str, fp: Path) -> bool:
  ext = fp.suffix.lower()
  return (rel.startswith("evidence/") and ext == ".txt") or ext in CORE_AUDIT_EXTS


def is_binary_bytes(data: bytes) -> bool:
  sample = data[:8192]
  if b"\x00" in sample:
    return True
  for magic in (b"\x7fELF", b"\x89PNG\r\n\x1a\n", b"PK\x03\x04", b"\x1f\x8b", b"%PDF-"):
    if sample.startswith(magic):
      return True
  return False


_JSON_OBJ_PAIRS = object()


def _scan_decoded_json_secrets(
    obj: Any, patterns: list[re.Pattern[str]], hits: set[int]
) -> None:
  stack: list[Any] = [obj]
  while stack:
    cur = stack.pop()
    if isinstance(cur, str):
      hits.update(find_secret_matches(cur, patterns))
    elif isinstance(cur, tuple) and len(cur) == 2 and cur[0] is _JSON_OBJ_PAIRS:
      for k, v in cur[1]:
        if isinstance(k, str):
          hits.update(find_secret_matches(k, patterns))
        pair_v = {} if (isinstance(v, tuple) and len(v) == 2 and v[0] is _JSON_OBJ_PAIRS and not v[1]) else v
        if is_sensitive_unredacted_pair(k, pair_v):
          hits.add(2)
        stack.append(v)
    elif isinstance(cur, list):
      stack.extend(cur)
    elif isinstance(cur, dict):
      for k, v in cur.items():
        if isinstance(k, str):
          hits.update(find_secret_matches(k, patterns))
        if is_sensitive_unredacted_pair(k, v):
          hits.add(2)
        stack.append(v)


def _find_file_secret_hits(
    text: str, suffix: str, patterns: list[re.Pattern[str]]
) -> list[int]:
  hits = set(find_secret_matches(text, patterns))
  if suffix == ".json":
    try:
      parsed = json.loads(text, object_pairs_hook=lambda pairs: (_JSON_OBJ_PAIRS, pairs))
    except ValueError:
      parsed = None
    except RecursionError:
      hits.add(0)
      parsed = None
    if parsed is not None:
      _scan_decoded_json_secrets(parsed, patterns, hits)
  return sorted(hits)


def scan_state_dir_redaction(
    state_dir: Path,
    patterns: list[re.Pattern[str]],
    redact_resolved: Path | None,
) -> list[str]:
  errors: list[str] = []
  if not state_dir.is_dir():
    return errors

  for dirpath, dirnames, filenames in os.walk(state_dir, followlinks=False):
    kept_dirs: list[str] = []
    for d in sorted(dirnames):
      dp = Path(dirpath) / d
      if dp.is_symlink():
        rel_d = dp.relative_to(state_dir).as_posix()
        errors.append(f"Refusing symlinked directory in state_dir: {rel_d}")
      else:
        kept_dirs.append(d)
    dirnames[:] = kept_dirs

    for fname in sorted(filenames):
      fp = Path(dirpath) / fname
      rel = fp.relative_to(state_dir).as_posix()
      if fp.is_symlink():
        errors.append(f"Refusing symlinked file in state_dir: {rel}")
        continue
      if rel.startswith("pyc/") and fp.suffix.lower() == ".pyc":
        continue
      if redact_resolved and fp.resolve() == redact_resolved:
        continue
      flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
      try:
        fd = os.open(str(fp), flags)
      except OSError as exc:
        errors.append(f"Unreadable file in state_dir ({rel}): {exc}")
        continue
      try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode):
          errors.append(f"Refusing non-regular file in state_dir: {rel}")
          continue
        chunks: list[bytes] = []
        while True:
          chunk = os.read(fd, 65536)
          if not chunk:
            break
          chunks.append(chunk)
        raw_bytes = b"".join(chunks)
      except OSError as exc:
        errors.append(f"Unreadable file in state_dir ({rel}): {exc}")
        continue
      finally:
        os.close(fd)

      if not _is_core_audit_file(rel, fp) and is_binary_bytes(raw_bytes):
        errors.append(f"Unexpected binary file in state_dir: {rel}")
      decoded = raw_bytes.decode("utf-8", errors="replace")
      for hit in _find_file_secret_hits(decoded, fp.suffix.lower(), patterns):
        if hit == 0:
          errors.append(f"Redaction failure: deeply nested JSON exceeded recursion limit in {rel}")
        else:
          errors.append(f"Redaction failure: sensitive pattern #{hit} matched in {rel}")
  return errors


def _digest_blocking_errors(
    root: Path,
    state_dir: Path,
    findings_data: dict[str, Any] | None,
    redact_errors: list[str],
) -> list[str]:
  errors: list[str] = list(redact_errors)
  findings_path = state_dir / "findings.json"
  if findings_data is None:
    if findings_path.exists() or findings_path.is_symlink():
      errors.append(f"Unreadable or invalid findings.json in {state_dir}")
  elif err := _check_repo_root("findings.json", findings_data.get("repo_root"), root):
    errors.append(err)
  ledger_path = state_dir / "coverage-ledger.json"
  if ledger_path.exists() or ledger_path.is_symlink():
    ldata, lerr = load_json_dict(ledger_path, "coverage-ledger.json")
    if lerr:
      errors.append(lerr)
    elif ldata is not None:
      if err := _check_repo_root("coverage-ledger.json", ldata.get("repo_root"), root):
        errors.append(err)
  return errors


def print_digest(
    findings_data: dict[str, Any] | None,
    patterns: list[re.Pattern[str]] | None = None,
) -> None:
  if not findings_data or not isinstance(findings_data.get("findings"), list):
    return
  lines: list[str] = []
  rejected: list[str] = []
  for f in findings_data["findings"]:
    if not isinstance(f, dict):
      continue
    fid = f.get("id", "?")
    v = f.get("verdict", "?")
    pr = f.get("priority") or "-"
    title = f.get("title", "")
    anchors = f.get("anchors") or []
    a0 = (
        f"{anchors[0].get('file')}:{anchors[0].get('line')}"
        if anchors and isinstance(anchors[0], dict)
        else "-"
    )
    if v == "rejected":
      rejected.append(f"{fid} | {title} | reason: {f.get('disproved_reason', '')}")
    else:
      lines.append(f"{fid} | {v} | {pr} | {a0} | {title}")
  active = BUILTIN_REDACT_PATTERNS if patterns is None else patterns
  _emit_json({"digest": lines, "rejected": rejected}, active, indent=2)


def main() -> int:
  parser = argparse.ArgumentParser(description="Validate project-audit JSON artifacts")
  parser.add_argument("--root", required=True, help="Audited repository root")
  parser.add_argument("--state-dir", required=True, help="Audit state directory")
  parser.add_argument(
      "--redact-file",
      default=None,
      help="Optional file with one fixed literal per line to check across state_dir",
  )
  parser.add_argument(
      "--skip-fingerprint",
      action="store_true",
      help="Skip read-only workspace fingerprint comparison",
  )
  parser.add_argument(
      "--digest",
      action="store_true",
      help="Print compact findings + rejected digest instead of validation JSON",
  )
  args = parser.parse_args()

  root, root_err = _normalize_path(args.root)
  if root_err or root is None:
    msg = f"Invalid --root {args.root!r}: {root_err or 'invalid path'}"
    _emit_json(_error_envelope([msg]), BUILTIN_REDACT_PATTERNS)
    return 1

  redact_patterns, redact_resolved, pat_err = load_redact_patterns(args.redact_file)
  if pat_err:
    _emit_json(_error_envelope([pat_err]), BUILTIN_REDACT_PATTERNS)
    return 2

  git_top = detect_git_top(root) if root.is_dir() else None
  state_dir, state_err = validate_state_dir(args.state_dir, root=root, git_top=git_top)
  if state_err or state_dir is None:
    msg = state_err or "Invalid --state-dir"
    _emit_json(_error_envelope([msg]), redact_patterns)
    return 2

  ledger_errors, surface_ids, ledger_sha = validate_ledger(
      root, state_dir / "coverage-ledger.json"
  )
  finding_errors, finding_warnings, counts, findings_data = validate_findings(
      root, state_dir, state_dir / "findings.json", surface_ids, ledger_sha
  )
  fp_errors, fp_warnings = (
      ([], [])
      if args.skip_fingerprint
      else verify_readonly_fingerprint(
          root, state_dir, state_dir / "coverage-ledger.json", git_top=git_top
      )
  )
  redact_errors = scan_state_dir_redaction(state_dir, redact_patterns, redact_resolved)

  if args.digest:
    digest_errors = _digest_blocking_errors(root, state_dir, findings_data, redact_errors)
    if digest_errors:
      _emit_json(_error_envelope(digest_errors), redact_patterns, indent=2)
      return 1
    print_digest(findings_data, redact_patterns)
    return 0

  all_errors = ledger_errors + finding_errors + fp_errors + redact_errors
  all_warnings = finding_warnings + fp_warnings
  result: dict[str, Any] = {
      "ok": len(all_errors) == 0,
      "counts": counts,
      "error_count": len(all_errors),
      "errors": all_errors,
      "warnings": all_warnings,
  }
  if all_errors:
    result["error"] = all_errors[0]
  _emit_json(result, redact_patterns, indent=2)
  return 0 if result["ok"] else 1


if __name__ == "__main__":
  sys.exit(main())
