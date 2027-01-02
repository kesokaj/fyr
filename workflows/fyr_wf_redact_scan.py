"""Quote-state, auth, bearer, and CLI-flag span scanners for fyr workflows."""

import re
import sys

sys.dont_write_bytecode = True

_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})
_AUTH_ASSIGN_RE = re.compile(r"(?i)" + _WORD_BOUNDARY + r"(?P<qopen>\\?[\"'])?(?P<key>auth" + r"orization)(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_AUTH_SCHEMES = frozenset({"bear" + "er", "basic", "tok" + "en", "digest"})
_AUTH_SCHEME_RE = re.compile(r"^[A-Za-z0-9._\-]{1,64}\Z")
_B64_AUTH8_RE = re.compile(r"^[A-Za-z0-9+/=]{8,}\Z")
_B64_AUTH16_RE = re.compile(r"^[A-Za-z0-9+/]{16,}={0,2}\Z")
_KV_AUTH_RE = re.compile(r"(?i)(?P<qopen>\\?[\"'])?(?P<key>_?au" + r"th|\.?dockerconfig" + r"json|creden" + r"tials?)(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_KV_SPLIT_RE = re.compile(r"[\s,;:\[\]{}()><&?!|@#$%^*~`]+")
_KV_EQ_SEG_RE = re.compile(r"[^=]+={0,2}")
_CRED_VAL16_RE = re.compile(r"^[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}\Z")


def _is_json_metric_number(s):
    if not s or len(s) > 24:
        return False
    if "." not in s and "e" not in s and "E" not in s:
        return len(s) <= 9 and (len(s) == 1 or s[0] != "0") and s.isascii() and s.isdigit()
    return bool(_JSON_FLOAT_RE.match(s))


def _scan_quoted_value(s, val_start, in_dq=False):
    n = len(s)
    if val_start >= n:
        return None, -1
    if s[val_start:val_start + 2] == '\\"':
        i = val_start + 2
        while i < n:
            ch = s[i]
            if ch in ("\n", "\r") or (in_dq and ch == '"'):
                return None, -1
            if ch == "\\" and i + 1 < n:
                if s[i + 1] == '"':
                    return s[val_start + 2:i], i + 2
                if s[i:i + 4] == '\\\\\\"':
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
    while i < n:
        ch = s[i]
        if ch in ("\n", "\r"):
            return None, -1
        if ch == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
            i += 2
            continue
        if ch == q:
            return s[val_start + 1:i], i + 1
        i += 1
    return None, -1


def _advance_quote_state(s, pos, target, in_dq, in_sq):
    n = len(s)
    while pos < target:
        ch = s[pos]
        if ch in ("\n", "\r"):
            in_dq = in_sq = False
        elif ch == "\\":
            if pos + 1 < target:
                nxt = s[pos + 1]
                if nxt not in ("\n", "\r") and (in_dq or in_sq or nxt in ("\\", '"', "'")):
                    pos += 2
                    continue
            elif target < n and s[target] not in ("\n", "\r") and (in_dq or in_sq or s[target] in ("\\", '"', "'")):
                break
        elif ch == '"' and not in_sq:
            if in_dq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum())):
                in_dq = not in_dq
        elif ch == "'" and not in_dq:
            if in_sq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum())):
                in_sq = not in_sq
        pos += 1
    return pos, in_dq, in_sq


def _advance_cred_state(s, pos, target, in_dq, in_sq, p_depth, b_depth, c_depth):
    n = len(s)
    while pos < target:
        ch = s[pos]
        if ch in ("\n", "\r"):
            in_dq = in_sq = False
            p_depth = b_depth = c_depth = 0
        elif ch == "\\":
            if pos + 1 < target:
                nxt = s[pos + 1]
                if nxt not in ("\n", "\r") and (in_dq or in_sq or nxt in ("\\", '"', "'")):
                    pos += 2
                    continue
            elif target < n and s[target] not in ("\n", "\r") and (in_dq or in_sq or s[target] in ("\\", '"', "'")):
                break
        elif ch == '"' and not in_sq:
            if in_dq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum())):
                in_dq = not in_dq
        elif ch == "'" and not in_dq:
            if in_sq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum())):
                in_sq = not in_sq
        elif not in_dq and not in_sq:
            if ch == "(":
                p_depth += 1
            elif ch == ")" and p_depth > 0:
                p_depth -= 1
            elif ch == "[":
                b_depth += 1
            elif ch == "]" and b_depth > 0:
                b_depth -= 1
            elif ch == "{":
                c_depth += 1
            elif ch == "}" and c_depth > 0:
                c_depth -= 1
        pos += 1
    return pos, in_dq, in_sq, p_depth, b_depth, c_depth


