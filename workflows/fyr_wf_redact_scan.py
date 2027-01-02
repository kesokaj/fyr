"""Quote-state, auth, bearer, and CLI-flag span scanners for fyr workflows."""

import re
import sys

sys.dont_write_bytecode = True

_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})
_AUTH_ASSIGN_RE = re.compile(r"(?i)" + _WORD_BOUNDARY + r"(?P<qopen>\\?[\"'])?(?P<key>auth" + r"orization)(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_AUTH_SCHEMES = frozenset({"bear" + "er", "basic", "tok" + "en", "digest", "ntlm"})
_AUTH_SCHEME_RE = re.compile(r"^[A-Za-z0-9._\-]{1,64}\Z")
_B64_AUTH8_RE = re.compile(r"^[A-Za-z0-9+/=]{8,}\Z")
_B64_AUTH16_RE = re.compile(r"^[A-Za-z0-9+/]{16,}={0,2}\Z")
_KV_AUTH_RE = re.compile(r"(?i)(?P<qopen>\\?[\"'])?(?P<key>_?au" + r"th|\.?dockerconfig" + r"json|creden" + r"tials?)(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_KV_SPLIT_RE = re.compile(r"(?:\\[nrt]|[\s,;:\[\]{}()><&?!|@#$%^*~`])+")
_KV_EQ_SEG_RE = re.compile(r"[^=]+={0,2}")
_B64_SEG_SPLIT_RE = re.compile(r"[._\-\\]+")
_CRED_VAL16_RE = re.compile(r"^[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}\Z")
_WS_CHARS = frozenset(" \t\n\f\r")


def _is_json_metric_number(s):
    if not s or len(s) > 24:
        return False
    return (len(s) <= 9 and (len(s) == 1 or s[0] != "0") and s.isascii() and s.isdigit()) if ("." not in s and "e" not in s and "E" not in s) else bool(_JSON_FLOAT_RE.match(s))


def _scan_quoted_value(s, val_start, in_dq=False, in_sq=False):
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


def _is_open_quote_pos(s, pos):
    return pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum()))


def _advance_cred_state(s, pos, target, in_dq, in_sq, p_depth, b_depth, c_depth):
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


def _advance_quote_state(s, pos, target, in_dq, in_sq):
    return _advance_cred_state(s, pos, target, in_dq, in_sq, 0, 0, 0)[:3]


def _scan_to_line_or_quote_end(s, start, in_dq, in_sq):
    end, n = start, len(s)
    while end < n and s[end] not in ("\n", "\r"):
        if s[end] == "\\" and end + 1 < n and s[end + 1] not in ("\n", "\r"):
            end += 2
            continue
        if ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and _is_clean_close_end(s, end + 1, False if s[end] == '"' else in_dq, False if s[end] == "'" else in_sq):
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
                bs, k = bs + 1, k - 1
            if bs % 2 == 1:
                break
            end -= 1
        else:
            break
    return end


def _skip_closers(s, k):
    n = len(s)
    while k < n and s[k] in (")", "]", "}"):
        k += 1
    return k


def _is_field_sep(s, i, in_dq=False, in_sq=False, _depth=0):
    j, n = i + 1, len(s)
    if j >= n or s[j] in _WS_CHARS:
        return True
    if s[j] in (",", ";"):
        return False
    if s.startswith("[REDACTED]", j):
        end = j + 10
        if end >= n or s[end] in _WS_CHARS:
            return True
        if s[end] in (")", "]", "}"):
            if _depth < 2:
                return _is_clean_close_end(s, end, in_dq, in_sq, _depth + 1)
            k = _skip_closers(s, end)
            return k >= n or s[k] in _WS_CHARS or (s[k] in (",", ";") and k + 1 < n and s[k + 1] not in (",", ";") and (s.startswith("[REDACTED]", k + 1) or s.startswith("{[REDACTED]}", k + 1)))
        if s[end] in (",", ";"):
            if end + 1 >= n or s[end + 1] in (",", ";"):
                return False
            if s.startswith("[REDACTED]", end + 1):
                e2 = end + 11
                return e2 >= n or s[e2] in " \t\n\f\r,;)]}" or (s[e2] == '"' and in_dq) or (s[e2] == "'" and in_sq)
            return _depth < 2 and _is_field_sep(s, end, in_dq, in_sq, _depth + 1)
        return ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and _is_clean_close_end(s, end + 1, False if s[end] == '"' else in_dq, False if s[end] == "'" else in_sq, _depth + 1)
    if s[j] in (")", "]", "}"):
        k = _skip_closers(s, j)
        if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
            return _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq, _depth + 1)
        return k >= n or s[k] in _WS_CHARS
    limit = min(n, j + 64)
    if s[j] in ('"', "'") or (in_dq and s[j:j + 2] == '\\"') or (in_sq and s[j:j + 2] == "\\'"):
        esc = s[j] == "\\"
        q, k = (s[j + 1], j + 2) if esc else (s[j], j + 1)
        while k < limit and s[k] not in ("\n", "\r", q):
            if esc and s[k] == "\\" and k + 1 < n and s[k + 1] == q:
                k += 2
                break
            k += 1
        else:
            if esc or k >= limit or s[k] != q:
                return False
            k += 1
        while k < n and s[k] in (" ", "\t"):
            k += 1
        return k < n and (s[k] == ":" or (not esc and ((s[k] == "]" and (k + 1 >= n or s[k + 1] in _WS_CHARS or s[k + 1] in ",;)]}")) or (s[k] == "," and k + 1 < n and s[k + 1] in ('"', "'", "[", "{", " ", "\t")))))
    if (s[j].isascii() and s[j].isalpha()) or s[j] == "_":
        k = j + 1
        while k < limit and ((s[k].isascii() and s[k].isalnum()) or s[k] in "_.-"):
            k += 1
        return k < n and s[k] == "=" and k + 1 < n and s[k + 1] not in "= \t\n\r,;)]}\"' "
    return False


def _is_clean_close_end(s, idx, in_dq, in_sq, _depth=0):
    n = len(s)
    if idx >= n or s[idx] in _WS_CHARS:
        return True
    if s[idx] in (",", ";"):
        return _is_field_sep(s, idx, in_dq, in_sq, _depth)
    if s[idx] not in (")", "]", "}"):
        return False
    k = _skip_closers(s, idx)
    if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
        return _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq, _depth)
    if k >= n or s[k] in _WS_CHARS:
        return True
    if s[k] not in (",", ";"):
        return False
    return _is_field_sep(s, k, in_dq, in_sq, _depth) or (k + 1 < n and s[k + 1] in ("{", "[") and (_is_field_sep(s, k + 1, in_dq, in_sq, _depth) or (s[k + 1] == "[" and k + 2 < n and s[k + 2] == "{" and _is_field_sep(s, k + 2, in_dq, in_sq, _depth))))


