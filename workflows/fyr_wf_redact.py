"""Secret redaction, prompt fencing, and string sanitization helpers for fyr workflows."""

import os
import re
import sys

sys.dont_write_bytecode = True

_FENCE = f"====={os.urandom(8).hex()}====="
_PEM_BEG, _PEM_END, _PEM_DASHES = "-----BEG" + "IN", "-----E" + "ND", "-----"
_PRIV_KEY, _PRIV_KEY_LABEL = r"PRIV" + r"ATE ?KEY", "PRIV" + "ATE KEY"
_PEM_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_PEM_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----", re.IGNORECASE)
def _build_assign_key(key_sep):
    suf = r"(?:[" + key_sep + r"][A-Za-z0-9" + key_sep + r"]{1,32}|[0-9]{1,8}(?:[" + key_sep + r"][A-Za-z0-9" + key_sep + r"]{1,32})?)?"
    return (
        r"(?:(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,47}[_-])?pa" + r"ss" + suf
        + r"|(?!oldp" + r"wd\b)(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,47}[_-]|[a-z0-9]{1,32})?(?:pa" + r"ss(?:word|wd|phrase)|p" + r"wd"
        + r"|(?:api|sec" + r"ret)[" + key_sep + r"]?key|tok" + r"en|(?:client[_-]?|app[_-]?)?sec" + r"ret)s?" + suf
        + r"|(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,47}[_-]|[a-z0-9]{1,32})?(?:acc" + r"ess|acc" + r"ount|sto" + r"rage)[" + key_sep + r"]?key(?![" + key_sep + r"]name\b)" + suf + r")"
    )

_ASSIGN_KEY_BARE, _ASSIGN_KEY_QUOTED = _build_assign_key(r"_-"), _build_assign_key(r"_ -")
_SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:" + _ASSIGN_KEY_QUOTED
    + r"|(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:auth(?:orization)?|priv" + r"ate[_ -]?key"
    + r"|(?:set[_-]?)?cook" + r"ie|creden" + r"tials?|bear" + r"er)(?:[_ -][A-Za-z0-9_-]{1,32})?)\Z"
)
_PROSE_COMPOUND_KEYS = frozenset(p + "pa" + "ss" for p in ("must-", "must_", "fast-", "smoke-", "first-", "second-", "single-", "multi-"))
_NUMERIC_COUNT_PREFIXES = frozenset("est always_on_est input output max min total actual cache cache_read cacheread cache_write cachewrite cached prompt completion context budget used limit num count window last_actual lastactual turn peak".split())
_NUMERIC_METRIC_KEYS = frozenset({"mean_tok" + "en_efficiency", "tok" + "en_efficiency", "tok" + "ens_in", "tok" + "ens_out", "tok" + "en_count", "tok" + "en_budget", "tok" + "en_limit"})
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_CRED_ASSIGN_RE = re.compile(r"(?i)(?:^|[^A-Za-z0-9]|\\[nrt])(?P<flag>--)?(?:(?P<qopen>[\"'])(?P<qkey>" + _ASSIGN_KEY_QUOTED + r")(?P<qclose>[\"'])|(?P<key>" + _ASSIGN_KEY_BARE + r")[\"']?)[ \t]*(?P<sep>[:=]|[ \t])[ \t]*")
_AUTH_ASSIGN_RE = re.compile(r"(?i)" + _WORD_BOUNDARY + r"(?P<qopen>[\"'])?(?P<key>auth" + r"orization)(?P<qclose>[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_AUTH_SCHEMES = frozenset({"bear" + "er", "basic", "tok" + "en", "digest"})
_AUTH_SCHEME_RE, _B64_AUTH8_RE, _B64_AUTH16_RE = re.compile(r"^[A-Za-z0-9._\-]{1,64}\Z"), re.compile(r"^[A-Za-z0-9+/=]{8,}\Z"), re.compile(r"^[A-Za-z0-9+/]{16,}={0,2}\Z")
_KV_AUTH_RE, _CRED_VAL16_RE = re.compile(r"(?i)(?P<qopen>[\"'])?(?P<key>_?au" + r"th|\.?dockerconfig" + r"json|creden" + r"tials?)(?P<qclose>[\"'])?[ \t]*(?P<sep>[:=])[ \t]*"), re.compile(r"^[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}\Z")
_USER_CRED_VAL_RE = re.compile(r'^(?:\\)?(?:(?P<q>["\'])(?:[A-Za-z0-9_.][^\s:%"\']{0,63})?[:%]|(?:["\'][A-Za-z0-9_.][^\s:%"\']{0,63}["\']|(?:[A-Za-z0-9_.][^\s:%"\']{0,63})?["\']?)[:%])(?P<rest>.*)\Z')
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})

