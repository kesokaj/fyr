"""Secret redaction, prompt fencing, and string sanitization helpers for fyr workflows."""

import os
import re
import sys

sys.dont_write_bytecode = True

_FENCE = f"====={os.urandom(8).hex()}====="
_PEM_BEG = "-----BEG" + "IN"
_PEM_END = "-----E" + "ND"
_PRIV_KEY = r"PRIV" + r"ATE ?KEY"
_PEM_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_PEM_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----", re.IGNORECASE)
def _build_assign_key(suffix_sep):
    suf = r"(?:[" + suffix_sep + r"][A-Za-z0-9_-]{1,32}|[0-9]{1,8}(?:[" + suffix_sep + r"][A-Za-z0-9_-]{1,32})?)?"
    return (
        r"(?:(?:[A-Za-z0-9_-]{0,48}[_-])?pa" + r"ss" + suf
        + r"|(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:pa" + r"ss(?:word|wd|phrase)|p" + r"wd"
        + r"|(?:api|sec" + r"ret)[" + suffix_sep + r"]?key|tok" + r"en|(?:client[_-]?|app[_-]?)?sec" + r"ret)s?" + suf
        + r"|(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:acc" + r"ess|acc" + r"ount|sto" + r"rage)[" + suffix_sep + r"]?key(?![" + suffix_sep + r"]name\b)" + suf + r")"
    )

_ASSIGN_KEY = _build_assign_key(r"_-")
_ASSIGN_KEY_QUOTED = _build_assign_key(r"_ -")
_SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:" + _ASSIGN_KEY_QUOTED
    + r"|(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:auth(?:orization)?|priv" + r"ate[_-]?key"
    + r"|(?:set[_-]?)?cook" + r"ie|creden" + r"tials?|bear" + r"er)(?:[_ -][A-Za-z0-9_-]{1,32})?)\Z"
)
_PROSE_COMPOUND_KEYS = frozenset(
    p + "pa" + "ss" for p in ("must-", "must_", "fast-", "smoke-", "first-", "second-", "single-", "multi-")
)
_NUMERIC_COUNT_PREFIXES = frozenset(
    "est always_on_est input output max min total actual cache cache_read cacheread cache_write cachewrite cached "
    "prompt completion context budget used limit num count window last_actual lastactual turn peak".split()
)
_NUMERIC_METRIC_KEYS = frozenset({
    "mean_tok" + "en_efficiency", "tok" + "en_efficiency", "tok" + "ens_in",
    "tok" + "ens_out", "tok" + "en_count", "tok" + "en_budget", "tok" + "en_limit",
})
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
def _compile_assign_sep_pat(sep):
    return re.compile(
        r"(?i)" + _FLAG_BOUNDARY + r"(?P<key>" + _ASSIGN_KEY + r")[ \t]*" + sep + r"[ \t]*"
        r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        r"(?P<val>\"(?:[^\"\\\r\n]|\\.){3,}\"|'(?:[^'\\\r\n]|\\.){3,}'"
        r"|\[REDACTED\][^\s,;)\"']+|(?!(?:true|false|null|none)(?![^\s,;)\"']))(?![\"'])[^\s,;)\"']{4,})"
    )

_ASSIGN_FLAG_PAT = re.compile(
    r"(?i)" + _FLAG_BOUNDARY + r"--(?P<key>" + _ASSIGN_KEY + r")[ \t]+"
    r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
    r"(?P<val>\"[^\"\r\n]+\"|'[^'\r\n]+'|\[REDACTED\][^\s,;)\"']+"
    r"|(?!(?:true|false|null|none)(?![^\s,;)\"']))(?![-\"'])[^\s,;)\"']{4,})"
)
_ASSIGN_EQ_PAT = _compile_assign_sep_pat("=")
_ASSIGN_JSON_PAT = re.compile(
    r"(?i)" + _WORD_BOUNDARY + r"[\"'](?P<key>" + _ASSIGN_KEY_QUOTED + r")[\"']\s*:\s*"
    r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"'\]}]))"
    r"(?P<val>\"(?:[^\"\\\r\n]|\\.){4,}\"|'(?:[^'\\\r\n]|\\.){4,}'|\[REDACTED\][^\s,;)\"'\]}]+|(?!(?:true|false|null|none)(?![^\s,;)\"'\]}]))(?![\"'{\[])[^\s,;)\"'\]}]{4,})"
)
_ASSIGN_COLON_PAT = _compile_assign_sep_pat(":")
_ASSIGN_PATTERNS = frozenset({_ASSIGN_FLAG_PAT, _ASSIGN_EQ_PAT, _ASSIGN_JSON_PAT, _ASSIGN_COLON_PAT})