def _is_quoted_val_end(s, idx, val_q, in_dq, in_sq):
    if _is_clean_close_end(s, idx, in_dq, in_sq):
        return True
    return ((val_q != '"' and s[idx] == '"' and in_dq) or (val_q != "'" and s[idx] == "'" and in_sq)) and _is_clean_close_end(s, idx + 1, False if s[idx] == '"' else in_dq, False if s[idx] == "'" else in_sq)


def _scan_compound_end(s, start, in_dq, in_sq, from_quoted=False, split_kv=True, allow_metric_sep=False, untracked=None):
    i, n, unclosed_sq = start, len(s), False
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
        if in_dq and ch == "\\" and i + 1 < n and s[i + 1] in ("n", "r", "t"):
            break
        if ch == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
            i += 2
            continue
        if ((ch == '"' and in_dq) or (ch == "'" and in_sq)) and _is_clean_close_end(s, i + 1, False if ch == '"' else in_dq, False if ch == "'" else in_sq):
            break
        if split_kv and not from_quoted and ch in (",", ";") and 0 < i - start <= 24:
            pref = s[start:i]
            if (pref == "[REDACTED]" or pref.lower() in _BENIGN_BARE_LITERALS or (allow_metric_sep and _is_json_metric_number(pref))) and _is_field_sep(s, i, in_dq, in_sq):
                break
        if (ch == '"' and not in_dq) or (ch == "'" and not in_sq and not unclosed_sq):
            _, qe = _scan_quoted_value(s, i, False, False)
            if qe >= 0:
                if untracked is not None and not _is_open_quote_pos(s, i):
                    untracked.append((i, qe))
                i = qe
                continue
            if ch == "'":
                unclosed_sq = True
            if ((ch == "'" and in_dq and i + 1 < n and s[i + 1] == '"') or (ch == '"' and in_sq and i + 1 < n and s[i + 1] == "'")) and _is_clean_close_end(s, i + 2, False if s[i + 1] == '"' else in_dq, False if s[i + 1] == "'" else in_sq):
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


def _is_clean_auth_redacted(val):
    v = val.strip()
    parts = v.split(None, 1)
    return not v or v == "[REDACTED]" or (len(parts) == 2 and parts[0].lower() in _AUTH_SCHEMES and parts[1].strip() == "[REDACTED]")