_TOK_PATS = (
    r"AI" + r"za[0-9A-Za-z\-_]{30,50}\b", r"ya" + r"29\.[0-9A-Za-z\-_.]{10,}", r"GOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b",
    r"1/" + r"/0[A-Za-z0-9_\-]{20,}", r"gh" + r"[pousr]_[A-Za-z0-9_]{20,}\b", r"github_" + r"pat_[A-Za-z0-9_]{20,}\b",
    r"gl" + r"(?:pat|dt|rt|ptt)-[A-Za-z0-9_\-]{12,}\b", r"(?:xo" + r"x(?:[baprs]|e-[0-9])|xap" + r"p-[0-9])-[A-Za-z0-9\-]{10,}",
    r"sk" + r"-(?:ant|proj|svcacct|admin|None)-[A-Za-z0-9_\-]{8,}\b", r"sk" + r"-[A-Za-z0-9\-_]{20,}\b",
    r"[sr]k" + r"_(?:live|test)_[A-Za-z0-9]{16,}\b", r"wh" + r"sec_[A-Za-z0-9]{16,}\b", r"py" + r"pi-[A-Za-z0-9\-_]{15,}\b",
    r"AGE-" + r"SECRET-KEY-(?:PQ-)?1[0-9A-Z]{9,}\b", r"do" + r"[por]_v1_[A-Za-z0-9]{16,}\b", r"npm" + r"_[A-Za-z0-9]{20,}\b",
    r"hf" + r"_[A-Za-z0-9]{20,}\b", r"dckr" + r"_(?:pat|oat)_[A-Za-z0-9_\-]{8,}", r"(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b",
    r"S" + r"G\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}\b", r"hv" + r"[sbr]\.[A-Za-z0-9_\-]{20,}\b",
    r"[A-Za-z0-9]{6,}\.at" + r"lasv1\.[A-Za-z0-9_=\-]{13,}", r"ey" + r"J[A-Za-z0-9_\-]{8,}\.(?:[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*|[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]{8,})",
)
_REDACT_PATTERNS = tuple(re.compile(_TOK_BOUNDARY + p) for p in _TOK_PATS) + (
    re.compile(r"(?i)(?:https?://)?disc" + r"ord(?:app)?\.com[:.]?[0-9]*/api(?:/v[0-9]+)?/web" + r"hooks/[^\s\"'<>]*"),
    re.compile(r"(?i)(?:https?://[^:\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"),
    re.compile(r"(?i)[?&]si" + r"g=[A-Za-z0-9%_\-]{16,}"),
    re.compile(r"(?i)(?:account" + r"key|sharedaccess" + r"key|storage_" + r"key|access_" + r"key)[ \t]*=[ \t]*(?!\"(?:\[REDACTED\]|)\"(?=$|[\s,;)\]}]|'(?:$|[\s,;)\]}]))|'(?:\[REDACTED\]|)'(?=$|[\s,;)\]}]|\"(?:$|[\s,;)\]}]))|\[REDACTED\](?![^\s,;)\"'\]}]))(?:\"(?:[^\"\\\r\n]|\\.)+\"|'(?:[^'\\\r\n]|\\.)+'|[^\s,;)\"'\]}]+)"),
    re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er\s+(?!\[REDACTED\](?![^\s,;)\"'\]}]|\"(?![\s,;)\]}]|$|'(?:$|[\s,;)\]}]))|'(?![\s,;)\]}]|$|\"(?:$|[\s,;)\]}]))|[ \t]+(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'|[A-Za-z0-9._\-~+/]{12,})))(?:\[REDACTED\](?:(?:[^\s,;)\"'\]}]|\"(?![\s,;)\]}]|$|'(?:$|[\s,;)\]}]))[^\"\r\n]*(?:\"|$)|'(?![\s,;)\]}]|$|\"(?:$|[\s,;)\]}]))[^'\r\n]*(?:'|$))+|[ \t]+(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'|[A-Za-z0-9._\-~+/]{12,}=*))|[A-Za-z0-9._\-~+/]{12,}=*)"),
    re.compile(r"(?i)(?:(?:\"(?:set-)?cook" + r"ie\"|'(?:set-)?cook" + r"ie')[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*(?:[,\]}]|\r|\n|$))[^\r\n]+|(?:set-)?cook" + r"ie[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*;?[ \t]*(?:\r|\n|$))[^\r\n]+)"),
    re.compile(r"(?i)document\.cook" + r"ie[ \t]*=[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|`(?:\[REDACTED\]|)`|\[REDACTED\])[ \t]*(?:;|\r|\n|$))(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))|`(?:[^`\\\r\n]|\\.)*(?:`|\\?(?=[\r\n]|$))|[^\r\n;\"'`])+"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@"),
    re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"),
)


_MAX_ORPHAN_PEM_LOOKBACK_LINES = 128
_ORPHAN_PEM_CLOSE_SUFFIXES = ("KEY", "KEY BLOCK", "CERTIFICATE", "CERTIFICATE REQUEST", "PGP MESSAGE", "PGP SIGNATURE", "PKCS7", "X509 CRL", "CSR")
_PEM_HEADER_KEYS = frozenset("proc-type dek-info content-domain key-info mic-info originator-id-asymmetric originator-id-symmetric originator-certificate issuer-certificate version comment messageid hash charset encryption".split())
_B64_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")
_HEX_LOWER_CHARS = frozenset("0123456789abcdef")
_PEM_NONE, _PEM_BLANK, _PEM_SHORT_TAIL, _PEM_HEADER, _PEM_BASE64 = 0, 1, 2, 3, 4
_PEM_CLOSE_CANDIDATE_RE = re.compile(_PEM_END + r"[^-\r\n]{1,64}(?:-----)?|(?:[\u2013\u2014\u2212]{1,5}[ \t]{0,4}|(?<![A-Za-z0-9]))E" + r"ND[A-Za-z0-9 ]{1,48}" + _PRIV_KEY + r"(?: ?BLOCK)?(?:[ \t]{0,4}[\u2013\u2014\u2212]{1,5})?", re.IGNORECASE)

def _is_orphan_pem_close_match(s, start, end):
    m = s[start:end]
    if _PEM_CLOSE_RE.fullmatch(m): return True
    upper = m.upper()
    bounded = upper.startswith(_PEM_DASHES) and upper.endswith(_PEM_DASHES)
    inner = upper[len(_PEM_DASHES):-len(_PEM_DASHES)] if bounded else upper.lstrip("-\u2013\u2014\u2212 \t").rstrip("-\u2013\u2014\u2212 \t")
    if not bounded and not upper.startswith(_PEM_DASHES) and start > 0 and s[start - 1].isalnum() and m[0] not in "\u2013\u2014\u2212": return False
    if not inner.startswith("E" + "ND "): return False
    label = inner[4:].strip()
    if not label or not all((c.isascii() and c.isalnum()) or c == " " for c in label): return False
    if any(label == suf or label.endswith(" " + suf) for suf in (_PRIV_KEY_LABEL, _PRIV_KEY_LABEL + " BLOCK")): return True
    return bounded and any(label == suf or label.endswith(" " + suf) for suf in _ORPHAN_PEM_CLOSE_SUFFIXES)

def _find_orphan_close_matches(s, region_start, region_end):
    matches, off = [], region_start
    while off < region_end:
        m = _PEM_CLOSE_CANDIDATE_RE.search(s, off, region_end)
        if m is None: break
        if _is_orphan_pem_close_match(s, m.start(), m.end()): matches.append((m.start(), m.end())); off = m.end()
        else: off = m.start() + 3
    return matches

def _is_pgp_checksum(s): return len(s) == 5 and s[0] == "=" and all(c in _B64_CHARS for c in s[1:])
def _is_valid_base64_token(s): body = s.rstrip("="); return (len(s) - len(body)) <= 2 and bool(body) and all(c in _B64_CHARS for c in body)

def _scan_base64_classes(s):
    up = lo = in_up = mid_up = adj_up = dig = plus = slash = eq = up_after = prev = False
    for i, c in enumerate(s):
        is_up = "A" <= c <= "Z"
        if is_up:
            up, in_up = True, in_up or i > 0
            mid_up, adj_up = mid_up or (i > 0 and s[i - 1] not in "/+"), adj_up or prev
            up_after = up_after or (i > 0 and ("a" <= s[i - 1] <= "z" or "0" <= s[i - 1] <= "9"))
        elif "a" <= c <= "z": lo = True
        elif "0" <= c <= "9": dig = True
        elif c == "+": plus = True
        elif c == "/": slash = True
        elif c == "=": eq = True
        prev = is_up
    return (up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after)
def _is_strong_pem_base64(s):
    if _is_pgp_checksum(s): return True
    n = len(s)
    if n < 4 or not _is_valid_base64_token(s): return False
    up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after = _scan_base64_classes(s)
    has_l = up or lo
    if s[0] == "/": return bool(up and lo and dig and (n >= 16 if eq else (n >= 48 and (plus or up_after))))
    if eq: return (n >= 16 and has_l) or (n >= 8 and up and lo and dig) or (not slash and not plus and (has_l or dig))
    if slash or plus: return bool(up and lo and (adj_up or mid_up) and (n >= 24 or (n >= 16 and n % 4 == 0 and dig)))
    if all(c in _HEX_LOWER_CHARS for c in s): return False
    if n >= 32: return has_l
    if n >= 16: return (up and lo) or (dig and has_l)
    if n >= 8: return (in_up and lo) or (dig and has_l)
    return n % 4 == 0 and up and lo and dig
def _classify_pem_line(raw):
    s = raw.replace("\x00", "").strip()
    if not s: return _PEM_BLANK
    if ":" in s:
        k, v = s.split(":", 1)
        if v.strip() and k.strip().lower() in _PEM_HEADER_KEYS: return _PEM_HEADER
    if _is_strong_pem_base64(s): return _PEM_BASE64
    if 4 <= len(s) <= 76 and _is_valid_base64_token(s):
        up, lo, _, _, _, dig, plus, slash, eq, up_after = _scan_base64_classes(s)
        has_l = up or lo
        if s[0] == "/":
            if eq and (has_l or dig): return _PEM_SHORT_TAIL
            if up and lo and dig and (s.count("/") == 1 or plus or (len(s) >= 16 and up_after)): return _PEM_SHORT_TAIL
        elif not (slash and (not has_l or (not up and s.count("/") >= 2))): return _PEM_SHORT_TAIL
    return _PEM_NONE
def _scan_orphan_pem_tail_idx(prev_lines):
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
def _has_matching_non_private_pem_open(s, c_start, c_end, min_offset):
    close_tok = s[c_start:c_end]
    if _PEM_CLOSE_RE.fullmatch(close_tok): return False
    up = close_tok.upper()
    if not up.startswith(_PEM_END.upper()) or not up.endswith(_PEM_DASHES) or c_start <= min_offset: return False
    label = up[len(_PEM_END):-len(_PEM_DASHES)].strip()
    return bool(label) and _PRIV_KEY_LABEL not in label and (_PEM_BEG + " " + label + _PEM_DASHES).upper() in s[max(0, min_offset):c_start].upper()
def _prefixed_pem_line_start(seg):
    eq_end = len(seg.rstrip(" \t\r\x00"))
    while eq_end > 0 and seg[eq_end - 1] == "=": eq_end -= 1
    for delim in ('"', "'", ":", "="):
        idx = seg.rfind(delim, 0, eq_end if delim == "=" else len(seg))
        if idx < 0: continue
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
def _orphan_pem_escaped_nl_start(s, m_start, min_offset):
    parts = s[min_offset:m_start].split("\\n")
    if len(parts) <= 1: return m_start
    prev_lines, off = [], min_offset
    for seg in parts[:-1]:
        prev_lines.append((off, seg[:-2] if seg.endswith("\\r") else seg))
        off += len(seg) + 2
    prev_lines = prev_lines[-_MAX_ORPHAN_PEM_LOOKBACK_LINES:]
    n, tail_idx = len(prev_lines), _scan_orphan_pem_tail_idx(prev_lines)
    start_off = prev_lines[tail_idx][0] if tail_idx < n else m_start
    if tail_idx > 0:
        b_off, b_seg = prev_lines[tail_idx - 1]
        p_idx, p_kind = _prefixed_pem_line_start(b_seg)
        if p_kind in (_PEM_BASE64, _PEM_HEADER): start_off = b_off + p_idx
        elif tail_idx > 1:
            b_kind = _classify_pem_line(b_seg)
            at_tail = tail_idx - 1 == n - 1 or (tail_idx - 1 == n - 2 and _is_pgp_checksum(prev_lines[n - 1][1].replace("\x00", "").strip()))
            if (b_kind == _PEM_SHORT_TAIL and at_tail) or (b_kind == _PEM_BLANK and tail_idx < n):
                p_off, p_seg = prev_lines[tail_idx - 2]
                p_idx, p_kind = _prefixed_pem_line_start(p_seg)
                if p_kind == _PEM_HEADER or (b_kind == _PEM_SHORT_TAIL and p_kind == _PEM_BASE64): start_off = p_off + p_idx
    if start_off < m_start: return start_off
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
    prev_lines, end = [], line_start
    while end > min_offset and len(prev_lines) < _MAX_ORPHAN_PEM_LOOKBACK_LINES:
        pnl = s.rfind("\n", min_offset, end - 1)
        start = min_offset if pnl < 0 else pnl + 1
        raw = s[start:end - 1]
        prev_lines.append((start, raw[:-1] if raw.endswith("\r") else raw))
        end = start
    prev_lines.reverse()
    tail_idx = _scan_orphan_pem_tail_idx(prev_lines)
    if tail_idx < len(prev_lines): return prev_lines[tail_idx][0]
    esc_start = _orphan_pem_escaped_nl_start(s, m_start, line_start)
    if esc_start < m_start: return esc_start
    prefix = s[line_start:m_start]
    if _classify_pem_line(prefix) == _PEM_BASE64:
        stripped = prefix.lstrip(" \t\r\x00")
        return m_start - len(stripped) if stripped else line_start
    return m_start
def _find_pem_spans(s):
    if _PEM_DASHES not in s and "key" not in s.lower(): return []
    spans, pos, n = [], 0, len(s)
    while pos < n:
        m_open = _PEM_OPEN_RE.search(s, pos)
        orphan_min = pos
        for c_start, c_end in _find_orphan_close_matches(s, pos, m_open.start() if m_open is not None else n):
            if not _has_matching_non_private_pem_open(s, c_start, c_end, orphan_min): spans.append((_orphan_pem_span_start(s, c_start, orphan_min), c_end))
            orphan_min = c_end
        if m_open is None: break
        m_close = _PEM_CLOSE_RE.search(s, m_open.end())
        end = m_close.end() if m_close is not None else n
        spans.append((m_open.start(), end)); pos = end
    return spans
def _redact_key_blocks(text):
    s = str(text or "")
    spans = _find_pem_spans(s)
    return _apply_redaction_spans(s, spans) if spans else s
def _is_json_metric_number(s):
    if not s or len(s) > 24: return False
    if "." not in s and "e" not in s and "E" not in s: return len(s) <= 9 and (len(s) == 1 or s[0] != "0") and s.isascii() and s.isdigit()
    return bool(_JSON_FLOAT_RE.match(s))
def _is_benign_numeric_token_count(key, val):
    low = key.lower()
    if "api" in low: return False
    is_metric = (low.endswith("tok" + "ens") and low[:-6].rstrip("_-") in _NUMERIC_COUNT_PREFIXES) or low.replace("-", "_") in _NUMERIC_METRIC_KEYS
    return is_metric and _is_json_metric_number(val.rstrip(",;)}]"))

_CLI_FLAG_SPECS = (
    (("ssh" + "pass", "my" + "sql", "maria" + "db", "lo" + "gin", "mon" + "go"), re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|docker[^\S\n]+lo" + r"gin|podman[^\S\n]+lo" + r"gin|mon" + r"go(?:sh)?)\b"), re.compile(r"[^\S\n]-p[^\S\n]*(?=\S)"), ""),
    (("redis-",), re.compile(r"(?i)\bredis-" + r"cli\b"), re.compile(r"[^\S\n]-a[^\S\n]*(?=\S)"), ""),
    (("sql" + "cmd",), re.compile(r"(?i)\bsql" + r"cmd\b"), re.compile(r"[^\S\n]-P[^\S\n]*(?=\S)"), ""),
    (("ld" + "ap",), re.compile(r"(?i)\bld" + r"ap\w+\b"), re.compile(r"[^\S\n]-w[^\S\n]*(?=\S)"), ""),
    (("lf" + "tp",), re.compile(r"(?i)\blf" + r"tp\b"), re.compile(r"(?i)[^\S\n]-u[^\S\n]*[^\s,]+,(?=\S)"), ""),
    (("sto" + "repa" + "ss", "ke" + "ypa" + "ss"), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss[^\S\n]+(?=\S)"), ""),
    (("-b", "--cook" + "ie"), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-b|--cook" + r"ie)(?:[^\S\n]+|=)(?=\S)"), "cookie"),
    (("pa" + "ss:",), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-pa" + r"ss(?:in|out|word)?[^\S\n]+(?=[\"']?pa" + r"ss:)"), "openssl"),
    (("-u", "--us" + "er"), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-u(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"']))?|--us" + r"er(?:name)?(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"'])))(?=[\\\"'A-Za-z0-9_.:%])"), "userpass"),
)

def _trim_val_end(s, start, end, in_dq, in_sq):
    while end > start and (s[end - 1] in ",;)]}" or (s[end - 1] == '"' and in_dq) or (s[end - 1] == "'" and in_sq)) and not (s[end - 1] == "]" and s.endswith("[REDACTED]", start, end)): end -= 1
    return end
def _is_cli_flag_secret(line, val_start, val_end, in_dq, in_sq, mode):
    val = line[val_start:_trim_val_end(line, val_start, val_end, in_dq, in_sq)]
    if not val or val in ("[REDACTED]", '"[REDACTED]"', "'[REDACTED]'"): return False
    if not mode: return True
    if mode == "cookie":
        if "[REDACTED]" in val: return True
        parts = val.split("=")
        return len(parts) > 1 and any(parts[i].strip("\"' \t") and parts[i + 1].strip("\"' \t") for i in range(len(parts) - 1))
    if mode == "openssl":
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'") and val[1:6].lower() == "pa" + "ss:": return val[6:-1] != "[REDACTED]"
        return val[5:] != "[REDACTED]" if val[:5].lower() == "pa" + "ss:" else val[:6].lower() in ('"pa' + "ss:", "'pa" + "ss:")
    m = _USER_CRED_VAL_RE.match(val)
    if m is None or not m.group("rest"): return False
    q, rest = m.group("q"), m.group("rest")
    return rest not in (q, "[REDACTED]" + q, "[REDACTED]\\" + q) if q else rest not in ("[REDACTED]", '"[REDACTED]"', "'[REDACTED]'")
def _find_cli_flag_secret_spans(s):
    spans, off = [], 0
    for line in s.split("\n"):
        low = line.lower()
        for needles, tool_re, flag_re, mode in _CLI_FLAG_SPECS:
            if not any(nd in low for nd in needles): continue
            if (mode == "cookie" and "=" not in line and "[REDACTED]" not in line) or (mode == "userpass" and ":" not in line and "%" not in line): continue
            pos, qpos, in_dq, in_sq = 0, 0, False, False
            if tool_re is None:
                while (cand := flag_re.search(line, pos)) is not None:
                    qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
                    v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False)
                    if _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode):
                        end = _trim_val_end(line, cand.end(), v_end, in_dq, in_sq) if mode else v_end
                        spans.append((off + cand.start(), off + end)); pos = max(end, cand.end() + 1)
                    else: pos = cand.end() if (mode == "cookie" and cand.end() < len(line) and line[cand.end()] == "-" and "=" not in line[cand.end():v_end]) else max(v_end, cand.end() + 1)
                continue
            while (tm := tool_re.search(line, pos)) is not None:
                fpos, fm, fm_end = tm.end(), None, -1
                while (cand := flag_re.search(line, fpos)) is not None:
                    qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
                    v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False)
                    if _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode): fm, fm_end = cand, v_end; break
                    fpos = max(v_end, cand.end() + 1)
                if fm is None: break
                cur_tm = tm
                while (ntm := tool_re.search(line, cur_tm.end(), fm.start())) is not None: cur_tm = ntm
                span_start, span_end, fpos = cur_tm.start(), fm_end, fm_end
                while (nfm := flag_re.search(line, fpos)) is not None and tool_re.search(line, fpos, nfm.start()) is None:
                    qpos, in_dq, in_sq = _advance_quote_state(line, qpos, nfm.end(), in_dq, in_sq)
                    nv_end = _scan_compound_end(line, nfm.end(), in_dq, in_sq, False)
                    if _is_cli_flag_secret(line, nfm.end(), nv_end, in_dq, in_sq, mode): span_end = nv_end
                    fpos = max(nv_end, nfm.end() + 1)
                spans.append((off + span_start, off + span_end)); pos = span_end
        off += len(line) + 1
    return spans

