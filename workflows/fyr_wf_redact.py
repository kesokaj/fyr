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
_ASSIGN_KEY = (
    r"(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:pass" + r"(?:word|wd|phrase)"
    + r"|(?:api|sec" + r"ret|acc" + r"ess|acc" + r"ount|sto" + r"rage)[_-]?" + r"key|tok" + r"en"
    + r"|(?:client[_-]?|app[_-]?)?" + r"sec" + r"ret|p" + r"wd)"
)
_SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:"
    + _ASSIGN_KEY
    + r"|(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:auth" + r"(?:orization)?|priv" + r"ate[_-]?key"
    + r"|(?:set[_-]?)?cook" + r"ie|creden" + r"tials?|bear" + r"er))$"
)
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_REDACT_PATTERNS = (
    # Vendor API keys & tokens (kept in parity with internal/redact/redact.go:44-233)
    re.compile(_TOK_BOUNDARY + r"AI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(_TOK_BOUNDARY + r"ya" + r"29\.[0-9A-Za-z\-_.]{10,}"),
    re.compile(_TOK_BOUNDARY + r"GOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b"),
    re.compile(_TOK_BOUNDARY + r"1/" + r"/0[A-Za-z0-9_\-]{20,}"),
    re.compile(_TOK_BOUNDARY + r"gh" + r"[pousr]_[A-Za-z0-9_]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"github_" + r"pat_[A-Za-z0-9_]{20,}\b"),
    re.compile(_TOK_BOUNDARY + r"gl" + r"(?:pat|dt|rt|ptt)-[A-Za-z0-9_\-]{12,}\b"),
    re.compile(_TOK_BOUNDARY + r"xo" + r"x[baprs]-[A-Za-z0-9\-]{10,}\b"),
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
    re.compile(r"(?i)(?:https?://[^\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"),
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
        r"|(?!\[REDACTED\](?![^\s,;\"'\]}]))(?:\[REDACTED\])?[^\s\"'][^\r\n\"']*)"
        r"|=[ \t]*(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'"
        r"|[A-Za-z0-9._\-]+[ \t]+(?!\[REDACTED\](?![^\s,;\"'\]}]))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/=:,]+))"
    ),
    re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er\s+(?!\[REDACTED\](?![^\s,;\"']))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/]{12,}=*"),
    re.compile(r"(?i)(?:set-)?" + r"cook" + r"ie[\"']?\s*:\s*(?!\[REDACTED\](?![^\s,;\"']))[^\r\n]+"),
    re.compile(
        r"(?i)(?:^|(?<=\s))(?:-b|--cook" + r"ie)[ =]"
        r"(?:\"(?!\[REDACTED\])[^\s\"=\r\n]+=[^\s\"\r\n][^\"\r\n]*\""
        r"|'(?!\[REDACTED\])[^\s'=\r\n]+=[^\s'\r\n][^'\r\n]*'"
        r"|[\"']?(?!\[REDACTED\])\S+=\S+)"
    ),
    re.compile(r"(?i)document\.cook" + r"ie\s*=\s*(?!\[REDACTED\])[^\r\n;]+"),
    re.compile(_TOK_BOUNDARY + r"ey" + r"J[A-Za-z0-9_\-]{8,}\.(?:[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*|[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]{8,})"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"),
    re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@"),
    # Command-line credentials
    re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-" + r"u|--us" + r"er|--user" + r"name)(?:\s+|=|[\"']\s*,\s*[\"'])?\\?[\"']?(?:[A-Za-z0-9_.][^\s:%\"']*)?[\"']?[:%][\"']?(?!\[REDACTED\])[^\s\"']+"),
    re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|redis-" + r"cli|docker\s+lo" + r"gin|podman\s+lo" + r"gin|mon" + r"go(?:sh)?|sql" + r"cmd)\b[^\n]*?\s-[pa]\s*(?!\[REDACTED\])\S+"),
    re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"),
    re.compile(r"(?i:\bld" + r"ap\w+\b)[^\n]*?\s-w\s*(?!\[REDACTED\])\S+"),
    re.compile(r"(?i)-pa" + r"ss(?:in|out|word)?\s+[\"']?pa" + r"ss:(?!\[REDACTED\])\S+"),
    re.compile(r"(?i)-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss\s+(?!\[REDACTED\])\S+"),
    re.compile(r"(?i)\blf" + r"tp\b[^\n]*?\s-u\s*[^\s,]+,(?!\[REDACTED\])\S+"),
    # Auth / credentials keys & generic secret assignments
    re.compile(r'(?i)"au' + r'th"\s*:\s*"(?!\[REDACTED\]")[A-Za-z0-9+/=]{8,}"'),
    re.compile(r"(?i)(?:[\"']?_?au" + r"th[\"']?|\.?dockerconfig" + r"json[\"']?)\s*[:=]\s*[\"']?(?!\[REDACTED\])[A-Za-z0-9+/]{16,}={0,2}"),
    re.compile(r"(?i)creden" + r"tials?[\"']?\s*[:=]\s*[\"']?(?!\[REDACTED\])[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}"),
    re.compile(
        r"(?i)" + _FLAG_BOUNDARY + r"--" + _ASSIGN_KEY + r"[ \t]+"
        r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        r"(?:\"[^\"\r\n]+\"|'[^'\r\n]+'"
        r"|\[REDACTED\][^\s,;)\"']+"
        r"|(?!(?:true|false|null|none)(?![^\s,;)\"']))(?![-\"'])[^\s,;)\"']{4,})"
    ),
    re.compile(
        r"(?i)" + _FLAG_BOUNDARY + _ASSIGN_KEY + r"[ \t]*=[ \t]*"
        r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        r"(?:\"(?:[^\"\\\r\n]|\\.){3,}\"|'(?:[^'\\\r\n]|\\.){3,}'"
        r"|\[REDACTED\][^\s,;)\"']+"
        r"|(?!(?:true|false|null|none)(?![^\s,;)\"']))(?![\"'])[^\s,;)\"']{4,})"
    ),
    re.compile(
        r"(?i)" + _WORD_BOUNDARY + r"[\"']" + _ASSIGN_KEY + r"[\"']\s*:\s*"
        r"(?!\"\[REDACTED\]\"|'\[REDACTED\]')"
        r"(?:\"(?:[^\"\\\r\n]|\\.){4,}\"|'(?:[^'\\\r\n]|\\.){4,}')"
    ),
    re.compile(
        r"(?i)" + _FLAG_BOUNDARY + _ASSIGN_KEY + r"[ \t]*:[ \t]*"
        r"(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        r"(?:\"(?:[^\"\\\r\n]|\\.){3,}\"|'(?:[^'\\\r\n]|\\.){3,}'"
        r"|\[REDACTED\][^\s,;)\"']+"
        r"|(?!(?:true|false|null|none)(?![^\s,;)\"']))(?![\"'])[^\s,;)\"']{4,})"
    ),
)


def _redact_key_blocks(text):
    s = str(text or "")
    if "-----" not in s:
        return s
    out, pos, n = [], 0, len(s)
    while pos < n:
        m_open = _PEM_OPEN_RE.search(s, pos)
        if m_open is None:
            out.append(s[pos:])
            break
        out.append(s[pos:m_open.start()])
        out.append("[REDACTED]")
        m_close = _PEM_CLOSE_RE.search(s, m_open.end())
        if m_close is None:
            break
        pos = m_close.end()
    return _PEM_CLOSE_RE.sub("[REDACTED]", "".join(out))


def _find_secret_spans(s, extra_patterns=()):
    spans = []
    if "-----" in s:
        pos, n = 0, len(s)
        while pos < n:
            m_open = _PEM_OPEN_RE.search(s, pos)
            if m_open is None:
                break
            m_close = _PEM_CLOSE_RE.search(s, m_open.end())
            end = m_close.end() if m_close is not None else n
            spans.append((m_open.start(), end))
            pos = end
        for m in _PEM_CLOSE_RE.finditer(s):
            spans.append((m.start(), m.end()))
    for pat in (*_REDACT_PATTERNS, *extra_patterns):
        for m in pat.finditer(s):
            if m.start() < m.end():
                spans.append((m.start(), m.end()))
    return spans


def _apply_redaction_spans(s, spans):
    if not spans:
        return s
    merged = []
    for start, end in sorted(spans):
        if merged and start <= merged[-1][1]:
            if end > merged[-1][1]:
                merged[-1] = (merged[-1][0], end)
        else:
            merged.append((start, end))
    out, pos = [], 0
    for start, end in merged:
        out.append(s[pos:start])
        out.append("[REDACTED]")
        pos = end
    out.append(s[pos:])
    return "".join(out)


def redact_text(text, extra_patterns=()):
    out = _redact_key_blocks(text)
    for pat in (*_REDACT_PATTERNS, *extra_patterns):
        out = pat.sub("[REDACTED]", out)
    if "\x00" in out:
        idx_map = [i for i, ch in enumerate(out) if ch != "\x00"]
        nul_stripped = "".join(out[i] for i in idx_map)
        spans = [
            (idx_map[s], idx_map[e - 1] + 1)
            for s, e in _find_secret_spans(nul_stripped, extra_patterns)
            if s < e <= len(idx_map)
        ]
        spans.extend(_find_secret_spans(out.replace("\x00", " "), extra_patterns))
        if spans:
            out = _apply_redaction_spans(out, spans)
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
            if isinstance(k, str) and _SENSITIVE_KEY_RE.match(k) and v not in (None, "", [], {}, "[REDACTED]"):
                out[rk] = "[REDACTED]"
            else:
                out[rk] = redact_value(v, extra_patterns)
        return out
    return val


def fence_data(label, text):
    safe_label = " ".join(str(label or "data").replace("\x00", " ").replace("\r", "\n").splitlines()).strip() or "data"
    safe = str(text or "").replace(_FENCE, "[fence-redacted]")
    return f"{_FENCE} BEGIN UNTRUSTED DATA ({safe_label}) {_FENCE}\n{safe}\n{_FENCE} END UNTRUSTED DATA {_FENCE}"


def safe_err_reason(exc, max_len=500):
    fallback = type(exc).__name__ if isinstance(exc, BaseException) else "error"
    raw = str(exc) if exc is not None else ""
    if not raw:
        raw = fallback
    redacted = redact_text(raw)
    no_ctrl = "".join(" " if (ord(c) < 32 or ord(c) == 127) else c for c in str(redacted))
    clean = " ".join(no_ctrl.split()).strip()
    if clean:
        clean = " ".join(redact_text(clean).split()).strip()
    if not clean:
        return fallback
    return clean[:max(16, int(max_len))]


def safe_cli_tail(stderr_s, stdout_s, returncode, max_len=500):
    src = stderr_s if str(stderr_s or "").strip() else stdout_s
    raw = redact_text(src or "")
    lines = [ln.strip() for ln in raw.splitlines() if ln.strip()]
    if not lines:
        return f"exit {returncode}"
    if len(lines) >= 2 and re.search(r"[:=]\s*$", lines[-2]):
        return safe_err_reason(f"{lines[-2]} {lines[-1]}", max_len=max_len)
    return safe_err_reason(lines[-1], max_len=max_len)


def safe_slug(raw, fallback):
    text = re.sub(r"[^A-Za-z0-9._-]+", "-", str(raw or "").strip())
    return re.sub(r"\.{2,}", "-", text).strip(".-") or fallback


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
