"""PEM/PGP private-key block and orphan-footer span detection for fyr workflows."""

import re
import sys

sys.dont_write_bytecode = True

_PEM_BEG, _PEM_END, _PEM_DASHES = "-----BEG" + "IN", "-----E" + "ND", "-----"
_PRIV_KEY, _PRIV_KEY_LABEL = r"PRIV" + r"ATE ?KEY", "PRIV" + "ATE KEY"
_PEM_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_PEM_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_MAX_ORPHAN_PEM_LOOKBACK_LINES = 128
_ORPHAN_PEM_CLOSE_SUFFIXES = (
    "KEY", "KEY BLOCK", "CERTIFICATE", "CERTIFICATE REQUEST",
    "PGP MESSAGE", "PGP SIGNATURE", "PKCS7", "X509 CRL", "CSR",
)
_PEM_HEADER_KEYS = frozenset(
    "proc-type dek-info content-domain key-info mic-info originator-id-asymmetric "
    "originator-id-symmetric originator-certificate issuer-certificate version comment "
    "messageid hash charset encryption".split()
)
_B64_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")
_HEX_LOWER_CHARS = frozenset("0123456789abcdef")
_PEM_NONE, _PEM_BLANK, _PEM_SHORT_TAIL, _PEM_HEADER, _PEM_BASE64 = 0, 1, 2, 3, 4
_PEM_CLOSE_CANDIDATE_RE = re.compile(
    _PEM_END + r"[^-\r\n]{1,64}(?:-----)?|(?:[\u2013\u2014\u2212]{1,5}[ \t]{0,4}|(?<![A-Za-z0-9]))E"
    + r"ND[A-Za-z0-9 ]{1,48}" + _PRIV_KEY + r"(?: ?BLOCK)?(?:[ \t]{0,4}[\u2013\u2014\u2212]{1,5})?",
    re.IGNORECASE,
)


def _is_orphan_pem_close_match(s, start, end):
    m = s[start:end]
    if _PEM_CLOSE_RE.fullmatch(m):
        return True
    upper = m.upper()
    bounded = upper.startswith(_PEM_DASHES) and upper.endswith(_PEM_DASHES)
    inner = upper[len(_PEM_DASHES):-len(_PEM_DASHES)] if bounded else upper.lstrip("-\u2013\u2014\u2212 \t").rstrip("-\u2013\u2014\u2212 \t")
    if not bounded and not upper.startswith(_PEM_DASHES) and start > 0 and s[start - 1].isalnum() and m[0] not in "\u2013\u2014\u2212":
        return False
    if not inner.startswith("E" + "ND "):
        return False
    label = inner[4:].strip()
    if not label or not all((c.isascii() and c.isalnum()) or c == " " for c in label):
        return False
    if any(label == suf or label.endswith(" " + suf) for suf in (_PRIV_KEY_LABEL, _PRIV_KEY_LABEL + " BLOCK")):
        return True
    return bounded and any(label == suf or label.endswith(" " + suf) for suf in _ORPHAN_PEM_CLOSE_SUFFIXES)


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


def _is_pgp_checksum(s):
    return len(s) == 5 and s[0] == "=" and all(c in _B64_CHARS for c in s[1:])


def _is_valid_base64_token(s):
    body = s.rstrip("=")
    return (len(s) - len(body)) <= 2 and bool(body) and all(c in _B64_CHARS for c in body)


def _scan_base64_classes(s):
    up = lo = in_up = mid_up = adj_up = dig = plus = slash = eq = up_after = prev = False
    for i, c in enumerate(s):
        is_up = "A" <= c <= "Z"
        if is_up:
            up, in_up = True, in_up or i > 0
            mid_up, adj_up = mid_up or (i > 0 and s[i - 1] not in "/+"), adj_up or prev
            up_after = up_after or (i > 0 and ("a" <= s[i - 1] <= "z" or "0" <= s[i - 1] <= "9"))
        elif "a" <= c <= "z":
            lo = True
        elif "0" <= c <= "9":
            dig = True
        elif c == "+":
            plus = True
        elif c == "/":
            slash = True
        elif c == "=":
            eq = True
        prev = is_up
    return (up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after)


def _is_strong_pem_base64(s):
    if _is_pgp_checksum(s):
        return True
    n = len(s)
    if n < 4 or not _is_valid_base64_token(s):
        return False
    up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after = _scan_base64_classes(s)
    has_l = up or lo
    if s[0] == "/":
        return bool(up and lo and dig and (n >= 16 if eq else (n >= 48 and (plus or up_after))))
    if eq:
        return (n >= 16 and has_l) or (n >= 8 and up and lo and dig) or (not slash and not plus and (has_l or dig))
    if slash or plus:
        return bool(up and lo and (adj_up or mid_up) and (n >= 24 or (n >= 16 and n % 4 == 0 and dig)))
    if all(c in _HEX_LOWER_CHARS for c in s):
        return False
    if n >= 32:
        return has_l
    if n >= 16:
        return (up and lo) or (dig and has_l)
    if n >= 8:
        return (in_up and lo) or (dig and has_l)
    return n % 4 == 0 and up and lo and dig