def _scan_quoted_value(s, val_start):
    if val_start >= len(s) or s[val_start] not in ('"', "'"): return None, -1
    q, i = s[val_start], val_start + 1
    while i < len(s):
        ch = s[i]
        if ch in ("\n", "\r"): return None, -1
        if ch == "\\" and i + 1 < len(s) and s[i + 1] not in ("\n", "\r"): i += 2; continue
        if ch == q: return s[val_start + 1:i], i + 1
        i += 1
    return None, -1
def _advance_quote_state(s, pos, target, in_dq, in_sq):
    while pos < target:
        ch = s[pos]
        if ch in ("\n", "\r"): in_dq = in_sq = False
        elif ch == "\\" and (in_dq or in_sq) and pos + 1 < target and s[pos + 1] not in ("\n", "\r"): pos += 2; continue
        elif ch == '"' and not in_sq and (in_dq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum()))): in_dq = not in_dq
        elif ch == "'" and not in_dq and (in_sq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum()))): in_sq = not in_sq
        pos += 1
    return pos, in_dq, in_sq
def _is_quoted_val_end(s, idx, val_q, in_dq, in_sq):
    n = len(s)
    if idx >= n or s[idx] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}"): return True
    if (val_q != '"' and s[idx] == '"' and in_dq) or (val_q != "'" and s[idx] == "'" and in_sq): return idx + 1 >= n or s[idx + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")
    return False
def _is_field_sep(s, i):
    j, n = i + 1, len(s)
    if j >= n or s[j] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}"): return True
    limit = min(n, j + 64)
    if s[j] in ('"', "'"):
        q, k = s[j], j + 1
        while k < limit and s[k] != q and s[k] not in ("\n", "\r"): k += 1
        if k < limit and s[k] == q:
            k += 1
            while k < n and s[k] in (" ", "\t"): k += 1
            return k < n and s[k] == ":"
        return False
    if s[j].isalpha() or s[j] == "_":
        k = j + 1
        while k < limit and (s[k].isalnum() or s[k] in "_.-"): k += 1
        return k < n and s[k] == "=" and k + 1 < n and s[k + 1] not in ("=", " ", "\t", "\n", "\r", ",", ";", ")", "]", "}", '"', "'")
    return False

