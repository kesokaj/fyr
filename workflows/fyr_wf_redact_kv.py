"""KV-auth / credentials / dockerconfigjson span scanner and linear cache for fyr workflows."""

import bisect
import re
import sys

sys.dont_write_bytecode = True


def _unbound_dep(name):
    def _fail(*_args, **_kwargs):
        raise RuntimeError(f"fyr_wf_redact_kv dependency {name!r} called before _bind_deps()")
    return _fail


_scan_quoted_value = _unbound_dep("_scan_quoted_value")
_advance_quote_state = _unbound_dep("_advance_quote_state")
_scan_to_line_or_quote_end = _unbound_dep("_scan_to_line_or_quote_end")
_trim_val_end = _unbound_dep("_trim_val_end")
_skip_closers = _unbound_dep("_skip_closers")
_is_clean_close_end = _unbound_dep("_is_clean_close_end")
_is_quoted_val_end = _unbound_dep("_is_quoted_val_end")
_scan_compound_end = _unbound_dep("_scan_compound_end")


def _bind_deps(scan_mod):
    global _scan_quoted_value, _advance_quote_state, _scan_to_line_or_quote_end, _trim_val_end
    global _skip_closers, _is_clean_close_end, _is_quoted_val_end, _scan_compound_end
    _scan_quoted_value = scan_mod._scan_quoted_value
    _advance_quote_state = scan_mod._advance_quote_state
    _scan_to_line_or_quote_end = scan_mod._scan_to_line_or_quote_end
    _trim_val_end = scan_mod._trim_val_end
    _skip_closers = scan_mod._skip_closers
    _is_clean_close_end = scan_mod._is_clean_close_end
    _is_quoted_val_end = scan_mod._is_quoted_val_end
    _scan_compound_end = scan_mod._scan_compound_end


_B64_AUTH8_RE = re.compile(r"^[A-Za-z0-9+/=]{8,}\Z")
_B64_AUTH16_RE = re.compile(r"^[A-Za-z0-9+/]{16,}={0,2}\Z")
_KV_AUTH_RE = re.compile(r"(?i)(?P<qopen>\\?[\"'])?(?P<key>_?au" + r"th|\.?dockerconfig" + r"json|creden" + r"tials?)(?P<qclose>\\?[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_KV_SPLIT_RE = re.compile(r"(?:\\[nrt]|[\s,;:\[\]{}()><&?!|@#$%^*~`])+")
_KV_EQ_SEG_RE = re.compile(r"[^=]+={0,2}")
_B64_SEG_SPLIT_RE = re.compile(r"[._\-\\]+")
_CRED_VAL16_RE = re.compile(r"^[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}\Z")
_WS_CHARS = frozenset(" \t\n\f\r")


def _is_kv_auth_secret(key, qopen, qclose, sep, val_q, val, check_prev=True):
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


def _dequote_kv_forms(raw):
    return (raw.replace('\\"', "").replace("\\'", "").replace('"', "").replace("'", ""), raw.replace('\\"', " ").replace("\\'", " ").replace('"', " ").replace("'", " "))


def _starts_red_after_quotes(s, pos):
    n = len(s)
    while pos < n:
        if s[pos] in ('"', "'") or (s[pos].isspace() and s[pos] not in ("\n", "\r")):
            pos += 1
        elif s[pos:pos + 2] in ('\\"', "\\'"):
            pos += 2
        else:
            break
    return s.startswith("[REDACTED]", pos)


def _kv_boundary_head(s, q_end, is_cred, kind):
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


def _kv_safe_end(s, scan_start, raw_end, kind):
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


def _kv_in_hole(holes, ptr, pos):
    if ptr >= len(holes) or pos <= holes[ptr][0]:
        return False
    if pos < holes[ptr][1]:
        return True
    idx = bisect.bisect_left(holes, (pos, 0), lo=ptr) - 1
    return idx >= ptr and holes[idx][0] < pos < holes[idx][1]


def _kv_cache_hit(bad_end, key, val_start, pos):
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


def _kv_cache_put(bad_end, key, val_start, s, scan_start, raw_end, kind, untracked=None):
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


def _kv_outer_quote_alt_end(s, orig_vs, orig_dq, orig_sq, key, qopen, qclose, sep, is_cred, bad_end):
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
    untracked = []
    raw_end = _scan_compound_end(s, q_end, c_dq, c_sq, True, untracked=untracked)
    trim_end = _trim_val_end(s, q_end, raw_end, c_dq, c_sq)
    suffix = s[q_end:trim_end]
    d_strip, d_split = _dequote_kv_forms(suffix[1:] if suffix.startswith(">") else suffix)
    cands = ((d_strip, False), (d_split, True)) if suffix.startswith(">") else ((d_strip, False), (d_split, True), (q_strip + d_strip, False), (q_strip + " " + d_split, True))
    if any(_is_kv_auth_secret(key, qopen, qclose, sep, val_q, c, cp) for c, cp in cands):
        return trim_end
    _kv_cache_put(bad_end, ckey, orig_vs, s, q_end, raw_end, kind, untracked)
    return -1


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
            untracked = []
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