def _scan_auth_eq_followup(s, q_end, quoted, in_dq, in_sq):
    n, ws = len(s), q_end
    while ws < n and s[ws] in (" ", "\t"):
        ws += 1
    closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq)
    if not (ws > q_end and ws < n and s[ws] not in ("\n", "\r") and not closing_outer):
        return -1, -1
    if s[ws] in ('"', "'") or s[ws:ws + 2] in ('\\"', "\\'"):
        eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
        return ws + len(s[ws:eol].rstrip(" \t")), eol
    tok2 = s[ws:_trim_val_end(s, ws, _scan_compound_end(s, ws, in_dq, in_sq, False), in_dq, in_sq)]
    if not tok2 or tok2.endswith(":") or ("://" in tok2 and "@" not in tok2):
        return -1, -1
    tok2_s = tok2.rstrip("=")
    if tok2.startswith("--") or (tok2.startswith("-") and len(tok2) <= 5 and tok2[1:].isalpha()) or not tok2_s or "=" in tok2_s:
        return -1, -1
    eol = _scan_to_line_or_quote_end(s, ws, in_dq, in_sq)
    rest = s[ws:eol].rstrip(" \t")
    if not _is_clean_auth_redacted(rest) and (quoted.strip().lower() in _AUTH_SCHEMES or tok2.lower() in _AUTH_SCHEMES or len(tok2) >= 6 or tok2.startswith("[REDACTED]") or ":" in tok2):
        return ws + len(rest), eol
    return -1, -1


def _is_auth_hdr_done(s, q_end, val_q, in_dq, in_sq):
    n, ws = len(s), q_end
    while ws < n and s[ws] in (" ", "\t"):
        ws += 1
    if ws >= n or s[ws] in ("\n", "\r"):
        return True
    if (val_q != '"' and s[ws] == '"' and in_dq) or (val_q != "'" and s[ws] == "'" and in_sq):
        return _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq)
    if s[q_end] not in (")", "]", "}"):
        return False
    k = _skip_closers(s, q_end)
    if k < n and ((s[k] == '"' and in_dq) or (s[k] == "'" and in_sq)):
        return _is_clean_close_end(s, k + 1, False if s[k] == '"' else in_dq, False if s[k] == "'" else in_sq)
    while k < n and s[k] in (" ", "\t"):
        k += 1
    return k >= n or s[k] in ("\n", "\r")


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
        quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
        if q_end >= 0 and quoted is not None:
            val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
            if sep == ":" and not (qopen and qopen == qclose):
                if _is_auth_hdr_done(s, q_end, val_q, in_dq, in_sq):
                    if not _is_clean_auth_redacted(quoted):
                        spans.append((span_start, q_end))
                    off = q_end
                    continue
            elif _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
                qs = quoted.strip()
                if sep == "=" and not (qopen and qopen == qclose) and (_is_clean_auth_redacted(quoted) or (bool(_AUTH_SCHEME_RE.match(qs)) and qs.lower() not in _BENIGN_BARE_LITERALS)):
                    f_end, eol = _scan_auth_eq_followup(s, q_end, quoted, in_dq, in_sq)
                    if f_end >= 0:
                        spans.append((span_start, f_end))
                        off = eol
                        continue
                if not _is_clean_auth_redacted(quoted):
                    spans.append((span_start, q_end))
                off = q_end
                continue
            else:
                c_dq, c_sq = in_dq and val_q != '"', in_sq and val_q != "'"
                off = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
                spans.append((span_start, off))
                continue
        if sep == ":":
            if qopen and qopen == qclose:
                bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
                bv = s[val_start:bare_end]
                if (bv == "[REDACTED]" or bv.lower() in _BENIGN_BARE_LITERALS) and _is_quoted_val_end(s, bare_end, "", in_dq, in_sq):
                    off = bare_end
                    continue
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
        closing_outer = ws < n and ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)) and _is_clean_close_end(s, ws + 1, False if s[ws] == '"' else in_dq, False if s[ws] == "'" else in_sq)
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
    had_redacted = False
    if "[REDACTED]" in v:
        starts_red, chunks, pos, nv = v.startswith("[REDACTED]"), [], 0, len(v)
        while (idx := v.find("[REDACTED]", pos)) >= 0:
            end = idx + 10
            next_ok = end == nv or (v[end] in " \t\n\r\f\v,;:)}]" and (v[end] != "]" or end + 1 == nv or v[end + 1] in " \t\n\r\f\v,;:)}]")) or v[end:end + 2] in ("\\n", "\\r", "\\t")
            if not next_ok:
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