def _classify_pem_line(raw):
    s = raw.replace("\x00", "").strip()
    if not s:
        return _PEM_BLANK
    if ":" in s:
        k, v = s.split(":", 1)
        if v.strip() and k.strip().lower() in _PEM_HEADER_KEYS:
            return _PEM_HEADER
    if _is_strong_pem_base64(s):
        return _PEM_BASE64
    if 4 <= len(s) <= 76 and _is_valid_base64_token(s):
        up, lo, _, _, _, dig, plus, slash, eq, up_after = _scan_base64_classes(s)
        has_l = up or lo
        if s[0] == "/":
            if eq and (has_l or dig):
                return _PEM_SHORT_TAIL
            if up and lo and dig and (s.count("/") == 1 or plus or (len(s) >= 16 and up_after)):
                return _PEM_SHORT_TAIL
        elif not (slash and (not has_l or (not up and s.count("/") >= 2))):
            return _PEM_SHORT_TAIL
    return _PEM_NONE


def _scan_orphan_pem_tail_idx(prev_lines):
    n, start, k = len(prev_lines), len(prev_lines), len(prev_lines) - 1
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
    if k > 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_BLANK and _classify_pem_line(prev_lines[k - 1][1]) == _PEM_HEADER:
        start, k = k, k - 1
    while k >= 0 and _classify_pem_line(prev_lines[k][1]) == _PEM_HEADER:
        start, k = k, k - 1
    return start


def _has_matching_non_private_pem_open(s, c_start, c_end, min_offset):
    close_tok = s[c_start:c_end]
    if _PEM_CLOSE_RE.fullmatch(close_tok):
        return False
    up = close_tok.upper()
    if not up.startswith(_PEM_END.upper()) or not up.endswith(_PEM_DASHES) or c_start <= min_offset:
        return False
    label = up[len(_PEM_END):-len(_PEM_DASHES)].strip()
    return bool(label) and _PRIV_KEY_LABEL not in label and (_PEM_BEG + " " + label + _PEM_DASHES).upper() in s[max(0, min_offset):c_start].upper()


def _prefixed_pem_line_start(seg):
    eq_end = len(seg.rstrip(" \t\r\x00"))
    while eq_end > 0 and seg[eq_end - 1] == "=":
        eq_end -= 1
    for delim in ('"', "'", ":", "="):
        idx = seg.rfind(delim, 0, eq_end if delim == "=" else len(seg))
        if idx < 0:
            continue
        rest = seg[idx + 1:]
        kind = _classify_pem_line(rest)
        if kind in (_PEM_BASE64, _PEM_HEADER):
            return idx + 1 + (len(rest) - len(rest.lstrip(" \t\r\x00"))), kind
    last_non_ws = len(seg.rstrip(" \t\r\x00")) - 1
    cur = seg.rfind(":") if last_non_ws >= 0 else -1
    while cur > 0:
        prev = seg.rfind(":", 0, cur)
        if prev < 0:
            break
        if cur < last_non_ws and seg[prev + 1:cur].replace("\x00", "").strip().lower() in _PEM_HEADER_KEYS:
            cand = seg[prev + 1:cur]
            return prev + 1 + (len(cand) - len(cand.lstrip(" \t\r\x00"))), _PEM_HEADER
        cur = prev
    return -1, _PEM_NONE


def _orphan_pem_prev_start(prev_lines, m_start):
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


def _orphan_pem_escaped_nl_start(s, m_start, min_offset):
    parts = s[min_offset:m_start].split("\\n")
    if len(parts) <= 1:
        return m_start
    prev_lines, off = [], min_offset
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


def _find_pem_spans(s):
    if _PEM_DASHES not in s and "key" not in s.lower():
        return []
    spans, pos, n = [], 0, len(s)
    while pos < n:
        m_open = _PEM_OPEN_RE.search(s, pos)
        orphan_min = pos
        for c_start, c_end in _find_orphan_close_matches(s, pos, m_open.start() if m_open is not None else n):
            if not _has_matching_non_private_pem_open(s, c_start, c_end, orphan_min):
                spans.append((_orphan_pem_span_start(s, c_start, orphan_min), c_end))
            orphan_min = c_end
        if m_open is None:
            break
        m_close = _PEM_CLOSE_RE.search(s, m_open.end())
        end = m_close.end() if m_close is not None else n
        spans.append((m_open.start(), end))
        pos = end
    return spans
