"""Quote-state, auth, bearer, and CLI-flag span scanners for fyr workflows."""

import re
import sys

sys.dont_write_bytecode = True

_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})
_AUTH_ASSIGN_RE = re.compile(r"(?i)(?:(?P<qopen>\\?[\"'])(?P<qkey>(?:[A-Za-z0-9_.-]{0,63}[_.-])?auth" + r"orization)(?P=qopen)|" + _WORD_BOUNDARY + r"(?P<key>auth" + r"orization)(?P<qclose>\\?[\"'])?)[ \t]*(?P<sep>[:=])[ \t]*")
_COOKIE_ASSIGN_RE = re.compile(r"(?i)(?:(?P<qopen>\\?[\"'])(?P<qkey>(?:[A-Za-z0-9_.-]{0,63}[_.-])?(?:set[_-]?)?cook" + r"ie)(?P=qopen)|(?P<key>(?:set-)?cook" + r"ie)(?P<qclose>\\?[\"'])?)[ \t]*:[ \t]*")
_AUTH_SCHEMES = frozenset({"bear" + "er", "basic", "tok" + "en", "digest", "ntlm", "oauth", "aws4-hmac-sha256"})
_AUTH_SCHEME_RE = re.compile(r"^[A-Za-z0-9._\-]{1,64}\Z")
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


def _scan_to_line_or_quote_end(s, start, in_dq, in_sq, strict_ws=False):
    end, n = start, len(s)
    while end < n and s[end] not in ("\n", "\r"):
        if s[end] == "\\" and end + 1 < n and s[end + 1] not in ("\n", "\r"):
            end += 2
            continue
        if ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and _is_clean_close_end(s, end + 1, False if s[end] == '"' else in_dq, False if s[end] == "'" else in_sq, not strict_ws, strict_ws):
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


def _is_clean_close_end(s, idx, in_dq, in_sq, allow_arr_elem=False, strict_ws=False):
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


def _is_quoted_val_end(s, idx, val_q, in_dq, in_sq):
    if _is_clean_close_end(s, idx, in_dq, in_sq):
        return True
    return ((val_q != '"' and s[idx] == '"' and in_dq) or (val_q != "'" and s[idx] == "'" and in_sq)) and _is_clean_close_end(s, idx + 1, False if s[idx] == '"' else in_dq, False if s[idx] == "'" else in_sq, True)


def _outer_quote_alt_end(s, orig_vs, orig_dq, orig_sq, mode="cred", sep="", followup_fn=None):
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


def _scan_compound_end(s, start, in_dq, in_sq, from_quoted=False, split_kv=True, allow_metric_sep=False, untracked=None):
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


def _is_clean_auth_redacted(val):
    v = val.strip()
    parts = v.split(None, 1)
    return not v or v == "[REDACTED]" or (len(parts) == 2 and parts[0].lower() in _AUTH_SCHEMES and parts[1].strip() == "[REDACTED]")


def _scan_auth_eq_followup(s, q_end, quoted, in_dq, in_sq):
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


def _is_auth_hdr_done(s, q_end, val_q, in_dq, in_sq):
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


def _is_json_auth_val_end(s, pos, val_q, in_dq, in_sq):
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


def _find_cookie_spans(s):
    if "cook" + "ie" not in s.lower():
        return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n and (m := _COOKIE_ASSIGN_RE.search(s, off)) is not None:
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


def _find_auth_spans(s):
    if "auth" not in s.lower():
        return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n and (m := _AUTH_ASSIGN_RE.search(s, off)) is not None:
        qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
        sep, val_start, qopen, qclose = m.group("sep"), m.end(), m.group("qopen"), m.group("qclose")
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