def _dequote_kv_forms(raw):
    return (raw.replace('\\"', "").replace("\\'", "").replace('"', "").replace("'", ""), raw.replace('\\"', " ").replace("\\'", " ").replace('"', " ").replace("'", " "))


def _kv_safe_end(s, scan_start, raw_end, kind):
    if kind != 2:
        return raw_end
    k = raw_end - 1
    while k >= scan_start and (s[k] in ('"', "'", "\\") or _KV_SPLIT_RE.match(s[k])):
        k -= 1
    while k >= scan_start:
        if s[k] in ('"', "'") or (s[k] == "\\" and k + 1 < raw_end and s[k + 1] in ('"', "'")):
            k -= 1
            continue
        if _KV_SPLIT_RE.match(s[k]) or (k > scan_start and s[k - 1] == "\\" and s[k] in ("n", "r", "t")):
            return k
        k -= 1
    return scan_start


def _kv_cache_hit(bad_end, key, pos):
    ent = bad_end.get(key)
    if ent is None or pos >= ent[0]:
        return False
    iv, ptr = ent[1], ent[2]
    while ptr < len(iv) and iv[ptr][1] <= pos:
        ptr += 1
    ent[2] = ptr
    return not (ptr < len(iv) and iv[ptr][0] <= pos < iv[ptr][1])


def _kv_cache_put(bad_end, key, s, scan_start, raw_end, kind, untracked=None):
    safe = _kv_safe_end(s, scan_start, raw_end, kind)
    if key not in bad_end or safe > bad_end[key][0]:
        bad_end[key] = [safe, [] if (raw_end >= len(s) or s[raw_end] in ("\n", "\r") or not untracked) else untracked, 0]


def _scan_kv_bare_prefix(s, val_start, is_cred):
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