def _scan_to_line_or_quote_end(s, start, in_dq, in_sq):
    end, n = start, len(s)
    while end < n and s[end] not in ("\n", "\r"):
        if s[end] == "\\" and end + 1 < n and s[end + 1] not in ("\n", "\r"):
            end += 2
            continue
        if ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and (end + 1 >= n or s[end + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
            break
        end += 1
    return end


def _trim_val_end(s, start, end, in_dq, in_sq):
    while end > start:
        ch = s[end - 1]
        if ch == "]" and s.endswith("[REDACTED]", start, end):
            break
        if ch in ",;)]}":
            end -= 1
        elif (ch == '"' and in_dq) or (ch == "'" and in_sq):
            bs, k = 0, end - 2
            while k >= start and s[k] == "\\":
                bs += 1
                k -= 1
            if bs % 2 == 1:
                break
            end -= 1
        else:
            break
    return end


def _is_field_sep(s, i, in_dq=False, in_sq=False):
    j, n = i + 1, len(s)
    if j >= n or s[j] in (" ", "\t", "\n", "\f", "\r"):
        return True
    if s[j] in (",", ";"):
        return False
    if s[j] in (")", "]", "}"):
        k = j
        while k < n and s[k] in (")", "]", "}"):
            k += 1
        if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
            return _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq)
        return k >= n or s[k] in (" ", "\t", "\n", "\f", "\r")
    limit = min(n, j + 64)
    if in_dq and s[j:j + 2] == '\\"':
        k = j + 2
        while k < limit and s[k] not in ("\n", "\r", '"'):
            if s[k:k + 2] == '\\"':
                k += 2
                while k < n and s[k] in (" ", "\t"):
                    k += 1
                return k < n and s[k] == ":"
            k += 1
        return False
    if s[j] in ('"', "'"):
        q, k = s[j], j + 1
        while k < limit and s[k] != q and s[k] not in ("\n", "\r"):
            k += 1
        if k < limit and s[k] == q:
            k += 1
            while k < n and s[k] in (" ", "\t"):
                k += 1
            return k < n and s[k] == ":"
        return False
    if s[j].isalpha() or s[j] == "_":
        k = j + 1
        while k < limit and (s[k].isalnum() or s[k] in "_.-"):
            k += 1
        return k < n and s[k] == "=" and k + 1 < n and s[k + 1] not in ("=", " ", "\t", "\n", "\r", ",", ";", ")", "]", "}", '"', "'")
    return False


def _is_clean_close_end(s, idx, in_dq, in_sq):
    n = len(s)
    if idx >= n or s[idx] in (" ", "\t", "\n", "\f", "\r"):
        return True
    if s[idx] in (",", ";"):
        return _is_field_sep(s, idx, in_dq, in_sq)
    if s[idx] in (")", "]", "}"):
        k = idx
        while k < n and s[k] in (")", "]", "}"):
            k += 1
        if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
            return _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq)
        if k >= n or s[k] in (" ", "\t", "\n", "\f", "\r"):
            return True
        if s[k] in (",", ";"):
            if _is_field_sep(s, k, in_dq, in_sq):
                return True
            if k + 1 < n and s[k + 1] in ("{", "["):
                return _is_field_sep(s, k + 1, in_dq, in_sq) or (
                    s[k + 1] == "[" and k + 2 < n and s[k + 2] == "{" and _is_field_sep(s, k + 2, in_dq, in_sq)
                )
            return False
        return False
    return False


def _is_quoted_val_end(s, idx, val_q, in_dq, in_sq):
    if _is_clean_close_end(s, idx, in_dq, in_sq):
        return True
    if (val_q != '"' and s[idx] == '"' and in_dq) or (val_q != "'" and s[idx] == "'" and in_sq):
        return _is_clean_close_end(s, idx + 1, False if s[idx] == '"' else in_dq, False if s[idx] == "'" else in_sq)
    return False