def _scan_compound_end(s, start, in_dq, in_sq, from_quoted=False):
    i, n, unclosed_dq, unclosed_sq = start, len(s), False, False
    while i < n and s[i] not in (" ", "\t", "\n", "\f", "\r"):
        ch = s[i]
        if ch == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"): i += 2; continue
        if ((ch == '"' and in_dq) or (ch == "'" and in_sq)) and (i + 1 >= n or s[i + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")): break
        if not from_quoted and ch in (",", ";") and 0 < i - start <= 24:
            pref = s[start:i]
            if (pref == "[REDACTED]" or pref.lower() in _BENIGN_BARE_LITERALS or _is_json_metric_number(pref)) and _is_field_sep(s, i): break
        if (ch == '"' and not in_dq and not unclosed_dq) or (ch == "'" and not in_sq and not unclosed_sq):
            _, qe = _scan_quoted_value(s, i)
            if qe >= 0: i = qe; continue
            if ch == '"': unclosed_dq = True
            else: unclosed_sq = True
            if ((ch == "'" and in_dq and i + 1 < n and s[i + 1] == '"') or (ch == '"' and in_sq and i + 1 < n and s[i + 1] == "'")) and (i + 2 >= n or s[i + 2] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")): break
            contr = False
            if ch == "'" and i > start and s[i - 1].islower():
                k = i + 1
                while k < min(n, i + 4) and s[k].islower(): k += 1
                contr = s[i + 1:k] in ("t", "s", "m", "d", "re", "ve", "ll") and (k >= n or not s[k].isalnum())
            if not contr and (from_quoted or i == start or not s[i - 1].isalnum() or s.endswith("[REDACTED]", start, i) or (i + 1 < n and s[i + 1] not in (" ", "\t", "\n", "\r", ",", ";", ")", "]", "}"))):
                while i < n and s[i] not in ("\n", "\r"):
                    if s[i] == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"): i += 2; continue
                    if ((s[i] == '"' and in_dq) or (s[i] == "'" and in_sq)) and (i + 1 >= n or s[i + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")): break
                    i += 1
                break
        i += 1
    return i

def _eval_cred_assign_match(s, m, in_dq=False, in_sq=False):
    sep_start, sep_end = m.start("sep"), m.end("sep")
    sep, flag = s[sep_start:sep_end].strip(), m.group("flag") or ""
    if not sep and not flag: return None, sep_end
    if sep == "=":
        if sep_start > 0 and s[sep_start - 1] in "=!<>": return None, sep_end
        if sep_end < len(s) and s[sep_end] == "=": return None, sep_end + 1
    qopen, qclose, key = m.group("qopen"), m.group("qclose"), (m.group("qkey") or m.group("key")).lower()
    if qopen and qopen != qclose: return None, sep_end
    if flag and key.endswith(("-file", "_file")): return None, sep_end
    span_start = m.start("flag") if flag else (m.start("qopen") if qopen else m.start("key"))
    val_start = m.end()
    quoted, q_end = _scan_quoted_value(s, val_start)
    if q_end >= 0 and quoted is not None:
        if _is_quoted_val_end(s, q_end, s[val_start], in_dq, in_sq):
            if not quoted or quoted == "[REDACTED]": return None, sep_end
            if qopen and qopen == qclose and sep == ":" and not flag and (key in _PROSE_COMPOUND_KEYS or _is_benign_numeric_token_count(key, quoted)): return None, sep_end
            return (span_start, q_end), q_end
        c_dq, c_sq = in_dq and s[val_start] != '"', in_sq and s[val_start] != "'"
        trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
        return (span_start, trim_end), trim_end
    end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
    bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
    v = s[val_start:bare_end]
    if not v or v == "[REDACTED]" or v.lower() in _BENIGN_BARE_LITERALS or (flag and not sep and v.startswith("-")): return None, sep_end
    if key.endswith(("account" + "key", "sharedaccess" + "key", "storage_" + "key", "access_" + "key")): return (span_start, bare_end), bare_end
    if ("pa" + "ss") in key or ("p" + "wd") in key or ("sec" + "ret") in key:
        if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS: return None, sep_end
        if len(v) >= 4: return (span_start, bare_end), bare_end
        raw_end = end
        while raw_end > val_start and (s[raw_end - 1] in ",;" or (s[raw_end - 1] == '"' and in_dq) or (s[raw_end - 1] == "'" and in_sq)): raw_end -= 1
        return ((span_start, raw_end), raw_end) if (raw_end - val_start) >= 4 else (None, sep_end)
    if not flag and _is_benign_numeric_token_count(key, v): return None, sep_end
    if len(v) >= 8 or (len(v) >= 6 and any("0" <= c <= "9" for c in v)): return (span_start, bare_end), bare_end
    return None, sep_end

def _find_cred_assign_spans(s):
    if ":" not in s and "=" not in s and "--" not in s: return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n:
        m = _CRED_ASSIGN_RE.search(s, off)
        if m is None: break
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        span, next_off = _eval_cred_assign_match(s, m, in_dq, in_sq)
        if span is not None: spans.append(span)
        off = next_off if next_off > off else max(m.end(), off + 1)
    return spans

def _is_clean_auth_redacted(val):
    v = val.strip()
    if not v or v == "[REDACTED]": return True
    parts = v.split(None, 1)
    return len(parts) == 2 and parts[0].lower() in _AUTH_SCHEMES and parts[1].strip() == "[REDACTED]"

def _find_auth_spans(s):
    if "auth" not in s.lower(): return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n and (m := _AUTH_ASSIGN_RE.search(s, off)) is not None:
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        sep, val_start, qopen, qclose = m.group("sep"), m.end(), m.group("qopen"), m.group("qclose")
        span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
        if val_start >= n or s[val_start] in ("\n", "\r"): off = val_start + 1; continue
        quoted, q_end = _scan_quoted_value(s, val_start)
        if q_end >= 0 and quoted is not None:
            if _is_quoted_val_end(s, q_end, s[val_start], in_dq, in_sq):
                if not _is_clean_auth_redacted(quoted): spans.append((span_start, q_end))
                off = q_end; continue
            c_dq, c_sq = in_dq and s[val_start] != '"', in_sq and s[val_start] != "'"
            trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
            spans.append((span_start, trim_end)); off = trim_end; continue
        if sep == ":":
            end = val_start
            while end < n and s[end] not in ("\n", "\r"):
                if s[end] == "\\" and end + 1 < n and s[end + 1] not in ("\n", "\r"): end += 2; continue
                if ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and (end + 1 >= n or s[end + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")): break
                end += 1
            v = s[val_start:end].rstrip(" \t")
            if not _is_clean_auth_redacted(v): spans.append((span_start, val_start + len(v)))
            off = end; continue
        end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
        first_tok, ws = s[val_start:end], end
        while ws < n and s[ws] in (" ", "\t"): ws += 1
        is_scheme = bool(_AUTH_SCHEME_RE.match(first_tok)) and first_tok.lower() not in _BENIGN_BARE_LITERALS
        if ws > end and ws < n and s[ws] not in ("\n", "\r") and (first_tok == "[REDACTED]" or is_scheme) and not ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)):
            eol = ws
            while eol < n and s[eol] not in ("\n", "\r"):
                if s[eol] == "\\" and eol + 1 < n and s[eol + 1] not in ("\n", "\r"): eol += 2; continue
                if ((s[eol] == '"' and in_dq) or (s[eol] == "'" and in_sq)) and (eol + 1 >= n or s[eol + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")): break
                eol += 1
            rest = s[ws:eol].rstrip(" \t")
            if not (first_tok.lower() in _AUTH_SCHEMES and rest == "[REDACTED]"): spans.append((span_start, ws + len(rest)))
            off = eol; continue
        bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
        v = s[val_start:bare_end]
        if v and v != "[REDACTED]" and v.lower() not in _BENIGN_BARE_LITERALS: spans.append((span_start, bare_end))
        off = max(bare_end, m.end())
    return spans

def _is_kv_auth_secret(key, qopen, qclose, sep, val_q, val, unclosed=False):
    if not val or val == "[REDACTED]": return False
    if val.startswith("[REDACTED]"): return True
    tok = val.split(None, 1)[0] if unclosed else val
    if key == "au" + "th" and qopen == '"' and qclose == '"' and sep == ":" and val_q == '"': return bool(_B64_AUTH8_RE.match(tok))
    return bool(_CRED_VAL16_RE.match(tok) if key.startswith("creden") else _B64_AUTH16_RE.match(tok))

def _find_kv_auth_spans(s):
    low = s.lower()
    if "au" + "th" not in low and "dockerconfig" + "json" not in low and "creden" + "tial" not in low: return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n and (m := _KV_AUTH_RE.search(s, off)) is not None:
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        qopen, qclose, key, sep, val_start = m.group("qopen"), m.group("qclose"), m.group("key").lower(), m.group("sep"), m.end()
        span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
        if val_start >= n or s[val_start] in ("\n", "\r"): off = val_start + 1; continue
        quoted, q_end = _scan_quoted_value(s, val_start)
        if q_end >= 0 and quoted is not None:
            if _is_quoted_val_end(s, q_end, s[val_start], in_dq, in_sq):
                if _is_kv_auth_secret(key, qopen, qclose, sep, s[val_start], quoted, False): spans.append((span_start, q_end))
                off = q_end; continue
            c_dq, c_sq = in_dq and s[val_start] != '"', in_sq and s[val_start] != "'"
            trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
            if quoted.startswith("[REDACTED]") or s[q_end:q_end + 1] in ('"', "'") or _is_kv_auth_secret(key, qopen, qclose, sep, s[val_start], quoted, False) or (not quoted and s[q_end:q_end + 1] != ">"): spans.append((span_start, trim_end))
            off = trim_end; continue
        if s[val_start] in ('"', "'"):
            end = val_start + 1
            while end < n and s[end] not in ("\n", "\r"): end += 1
            if _is_kv_auth_secret(key, qopen, qclose, sep, s[val_start], s[val_start + 1:end].rstrip(" \t"), True): spans.append((span_start, end))
            off = end; continue
        bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
        if _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end], False): spans.append((span_start, bare_end))
        off = max(bare_end, m.end())
    return spans

def _is_sensitive_dict_entry(k, v):
    if not isinstance(k, str) or v is None or isinstance(v, bool) or v in ("", "[REDACTED]", [], (), {}): return False
    cands = (k, k.strip(), k.replace("\x00", ""), k.replace("\x00", "").strip(), k.replace("\x00", " ").strip()) if ("\x00" in k or k != k.strip()) else (k,)
    low = next((c.lower() for c in cands if c and _SENSITIVE_KEY_RE.match(c)), "")
    if not low or low in _PROSE_COMPOUND_KEYS: return False
    if isinstance(v, str): return not _is_benign_numeric_token_count(low, v)
    if isinstance(v, (int, float)): return not _is_benign_numeric_token_count(low, str(v))
    return True

def _find_secret_spans(s, extra_patterns=(), include_pem=True):
    spans = (_find_pem_spans(s) if include_pem else []) + _find_cred_assign_spans(s) + _find_auth_spans(s) + _find_kv_auth_spans(s) + _find_cli_flag_secret_spans(s)
    for pat in (*_REDACT_PATTERNS, *extra_patterns): spans.extend((m.start(), m.end()) for m in pat.finditer(s) if m.start() < m.end())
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
    spans = _find_secret_spans(out, extra_patterns, False)
    if "\x00" in out:
        idx_map = [i for i, ch in enumerate(out) if ch != "\x00"]
        spans.extend((idx_map[s], idx_map[e - 1] + 1) for s, e in _find_secret_spans("".join(out[i] for i in idx_map), extra_patterns) if s < e <= len(idx_map))
        spans.extend(_find_secret_spans(out.replace("\x00", " "), extra_patterns))
    return _apply_redaction_spans(out, spans) if spans else out
def redact_value(val, extra_patterns=()):
    if isinstance(val, str): return redact_text(val, extra_patterns)
    if isinstance(val, (list, tuple)): return [redact_value(item, extra_patterns) for item in val]
    if isinstance(val, dict): return {(redact_text(k, extra_patterns) if isinstance(k, str) else k): ("[REDACTED]" if isinstance(k, str) and _is_sensitive_dict_entry(k, v) else redact_value(v, extra_patterns)) for k, v in val.items()}
    return val
def fence_data(label, text):
    safe_label = " ".join(str(label or "data").replace("\x00", " ").replace("\r", "\n").splitlines()).strip() or "data"
    return f"{_FENCE} BEGIN UNTRUSTED DATA ({safe_label}) {_FENCE}\n{str(text or '').replace(_FENCE, '[fence-redacted]')}\n{_FENCE} END UNTRUSTED DATA {_FENCE}"
def safe_err_reason(exc, max_len=500):
    fallback = type(exc).__name__ if isinstance(exc, BaseException) else "error"
    raw = (str(exc) if exc is not None else "") or fallback
    clean = " ".join("".join(" " if (ord(c) < 32 or ord(c) == 127) else c for c in str(redact_text(raw))).split()).strip()
    if clean: clean = " ".join(redact_text(clean).split()).strip()
    return (clean or fallback)[:max(16, int(max_len))]
def safe_cli_tail(stderr_s, stdout_s, returncode, max_len=500):
    lines = [ln.strip() for ln in redact_text((stderr_s if str(stderr_s or "").strip() else stdout_s) or "").splitlines() if ln.strip()]
    if not lines: return f"exit {returncode}"
    return safe_err_reason(f"{lines[-2]} {lines[-1]}" if len(lines) >= 2 and re.search(r"[:=]\s*$", lines[-2]) else lines[-1], max_len=max_len)
def safe_slug(raw, fallback): return re.sub(r"\.{2,}", "-", re.sub(r"[^A-Za-z0-9._-]+", "-", str(raw or "").strip())).strip(".-") or fallback
def as_bool(raw, default=False):
    if raw is None: return default
    if isinstance(raw, bool): return raw
    if isinstance(raw, str):
        norm = raw.strip().lower()
        if norm in ("false", "0", "no", "off", ""): return False
        if norm in ("true", "1", "yes", "on"): return True
    return bool(raw)
def clamp_timeout(raw, default=300):
    try: return max(30, min(900, int(raw)))
    except (TypeError, ValueError): return default
def _has_control_chars(s): return any(ord(ch) < 32 or ord(ch) == 127 for ch in s)
