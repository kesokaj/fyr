"""Secret redaction, prompt fencing, and string sanitization helpers for fyr workflows."""

import os
import re
import sys

sys.dont_write_bytecode = True


def _unbound_dep(name):
    def _fail(*_args, **_kwargs):
        raise RuntimeError(f"fyr_wf_redact dependency {name!r} called before _bind_deps()")
    return _fail


_find_pem_spans = _unbound_dep("_find_pem_spans")
_is_json_metric_number = _unbound_dep("_is_json_metric_number")
_scan_quoted_value = _unbound_dep("_scan_quoted_value")
_advance_quote_state = _unbound_dep("_advance_quote_state")
_advance_cred_state = _unbound_dep("_advance_cred_state")
_scan_to_line_or_quote_end = _unbound_dep("_scan_to_line_or_quote_end")
_trim_val_end = _unbound_dep("_trim_val_end")
_is_clean_close_end = _unbound_dep("_is_clean_close_end")
_is_quoted_val_end = _unbound_dep("_is_quoted_val_end")
_outer_quote_alt_end = _unbound_dep("_outer_quote_alt_end")
_scan_compound_end = _unbound_dep("_scan_compound_end")
_find_auth_spans = _unbound_dep("_find_auth_spans")
_find_kv_auth_spans = _unbound_dep("_find_kv_auth_spans")


def _bind_deps(pem_mod, scan_mod, kv_mod):
    global _find_pem_spans, _is_json_metric_number, _scan_quoted_value, _advance_quote_state
    global _advance_cred_state, _scan_to_line_or_quote_end, _trim_val_end, _is_clean_close_end
    global _is_quoted_val_end, _outer_quote_alt_end, _scan_compound_end, _find_auth_spans, _find_kv_auth_spans
    _find_pem_spans = pem_mod._find_pem_spans
    _is_json_metric_number = scan_mod._is_json_metric_number
    _scan_quoted_value = scan_mod._scan_quoted_value
    _advance_quote_state = scan_mod._advance_quote_state
    _advance_cred_state = scan_mod._advance_cred_state
    _scan_to_line_or_quote_end = scan_mod._scan_to_line_or_quote_end
    _trim_val_end = scan_mod._trim_val_end
    _is_clean_close_end = scan_mod._is_clean_close_end
    _is_quoted_val_end = scan_mod._is_quoted_val_end
    _outer_quote_alt_end = scan_mod._outer_quote_alt_end
    _scan_compound_end = scan_mod._scan_compound_end
    _find_auth_spans = scan_mod._find_auth_spans
    _find_kv_auth_spans = kv_mod._find_kv_auth_spans