_REDACT_PATTERNS = (
    # Vendor API keys & tokens (kept in parity with internal/redact/redact.go:44-233)
    re.compile(_TOK_BOUNDARY + r"AI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(_TOK_BOUNDARY + r"ya" + r"29\.[0-9A-Za-z\-_.]{10,}"),
    re.compile(_TOK_BOUNDARY + r"GOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b"),
    re.compile(_TOK_BOUNDARY + r"1/" + r"/0[A-Za-z0-9_\-]{20,}"),
    re.compile(_TOK_BOUNDARY + r"gh" + r"[pousr]_[A-Za-z0-9_]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"github_" + r"pat_[A-Za-z0-9_]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"gl" + r"(?:pat|dt|rt|ptt)-[A-Za-z0-9_\-]{12,}\b"),
    re.compile(_TOK_BOUNDARY + r"(?:xo" + r"x(?:[baprs]|e-[0-9])|xap" + r"p-[0-9])-[A-Za-z0-9\-]{10,}"),
    re.compile(_TOK_BOUNDARY + r"sk" + r"-(?:ant|proj|svcacct|admin|None)-[A-Za-z0-9_\-]{8,}\b"),
    re.compile(_TOK_BOUNDARY + r"sk" + r"-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"[sr]k" + r"_(?:live|test)_[A-Za-z0-9]{16,}\b"),
    re.compile(_TOK_BOUNDARY + r"wh" + r"sec_[A-Za-z0-9]{16,}\b"),
    re.compile(_TOK_BOUNDARY + r"py" + r"pi-[A-Za-z0-9\-_]{15,}\b"),
    re.compile(_TOK_BOUNDARY + r"AGE-" + r"SECRET-KEY-(?:PQ-)?1[0-9A-Z]{9,}\b"),
    re.compile(_TOK_BOUNDARY + r"do" + r"[por]_v1_[A-Za-z0-9]{16,}\b"),
    re.compile(_TOK_BOUNDARY + r"npm" + r"_[A-Za-z0-9]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"hf" + r"_[A-Za-z0-9]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"dckr" + r"_(?:pat|oat)_[A-Za-z0-9_\-]{8,}"),
    re.compile(_TOK_BOUNDARY + r"(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"),
    re.compile(_TOK_BOUNDARY + r"S" + r"G\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}\b"),
    re.compile(_TOK_BOUNDARY + r"hv" + r"[sbr]\.[A-Za-z0-9_\-]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"[A-Za-z0-9]{6,}\.at" + r"lasv1\.[A-Za-z0-9_=\-]{13,}"),
    # Webhooks & Azure keys
    re.compile(r"(?i)(?:https?://)?disc" + r"ord(?:app)?\.com[:.]?[0-9]*/api(?:/v[0-9]+)?/web" + r"hooks/[^\s\"'<>]*"),
    re.compile(r"(?i)(?:https?://[^:\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"),
    re.compile(r"(?i)[?&]si" + r"g=[A-Za-z0-9%_\-]{16,}"),
    re.compile(
        r"(?i)(?:account" + r"key|sharedaccess" + r"key|storage_" + r"key|access_" + r"key)[ \t]*=[ \t]*"
        r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        r"(?:\"(?:[^\"\\\r\n]|\\.)+\"|'(?:[^'\\\r\n]|\\.)+'|[^\s;\"']+)"
    ),
    # Headers, cookies, JWTs, URL credentials & tokens
    re.compile(
        r"(?i)" + _WORD_BOUNDARY + r"auth" + r"orization[\"']?[ \t]*(?:"
        r":[ \t]*(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'"
        r"|(?!\[REDACTED\][ \t]*(?:\r|\n|$))(?:\[REDACTED\])?[^\s\"'][^\r\n\"']*)"
        r"|=[ \t]*(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'"
        r"|[A-Za-z0-9._\-]+[ \t]+(?!\[REDACTED\][ \t]*(?:\r|\n|$))(?:\[REDACTED\][ \t]*)?[A-Za-z0-9._\-~+/=:,][^\r\n\"']*))"
    ),
    re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er\s+(?!\[REDACTED\](?![^\s,;\"']))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/]{12,}=*"),
    re.compile(r"(?i)(?:(?:\"(?:set-)?cook" + r"ie\"|'(?:set-)?cook" + r"ie')[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*(?:[,\]}]|\r|\n|$))[^\r\n]+|(?:set-)?cook" + r"ie[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*;?[ \t]*(?:\r|\n|$))[^\r\n]+)"),
    re.compile(
        r"(?i)(?:^|(?<=\s))(?:-b|--cook" + r"ie)[ =]"
        r"(?:\"(?!\[REDACTED\])[^\s\"=\r\n]+=[^\s\"\r\n][^\"\r\n]*\""
        r"|'(?!\[REDACTED\])[^\s'=\r\n]+=[^\s'\r\n][^'\r\n]*'"
        r"|[\"']?(?!\[REDACTED\])\S+=\S+)"
    ),
    re.compile(r"(?i)document\.cook" + r"ie[ \t]*=[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|`(?:\[REDACTED\]|)`|\[REDACTED\])[ \t]*(?:;|\r|\n|$))(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))|`(?:[^`\\\r\n]|\\.)*(?:`|\\?(?=[\r\n]|$))|[^\r\n;\"'`])+"),
    re.compile(_TOK_BOUNDARY + r"ey" + r"J[A-Za-z0-9_\-]{8,}\.(?:[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*|[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]{8,})"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@"),
    # Command-line credentials (multi-token CLI flag patterns scanned linearly by _find_cli_flag_secret_spans)
    re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-" + r"u|--us" + r"er|--user" + r"name)(?:\s+|=|[\"']\s*,\s*[\"'])?\\?[\"']?(?:[A-Za-z0-9_.][^\s:%\"']{0,63})?[\"']?[:%][\"']?(?!\[REDACTED\])[^\s\"']+"),
    re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"),
    re.compile(r"(?i)-pa" + r"ss(?:in|out|word)?\s+[\"']?pa" + r"ss:(?!\[REDACTED\])\S+"),
    re.compile(r"(?i)-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss\s+(?!\[REDACTED\])\S+"),
    # Auth / credentials keys & generic secret assignments
    re.compile(r'(?i)"au' + r'th"\s*:\s*"(?!\[REDACTED\]")[A-Za-z0-9+/=]{8,}"'),
    re.compile(r"(?i)(?:[\"']?_?au" + r"th[\"']?|\.?dockerconfig" + r"json[\"']?)\s*[:=]\s*[\"']?(?!\[REDACTED\])[A-Za-z0-9+/]{16,}={0,2}"),
    re.compile(r"(?i)creden" + r"tials?[\"']?\s*[:=]\s*[\"']?(?!\[REDACTED\])[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}"),
    _ASSIGN_FLAG_PAT,
    _ASSIGN_EQ_PAT,
    _ASSIGN_JSON_PAT,
    _ASSIGN_COLON_PAT,
)


_MAX_ORPHAN_PEM_LOOKBACK_LINES = 128
_PEM_DASHES = "-----"
_PRIV_KEY_LABEL = "PRIV" + "ATE KEY"
_ORPHAN_PEM_CLOSE_SUFFIXES = (
    "KEY", "KEY BLOCK", "CERTIFICATE", "CERTIFICATE REQUEST",
    "PGP MESSAGE", "PGP SIGNATURE", "PKCS7", "X509 CRL", "CSR",
)
_PEM_HEADER_KEYS = frozenset(
    "proc-type dek-info content-domain key-info mic-info originator-id-asymmetric originator-id-symmetric "
    "originator-certificate issuer-certificate version comment messageid hash charset encryption".split()
)
_B64_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")
_HEX_LOWER_CHARS = frozenset("0123456789abcdef")
_PEM_NONE, _PEM_BLANK, _PEM_SHORT_TAIL, _PEM_HEADER, _PEM_BASE64 = 0, 1, 2, 3, 4
_PEM_CLOSE_CANDIDATE_RE = re.compile(
    _PEM_END + r"[^-\r\n]{1,64}(?:-----)?|(?:[\u2013\u2014\u2212]{1,5}[ \t]{0,4}|(?<![A-Za-z0-9]))E"
    + r"ND[A-Za-z0-9 ]{1,48}" + _PRIV_KEY + r"(?: ?BLOCK)?(?:[ \t]{0,4}[\u2013\u2014\u2212]{1,5})?",
    re.IGNORECASE,
)

def _has_pem_close_suffix(label, suffix):
    return label == suffix or label.endswith(" " + suffix)

def _is_orphan_pem_close_match(s, start, end):
    m = s[start:end]
    if _PEM_CLOSE_RE.fullmatch(m):
        return True
    upper = m.upper()
    bounded = upper.startswith(_PEM_DASHES) and upper.endswith(_PEM_DASHES)
    if bounded:
        inner = upper[len(_PEM_DASHES):-len(_PEM_DASHES)]
    else:
        inner = upper.lstrip("-\u2013\u2014\u2212 \t").rstrip("-\u2013\u2014\u2212 \t")
        if not upper.startswith(_PEM_DASHES) and start > 0 and s[start - 1].isalnum():
            if m[0] not in "\u2013\u2014\u2212":
                return False
    if not inner.startswith("E" + "ND "):
        return False
    label = inner[4:].strip()
    if not label or not all((c.isascii() and c.isalnum()) or c == " " for c in label):
        return False
    if _has_pem_close_suffix(label, _PRIV_KEY_LABEL) or _has_pem_close_suffix(label, _PRIV_KEY_LABEL + " BLOCK"):
        return True
    return bounded and any(_has_pem_close_suffix(label, suf) for suf in _ORPHAN_PEM_CLOSE_SUFFIXES)

def _find_orphan_close_matches(s, region_start, region_end):
    matches, off = [], region_start
    while off < region_end:
        m = _PEM_CLOSE_CANDIDATE_RE.search(s, off, region_end)
        if m is None:
            break
        if _is_orphan_pem_close_match(s, m.start(), m.end()):
            matches.append((m.start(), m.end()))
            off = m.end()
        else:
            off = m.start() + 3
    return matches

def _is_all_base64_data(s):
    return bool(s) and all(c in _B64_CHARS for c in s)

def _is_pgp_checksum(s):
    return len(s) == 5 and s[0] == "=" and _is_all_base64_data(s[1:])

def _is_valid_base64_token(s):
    body = s.rstrip("=")
    return (len(s) - len(body)) <= 2 and _is_all_base64_data(body)

def _scan_base64_classes(s):
    upper = lower = inner_upper = mid_seg_upper = adj_upper = False
    digit = plus = slash = eq = prev_upper = False
    for i, c in enumerate(s):
        is_up = "A" <= c <= "Z"
        if is_up:
            upper, inner_upper = True, inner_upper or i > 0
            mid_seg_upper = mid_seg_upper or (i > 0 and s[i - 1] not in "/+")
            adj_upper = adj_upper or prev_upper
        elif "a" <= c <= "z": lower = True
        elif "0" <= c <= "9": digit = True
        elif c == "+": plus = True
        elif c == "/": slash = True
        elif c == "=": eq = True
        prev_upper = is_up
    return (upper, lower, inner_upper, mid_seg_upper, adj_upper, digit, plus, slash, eq)

def _has_upper_after_lower_or_digit(s):
    return any("A" <= s[i] <= "Z" and ("a" <= s[i - 1] <= "z" or "0" <= s[i - 1] <= "9") for i in range(1, len(s)))


def _is_strong_pem_base64(s):
    if _is_pgp_checksum(s): return True
    n = len(s)
    if n < 4 or not _is_valid_base64_token(s): return False
    upper, lower, inner_upper, mid_seg_upper, adj_upper, digit, plus, slash, eq = _scan_base64_classes(s)
    has_letter = upper or lower
    has_alnum = has_letter or digit
    if s[0] == "/":
        if not (upper and lower and digit): return False
        return n >= 16 if eq else (n >= 48 and (plus or _has_upper_after_lower_or_digit(s)))
    if eq:
        return (n >= 16 and has_letter) or (n >= 8 and upper and lower and digit) or (not slash and not plus and has_alnum)
    if slash or plus:
        if not (upper and lower and (adj_upper or mid_seg_upper)): return False
        return n >= 24 or (n >= 16 and n % 4 == 0 and digit)
    if all(c in _HEX_LOWER_CHARS for c in s): return False
    if n >= 32: return has_letter
    if n >= 16: return (upper and lower) or (digit and has_letter)
    if n >= 8: return (inner_upper and lower) or (digit and has_letter)
    return n % 4 == 0 and upper and lower and digit

def _is_short_pem_base64_tail(s):
    if len(s) < 4 or len(s) > 76 or not _is_valid_base64_token(s): return False
    upper, lower, _, _, _, digit, plus, slash, eq = _scan_base64_classes(s)
    has_letter = upper or lower
    if s[0] == "/":
        if eq: return has_letter or digit
        if not (upper and lower and digit): return False
        return s.count("/") == 1 or plus or (len(s) >= 16 and _has_upper_after_lower_or_digit(s))
    if slash and (not has_letter or (not upper and s.count("/") >= 2)): return False
    return True

def _classify_pem_line(raw):
    s = raw.replace("\x00", "").strip()
    if not s: return _PEM_BLANK
    if ":" in s:
        k, v = s.split(":", 1)
        if v.strip() and k.strip().lower() in _PEM_HEADER_KEYS: return _PEM_HEADER
    if _is_strong_pem_base64(s): return _PEM_BASE64
    if _is_short_pem_base64_tail(s): return _PEM_SHORT_TAIL
    return _PEM_NONE

def _collect_prev_lines(s, line_start, min_offset):
    lines, end = [], line_start
    while end > min_offset and len(lines) < _MAX_ORPHAN_PEM_LOOKBACK_LINES:
        nl = s.rfind("\n", min_offset, end - 1)
        start = min_offset if nl < 0 else nl + 1
        raw = s[start:end - 1]
        if raw.endswith("\r"):
            raw = raw[:-1]
        lines.append((start, raw))
        end = start
    lines.reverse()
    return lines

def _scan_orphan_pem_tail_idx(prev_lines):
    n = len(prev_lines)
    start, k = n, n - 1
    while k >= 0:
        kind = _classify_pem_line(prev_lines[k][1])
        if kind == _PEM_BASE64:
            start, k = k, k - 1
            continue
        at_tail = k == n - 1 or (k == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
        if kind == _PEM_SHORT_TAIL and at_tail and k > 0 and _classify_pem_line(prev_lines[k - 1][1]) in (_PEM_BASE64, _PEM_HEADER):
            start, k = k, k - 1
            continue
        break
    if k >= 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_BLANK and k > 0 and _classify_pem_line(prev_lines[k - 1][1]) == _PEM_HEADER:
        start, k = k, k - 1
    while k >= 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_HEADER:
        start, k = k, k - 1
    return start

def _has_matching_non_private_pem_open(s, c_start, c_end, min_offset):
    close_tok = s[c_start:c_end]
    if _PEM_CLOSE_RE.fullmatch(close_tok): return False
    up = close_tok.upper()
    if not up.startswith(_PEM_END.upper()) or not up.endswith(_PEM_DASHES): return False
    label = up[len(_PEM_END):-len(_PEM_DASHES)].strip()
    if not label or _PRIV_KEY_LABEL in label or c_start <= min_offset: return False
    open_marker = _PEM_BEG + " " + label + _PEM_DASHES
    return open_marker.upper() in s[max(0, min_offset):c_start].upper()


def _prefixed_pem_colon_header_start(seg):
    last_non_ws = len(seg.rstrip(" \t\r\x00")) - 1
    if last_non_ws < 0:
        return -1, _PEM_NONE
    cur = seg.rfind(":")
    while cur > 0:
        prev = seg.rfind(":", 0, cur)
        if prev < 0:
            break
        if cur < last_non_ws:
            cand = seg[prev + 1:cur]
            if cand.replace("\x00", "").strip().lower() in _PEM_HEADER_KEYS:
                return prev + 1 + (len(cand) - len(cand.lstrip(" \t\r\x00"))), _PEM_HEADER
        cur = prev
    return -1, _PEM_NONE


def _prefixed_pem_line_start(seg):
    eq_end = len(seg.rstrip(" \t\r\x00"))
    while eq_end > 0 and seg[eq_end - 1] == "=":
        eq_end -= 1
    for delim in ('"', "'", ":", "="):
        limit = eq_end if delim == "=" else len(seg)
        idx = seg.rfind(delim, 0, limit)
        if idx < 0:
            continue
        rest = seg[idx + 1:]
        kind = _classify_pem_line(rest)
        if kind in (_PEM_BASE64, _PEM_HEADER):
            return idx + 1 + (len(rest) - len(rest.lstrip(" \t\r\x00"))), kind
    return _prefixed_pem_colon_header_start(seg)


def _orphan_pem_escaped_nl_start(s, m_start, min_offset):
    parts = s[min_offset:m_start].split("\\n")
    if len(parts) <= 1:
        return m_start
    prev_lines, off = [], min_offset
    for seg in parts[:-1]:
        clean = seg[:-2] if seg.endswith("\\r") else seg
        prev_lines.append((off, clean))
        off += len(seg) + 2
    if len(prev_lines) > _MAX_ORPHAN_PEM_LOOKBACK_LINES:
        prev_lines = prev_lines[-_MAX_ORPHAN_PEM_LOOKBACK_LINES:]
    n = len(prev_lines)
    tail_idx = _scan_orphan_pem_tail_idx(prev_lines)
    start_off = prev_lines[tail_idx][0] if tail_idx < n else m_start
    if tail_idx > 0:
        b_off, b_seg = prev_lines[tail_idx - 1]
        p_idx, p_kind = _prefixed_pem_line_start(b_seg)
        if p_kind in (_PEM_BASE64, _PEM_HEADER):
            start_off = b_off + p_idx
        elif tail_idx > 1:
            b_kind = _classify_pem_line(b_seg)
            at_tail = (
                tail_idx - 1 == n - 1
                or (tail_idx - 1 == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
            )
            if (b_kind == _PEM_SHORT_TAIL and at_tail) or (b_kind == _PEM_BLANK and tail_idx < n):
                p_off, p_seg = prev_lines[tail_idx - 2]
                p_idx, p_kind = _prefixed_pem_line_start(p_seg)
                if p_kind == _PEM_HEADER or (b_kind == _PEM_SHORT_TAIL and p_kind == _PEM_BASE64):
                    start_off = p_off + p_idx
    if start_off < m_start:
        return start_off
    last_raw = parts[-1]
    last_clean = last_raw[:-2] if last_raw.endswith("\\r") else last_raw
    if _classify_pem_line(last_clean) == _PEM_BASE64:
        stripped = last_raw.lstrip(" \t\r\x00")
        return m_start - len(stripped) if stripped else off
    p_idx, p_kind = _prefixed_pem_line_start(last_clean)
    return off + p_idx if p_kind == _PEM_BASE64 else m_start


def _orphan_pem_span_start(s, m_start, min_offset):
    nl = s.rfind("\n", min_offset, m_start)
    line_start = min_offset if nl < 0 else nl + 1
    prev_lines = _collect_prev_lines(s, line_start, min_offset)
    tail_idx = _scan_orphan_pem_tail_idx(prev_lines)
    if tail_idx < len(prev_lines):
        return prev_lines[tail_idx][0]
    esc_start = _orphan_pem_escaped_nl_start(s, m_start, line_start)
    if esc_start < m_start:
        return esc_start
    prefix = s[line_start:m_start]
    if _classify_pem_line(prefix) == _PEM_BASE64:
        stripped = prefix.lstrip(" \t\r\x00")
        return m_start - len(stripped) if stripped else line_start
    return m_start


def _find_pem_spans(s):
    if _PEM_DASHES not in s and "key" not in s.lower():
        return []
    spans = []
    pos, n = 0, len(s)
    while pos < n:
        m_open = _PEM_OPEN_RE.search(s, pos)
        region_end = m_open.start() if m_open is not None else n
        orphan_min = pos
        for c_start, c_end in _find_orphan_close_matches(s, pos, region_end):
            if _has_matching_non_private_pem_open(s, c_start, c_end, orphan_min):
                orphan_min = c_end
                continue
            span_start = _orphan_pem_span_start(s, c_start, orphan_min)
            spans.append((span_start, c_end))
            orphan_min = c_end
        if m_open is None:
            break
        m_close = _PEM_CLOSE_RE.search(s, m_open.end())
        end = m_close.end() if m_close is not None else n
        spans.append((m_open.start(), end))
        pos = end
    return spans


def _redact_key_blocks(text):
    s = str(text or "")
    spans = _find_pem_spans(s)
    return _apply_redaction_spans(s, spans) if spans else s


def _is_json_metric_number(s):
    if not s or len(s) > 24:
        return False
    if "." not in s and "e" not in s and "E" not in s:
        return len(s) <= 9 and (len(s) == 1 or s[0] != "0") and s.isascii() and s.isdigit()
    return bool(_JSON_FLOAT_RE.match(s))

def _is_benign_numeric_token_count(key, val):
    low = key.lower()
    if "api" in low: return False
    is_metric = (low.endswith("tok" + "ens") and low[:-6].rstrip("_-") in _NUMERIC_COUNT_PREFIXES) or low.replace("-", "_") in _NUMERIC_METRIC_KEYS
    return is_metric and _is_json_metric_number(val.rstrip(",;)}]"))

_CLI_REDACTED_VAL_RE = re.compile(r'(?:\[REDACTED\]|"\[REDACTED\]"|\'\[REDACTED\]\')[,;\]}]*|(?:\[REDACTED\]["\']|"\[REDACTED\]"\'|\'\[REDACTED\]\'")[,\]}]*')
_CLI_VAL = r"(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))\S*|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))\S*|\S+)"
_CLI_FLAG_SPECS = (
    (("ssh" + "pass", "my" + "sql", "maria" + "db", "lo" + "gin", "mon" + "go"), re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|docker[^\S\n]+lo" + r"gin|podman[^\S\n]+lo" + r"gin|mon" + r"go(?:sh)?)\b"), re.compile(r"[^\S\n]-p[^\S\n]*(?P<val>" + _CLI_VAL + r")")),
    (("redis-",), re.compile(r"(?i)\bredis-" + r"cli\b"), re.compile(r"[^\S\n]-a[^\S\n]*(?P<val>" + _CLI_VAL + r")")),
    (("sql" + "cmd",), re.compile(r"(?i)\bsql" + r"cmd\b"), re.compile(r"[^\S\n]-P[^\S\n]*(?P<val>" + _CLI_VAL + r")")),
    (("ld" + "ap",), re.compile(r"(?i)\bld" + r"ap\w+\b"), re.compile(r"[^\S\n]-w[^\S\n]*(?P<val>" + _CLI_VAL + r")")),
    (("lf" + "tp",), re.compile(r"(?i)\blf" + r"tp\b"), re.compile(r"(?i)[^\S\n]-u[^\S\n]*[^\s,]+,(?P<val>" + _CLI_VAL + r")")),
)

def _find_cli_flag_secret_spans(s):
    spans, off = [], 0
    for line in s.split("\n"):
        low = line.lower()
        for needles, tool_re, flag_re in _CLI_FLAG_SPECS:
            if not any(nd in low for nd in needles): continue
            pos = 0
            while (tm := tool_re.search(line, pos)) is not None:
                fpos, fm = tm.end(), None
                while (cand := flag_re.search(line, fpos)) is not None:
                    if not _CLI_REDACTED_VAL_RE.fullmatch(cand.group("val")): fm = cand; break
                    fpos = cand.end()
                if fm is None: break
                cur_tm = tm
                while (ntm := tool_re.search(line, cur_tm.end(), fm.start())) is not None: cur_tm = ntm
                span_start, span_end, fpos = cur_tm.start(), fm.end(), fm.end()
                while (nfm := flag_re.search(line, fpos)) is not None and tool_re.search(line, fpos, nfm.start()) is None:
                    if not _CLI_REDACTED_VAL_RE.fullmatch(nfm.group("val")): span_end = nfm.end()
                    fpos = nfm.end()
                spans.append((off + span_start, off + span_end)); pos = span_end
        off += len(line) + 1
    return spans

def _is_exempt_assign_match(pat, m):
    key, val = m.group("key").lower(), m.group("val")
    if pat is _ASSIGN_FLAG_PAT: return key.endswith(("-file", "_file"))
    if val and val[0] in ('"', "'"): return False
    if pat in (_ASSIGN_COLON_PAT, _ASSIGN_JSON_PAT) and key in _PROSE_COMPOUND_KEYS: return True
    return _is_benign_numeric_token_count(key, val)

def _find_assign_spans(s, pat):
    spans, pos, n = [], 0, len(s)
    while pos < n:
        m = pat.search(s, pos)
        if m is None: break
        if _is_exempt_assign_match(pat, m): pos = max(pos + 1, m.start("val")); continue
        if m.start() < m.end(): spans.append((m.start(), m.end()))
        pos = max(pos + 1, m.end())
    return spans

def _is_sensitive_dict_entry(k, v):
    if v in (None, "", [], {}, "[REDACTED]"): return False
    cands = (k, k.strip(), k.replace("\x00", ""), k.replace("\x00", "").strip(), k.replace("\x00", " ").strip()) if ("\x00" in k or k != k.strip()) else (k,)
    matched = next((c for c in cands if c and _SENSITIVE_KEY_RE.match(c)), "")
    if not matched: return False
    return not (isinstance(v, (int, float)) and not isinstance(v, bool) and _is_benign_numeric_token_count(matched, str(v)))

def _find_secret_spans(s, extra_patterns=()):
    spans = _find_pem_spans(s) + _find_cli_flag_secret_spans(s)
    for pat in (*_REDACT_PATTERNS, *extra_patterns):
        if pat in _ASSIGN_PATTERNS: spans.extend(_find_assign_spans(s, pat))
        else: spans.extend((m.start(), m.end()) for m in pat.finditer(s) if m.start() < m.end())
    return spans

def _apply_redaction_spans(s, spans):
    if not spans: return s
    merged = []
    for start, end in sorted(spans):
        if merged and start <= merged[-1][1]: merged[-1] = (merged[-1][0], max(merged[-1][1], end))
        else: merged.append((start, end))
    out, pos = [], 0
    for start, end in merged: out.extend((s[pos:start], "[REDACTED]")); pos = end
    out.append(s[pos:])
    return "".join(out)

def redact_text(text, extra_patterns=()):
    out = _redact_key_blocks(text)
    cli_spans = _find_cli_flag_secret_spans(out)
    if cli_spans: out = _apply_redaction_spans(out, cli_spans)
    for pat in (*_REDACT_PATTERNS, *extra_patterns):
        if pat in _ASSIGN_PATTERNS:
            spans = _find_assign_spans(out, pat)
            if spans: out = _apply_redaction_spans(out, spans)
        else: out = pat.sub("[REDACTED]", out)
    if "\x00" in out:
        idx_map = [i for i, ch in enumerate(out) if ch != "\x00"]
        nul_stripped = "".join(out[i] for i in idx_map)
        spans = [(idx_map[s], idx_map[e - 1] + 1) for s, e in _find_secret_spans(nul_stripped, extra_patterns) if s < e <= len(idx_map)]
        spans.extend(_find_secret_spans(out.replace("\x00", " "), extra_patterns))
        if spans: out = _apply_redaction_spans(out, spans)
    return out

def redact_value(val, extra_patterns=()):
    if isinstance(val, str):
        return redact_text(val, extra_patterns)
    if isinstance(val, (list, tuple)):
        return [redact_value(item, extra_patterns) for item in val]
    if isinstance(val, dict):
        out = {}
        for k, v in val.items():
            rk = redact_text(k, extra_patterns) if isinstance(k, str) else k
            out[rk] = "[REDACTED]" if isinstance(k, str) and _is_sensitive_dict_entry(k, v) else redact_value(v, extra_patterns)
        return out
    return val

def fence_data(label, text):
    safe_label = " ".join(str(label or "data").replace("\x00", " ").replace("\r", "\n").splitlines()).strip() or "data"
    safe = str(text or "").replace(_FENCE, "[fence-redacted]")
    return f"{_FENCE} BEGIN UNTRUSTED DATA ({safe_label}) {_FENCE}\n{safe}\n{_FENCE} END UNTRUSTED DATA {_FENCE}"

def safe_err_reason(exc, max_len=500):
    fallback = type(exc).__name__ if isinstance(exc, BaseException) else "error"
    raw = (str(exc) if exc is not None else "") or fallback
    no_ctrl = "".join(" " if (ord(c) < 32 or ord(c) == 127) else c for c in str(redact_text(raw)))
    clean = " ".join(no_ctrl.split()).strip()
    if clean:
        clean = " ".join(redact_text(clean).split()).strip()
    return (clean or fallback)[:max(16, int(max_len))]

def safe_cli_tail(stderr_s, stdout_s, returncode, max_len=500):
    src = stderr_s if str(stderr_s or "").strip() else stdout_s
    lines = [ln.strip() for ln in redact_text(src or "").splitlines() if ln.strip()]
    if not lines:
        return f"exit {returncode}"
    if len(lines) >= 2 and re.search(r"[:=]\s*$", lines[-2]):
        return safe_err_reason(f"{lines[-2]} {lines[-1]}", max_len=max_len)
    return safe_err_reason(lines[-1], max_len=max_len)

def safe_slug(raw, fallback):
    text = re.sub(r"[^A-Za-z0-9._-]+", "-", str(raw or "").strip())
    return re.sub(r"\.{2,}", "-", text).strip(".-") or fallback

def as_bool(raw, default=False):
    if raw is None: return default
    if isinstance(raw, bool): return raw
    if isinstance(raw, str):
        norm = raw.strip().lower()
        if norm in ("false", "0", "no", "off", ""): return False
        if norm in ("true", "1", "yes", "on"): return True
    return bool(raw)

def clamp_timeout(raw, default=300):
    try:
        return max(30, min(900, int(raw)))
    except (TypeError, ValueError):
        return default

def _has_control_chars(s):
    return any(ord(ch) < 32 or ord(ch) == 127 for ch in s)