def _scan_compound_end(s, start, in_dq, in_sq, from_quoted=False, split_kv=True, allow_metric_sep=False):
    i, n, unclosed_dq, unclosed_sq, unclosed_edq = start, len(s), False, False, False
    while i < n and s[i] not in (" ", "\t", "\n", "\f", "\r"):
        ch = s[i]
        if in_dq and not unclosed_edq and s[i:i + 2] == '\\"':
            _, qe = _scan_quoted_value(s, i, True)
            if qe >= 0:
                i = qe
                continue
            if i > start and (i + 2 >= n or s[i + 2] in ("\n", "\r", ",", ";", ")", "]", "}", '"')):
                break
            unclosed_edq = True
            while i < n and s[i] not in ("\n", "\r", '"'):
                if s[i] == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
                    i += 2
                    continue
                i += 1
            break
        if ch == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
            i += 2
            continue
        if ((ch == '"' and in_dq) or (ch == "'" and in_sq)) and (i + 1 >= n or s[i + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
            break
        if split_kv and not from_quoted and ch in (",", ";") and 0 < i - start <= 24:
            pref = s[start:i]
            if (pref == "[REDACTED]" or pref.lower() in _BENIGN_BARE_LITERALS or (allow_metric_sep and _is_json_metric_number(pref))) and _is_field_sep(s, i, in_dq, in_sq):
                break
        if (ch == '"' and not in_dq and not unclosed_dq) or (ch == "'" and not in_sq and not unclosed_sq):
            _, qe = _scan_quoted_value(s, i, False)
            if qe >= 0:
                i = qe
                continue
            if ch == '"':
                unclosed_dq = True
            else:
                unclosed_sq = True
            if ((ch == "'" and in_dq and i + 1 < n and s[i + 1] == '"') or (ch == '"' and in_sq and i + 1 < n and s[i + 1] == "'")) and (i + 2 >= n or s[i + 2] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
                break
            contr = False
            if ch == "'" and i > start and s[i - 1].islower():
                k = i + 1
                while k < min(n, i + 4) and s[k].islower():
                    k += 1
                contr = s[i + 1:k] in ("t", "s", "m", "d", "re", "ve", "ll") and (k >= n or not s[k].isalnum())
            if not contr:
                i = _scan_to_line_or_quote_end(s, i, in_dq, in_sq)
                break
        i += 1
    return i


def _is_clean_auth_redacted(val):
    v = val.strip()
    if not v or v == "[REDACTED]":
        return True
    parts = v.split(None, 1)
    return len(parts) == 2 and parts[0].lower() in _AUTH_SCHEMES and parts[1].strip() == "[REDACTED]"


def _find_auth_spans(s):
    if "auth" not in s.lower():
        return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n and (m := _AUTH_ASSIGN_RE.search(s, off)) is not None:
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        sep, val_start, qopen, qclose = m.group("sep"), m.end(), m.group("qopen"), m.group("qclose")
        span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
        if val_start >= n or s[val_start] in ("\n", "\r"):
            off = val_start + 1
            continue
        unquoted_hdr = sep == ":" and not (qopen and qopen == qclose)
        quoted, q_end = _scan_quoted_value(s, val_start, in_dq)
        if q_end >= 0 and quoted is not None:
            val_q = '\\"' if s[val_start] == "\\" else s[val_start]
            if unquoted_hdr:
                ws = q_end
                while ws < n and s[ws] in (" ", "\t"):
                    ws += 1
                hdr_done = ws >= n or s[ws] in ("\n", "\r")
                if not hdr_done and ((val_q != '"' and s[ws] == '"' and in_dq) or (val_q != "'" and s[ws] == "'" and in_sq)):
                    hdr_done = _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq)
                if not hdr_done and s[q_end] in (")", "]", "}"):
                    k = q_end
                    while k < n and s[k] in (")", "]", "}"):
                        k += 1
                    if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
                        hdr_done = _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq)
                    else:
                        while k < n and s[k] in (" ", "\t"):
                            k += 1
                        hdr_done = k >= n or s[k] in ("\n", "\r")
                if hdr_done:
                    if not _is_clean_auth_redacted(quoted):
                        spans.append((span_start, q_end))
                    off = q_end
                    continue
            elif _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
                if not _is_clean_auth_redacted(quoted):
                    spans.append((span_start, q_end))
                    off = q_end
                    continue
                if sep == "=" and not (qopen and qopen == qclose):
                    ws = q_end
                    while ws < n and s[ws] in (" ", "\t"):
                        ws += 1
                    closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and (ws + 1 >= n or s[ws + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}"))
                    if ws > q_end and ws < n and s[ws] not in ("\n", "\r") and not closing_outer:
                        if s[ws] in ('"', "'") or s[ws:ws + 2] == '\\"':
                            eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
                            rest = s[ws:eol].rstrip(" \t")
                            spans.append((span_start, ws + len(rest)))
                            off = eol
                            continue
                        end2 = _scan_compound_end(s, ws, in_dq, in_sq, False)
                        tok2 = s[ws:_trim_val_end(s, ws, end2, in_dq, in_sq)]
                        if tok2 and not tok2.startswith("-") and "=" not in tok2 and ":" not in tok2 and (len(tok2) >= 6 or tok2.startswith("[REDACTED]")):
                            eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
                            rest = s[ws:eol].rstrip(" \t")
                            spans.append((span_start, ws + len(rest)))
                            off = eol
                            continue
                off = q_end
                continue
            else:
                c_dq, c_sq = in_dq and val_q != '"', in_sq and val_q != "'"
                trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
                spans.append((span_start, trim_end))
                off = trim_end
                continue
        if sep == ":":
            end = _scan_to_line_or_quote_end(s, val_start, in_dq, in_sq)
            v = s[val_start:end].rstrip(" \t")
            if not _is_clean_auth_redacted(v):
                spans.append((span_start, val_start + len(v)))
            off = end
            continue
        end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
        first_tok, ws = s[val_start:end], end
        while ws < n and s[ws] in (" ", "\t"):
            ws += 1
        is_scheme = bool(_AUTH_SCHEME_RE.match(first_tok)) and first_tok.lower() not in _BENIGN_BARE_LITERALS
        closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and (ws + 1 >= n or s[ws + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}"))
        if ws > end and ws < n and s[ws] not in ("\n", "\r") and (first_tok == "[REDACTED]" or is_scheme) and not closing_outer:
            eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
            rest = s[ws:eol].rstrip(" \t")
            if not (first_tok.lower() in _AUTH_SCHEMES and rest == "[REDACTED]"):
                spans.append((span_start, ws + len(rest)))
            off = eol
            continue
        bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
        v = s[val_start:bare_end]
        if v and v != "[REDACTED]" and v.lower() not in _BENIGN_BARE_LITERALS:
            spans.append((span_start, bare_end))
        off = max(bare_end, m.end())
    return spans


def _is_kv_auth_secret(key, qopen, qclose, sep, val_q, val):
    v = val.strip()
    if not v or v == "[REDACTED]":
        return False
    if v.startswith("[REDACTED]"):
        return True
    parts = [p for p in _KV_SPLIT_RE.split(v) if p]
    if not parts:
        return False
    if any(t.startswith("[REDACTED]") and t != "[REDACTED]" for t in parts):
        return True
    is_json_auth = key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')
    is_cred, single = key.startswith("creden"), len(parts) == 1
    for raw_tok in parts:
        tok = raw_tok.rstrip(",;)]}") if not raw_tok.endswith("[REDACTED]") else raw_tok
        if not tok:
            continue
        cands = (tok,) if "=" not in tok else (tok, *(sm.group(0) for sm in _KV_EQ_SEG_RE.finditer(tok)))
        for cand in cands:
            segs = cand.split(".") if (not is_cred and "." in cand) else (cand,)
            for seg in segs:
                if is_cred:
                    if _CRED_VAL16_RE.match(seg):
                        return True
                elif _B64_AUTH16_RE.match(seg):
                    return True
                elif is_json_auth and _B64_AUTH8_RE.match(seg) and (single or any(c in "0123456789+/=" for c in seg) or any(c.isupper() for c in seg[1:])):
                    return True
    return False


def _find_kv_auth_spans(s):
    low = s.lower()
    if "au" + "th" not in low and "dockerconfig" + "json" not in low and "creden" + "tial" not in low:
        return []
    spans, off, n, qpos, in_dq, in_sq, bad_end = [], 0, len(s), 0, False, False, [-1, -1, -1]
    while off < n and (m := _KV_AUTH_RE.search(s, off)) is not None:
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        qopen, qclose, key, sep, sep_end, val_start = m.group("qopen"), m.group("qclose"), m.group("key").lower(), m.group("sep"), m.end("sep"), m.end()
        span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
        if val_start >= n or s[val_start] in ("\n", "\r"):
            off = val_start + 1
            continue
        is_cred = key.startswith("creden")
        quoted, q_end = _scan_quoted_value(s, val_start, in_dq)
        if q_end >= 0 and quoted is not None:
            val_q = '\\"' if s[val_start] == "\\" else s[val_start]
            kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
            if _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
                if _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted):
                    spans.append((span_start, q_end))
                    off = q_end
                else:
                    off = sep_end
                continue
            q_strip, c_dq, c_sq = quoted.strip(), in_dq and val_q != '"', in_sq and val_q != "'"
            fast_hit = q_strip.startswith("[REDACTED]") or s[q_end:q_end + 1] in ('"', "'") or (not q_strip and s[q_end:q_end + 1] != ">") or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted)
            if fast_hit:
                trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
                spans.append((span_start, trim_end))
                off = trim_end
                continue
            if q_end < bad_end[kind]:
                off = sep_end
                continue
            trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
            suffix = s[q_end:trim_end]
            deq_suf = suffix.replace('\\"', "").replace('"', "").replace("'", "")
            if suffix.startswith(">"):
                hit = _is_kv_auth_secret(key, qopen, qclose, sep, val_q, deq_suf[1:])
            else:
                hit = _is_kv_auth_secret(key, qopen, qclose, sep, val_q, deq_suf) or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, q_strip + deq_suf)
            if hit:
                spans.append((span_start, trim_end))
                off = trim_end
            else:
                if trim_end > bad_end[kind]:
                    bad_end[kind] = trim_end
                off = sep_end
            continue
        if s[val_start] in ('"', "'") or s[val_start:val_start + 2] == '\\"':
            if (s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq):
                off = sep_end
                continue
            step = 2 if s[val_start] == "\\" else 1
            val_q = '\\"' if s[val_start] == "\\" else s[val_start]
            kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
            if val_start < bad_end[kind]:
                off = sep_end
                continue
            end = _scan_to_line_or_quote_end(s, val_start + step, in_dq, in_sq)
            body = s[val_start + step:end].replace('\\"', "").replace('"', "").replace("'", "")
            if _is_kv_auth_secret(key, qopen, qclose, sep, val_q, body):
                spans.append((span_start, end))
                off = end
            else:
                if end > bad_end[kind]:
                    bad_end[kind] = end
                off = sep_end
            continue
        if s.startswith("[REDACTED]", val_start):
            bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
            if _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end]):
                spans.append((span_start, bare_end))
                off = bare_end
            else:
                off = sep_end
            continue
        ch0, kind = s[val_start], 1 if is_cred else 0
        if (is_cred and not (ch0.isalnum() or ch0 in "+=_-")) or (not is_cred and not (ch0.isalnum() or ch0 in "+/")):
            off = sep_end
            continue
        i = val_start
        if is_cred:
            while i < n and (s[i].isalnum() or s[i] in "+/=_.-"):
                i += 1
        else:
            eq_seen = 0
            while i < n:
                c = s[i]
                if c == "=":
                    if eq_seen >= 2:
                        break
                    eq_seen += 1
                elif eq_seen > 0 or not (c.isalnum() or c in "+/"):
                    break
                i += 1
        if i < n and s[i] in ('"', "'", "[", "\\"):
            if val_start < bad_end[kind]:
                off = sep_end
                continue
            bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
            deq_v = s[val_start:bare_end].replace('\\"', "").replace('"', "").replace("'", "")
            if _is_kv_auth_secret(key, qopen, qclose, sep, "", deq_v):
                spans.append((span_start, bare_end))
                off = bare_end
            else:
                if bare_end > bad_end[kind]:
                    bad_end[kind] = bare_end
                off = sep_end
            continue
        bare_end = _trim_val_end(s, val_start, i, in_dq, in_sq)
        if _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end]):
            spans.append((span_start, bare_end))
            off = bare_end
        else:
            off = sep_end
    return spans