def _find_kv_auth_spans(s):
    low = s.lower()
    if "au" + "th" not in low and "dockerconfig" + "json" not in low and "creden" + "tial" not in low:
        return []
    spans, off, n, qpos, in_dq, in_sq, bad_end = [], 0, len(s), 0, False, False, {}
    while off < n and (m := _KV_AUTH_RE.search(s, off)) is not None:
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        qopen, qclose, key, sep, sep_end, val_start = m.group("qopen"), m.group("qclose"), m.group("key").lower(), m.group("sep"), m.end("sep"), m.end()
        span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
        if val_start >= n or s[val_start] in ("\n", "\r"):
            off = val_start + 1
            continue
        is_cred = key.startswith("creden")
        quoted, q_end = _scan_quoted_value(s, val_start, in_dq, in_sq)
        if q_end >= 0 and quoted is not None:
            val_q = s[val_start:val_start + 2] if s[val_start] == "\\" else s[val_start]
            kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
            if _is_quoted_val_end(s, q_end, val_q, in_dq, in_sq):
                hit = _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted)
                if hit:
                    spans.append((span_start, q_end))
                off = q_end if hit else sep_end
                continue
            q_strip, c_dq, c_sq = quoted.strip(), in_dq and val_q != '"', in_sq and val_q != "'"
            if q_strip.startswith("[REDACTED]") or s[q_end:q_end + 1] in ('"', "'") or (not q_strip and s[q_end:q_end + 1] != ">") or _is_kv_auth_secret(key, qopen, qclose, sep, val_q, quoted):
                off = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
                spans.append((span_start, off))
                continue
            ckey = (kind, 0, c_dq, c_sq)
            if _kv_cache_hit(bad_end, ckey, q_end):
                off = sep_end
                continue
            untracked = []
            raw_end = _scan_compound_end(s, q_end, c_dq, c_sq, True, untracked=untracked)
            trim_end = _trim_val_end(s, q_end, raw_end, c_dq, c_sq)
            suffix = s[q_end:trim_end]
            d_strip, d_split = _dequote_kv_forms(suffix[1:] if suffix.startswith(">") else suffix)
            cands = (d_strip, d_split) if suffix.startswith(">") else (d_strip, d_split, q_strip + d_strip, q_strip + " " + d_split)
            hit = any(_is_kv_auth_secret(key, qopen, qclose, sep, val_q, c) for c in cands)
            if hit:
                spans.append((span_start, trim_end))
            else:
                _kv_cache_put(bad_end, ckey, s, q_end, raw_end, kind, untracked)
            off = trim_end if hit else sep_end
            continue
        if s[val_start] in ('"', "'") or s[val_start:val_start + 2] in ('\\"', "\\'"):
            if (s[val_start] == '"' and in_dq) or (s[val_start] == "'" and in_sq):
                c_dq, c_sq = False if s[val_start] == '"' else in_dq, False if s[val_start] == "'" else in_sq
                if _is_clean_close_end(s, val_start + 1, c_dq, c_sq):
                    off = sep_end
                    continue
                bare_end = _trim_val_end(s, val_start + 1, _scan_compound_end(s, val_start + 1, c_dq, c_sq, False), c_dq, c_sq)
                hit = any(_is_kv_auth_secret(key, qopen, qclose, sep, "", c) for c in _dequote_kv_forms(s[val_start + 1:bare_end]))
                if hit:
                    spans.append((span_start, bare_end))
                off = bare_end if hit else sep_end
                continue
            step = 2 if s[val_start] == "\\" else 1
            val_q = s[val_start:val_start + 2] if step == 2 else s[val_start]
            kind = 2 if (key == "au" + "th" and qopen in ('"', '\\"') and qclose == qopen and sep == ":" and val_q in ('"', '\\"')) else (1 if is_cred else 0)
            ws_p = val_start + step
            while ws_p < n and s[ws_p] in (" ", "\t"):
                ws_p += 1
            ckey = (kind, 1, in_dq, in_sq)
            if not s.startswith("[REDACTED]", ws_p) and _kv_cache_hit(bad_end, ckey, val_start):
                off = sep_end
                continue
            end = _scan_to_line_or_quote_end(s, val_start + step, in_dq, in_sq)
            hit = any(_is_kv_auth_secret(key, qopen, qclose, sep, val_q, c) for c in _dequote_kv_forms(s[val_start + step:end]))
            if hit:
                spans.append((span_start, end))
            else:
                _kv_cache_put(bad_end, ckey, s, val_start + step, end, kind)
            off = end if hit else sep_end
            continue
        if s.startswith("[REDACTED]", val_start):
            bare_end = _trim_val_end(s, val_start, _scan_compound_end(s, val_start, in_dq, in_sq, False), in_dq, in_sq)
            hit = _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end])
            if hit:
                spans.append((span_start, bare_end))
            off = bare_end if hit else sep_end
            continue
        ch0, kind = s[val_start], 1 if is_cred else 0
        if not ((ch0.isascii() and ch0.isalnum()) or ch0 in ("+=_-[(" if is_cred else "+/[(")):
            off = sep_end
            continue
        i = _scan_kv_bare_prefix(s, val_start, is_cred)
        if s[val_start:i].lower() in ("http", "https") and s[i:i + 3] == "://":
            off = sep_end
            continue
        ext_bare = i < n and ch0 not in "[(" and (s[i] in (".", ":", "=") or (i > val_start and s[i - 1] == "=" and ((s[i].isascii() and s[i].isalnum()) or s[i] in "+/")))
        if ext_bare:
            if _kv_cache_hit(bad_end, (kind, 2, in_dq, in_sq), val_start):
                off = sep_end
                continue
            while i < n and ((s[i].isascii() and s[i].isalnum()) or s[i] in "+/=_.:-"):
                i += 1
        if ch0 in "[(" or (i < n and s[i] in ('"', "'", "[", "(", "\\") and s[i:i + 2] not in ("\\n", "\\r", "\\t")):
            ckey = (kind, 0, in_dq, in_sq)
            if _kv_cache_hit(bad_end, ckey, val_start):
                off = sep_end
                continue
            untracked = []
            raw_end = _scan_compound_end(s, val_start, in_dq, in_sq, False, untracked=untracked)
            bare_end = _trim_val_end(s, val_start, raw_end, in_dq, in_sq)
            if (ch0 == "[" and bare_end < raw_end and s[bare_end] == "]") or (ch0 == "(" and bare_end < raw_end and s[bare_end] == ")"):
                bare_end += 1
            cands = (s[val_start:i], *_dequote_kv_forms(s[val_start:bare_end])) if i > val_start else _dequote_kv_forms(s[val_start:bare_end])
            hit = any(_is_kv_auth_secret(key, qopen, qclose, sep, "", c) for c in cands)
            if hit:
                spans.append((span_start, bare_end))
            else:
                _kv_cache_put(bad_end, ckey, s, val_start, raw_end, kind, untracked)
            off = bare_end if hit else sep_end
            continue
        bare_end = _trim_val_end(s, val_start, i, in_dq, in_sq)
        hit = _is_kv_auth_secret(key, qopen, qclose, sep, "", s[val_start:bare_end])
        if hit:
            spans.append((span_start, bare_end))
        elif ext_bare:
            _kv_cache_put(bad_end, (kind, 2, in_dq, in_sq), s, val_start, i, kind)
        off = bare_end if hit else sep_end
    return spans