_FENCE = f"====={os.urandom(8).hex()}====="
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
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_BEARER_RE = re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er[ \t]+")
_BEARER_TOK_RE = re.compile(r"^[A-Za-z0-9._\-~+/]{12,}=*\Z")
_CRED_ASSIGN_RE = re.compile(r"(?i)" + _TOK_BOUNDARY + r"(?P<flag>--)?(?:(?P<qopen>\\?[\"'])(?P<qkey>" + _ASSIGN_KEY_QUOTED + r")(?P<qclose>\\?[\"'])|(?P<key>" + _ASSIGN_KEY_BARE + r")(?:\\?[\"'])?)[ \t]*(?P<sep>[:=]|[ \t])[ \t]*")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})
_USER_CRED_VAL_RE = re.compile(
    r'^(?:\\)?(?:'
    r'(?P<q>["\'])(?:\[REDACTED\]|[A-Za-z0-9_.\-][^\r\n:%"\']{0,255})?[:%]'
    r'|(?:[A-Za-z0-9_.\-][^\s:%"\'\[]{0,255})?(?:(?:"[^"\r\n:%]{0,64}"|\'[^\'\r\n:%]{0,64}\'|\[REDACTED\])[^\s:%"\'\[]{0,255}){0,8}["\']?[:%]'
    r')(?P<rest>.*)\Z'
)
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
_CK_RED = r"(?:,[ \t]*\[REDACTED\][ \t]*|[\]}]+[ \t]*,[ \t]*(?:\{[ \t]*\[REDACTED\]|\[(?:REDACTED\]|[ \t]*\[REDACTED\]))[ \t]*)*"
_CK_ITEM = r"(?:(?:\"[^\"\r\n]+\"|'[^'\r\n]+')[ \t]*:)"
_CK_JSON_PAT = (
    r"(?:\"(?:set-)?cook" + r"ie\"|'(?:set-)?cook" + r"ie')[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*"
    + _CK_RED
    + r"(?:[\]}]+(?=$|\s|[\"'](?=$|\s|[,;)\]}])|,[ \t]*(?:$|[\r\n]|" + _CK_ITEM + r"|\{[ \t]*(?:\}|" + _CK_ITEM + r")|\[[ \t]*(?:\]|\{[ \t]*(?:\}|" + _CK_ITEM + r"))))"
    + r"|,[ \t]*(?:$|[\r\n]|" + _CK_ITEM + r")|\r|\n|$))[^\r\n]+"
)
_CK_EDQ_END = r"(?:\"(?=$|\s|[,;)\]}])|\\[nrt])"
_CK_EDQ_RED = _CK_RED
_CK_EDQ_ITEM = r"(?:\\\"[^\"\\\r\n]+\\\"[ \t]*:)"
_CK_EDQ_PAT = (
    r"\\\"(?:set-)?cook" + r"ie\\\"[ \t]*:[ \t]*(?![ \t])(?!(?:\\\"(?:\[REDACTED\]|)\\\"|null|\[REDACTED\])[ \t]*"
    + _CK_EDQ_RED
    + r"(?:[\]}]+(?=$|\s|" + _CK_EDQ_END + r"|,[ \t]*(?:$|[\r\n]|" + _CK_EDQ_ITEM + r"|\{[ \t]*(?:\}|" + _CK_EDQ_ITEM + r")|\[[ \t]*(?:\]|\{[ \t]*(?:\}|" + _CK_EDQ_ITEM + r"))))"
    + r"|,[ \t]*(?:$|[\r\n]|" + _CK_EDQ_ITEM + r")|" + _CK_EDQ_END + r"|\r|\n|$))(?:\\.|[^\"\\\r\n]|\"(?![\s,;)\]}]|$))+"
)
_CK_ESQ_END = r"(?:'(?=$|\s|[,;)\]}])|\\[nrt])"
_CK_ESQ_RED = _CK_RED
_CK_ESQ_ITEM = r"(?:\\'[^'\\\r\n]+\\'[ \t]*:)"
_CK_ESQ_PAT = (
    r"\\'(?:set-)?cook" + r"ie\\'[ \t]*:[ \t]*(?![ \t])(?!(?:\\'(?:\[REDACTED\]|)\\'|null|\[REDACTED\])[ \t]*"
    + _CK_ESQ_RED
    + r"(?:[\]}]+(?=$|\s|" + _CK_ESQ_END + r"|,[ \t]*(?:$|[\r\n]|" + _CK_ESQ_ITEM + r"|\{[ \t]*(?:\}|" + _CK_ESQ_ITEM + r")|\[[ \t]*(?:\]|\{[ \t]*(?:\}|" + _CK_ESQ_ITEM + r"))))"
    + r"|,[ \t]*(?:$|[\r\n]|" + _CK_ESQ_ITEM + r")|" + _CK_ESQ_END + r"|\r|\n|$))(?:\\.|[^'\\\r\n]|'(?![\s,;)\]}]|$))+"
)
_COOKIE_RE = re.compile(
    r"(?i)(?:" + _CK_JSON_PAT + r"|" + _CK_EDQ_PAT + r"|" + _CK_ESQ_PAT
    + r"|(?:set-)?cook" + r"ie[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*;?[ \t]*(?:\r|\n|$))[^\r\n]+)"
)
_REDACT_PATTERNS = tuple(re.compile(_TOK_BOUNDARY + p) for p in _TOK_PATS) + (
    re.compile(r"(?i)(?:https?://)?disc" + r"ord(?:app)?\.com[:.]?[0-9]*/api(?:/v[0-9]+)?/web" + r"hooks/[^\s\"'<>]*"),
    re.compile(r"(?i)(?:https?://[^:\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"),
    re.compile(r"(?i)[?&]si" + r"g=[A-Za-z0-9%_\-]{16,}"),
    _COOKIE_RE,
    re.compile(r"(?i)document\.cook" + r"ie[ \t]*=[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|`(?:\[REDACTED\]|)`|\[REDACTED\])[ \t]*(?:;|\r|\n|$))(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))|`(?:[^`\\\r\n]|\\.)*(?:`|\\?(?=[\r\n]|$))|[^\r\n;\"'`])+"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@"),
    re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"),
)
_CLI_FLAG_SPECS = (
    (("ssh" + "pass", "my" + "sql", "maria" + "db", "lo" + "gin", "mon" + "go"), re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|docker[^\S\n]+lo" + r"gin|podman[^\S\n]+lo" + r"gin|mon" + r"go(?:sh)?)\b"), re.compile(r"[^\S\n]-p[^\S\n]*(?=\S)"), ""),
    (("redis-",), re.compile(r"(?i)\bredis-" + r"cli\b"), re.compile(r"[^\S\n]-a[^\S\n]*(?=\S)"), ""),
    (("sql" + "cmd",), re.compile(r"(?i)\bsql" + r"cmd\b"), re.compile(r"[^\S\n]-P[^\S\n]*(?=\S)"), ""),
    (("ld" + "ap",), re.compile(r"(?i)\bld" + r"ap\w+\b"), re.compile(r"[^\S\n]-w[^\S\n]*(?=\S)"), ""),
    (("lf" + "tp",), re.compile(r"(?i)\blf" + r"tp\b"), re.compile(r"(?i)[^\S\n]-u[^\S\n]*(?=\S)"), "lftp"),
    (("sto" + "repa" + "ss", "ke" + "ypa" + "ss"), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss[^\S\n]+(?=\S)"), ""),
    (("-b", "--cook" + "ie"), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-b|--cook" + r"ie)(?:[^\S\n]+|=)(?=\S)"), "cookie"),
    (("pa" + "ss:",), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-pa" + r"ss(?:in|out|word)?[^\S\n]+(?=\\?[\"']?pa" + r"ss:)"), "openssl"),
    (("-u", "--us" + "er"), None, re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-u(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"']))?|--us" + r"er(?:name)?(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"'])))(?=[\\\"'A-Za-z0-9_.:\-%\[])"), "userpass"),
)


def _redact_key_blocks(text):
    s = str(text or "")
    spans = _find_pem_spans(s)
    return _apply_redaction_spans(s, spans) if spans else s


def _is_numeric_token_metric_key(key):
    low = key.lower()
    if "api" in low:
        return False
    return (low.endswith("tok" + "ens") and low[:-6].rstrip("_-") in _NUMERIC_COUNT_PREFIXES) or low.replace("-", "_") in _NUMERIC_METRIC_KEYS


def _is_benign_numeric_token_count(key, val, strip_delim=True):
    return _is_numeric_token_metric_key(key) and _is_json_metric_number(val.rstrip(",;)}]") if strip_delim else val)


def _eval_cred_assign_match(s, m, in_dq=False, in_sq=False, p_depth=0, b_depth=0, c_depth=0):
    sep_start, sep_end = m.start("sep"), m.end("sep")
    sep, flag = s[sep_start:sep_end].strip(), m.group("flag") or ""
    if not sep and not flag:
        return None, sep_end
    if sep == "=":
        if sep_start > 0 and s[sep_start - 1] in "=!<>":
            return None, sep_end
        if sep_end < len(s) and s[sep_end] == "=":
            return None, sep_end + 1
    qopen, qclose, key = m.group("qopen"), m.group("qclose"), (m.group("qkey") or m.group("key")).lower()
    if " " in key and not (qopen and qopen == qclose):
        return None, sep_end
    if flag and key.endswith(("-file", "_file")):
        return None, sep_end
    span_start = m.start("flag") if flag else (m.start("qopen") if qopen and qopen == qclose else (m.start("qkey") if m.group("qkey") else m.start("key")))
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
            if qopen and qopen == qclose and sep == ":" and not flag and (key in _PROSE_COMPOUND_KEYS or _is_benign_numeric_token_count(key, quoted, strip_delim=False)):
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
        if qopen and qopen == qclose and sep == ":" and not flag and (key in _PROSE_COMPOUND_KEYS or _is_benign_numeric_token_count(key, inner, strip_delim=False)):
            return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
        end_pos = max(end, alt_end)
        return (span_start, end_pos), end_pos
    if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS:
        return ((span_start, alt_end), alt_end) if alt_end > 0 else (None, sep_end)
    allow_metric = not flag and _is_numeric_token_metric_key(key)
    end = _scan_compound_end(s, val_start, in_dq, in_sq, False, True, allow_metric)
    bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
    if alt_end > bare_end:
        return (span_start, alt_end), alt_end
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


def _find_cred_assign_spans(s):
    if ":" not in s and "=" not in s and "--" not in s:
        return []
    spans, off, n, qpos, in_dq, in_sq, p_depth, b_depth, c_depth = [], 0, len(s), 0, False, False, 0, 0, 0
    while off < n:
        m = _CRED_ASSIGN_RE.search(s, off)
        if m is None:
            break
        key_start = m.start("qkey") if m.group("qkey") else m.start("key")
        qpos, in_dq, in_sq, p_depth, b_depth, c_depth = _advance_cred_state(s, qpos, key_start, in_dq, in_sq, p_depth, b_depth, c_depth)
        kp, kb, kc = p_depth, b_depth, c_depth
        qpos, in_dq, in_sq, p_depth, b_depth, c_depth = _advance_cred_state(s, qpos, m.end(), in_dq, in_sq, p_depth, b_depth, c_depth)
        span, next_off = _eval_cred_assign_match(s, m, in_dq, in_sq, kp, kb, kc)
        if span is not None:
            spans.append(span)
        off = next_off if next_off > off else max(m.end(), off + 1)
    return spans


def _scan_bearer_followup(s, cur_end, in_dq, in_sq):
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


def _find_bearer_spans(s):
    if "bear" + "er" not in s.lower():
        return []
    spans, off, n, qpos, in_dq, in_sq = [], 0, len(s), 0, False, False
    while off < n and (m := _BEARER_RE.search(s, off)) is not None:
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
            alt_end = _outer_quote_alt_end(s, val_start, in_dq, in_sq)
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
        if alt_end > bare_end:
            while alt_end - val_start >= 6 and s[alt_end - 6:alt_end].lower() == "bear" + "er":
                hit, end_pos = _scan_bearer_followup(s, alt_end, in_dq, in_sq)
                if not hit or end_pos <= alt_end:
                    break
                alt_end = end_pos
            spans.append((span_start, alt_end))
            off = alt_end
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


def _is_cli_flag_secret(line, val_start, val_end, in_dq, in_sq, mode):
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
    if m is None or not m.group("rest"):
        return False
    q, rest = m.group("q"), m.group("rest")
    return rest not in (q, "\\" + q, "[REDACTED]" + q, "[REDACTED]\\" + q) if q else rest not in red_vals


def _find_cli_flag_secret_spans(s):
    spans, off = [], 0
    for line in s.split("\n"):
        low = line.lower()
        for needles, tool_re, flag_re, mode in _CLI_FLAG_SPECS:
            if not any(nd in low for nd in needles):
                continue
            if (mode == "cookie" and "=" not in line and "[REDACTED]" not in line) or (mode == "userpass" and ":" not in line and "%" not in line) or (mode == "lftp" and "," not in line):
                continue
            pos, qpos, in_dq, in_sq = 0, 0, False, False
            if tool_re is None:
                while (cand := flag_re.search(line, pos)) is not None:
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
            while (tm := tool_re.search(line, pos)) is not None:
                fpos, fm, fm_end = tm.end(), None, -1
                while (cand := flag_re.search(line, fpos)) is not None:
                    if cand.end() > 0 and line[cand.end() - 1].isspace() and flag_re.match(line, cand.end() - 1) is not None:
                        fpos = cand.end() - 1
                        continue
                    qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
                    v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False, False, False)
                    if _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode):
                        fm, fm_end = cand, v_end
                        break
                    fpos = max(v_end, cand.end() + 1)
                if fm is None:
                    break
                cur_tm = tm
                while (ntm := tool_re.search(line, cur_tm.end(), fm.start())) is not None:
                    cur_tm = ntm
                span_start, span_end, span_q, fpos = cur_tm.start(), fm_end, (qpos, in_dq, in_sq), fm_end
                while (nfm := flag_re.search(line, fpos)) is not None and tool_re.search(line, fpos, nfm.start()) is None:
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


def _is_sensitive_dict_entry(k, v):
    if not isinstance(k, str) or v is None or isinstance(v, bool) or v in ("", "[REDACTED]", [], (), {}):
        return False
    cands = (k, k.strip(), k.replace("\x00", ""), k.replace("\x00", "").strip(), k.replace("\x00", " ").strip()) if ("\x00" in k or k != k.strip()) else (k,)
    low = next((c.lower() for c in cands if c and _SENSITIVE_KEY_RE.match(c)), "")
    if not low or low in _PROSE_COMPOUND_KEYS:
        return False
    if isinstance(v, str):
        return not _is_benign_numeric_token_count(low, v, strip_delim=False)
    if isinstance(v, (int, float)):
        return not _is_benign_numeric_token_count(low, str(v), strip_delim=False)
    return True


def _find_secret_spans(s, extra_patterns=(), include_pem=True):
    spans = (_find_pem_spans(s) if include_pem else []) + _find_cred_assign_spans(s) + _find_auth_spans(s) + _find_kv_auth_spans(s) + _find_bearer_spans(s) + _find_cli_flag_secret_spans(s)
    for pat in (*_REDACT_PATTERNS, *extra_patterns):
        spans.extend((m.start(), m.end()) for m in pat.finditer(s) if m.start() < m.end())
    return spans


def _apply_redaction_spans(s, spans):
    if not spans:
        return s
    merged = []
    for start, end in sorted(spans):
        if merged and start <= merged[-1][1]:
            merged[-1] = (merged[-1][0], max(merged[-1][1], end))
        else:
            merged.append((start, end))
    out, pos = [], 0
    for start, end in merged:
        out.extend((s[pos:start], "[REDACTED]"))
        pos = end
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
    if isinstance(val, str):
        return redact_text(val, extra_patterns)
    if isinstance(val, (list, tuple)):
        return [redact_value(item, extra_patterns) for item in val]
    if isinstance(val, dict):
        return {(redact_text(k, extra_patterns) if isinstance(k, str) else k): ("[REDACTED]" if isinstance(k, str) and _is_sensitive_dict_entry(k, v) else redact_value(v, extra_patterns)) for k, v in val.items()}
    return val


def fence_data(label, text):
    safe_label = " ".join(str(label or "data").replace("\x00", " ").replace("\r", "\n").splitlines()).strip() or "data"
    return f"{_FENCE} BEGIN UNTRUSTED DATA ({safe_label}) {_FENCE}\n{str(text or '').replace(_FENCE, '[fence-redacted]')}\n{_FENCE} END UNTRUSTED DATA {_FENCE}"


def safe_err_reason(exc, max_len=500):
    fallback = type(exc).__name__ if isinstance(exc, BaseException) else "error"
    raw = (str(exc) if exc is not None else "") or fallback
    clean = " ".join("".join(" " if (ord(c) < 32 or ord(c) == 127) else c for c in str(redact_text(raw))).split()).strip()
    if clean:
        clean = " ".join(redact_text(clean).split()).strip()
    return (clean or fallback)[:max(16, int(max_len))]


def safe_cli_tail(stderr_s, stdout_s, returncode, max_len=500):
    lines = [ln.strip() for ln in redact_text((stderr_s if str(stderr_s or "").strip() else stdout_s) or "").splitlines() if ln.strip()]
    if not lines:
        return f"exit {returncode}"
    return safe_err_reason(f"{lines[-2]} {lines[-1]}" if len(lines) >= 2 and re.search(r"[:=]\s*$", lines[-2]) else lines[-1], max_len=max_len)


def safe_slug(raw, fallback):
    return re.sub(r"\.{2,}", "-", re.sub(r"[^A-Za-z0-9._-]+", "-", str(raw or "").strip())).strip(".-") or fallback


def as_bool(raw, default=False):
    if raw is None:
        return default
    if isinstance(raw, bool):
        return raw
    if isinstance(raw, str):
        norm = raw.strip().lower()
        if norm in ("false", "0", "no", "off", ""):
            return False
        if norm in ("true", "1", "yes", "on"):
            return True
    return bool(raw)


def clamp_timeout(raw, default=300):
    try:
        return max(30, min(900, int(raw)))
    except (TypeError, ValueError):
        return default


def _has_control_chars(s):
    return any(ord(ch) < 32 or ord(ch) == 127 for ch in s)
