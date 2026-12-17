"""Shared library for fyr workflow scripts (cross-family routing, headless agy execution, and metrics recording)."""

import asyncio
from datetime import datetime, timezone
import errno
import json
import os
import re
import shutil
import signal
import stat
import subprocess
import sys
import time

sys.dont_write_bytecode = True

MODEL_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}\Z")
_TIER_ALIASES = frozenset({"pro", "flash", "flash_lite", "flash-lite", "auto", "inherit"})
_MODEL_SIZE_TOK_RE = re.compile(r"^\d+(?:\.\d+)?(?:[bkm])?\Z")
_EFFORT_SUFFIXES = ("-xhigh", "-max", "-high", "-medium", "-low", "-minimal")
_PICK_ROLE_RE = re.compile(r"^[a-z][a-z0-9_-]{0,31}\Z")
_SAFE_ARTIFACT_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*\.md\Z")
_GC_MARKER_FILE = ".fyr-gc.json"
_GC_MARKER_MAX_BYTES = 8192
_GC_MARKER_KEYS = frozenset({"version", "mode", "producer", "created_at", "ttl", "owner_pid", "strip_paths"})
_GC_TTL_RE = re.compile(r"^(?:0|[0-9]+d|(?:[0-9]+(?:\.[0-9]+)?(?:ns|us|µs|ms|s|m|h))+)\Z")
PICK_TIMEOUT_SEC = 15
MAX_HEADLESS_PROMPT_BYTES = 120 * 1024
MAX_HEADLESS_OUTPUT_BYTES = 4 * 1024 * 1024
MAX_HEADLESS_STDERR_BYTES = 1 * 1024 * 1024
DEFAULT_MAX_CONCURRENCY = 4
_HEADLESS_TIMEOUT_GRACE_SEC = 15
_TERM_GRACE_SEC = 0.5
_POST_KILL_WAIT_SEC = 5.0
_FENCE = f"====={os.urandom(8).hex()}====="
_QUOTA_EXHAUSTED_RE = re.compile(
    r"(?i)(?:\b(?:resource_exhausted|too many requests|usage limit reached|quota exceeded|rate[ _-]?limit(?:ed)?)\b"
    r"|(?:http|status|code|error_code)[\"':\s=]+429\b)"
)


def is_quota_exhausted_error(err_text):
    return bool(err_text and _QUOTA_EXHAUSTED_RE.search(str(err_text)))


class ModelCircuitBreaker:
    """In-memory per-model circuit breaker shared across parallel workflow stages."""

    def __init__(self):
        self._tripped = {}

    @staticmethod
    def _key(model_id):
        return str(model_id or "").strip().lower()

    def is_tripped(self, model_id):
        key = self._key(model_id)
        return bool(key and key in self._tripped)

    def reason(self, model_id):
        return self._tripped.get(self._key(model_id), "")

    def trip(self, model_id, reason):
        key = self._key(model_id)
        if not key:
            return False
        first = key not in self._tripped
        if first:
            self._tripped[key] = safe_err_reason(reason)
        return first

    def tripped_models(self):
        return sorted(self._tripped)
_PEM_BEG = "-----BEG" + "IN"
_PEM_END = "-----E" + "ND"
_PRIV_KEY = r"PRIV" + r"ATE ?KEY"
_PEM_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----")
_PEM_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY + r"(?: ?BLOCK)?-----")
_ASSIGN_KEY = (
    r"(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:pass" + r"(?:word|wd|phrase)|api[_-]?" + r"key|tok" + r"en"
    + r"|(?:client[_-]?|app[_-]?)?" + r"sec" + r"ret|p" + r"wd)"
)
_SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:"
    + _ASSIGN_KEY
    + r"|(?:[A-Za-z0-9_-]{0,48}[_-]|[a-z0-9]{1,32})?(?:auth" + r"(?:orization)?|priv" + r"ate[_-]?key))$"
)
_REDACT_PATTERNS = (
    re.compile(r"\bAI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(r"\bya" + r"29\.[0-9A-Za-z\-_.]{10,}"),
    re.compile(r"\bGOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b"),
    re.compile(r"\bgh" + r"[pousr]_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bgithub_" + r"pat_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bgl" + r"pat-[A-Za-z0-9\-_]{15,}\b"),
    re.compile(r"\bxo" + r"x[baprs]-[A-Za-z0-9\-]{10,}\b"),
    re.compile(r"\bsk" + r"-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(r"\bsk" + r"_(?:live|test)_[A-Za-z0-9]{16,}\b"),
    re.compile(r"\bwh" + r"sec_[A-Za-z0-9]{16,}\b"),
    re.compile(r"\bpy" + r"pi-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(r"\bAGE-" + r"SECRET-KEY-1[0-9A-Z]{20,}\b"),
    re.compile(r"\bdo" + r"[por]_v1_[0-9a-fA-F]{32,}\b"),
    re.compile(r"\bnpm" + r"_[A-Za-z0-9]{20,}\b"),
    re.compile(r"\bhf" + r"_[A-Za-z0-9]{20,}\b"),
    re.compile(r"\bdckr" + r"_(?:pat|oat)_[A-Za-z0-9_\-]{15,}"),
    re.compile(r"\b(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"),
    re.compile(r"(?i)\bauth" + r"orization[\"']?\s*[:=]\s*[\"']?(?:bear" + r"er|basic|token|digest|apikey|aws4-hmac-sha256)\s+(?!\[REDACTED\](?![^\s,;\"']))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/=:,]+"),
    re.compile(r"(?i)\bbear" + r"er\s+(?!\[REDACTED\](?![^\s,;\"']))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/]{12,}=*"),
    re.compile(r"\bey" + r"J[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{3,}\.[A-Za-z0-9_\-]{8,}"),
    re.compile(r"[A-Za-z][A-Za-z0-9+.\-]*:" + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"),
    re.compile(r"(?i)(?<![A-Za-z0-9_-])" + _ASSIGN_KEY + r"\s*=\s*(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))(?:\"[^\"\n]{3,}\"|'[^'\n]{3,}'|(?:\[REDACTED\])?(?!(?:true|false|null|none)\b)[A-Za-z0-9._\-+/@]{4,})"),
    re.compile(r"(?i)(?<![A-Za-z0-9_])[\"']" + _ASSIGN_KEY + r"[\"']\s*:\s*[\"'](?!\[REDACTED\][\"'])[^\"'\n]{4,}[\"']"),
    re.compile(r"(?i)(?<![A-Za-z0-9_-])" + _ASSIGN_KEY + r"[ \t]*:[ \t]*(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))(?:\"[^\"\n]{3,}\"|'[^'\n]{3,}'|(?:\[REDACTED\])?(?!(?:true|false|null|none)(?![A-Za-z0-9._\-+/@=]))[A-Za-z0-9._\-+/@=]{4,})"),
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


def _env_home(env=None):
    src = os.environ if env is None else env
    raw = src.get("HOME")
    if not isinstance(raw, str) or _has_control_chars(raw):
        return ""
    home = raw.strip()
    return os.path.abspath(home) if home and not home.startswith("-") and os.path.isabs(home) else ""


def expand_home_path(raw, env=None):
    """Expand only '~' or '~/...' via validated $HOME; reject '~otheruser' and invalid/unset $HOME."""
    if not isinstance(raw, str) or _has_control_chars(raw):
        return None
    s = raw.strip()
    if not s:
        return None
    if not s.startswith("~"):
        return s
    if s != "~" and not s.startswith(("~/", "~" + os.sep)):
        return None
    home = _env_home(env)
    if not home:
        return None
    rest = s[2:].lstrip("/" + os.sep) if len(s) > 1 else ""
    return os.path.join(home, rest) if rest else home


def _normalize_bin_roots(raw_root):
    if raw_root is None:
        return []
    if isinstance(raw_root, (list, tuple, set)):
        return list(raw_root)
    return [raw_root]


def _excluded_bin_bases(roots, env=None):
    """Return workspace roots and enclosing git-repo bases excluded from binary lookup.

    Raises ValueError if any non-empty root is non-string, contains control
    characters, or fails strict expand_home_path so untrusted-repo binary
    isolation always fails closed instead of silently skipping tainted roots.

    Note: if $HOME/.git exists (a dotfiles repository in $HOME), walking upward
    from any workspace under $HOME adds $HOME to excluded git-repo bases and
    intentionally excludes binaries under $HOME (such as ~/.local/bin/{fyr,agy})
    for untrusted-repo binary isolation.
    """
    bases = set()
    for r in roots:
        if r is None:
            continue
        if not isinstance(r, str) or _has_control_chars(r):
            raise ValueError("invalid root for binary isolation")
        if not r.strip():
            continue
        exp = expand_home_path(r, env=env)
        if not exp:
            raise ValueError("invalid root for binary isolation")
        for start in (os.path.abspath(exp), os.path.realpath(exp)):
            bases.add(start)
            cur = start
            while True:
                if os.path.lexists(os.path.join(cur, ".git")):
                    bases.add(cur)
                    bases.add(os.path.realpath(cur))
                parent = os.path.dirname(cur)
                if parent == cur:
                    break
                cur = parent
    return bases


def _find_excluded_base(path, bases, check_contains=False):
    if not path:
        return ""
    ordered = sorted(bases, key=len, reverse=True)
    for cand in (os.path.abspath(path), os.path.realpath(path)):
        for base in ordered:
            try:
                cp = os.path.commonpath([cand, base])
                if cp == base or (check_contains and cp == cand):
                    return base
            except ValueError:
                continue
    return ""


def _format_excluded_bin_reason(name, cand, base):
    has_git = os.path.lexists(os.path.join(base, ".git")) or os.path.lexists(os.path.join(os.path.realpath(base), ".git"))
    home_abs = _env_home(os.environ)
    home_real = os.path.realpath(home_abs) if home_abs else ""
    if has_git and home_real and os.path.realpath(base) == home_real:
        return f"{name} binary excluded by git-repo isolation ($HOME/.git encloses {cand})"
    if has_git:
        return f"{name} binary excluded by git-repo isolation (enclosing git repo {base})"
    return f"{name} binary excluded by workspace/git-repo isolation ({base})"


def resolve_bin_with_reason(name, root=None):
    """Resolve an executable on PATH or ~/.local/bin, returning (path, reason)."""
    if not isinstance(name, str) or not name or _has_control_chars(name) or os.sep in name or "/" in name:
        return None, f"invalid binary name {name!r}"
    roots = _normalize_bin_roots(root)
    try:
        roots.append(os.getcwd())
    except OSError:
        pass
    try:
        bases = _excluded_bin_bases(roots)
    except ValueError:
        return None, "invalid root for binary isolation"
    found = shutil.which(name)
    if found:
        if not os.path.isabs(found):
            return None, f"{name} binary excluded (non-absolute PATH entry: {found})"
        base = _find_excluded_base(found, bases)
        return (None, _format_excluded_bin_reason(name, found, base)) if base else (found, "")
    home_abs = _env_home(os.environ)
    if home_abs:
        cand = os.path.join(home_abs, ".local", "bin", name)
        if os.path.isfile(cand) and os.access(cand, os.X_OK):
            base = _find_excluded_base(cand, bases)
            return (None, _format_excluded_bin_reason(name, cand, base)) if base else (cand, "")
    return None, f"{name} binary not found on PATH"


def resolve_bin(name, root=None):
    """Resolve an executable on PATH or ~/.local/bin, excluding repo/workspace trees.

    See _excluded_bin_bases: if $HOME/.git exists (a dotfiles repository in $HOME),
    binaries under $HOME (such as ~/.local/bin/{fyr,agy}) are intentionally
    excluded for untrusted-repo binary isolation.
    """
    path, _ = resolve_bin_with_reason(name, root=root)
    return path


def normalize_family(raw):
    f = str(raw or "").strip().lower()
    if f in ("gemini", "google"):
        return "gemini"
    if f in ("anthropic", "claude"):
        return "anthropic"
    if f in ("other", "openai", "gpt"):
        return "other"
    return ""


def model_family(model_id):
    m = str(model_id or "").strip().lower()
    if m.startswith("models/"):
        m = m[7:]
    if m.startswith("gemini") or "gemini" in m:
        return "gemini"
    if m.startswith("claude") or "claude" in m or "anthropic" in m:
        return "anthropic"
    return "other" if m else ""


def model_subfamily(model_id):
    low = str(model_id or "").strip().lower()
    if low.startswith("models/"):
        low = low[7:]
    if not low:
        return ""
    if "orchestrator" in low:
        return "orchestrator"
    stem = low
    for suf in _EFFORT_SUFFIXES:
        if stem.endswith(suf) and len(stem) > len(suf):
            stem = stem[:-len(suf)]
            break
    parts = [tok for tok in re.split(r"[-_]+", stem) if tok]
    kept = [
        tok for idx, tok in enumerate(parts)
        if not ((idx == 0 and tok in ("gemini", "claude")) or _MODEL_SIZE_TOK_RE.match(tok))
    ]
    return "-".join(kept) if kept else (model_family(low) or "other")


def is_tier_alias(raw):
    m = str(raw or "").strip().lower()
    if m.startswith("models/"):
        m = m[7:].strip()
    return m in _TIER_ALIASES


def valid_model_id(raw):
    if not isinstance(raw, str) or _has_control_chars(raw):
        return ""
    m = raw.strip()
    if not m or is_tier_alias(m) or not MODEL_ID_RE.fullmatch(m):
        return ""
    return m


_valid_model_id = valid_model_id


def resolve_caller_model(args_dict, caller_model=""):
    arg_cm = args_dict.get("caller_model") if isinstance(args_dict, dict) else ""
    for cand in (caller_model, arg_cm, os.environ.get("FYR_CALLER_MODEL")):
        valid = _valid_model_id(cand)
        if valid:
            return valid
    return ""


def resolve_caller_family(args_dict, caller_model=""):
    explicit_cm = _valid_model_id(caller_model)
    if explicit_cm:
        fam = model_family(explicit_cm)
        if fam:
            return fam
    fam = normalize_family(args_dict.get("caller_family") if isinstance(args_dict, dict) else "")
    if fam:
        return fam
    raw_model = resolve_caller_model(args_dict)
    if raw_model:
        fam = model_family(raw_model)
        if fam:
            return fam
    return "gemini"


def is_cross_family_model(model_id, caller_family="gemini", explicit_family=""):
    m = _valid_model_id(model_id)
    if not m:
        return False
    picked_fam = normalize_family(explicit_family) or model_family(m)
    caller_fam = normalize_family(caller_family) or "gemini"
    return bool(picked_fam and picked_fam != caller_fam)


def is_cross_subfamily_model(model_id, caller_model="", explicit_subfamily=""):
    m = _valid_model_id(model_id)
    cm = _valid_model_id(caller_model)
    if not m or not cm:
        return False
    picked_sub = str(explicit_subfamily or "").strip().lower() or model_subfamily(m)
    caller_sub = model_subfamily(cm)
    return bool(picked_sub and caller_sub and picked_sub != caller_sub)


def _runtime_flag_enabled(args_dict, key, conversation_id=""):
    raw = args_dict.get(key)
    if raw is None or (isinstance(raw, str) and not raw.strip()):
        return bool(str(conversation_id or "").strip()) and not os.environ.get("FYR_WORKFLOW_MOCKS")
    return as_bool(raw, False)


def exec_cli_enabled(args_dict, conversation_id=""):
    return _runtime_flag_enabled(args_dict, "exec_cli", conversation_id)


def cross_family_enabled(args_dict, conversation_id=""):
    return _runtime_flag_enabled(args_dict, "cross_family", conversation_id)


def _is_clean_dir_under(cand, anchor):
    if not cand or not os.path.isabs(cand) or _has_control_chars(cand):
        return False
    if os.path.islink(cand) or not os.path.isdir(cand):
        return False
    if anchor:
        if os.path.islink(anchor) or not os.path.isdir(anchor):
            return False
        cur, stop = os.path.abspath(cand), os.path.abspath(anchor)
        while True:
            if os.path.islink(cur):
                return False
            if cur == stop:
                break
            parent = os.path.dirname(cur)
            if parent == cur:
                return False
            cur = parent
        try:
            if os.path.commonpath([os.path.realpath(cand), os.path.realpath(anchor)]) != os.path.realpath(anchor):
                return False
        except ValueError:
            return False
    return True


def _candidate_tool_dirs(env):
    cands, home_abs = [], _env_home(env)
    raw_gopath = env.get("GOPATH")
    if isinstance(raw_gopath, str) and raw_gopath.strip():
        for entry in raw_gopath.split(os.pathsep):
            part = entry.strip()
            if not part or _has_control_chars(part):
                continue
            from_home = part == "~" or part.startswith(("~/", "~" + os.sep))
            if from_home:
                if not home_abs:
                    continue
                rest = part[2:].lstrip("/" + os.sep) if len(part) > 1 else ""
                part = os.path.join(home_abs, rest) if rest else home_abs
            if os.path.isabs(part):
                norm = os.path.abspath(part)
                cands.append((os.path.join(norm, "bin"), home_abs if from_home else norm))
    elif home_abs:
        cands.append((os.path.join(home_abs, "go", "bin"), home_abs))
    cands.append(("/usr/local/go/bin", ""))
    if home_abs:
        cands.append((os.path.join(home_abs, ".local", "bin"), home_abs))
    return cands


def headless_env(base_env=None, repo_root=None, isolate_git_config=True):
    src = os.environ if base_env is None else base_env
    env = {k: v for k, v in src.items() if not k.startswith("GIT_")}
    roots = _normalize_bin_roots(repo_root)
    try:
        cwd_now = os.getcwd()
        if cwd_now not in roots:
            roots.append(cwd_now)
    except OSError:
        pass
    try:
        excluded = _excluded_bin_bases(roots, env=src)
    except ValueError:
        env.pop("PATH", None)
        if isolate_git_config:
            env["GIT_CONFIG_GLOBAL"] = os.devnull
            env["GIT_CONFIG_NOSYSTEM"] = "1"
        env["GIT_TERMINAL_PROMPT"] = "0"
        env["GIT_NO_LAZY_FETCH"] = "1"
        return env
    cur_path = str(env.get("PATH") or "")
    parts, seen, seen_real = [], set(), set()
    for p in (cur_path.split(os.pathsep) if cur_path else []):
        if not p or _has_control_chars(p) or not os.path.isabs(p):
            continue
        if _find_excluded_base(p, excluded, check_contains=True):
            continue
        if p not in seen:
            parts.append(p)
            seen.add(p)
            if os.path.isdir(p):
                seen_real.add(os.path.realpath(p))
    for cand, anchor in _candidate_tool_dirs(env):
        if not _is_clean_dir_under(cand, anchor) or _find_excluded_base(cand, excluded, check_contains=True):
            continue
        cand_abs, cand_real = os.path.abspath(cand), os.path.realpath(cand)
        if cand_abs not in seen and cand_real not in seen_real:
            parts.append(cand_abs)
            seen.add(cand_abs)
            seen_real.add(cand_real)
    if parts:
        env["PATH"] = os.pathsep.join(parts)
    else:
        env.pop("PATH", None)
    if isolate_git_config:
        env["GIT_CONFIG_GLOBAL"] = os.devnull
        env["GIT_CONFIG_NOSYSTEM"] = "1"
    env["GIT_TERMINAL_PROMPT"] = "0"
    env["GIT_NO_LAZY_FETCH"] = "1"
    return env


def make_route(enabled, model=None, source="fallback", reason="", agy_bin=None, diversity_satisfied="", subfamily=""):
    clean_reason = safe_err_reason(reason) if str(reason or "").strip() else ""
    res = {
        "enabled": enabled,
        "model": model,
        "source": source,
        "reason": clean_reason,
        "diversity_satisfied": str(diversity_satisfied or "").strip(),
        "subfamily": str(subfamily or "").strip(),
    }
    if agy_bin:
        res["agy_bin"] = agy_bin
    return res


def normalize_fyr_home(raw):
    if raw is None:
        return "", None
    if not isinstance(raw, str) or _has_control_chars(raw):
        return None, "invalid fyr_home"
    fyr_home = raw.strip()
    if not fyr_home:
        return "", None
    if fyr_home.startswith("-"):
        return None, "invalid fyr_home"
    if fyr_home == "~" or fyr_home.startswith(("~/", "~" + os.sep)):
        raw_home = os.environ.get("HOME", "")
        if _has_control_chars(raw_home):
            return None, "invalid fyr_home"
        home_env = raw_home.strip()
        if not home_env:
            return None, "cannot expand ~ in fyr_home: HOME is unset or empty"
        if home_env.startswith("-") or not os.path.isabs(home_env):
            return None, "invalid fyr_home"
        rest = fyr_home[2:].lstrip("/" + os.sep) if len(fyr_home) > 1 else ""
        expanded = os.path.join(home_env, rest) if rest else home_env
    elif fyr_home.startswith("~"):
        return None, "invalid fyr_home"
    else:
        expanded = fyr_home
    if _has_control_chars(expanded) or expanded.startswith("-"):
        return None, "invalid fyr_home"
    return expanded, None


def _pick_judge_model(fyr_bin, caller_fam, args_dict, role="judge", caller_model="", exclude_families=()):
    pick_role = str(role or "judge").strip().lower() or "judge"
    if not _PICK_ROLE_RE.fullmatch(pick_role):
        return None, safe_err_reason(f"invalid pick role {role!r}")
    cmd = [fyr_bin, "models", "--pick", pick_role, "--json", "--caller-family", caller_fam]
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    if eff_caller_model:
        cmd.extend(["--caller-model", eff_caller_model])
    for raw_fam in exclude_families or ():
        nfam = normalize_family(raw_fam)
        if nfam:
            cmd.extend(["--exclude-family", nfam])
    fyr_home, home_err = normalize_fyr_home(args_dict.get("fyr_home"))
    if home_err:
        return None, home_err
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        proc = subprocess.run(
            cmd, capture_output=True, text=True, timeout=PICK_TIMEOUT_SEC, check=False,
            env=headless_env(repo_root=[args_dict.get("project_root"), args_dict.get("cwd")]),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return None, safe_err_reason(f"fyr models --pick {pick_role} failed: {exc}")
    if proc.returncode != 0:
        tail = safe_cli_tail(proc.stderr, proc.stdout, proc.returncode)
        return None, safe_err_reason(f"fyr models --pick {pick_role}: {tail}")
    try:
        picked = json.loads(proc.stdout)
    except ValueError as exc:
        return None, safe_err_reason(f"invalid pick JSON: {exc}")
    if not isinstance(picked, dict):
        return None, "pick JSON was not an object"
    return picked, None


def _pick_judge_panel(fyr_bin, caller_fam, args_dict, role="judge", caller_model="", seats=3):
    pick_role = str(role or "judge").strip().lower() or "judge"
    if not _PICK_ROLE_RE.fullmatch(pick_role):
        return None, safe_err_reason(f"invalid pick role {role!r}")
    cmd = [fyr_bin, "models", "--pick", pick_role, "--panel", str(int(seats)), "--json", "--caller-family", caller_fam]
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    if eff_caller_model:
        cmd.extend(["--caller-model", eff_caller_model])
    fyr_home, home_err = normalize_fyr_home(args_dict.get("fyr_home"))
    if home_err:
        return None, home_err
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        proc = subprocess.run(
            cmd, capture_output=True, text=True, timeout=PICK_TIMEOUT_SEC, check=False,
            env=headless_env(repo_root=[args_dict.get("project_root"), args_dict.get("cwd")]),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return None, safe_err_reason(f"fyr models --pick {pick_role} --panel failed: {exc}")
    if proc.returncode != 0:
        tail = safe_cli_tail(proc.stderr, proc.stdout, proc.returncode)
        return None, safe_err_reason(f"fyr models --pick {pick_role} --panel: {tail}")
    try:
        picked = json.loads(proc.stdout)
    except ValueError as exc:
        return None, safe_err_reason(f"invalid panel pick JSON: {exc}")
    if not isinstance(picked, dict) or not isinstance(picked.get("seats"), list):
        return None, "panel pick JSON missing seats list"
    return picked, None


def resolve_fallback_diverse_routes(args_dict, excluded_models=(), conversation_id="", role="judge", caller_model=""):
    """Resolve healthy secondary diverse headless routes excluding exhausted models."""
    if not cross_family_enabled(args_dict, conversation_id):
        return []
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    caller_fam = resolve_caller_family(args_dict, caller_model)
    bin_roots = [args_dict.get("project_root"), args_dict.get("cwd")]
    agy_bin = resolve_bin("agy", bin_roots)
    fyr_bin = resolve_bin("fyr", bin_roots)
    if not agy_bin or not fyr_bin:
        return []
    excl_set = {str(m or "").strip().lower() for m in (excluded_models or ()) if str(m or "").strip()}
    seen = set(excl_set)
    routes = []

    def _try_add(pick_obj, source):
        if not isinstance(pick_obj, dict):
            return
        model_id = _valid_model_id(pick_obj.get("model") or "")
        if not model_id or model_id.lower() in seen:
            return
        ok, div_sat, picked_sub = _evaluate_picked_diversity(model_id, caller_fam, eff_caller_model, pick_obj)
        if not ok:
            return
        seen.add(model_id.lower())
        reason = str(pick_obj.get("reason") or "").strip() or f"fallback diverse pick {model_id}"
        routes.append(make_route(
            True, model_id, source, reason, agy_bin,
            diversity_satisfied=div_sat, subfamily=picked_sub,
        ))

    panel, _ = _pick_judge_panel(fyr_bin, caller_fam, args_dict, role=role, caller_model=eff_caller_model, seats=3)
    if panel:
        for seat in panel.get("seats") or ():
            if isinstance(seat, dict):
                _try_add(seat.get("pick"), "fyr-models-panel-fallback")

    excl_fams = sorted({model_family(m) for m in excl_set if model_family(m)})
    if excl_fams:
        picked, _ = _pick_judge_model(
            fyr_bin, caller_fam, args_dict, role=role, caller_model=eff_caller_model, exclude_families=excl_fams,
        )
        if picked:
            _try_add(picked, "fyr-models-exclude-fallback")
    return routes


def _evaluate_picked_diversity(model_id, caller_fam, caller_model, picked):
    m = _valid_model_id(model_id)
    if not m:
        return False, "", ""
    picked_fam = str(picked.get("family") or "").strip()
    picked_sub = str(picked.get("subfamily") or "").strip().lower() or model_subfamily(m)
    raw_div = str(picked.get("diversity_satisfied") or "").strip().lower()
    if raw_div == "cross_family" and is_cross_family_model(m, caller_fam, picked_fam):
        return True, "cross_family", picked_sub
    if raw_div == "cross_subfamily":
        if bool(picked_sub) and (not caller_model or is_cross_subfamily_model(m, caller_model, picked_sub)):
            return True, "cross_subfamily", picked_sub
        same = bool(caller_model and picked_sub and picked_sub == model_subfamily(caller_model))
        return False, ("same_subfamily" if same else ""), picked_sub
    if raw_div in ("same_subfamily", "none"):
        return False, raw_div, picked_sub
    if is_cross_family_model(m, caller_fam, picked_fam):
        return True, "cross_family", picked_sub
    if is_cross_subfamily_model(m, caller_model, picked_sub):
        return True, "cross_subfamily", picked_sub
    same = bool(caller_model and picked_sub and picked_sub == model_subfamily(caller_model))
    return False, ("same_subfamily" if same else ""), picked_sub


def check_model_policy(model_id, args_dict, fyr_bin=None):
    if not isinstance(model_id, str) or _has_control_chars(model_id):
        return False, "invalid", f"invalid model ID {safe_err_reason(model_id, max_len=80)!r}"
    m = model_id.strip()
    if not m or m.startswith("-"):
        return False, "invalid", f"invalid model ID {safe_err_reason(m, max_len=80)!r}"
    if is_tier_alias(m):
        return False, "tier_alias", f"bare tier alias {m!r} is forbidden; use a concrete model ID"
    if not MODEL_ID_RE.fullmatch(m):
        return False, "invalid", f"invalid model ID {safe_err_reason(m, max_len=80)!r}"
    args_d = args_dict if isinstance(args_dict, dict) else {}
    fyr_home, home_err = normalize_fyr_home(args_d.get("fyr_home"))
    if home_err:
        return False, "error", home_err
    bin_roots = [args_d.get("project_root"), args_d.get("cwd")]
    if not fyr_bin:
        fyr_bin, fyr_err = resolve_bin_with_reason("fyr", bin_roots)
        if not fyr_bin:
            return False, "error", fyr_err
    cmd = [fyr_bin, "models", "policy", "check", m, "--json"]
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        proc = subprocess.run(
            cmd, capture_output=True, text=True, timeout=PICK_TIMEOUT_SEC, check=False,
            env=headless_env(repo_root=bin_roots),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, "error", safe_err_reason(f"fyr models policy check {m} failed: {exc}")
    dec = None
    if proc.stdout.strip():
        try:
            dec = json.loads(proc.stdout)
        except ValueError:
            dec = None
    if isinstance(dec, dict):
        if proc.returncode == 0 and dec.get("allowed") is True:
            return True, "", ""
        if dec.get("allowed") is False:
            rule = str(dec.get("rule") or "policy_blocked").strip() or "policy_blocked"
            reason = str(dec.get("reason") or f"model {m!r} blocked by policy ({rule})").strip()
            return False, rule, safe_err_reason(reason)
    tail = safe_cli_tail(proc.stderr, proc.stdout, proc.returncode)
    return False, "error", safe_err_reason(f"fyr models policy check {m}: {tail}")


def resolve_cross_family_route(args_dict, conversation_id="", role="judge", caller_model=""):
    raw_cf = args_dict.get("cross_family")
    if not cross_family_enabled(args_dict, conversation_id):
        omitted = raw_cf is None or (isinstance(raw_cf, str) and not raw_cf.strip())
        return make_route(False, source="disabled", reason="default disabled (no CONVERSATION_ID)" if omitted else "cross_family=false")
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    caller_fam = resolve_caller_family(args_dict, caller_model)
    bin_roots = [args_dict.get("project_root"), args_dict.get("cwd")]
    agy_bin, agy_err = resolve_bin_with_reason("agy", bin_roots)
    explicit = str(args_dict.get("judge_model") or args_dict.get("model_override") or "").strip()
    if explicit:
        ok_pol, _, pol_reason = check_model_policy(explicit, args_dict)
        if not ok_pol:
            return make_route(False, None, "policy-blocked", pol_reason)
        explicit_sub = model_subfamily(explicit)
        if is_cross_family_model(explicit, caller_fam):
            div = "cross_family"
        elif is_cross_subfamily_model(explicit, eff_caller_model, explicit_sub):
            div = "cross_subfamily"
        else:
            same = bool(eff_caller_model and explicit_sub and explicit_sub == model_subfamily(eff_caller_model))
            return make_route(
                False, explicit, "fallback", f"explicit model {explicit!r} matches caller family/subfamily; using native inherit",
                diversity_satisfied="same_subfamily" if same else "", subfamily=explicit_sub,
            )
        if agy_bin:
            return make_route(True, explicit, "explicit", f"explicit model {explicit}", agy_bin, diversity_satisfied=div, subfamily=explicit_sub)
        return make_route(False, explicit, "fallback", agy_err, diversity_satisfied=div, subfamily=explicit_sub)
    fyr_bin, fyr_err = resolve_bin_with_reason("fyr", bin_roots)
    if not fyr_bin:
        return make_route(False, reason=fyr_err)
    picked, err = _pick_judge_model(fyr_bin, caller_fam, args_dict, role=role, caller_model=eff_caller_model)
    if err:
        return make_route(False, reason=err)
    model_id = str(picked.get("model") or "").strip()
    reason = str(picked.get("reason") or "").strip()
    fb_reason = str(picked.get("fallback_reason") or "").strip()
    ok, div_sat, picked_sub = _evaluate_picked_diversity(model_id, caller_fam, eff_caller_model, picked)
    if not ok:
        return make_route(
            False, model_id or None, f"fallback-{caller_fam}",
            fb_reason or reason or f"non-diverse pick {model_id!r}",
            diversity_satisfied=div_sat, subfamily=picked_sub,
        )
    if not agy_bin:
        return make_route(False, model_id, "fallback", agy_err, diversity_satisfied=div_sat, subfamily=picked_sub)
    return make_route(True, model_id, "fyr-models-pick", reason or f"picked {model_id}", agy_bin, diversity_satisfied=div_sat, subfamily=picked_sub)


def strip_json_fences(text):
    s = str(text or "").strip()
    if s.startswith("```"):
        s = re.sub(r"^```[A-Za-z0-9_-]*\s*", "", s)
        s = re.sub(r"\s*```\s*$", "", s)
    return s.strip()


def unwrap_agy_json(raw_stdout):
    trimmed = str(raw_stdout or "").strip()
    if not trimmed:
        return None, "empty headless output"
    try:
        parsed = json.loads(trimmed)
    except ValueError:
        try:
            parsed = json.loads(strip_json_fences(trimmed))
        except ValueError as exc:
            return None, f"invalid JSON output: {exc}"
    if not isinstance(parsed, dict):
        return None, "headless JSON root is not an object"
    if not any(k in parsed for k in ("conversation_id", "response", "error", "structured_output", "denied_actions")):
        return parsed, None
    if str(parsed.get("error") or "").strip():
        return None, f"agy error: {str(parsed.get('error')).strip()}"
    status = str(parsed.get("status") or "").strip()
    if status and status.upper() != "SUCCESS":
        return None, f"agy status {status}"
    denied = parsed.get("denied_actions")
    if isinstance(denied, list) and denied:
        return None, f"headless agy had {len(denied)} denied tool action(s)"
    if isinstance(parsed.get("structured_output"), dict):
        return parsed["structured_output"], None
    resp = strip_json_fences(parsed.get("response") or "")
    if resp:
        try:
            inner = json.loads(resp)
        except ValueError as exc:
            return None, f"invalid JSON in response: {exc}"
        if isinstance(inner, dict):
            return inner, None
    return None, "missing structured_output in agy envelope"


def safe_artifact_rel(candidate, default_rel):
    if not isinstance(candidate, str) or any(ch in candidate for ch in ("\x00", "\r", "\n")):
        return default_rel
    cand = candidate.strip().replace("\\", "/")
    if not cand:
        return default_rel
    norm = os.path.normpath(cand)
    base = os.path.basename(norm)
    if os.path.dirname(norm) == ".agents/scratch/agents" and _SAFE_ARTIFACT_NAME_RE.match(base) and ".." not in base:
        return norm
    return default_rel


def _write_temp_artifact(agents_fd, base_name, body):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    tmp_name = f".{base_name}.{os.getpid()}.{os.urandom(6).hex()}.tmp"
    fd = os.open(tmp_name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | nofollow, 0o600, dir_fd=agents_fd)
    try:
        if hasattr(os, "fchmod"):
            os.fchmod(fd, 0o600)
        fh = os.fdopen(fd, "w", encoding="utf-8")
    except Exception:
        os.close(fd)
        try:
            os.unlink(tmp_name, dir_fd=agents_fd)
        except OSError:
            pass
        raise
    try:
        with fh:
            fh.write(body)
    except Exception:
        try:
            os.unlink(tmp_name, dir_fd=agents_fd)
        except OSError:
            pass
        raise
    return tmp_name


_MAX_ARTIFACT_SCRUB_BYTES = 8 * 1024 * 1024


def _read_fd_bounded(fd, max_bytes):
    chunks = []
    total = 0
    while total < max_bytes:
        chunk = os.read(fd, min(65536, max_bytes - total))
        if not chunk:
            break
        chunks.append(chunk)
        total += len(chunk)
    return b"".join(chunks)


def _scrub_existing_artifact_fd(agents_fd, base_name, extra_patterns=()):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    ro_flags = os.O_RDONLY | nofollow | getattr(os, "O_NONBLOCK", 0)
    try:
        ex_fd = os.open(base_name, ro_flags, dir_fd=agents_fd)
    except OSError:
        return False
    existing_raw = None
    dev_ino = None
    try:
        st = os.fstat(ex_fd)
        if not stat.S_ISREG(st.st_mode):
            return False
        if st.st_size <= 0:
            return False
        if st.st_size > _MAX_ARTIFACT_SCRUB_BYTES:
            return True
        existing_raw = _read_fd_bounded(ex_fd, _MAX_ARTIFACT_SCRUB_BYTES + 1)
        if len(existing_raw) > _MAX_ARTIFACT_SCRUB_BYTES:
            return True
        dev_ino = (st.st_dev, st.st_ino)
    finally:
        os.close(ex_fd)
    raw_text = existing_raw.decode("utf-8", errors="replace")
    scrubbed = redact_text(raw_text, extra_patterns)
    if scrubbed != raw_text:
        scrub_tmp = _write_temp_artifact(agents_fd, base_name, scrubbed)
        try:
            st2 = os.lstat(base_name, dir_fd=agents_fd)
            if not stat.S_ISREG(st2.st_mode) or (st2.st_dev, st2.st_ino) != dev_ino:
                os.unlink(scrub_tmp, dir_fd=agents_fd)
                return True
            os.replace(scrub_tmp, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
        except OSError:
            try:
                os.unlink(scrub_tmp, dir_fd=agents_fd)
            except OSError:
                pass
    return True


def _place_artifact_atomic(agents_fd, tmp_name, base_name, extra_patterns=()):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    moved = False
    try:
        try:
            os.link(tmp_name, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
            return
        except FileExistsError:
            pass
        except OSError as exc:
            if exc.errno not in (errno.EPERM, errno.EOPNOTSUPP, errno.EXDEV):
                raise
            try:
                os.lstat(base_name, dir_fd=agents_fd)
            except FileNotFoundError:
                os.replace(tmp_name, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
                moved = True
                return
        ro_flags = os.O_RDONLY | nofollow | getattr(os, "O_NONBLOCK", 0)
        try:
            ex_fd = os.open(base_name, ro_flags, dir_fd=agents_fd)
        except OSError:
            return
        try:
            st = os.fstat(ex_fd)
            if not stat.S_ISREG(st.st_mode):
                return
            has_content = st.st_size > 0
        finally:
            os.close(ex_fd)
        if has_content:
            _scrub_existing_artifact_fd(agents_fd, base_name, extra_patterns=extra_patterns)
            return
        os.replace(tmp_name, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
        moved = True
    finally:
        if not moved:
            try:
                os.unlink(tmp_name, dir_fd=agents_fd)
            except OSError:
                pass


def scrub_artifact_file(artifact_rel, extra_patterns=()):
    if not isinstance(artifact_rel, str) or not artifact_rel or any(ch in artifact_rel for ch in ("\x00", "\r", "\n")):
        return
    base = os.path.realpath(os.getcwd())
    agents_dir = os.path.join(base, ".agents", "scratch", "agents")
    full_path = os.path.normpath(os.path.join(base, artifact_rel))
    base_name = os.path.basename(full_path)
    if os.path.dirname(full_path) != agents_dir or not _SAFE_ARTIFACT_NAME_RE.match(base_name) or ".." in base_name:
        return
    old_umask = os.umask(0o077)
    agents_fd = None
    try:
        agents_fd = _open_agents_dir_fd(base, create=False)
        if agents_fd is None:
            return
        _scrub_existing_artifact_fd(agents_fd, base_name, extra_patterns=extra_patterns)
    except OSError:
        return
    finally:
        if agents_fd is not None:
            try:
                os.close(agents_fd)
            except OSError:
                pass
        os.umask(old_umask)


def ensure_artifact_file(artifact_rel, body, extra_patterns=()):
    if not isinstance(artifact_rel, str) or not artifact_rel or any(ch in artifact_rel for ch in ("\x00", "\r", "\n")):
        return
    base = os.path.realpath(os.getcwd())
    agents_dir = os.path.join(base, ".agents", "scratch", "agents")
    full_path = os.path.normpath(os.path.join(base, artifact_rel))
    base_name = os.path.basename(full_path)
    if os.path.dirname(full_path) != agents_dir or not _SAFE_ARTIFACT_NAME_RE.match(base_name) or ".." in base_name:
        return
    redacted_body = redact_text(body, extra_patterns)
    old_umask = os.umask(0o077)
    agents_fd = None
    try:
        agents_fd = _open_agents_dir_fd(base)
        if agents_fd is None:
            return
        try:
            st = os.lstat(base_name, dir_fd=agents_fd)
        except FileNotFoundError:
            st = None
        if st is not None and stat.S_ISLNK(st.st_mode):
            return
        tmp_name = _write_temp_artifact(agents_fd, base_name, redacted_body)
        _place_artifact_atomic(agents_fd, tmp_name, base_name, extra_patterns=extra_patterns)
        _ensure_agents_gc_marker_fd(agents_fd)
    except OSError:
        return
    finally:
        if agents_fd is not None:
            try:
                os.close(agents_fd)
            except OSError:
                pass
        os.umask(old_umask)


def _step_no_symlink_dir_fd(parent_fd, name, mode, create=True):
    dir_flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        st = os.lstat(name, dir_fd=parent_fd)
    except FileNotFoundError:
        if not create:
            return None
        try:
            os.mkdir(name, mode, dir_fd=parent_fd)
        except FileExistsError:
            pass
        st = os.lstat(name, dir_fd=parent_fd)
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISDIR(st.st_mode):
        return None
    fd = os.open(name, dir_flags, dir_fd=parent_fd)
    try:
        fst = os.fstat(fd)
        if not stat.S_ISDIR(fst.st_mode) or (fst.st_dev, fst.st_ino) != (st.st_dev, st.st_ino):
            os.close(fd)
            return None
        return fd
    except OSError:
        os.close(fd)
        return None


def _open_agents_dir_fd(root, create=True):
    if not isinstance(root, str) or not root.strip() or _has_control_chars(root):
        return None
    base = os.path.abspath(root.strip())
    dir_flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        st = os.lstat(base)
        if stat.S_ISLNK(st.st_mode) or not stat.S_ISDIR(st.st_mode):
            return None
        cur_fd = os.open(base, dir_flags)
    except OSError:
        return None
    ok = False
    try:
        fst = os.fstat(cur_fd)
        if stat.S_ISDIR(fst.st_mode) and (fst.st_dev, fst.st_ino) == (st.st_dev, st.st_ino):
            ok = True
    except OSError:
        return None
    finally:
        if not ok:
            try:
                os.close(cur_fd)
            except OSError:
                pass
    if not ok:
        return None
    for seg, mode in ((".agents", 0o755), ("scratch", 0o755), ("agents", 0o700)):
        try:
            nxt = _step_no_symlink_dir_fd(cur_fd, seg, mode, create=create)
        except OSError:
            nxt = None
        finally:
            try:
                os.close(cur_fd)
            except OSError:
                pass
        if nxt is None:
            return None
        cur_fd = nxt
    return cur_fd


def _valid_agents_gc_marker_doc(doc):
    if not isinstance(doc, dict) or not set(doc).issubset(_GC_MARKER_KEYS):
        return False
    ver = doc.get("version")
    if not (isinstance(ver, int) and not isinstance(ver, bool)) or ver != 1 or doc.get("mode") != "children":
        return False
    for key in ("producer", "created_at", "ttl"):
        val = doc.get(key)
        if not isinstance(val, str) or not val.strip() or _has_control_chars(val):
            return False
    if not _GC_TTL_RE.match(doc["ttl"]):
        return False
    ts = doc["created_at"]
    if "T" not in ts and "t" not in ts:
        return False
    try:
        dt = datetime.fromisoformat(ts[:-1] + "+00:00" if ts.endswith(("Z", "z")) else ts)
    except ValueError:
        return False
    if dt.tzinfo is None:
        return False
    pid = doc.get("owner_pid", 0)
    if not (isinstance(pid, int) and not isinstance(pid, bool)) or pid < 0:
        return False
    if "strip_paths" in doc:
        strip = doc["strip_paths"]
        if not isinstance(strip, list) or not all(isinstance(s, str) for s in strip):
            return False
    return True


def _agents_gc_marker_status(agents_fd):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    ro_flags = os.O_RDONLY | nofollow | getattr(os, "O_NONBLOCK", 0)
    try:
        st = os.lstat(_GC_MARKER_FILE, dir_fd=agents_fd)
    except FileNotFoundError:
        return "missing"
    except OSError:
        return "invalid"
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISREG(st.st_mode) or st.st_size > _GC_MARKER_MAX_BYTES:
        return "invalid"
    try:
        fd = os.open(_GC_MARKER_FILE, ro_flags, dir_fd=agents_fd)
    except OSError:
        return "invalid"
    chunks, total = [], 0
    try:
        fst = os.fstat(fd)
        if not stat.S_ISREG(fst.st_mode) or fst.st_size > _GC_MARKER_MAX_BYTES:
            return "invalid"
        while total <= _GC_MARKER_MAX_BYTES:
            buf = os.read(fd, _GC_MARKER_MAX_BYTES + 1 - total)
            if not buf:
                break
            chunks.append(buf)
            total += len(buf)
    except OSError:
        return "invalid"
    finally:
        os.close(fd)
    if total > _GC_MARKER_MAX_BYTES:
        return "invalid"
    try:
        doc = json.loads(b"".join(chunks).decode("utf-8"))
    except (UnicodeDecodeError, ValueError):
        return "invalid"
    return "valid" if _valid_agents_gc_marker_doc(doc) else "invalid"


def _place_marker_no_clobber(agents_fd, tmp_name):
    moved = False
    try:
        try:
            os.link(tmp_name, _GC_MARKER_FILE, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
            return True
        except FileExistsError:
            return _agents_gc_marker_status(agents_fd) == "valid"
        except OSError as exc:
            if exc.errno not in (errno.EPERM, errno.EOPNOTSUPP, errno.EXDEV):
                return False
            try:
                os.lstat(_GC_MARKER_FILE, dir_fd=agents_fd)
                return _agents_gc_marker_status(agents_fd) == "valid"
            except FileNotFoundError:
                os.replace(tmp_name, _GC_MARKER_FILE, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
                moved = True
                return True
    except OSError:
        return False
    finally:
        if not moved:
            try:
                os.unlink(tmp_name, dir_fd=agents_fd)
            except OSError:
                pass


def _write_agents_gc_marker_atomic(agents_fd, payload):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    tmp_name = f".fyr-gc.{os.getpid()}.{os.urandom(6).hex()}.tmp"
    try:
        tfd = os.open(tmp_name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | nofollow, 0o600, dir_fd=agents_fd)
    except OSError:
        return False
    wrote = False
    try:
        try:
            if hasattr(os, "fchmod"):
                os.fchmod(tfd, 0o600)
            data = payload.encode("utf-8")
            written = 0
            while written < len(data):
                n = os.write(tfd, data[written:])
                if n <= 0:
                    raise OSError("short write")
                written += n
            if hasattr(os, "fsync"):
                os.fsync(tfd)
            wrote = True
        finally:
            os.close(tfd)
        return _place_marker_no_clobber(agents_fd, tmp_name)
    except OSError:
        return False
    finally:
        if not wrote:
            try:
                os.unlink(tmp_name, dir_fd=agents_fd)
            except OSError:
                pass


def _ensure_agents_gc_marker_fd(agents_fd):
    status = _agents_gc_marker_status(agents_fd)
    if status == "valid":
        return True
    if status != "missing":
        return False
    payload = json.dumps(
        {
            "version": 1,
            "mode": "children",
            "producer": "agents",
            "created_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
            "ttl": "7d",
            "owner_pid": 0,
        },
        indent=2,
    ) + "\n"
    return _write_agents_gc_marker_atomic(agents_fd, payload)


def ensure_agents_gc_marker(root="."):
    agents_fd = _open_agents_dir_fd(root)
    if agents_fd is None:
        return False
    try:
        return _ensure_agents_gc_marker_fd(agents_fd)
    finally:
        os.close(agents_fd)


class _StreamOverflowError(Exception):
    def __init__(self, stream_name, limit_bytes):
        self.stream_name = stream_name
        self.limit_bytes = limit_bytes
        super().__init__(f"{stream_name} exceeded {limit_bytes} byte cap")


def _signal_process_group(proc, sig):
    pid = getattr(proc, "pid", None)
    if os.name == "posix" and pid and sig is not None and hasattr(os, "killpg"):
        try:
            os.killpg(pid, sig)
            return
        except ProcessLookupError:
            if proc.returncode is not None:
                return
        except PermissionError:
            pass
    try:
        if sig == getattr(signal, "SIGTERM", None) and hasattr(proc, "terminate"):
            proc.terminate()
        else:
            proc.kill()
    except OSError:
        pass


def _pgroup_alive(pid):
    if os.name != "posix" or not pid or not hasattr(os, "killpg"):
        return False
    try:
        os.killpg(pid, 0)
        return True
    except ProcessLookupError:
        return False
    except PermissionError:
        return True


async def _terminate_process_group(proc, grace_sec=_TERM_GRACE_SEC, wait_sec=_POST_KILL_WAIT_SEC):
    if proc is None:
        return
    pid = getattr(proc, "pid", None)
    if proc.stdin is not None:
        try:
            proc.stdin.close()
        except OSError:
            pass
    sigterm = getattr(signal, "SIGTERM", None)
    deadline = time.monotonic() + max(0.0, float(grace_sec))
    if sigterm is not None and (proc.returncode is None or _pgroup_alive(pid)):
        _signal_process_group(proc, sigterm)
        if proc.returncode is None:
            try:
                await asyncio.wait_for(proc.wait(), timeout=max(0.0, deadline - time.monotonic()))
            except asyncio.TimeoutError:
                pass
        while _pgroup_alive(pid) and time.monotonic() < deadline:
            await asyncio.sleep(min(0.05, max(0.0, deadline - time.monotonic())))
    if proc.returncode is None or _pgroup_alive(pid):
        _signal_process_group(proc, getattr(signal, "SIGKILL", None))
    if proc.returncode is None:
        try:
            await asyncio.wait_for(proc.wait(), timeout=wait_sec)
        except asyncio.TimeoutError:
            pass


async def _read_stream_capped(stream, limit_bytes, stream_name):
    if stream is None:
        return b""
    chunks, total = [], 0
    while True:
        chunk = await stream.read(65536)
        if not chunk:
            break
        total += len(chunk)
        if total > limit_bytes:
            raise _StreamOverflowError(stream_name, limit_bytes)
        chunks.append(chunk)
    return b"".join(chunks)


async def _write_stdin_bytes(proc, data):
    if proc.stdin is None:
        return
    try:
        if data:
            proc.stdin.write(data)
            await proc.stdin.drain()
    except OSError:
        pass
    finally:
        try:
            proc.stdin.close()
            if hasattr(proc.stdin, "wait_closed"):
                await proc.stdin.wait_closed()
        except OSError:
            pass


async def _cancel_and_cleanup(tasks, proc):
    for task in tasks:
        if not task.done():
            task.cancel()
    await _terminate_process_group(proc)
    await asyncio.gather(*tasks, return_exceptions=True)


async def run_subprocess_bounded(
    cmd,
    *,
    timeout_sec,
    env=None,
    cwd=None,
    stdin_bytes=None,
    capture_output=True,
    max_stdout_bytes=None,
    max_stderr_bytes=None,
):
    out_cap = MAX_HEADLESS_OUTPUT_BYTES if max_stdout_bytes is None else int(max_stdout_bytes)
    err_cap = MAX_HEADLESS_STDERR_BYTES if max_stderr_bytes is None else int(max_stderr_bytes)
    kwargs = {
        "stdin": asyncio.subprocess.PIPE if stdin_bytes is not None else None,
        "stdout": asyncio.subprocess.PIPE if capture_output else asyncio.subprocess.DEVNULL,
        "stderr": asyncio.subprocess.PIPE if capture_output else asyncio.subprocess.DEVNULL,
        "env": env,
        "cwd": cwd,
    }
    if os.name == "posix":
        kwargs["start_new_session"] = True
    try:
        proc = await asyncio.create_subprocess_exec(*cmd, **kwargs)
    except OSError as exc:
        return b"", b"", None, "spawn", str(exc)
    tasks = []
    if stdin_bytes is not None:
        tasks.append(asyncio.create_task(_write_stdin_bytes(proc, stdin_bytes)))
    stdout_task = asyncio.create_task(_read_stream_capped(proc.stdout, out_cap, "stdout")) if capture_output else None
    stderr_task = asyncio.create_task(_read_stream_capped(proc.stderr, err_cap, "stderr")) if capture_output else None
    if stdout_task is not None:
        tasks.append(stdout_task)
    if stderr_task is not None:
        tasks.append(stderr_task)
    tasks.append(asyncio.create_task(proc.wait()))
    try:
        await asyncio.wait_for(asyncio.gather(*tasks), timeout=timeout_sec)
    except asyncio.TimeoutError:
        await _cancel_and_cleanup(tasks, proc)
        return b"", b"", None, "timeout", f"timed out after {timeout_sec}s"
    except _StreamOverflowError as exc:
        await _cancel_and_cleanup(tasks, proc)
        return b"", b"", None, f"overflow_{exc.stream_name}", str(exc)
    except BaseException:
        await _cancel_and_cleanup(tasks, proc)
        raise
    stdout_b = stdout_task.result() if stdout_task is not None else b""
    stderr_b = stderr_task.result() if stderr_task is not None else b""
    return stdout_b, stderr_b, proc.returncode, None, None


async def _exec_agy_headless(prompt_text, schema, route, timeout_sec, cwd=None):
    if len(prompt_text.encode("utf-8")) >= MAX_HEADLESS_PROMPT_BYTES:
        return None, "headless prompt exceeds 120 KiB safety cap"
    agy_bin = route.get("agy_bin")
    if not isinstance(agy_bin, str) or not os.path.isabs(agy_bin) or _has_control_chars(agy_bin):
        return None, "invalid agy binary path"
    cmd = [
        agy_bin, "-p", prompt_text, "--model", route["model"],
        "--disable-slash-commands", "--output-format", "json",
        "--json-schema", json.dumps(schema), "--print-timeout", f"{timeout_sec}s",
    ]
    run_cwd = None
    if cwd is not None:
        if not isinstance(cwd, str) or _has_control_chars(cwd):
            return None, "invalid headless cwd"
        cand = cwd.strip()
        if cand and os.path.isdir(cand):
            run_cwd = cand
    stdout_b, stderr_b, rc, err_kind, err_detail = await run_subprocess_bounded(
        cmd,
        timeout_sec=timeout_sec + _HEADLESS_TIMEOUT_GRACE_SEC,
        env=headless_env(repo_root=run_cwd),
        cwd=run_cwd,
        capture_output=True,
    )
    if err_kind == "spawn":
        return None, safe_err_reason(f"spawn agy failed: {err_detail}")
    if err_kind == "timeout":
        return None, f"headless agy timed out after {timeout_sec}s"
    if err_kind == "overflow_stdout":
        return None, "headless output exceeded 4 MiB cap"
    if err_kind == "overflow_stderr":
        return None, "headless stderr exceeded 1 MiB cap"
    stdout_s = stdout_b.decode("utf-8", errors="replace")
    stderr_s = stderr_b.decode("utf-8", errors="replace").strip()
    if rc != 0:
        tail = safe_cli_tail(stderr_s, stdout_s, rc)
        return None, safe_err_reason(f"headless agy failed ({tail})")
    return stdout_s, None


def clamp_concurrency(raw, default=DEFAULT_MAX_CONCURRENCY, lo=1, hi=8):
    try:
        val = int(raw)
    except (TypeError, ValueError):
        return default
    return max(lo, min(hi, val))


class HeadlessFailoverRunner:
    """Bounded-concurrency headless runner with shared ModelCircuitBreaker and diverse failover."""

    def __init__(
        self,
        args_dict,
        *,
        conversation_id="",
        role="judge",
        caller_model="",
        max_concurrency=None,
        default_concurrency=DEFAULT_MAX_CONCURRENCY,
        log_fn=None,
        log_prefix="workflow",
        breaker=None,
        cwd=None,
    ):
        self.args_dict = args_dict if isinstance(args_dict, dict) else {}
        self.conversation_id = conversation_id
        self.role = role
        self.caller_model = caller_model
        raw_conc = self.args_dict.get("max_concurrency") if max_concurrency is None else max_concurrency
        self.max_concurrency = clamp_concurrency(raw_conc, default=default_concurrency)
        self.semaphore = asyncio.Semaphore(self.max_concurrency)
        self.breaker = breaker if breaker is not None else ModelCircuitBreaker()
        self.log_fn = log_fn
        self.log_prefix = log_prefix
        self.cwd = cwd
        self._fallback_lock = asyncio.Lock()
        self._fallback_cache = {"queried_for": None, "routes": []}
        self._logged_events = set()

    def _emit(self, message):
        if callable(self.log_fn):
            self.log_fn(message)

    def _log_once(self, key, message):
        if key not in self._logged_events:
            self._logged_events.add(key)
            self._emit(message)

    async def _get_backup_diverse_routes(self):
        tripped = tuple(self.breaker.tripped_models())
        if not tripped:
            return []
        async with self._fallback_lock:
            if self._fallback_cache["queried_for"] != tripped:
                self._fallback_cache["routes"] = await asyncio.to_thread(
                    resolve_fallback_diverse_routes,
                    self.args_dict,
                    excluded_models=tripped,
                    conversation_id=self.conversation_id,
                    role=self.role,
                    caller_model=self.caller_model,
                )
                self._fallback_cache["queried_for"] = tripped
            return [r for r in self._fallback_cache["routes"] if not self.breaker.is_tripped(r.get("model"))]

    async def _try_route(self, prompt_text, schema, candidate_route, timeout_sec, validate_fn, render_artifact_fn, on_headless_result):
        model_id = str(candidate_route.get("model") or "").strip()
        if self.breaker.is_tripped(model_id):
            return None, None, True
        art_cb = None
        if render_artifact_fn is not None and on_headless_result is None:
            src = candidate_route.get("source", "")
            art_cb = lambda result: render_artifact_fn(result, model_id, src)
        try:
            res, err = await run_headless_cross_family(
                prompt_text, schema, candidate_route, timeout_sec,
                validate_fn, art_cb, cwd=self.cwd, breaker=self.breaker,
            )
        except Exception as exc:
            res, err = None, safe_err_reason(exc)
        if res is not None:
            if callable(on_headless_result):
                on_headless_result(res, candidate_route)
            return res, None, False
        tripped_now = self.breaker.is_tripped(model_id)
        if tripped_now:
            self._log_once(
                ("trip", model_id.lower()),
                f"[{self.log_prefix}] model {model_id} hit quota/429 (circuit open; skipping for remaining stages): {safe_err_reason(err)}",
            )
        return None, err, tripped_now

    async def _try_secondary_backups(self, active_route, prompt_text, schema, timeout_sec, validate_fn, render_artifact_fn, on_headless_result, item_label):
        logged_backup_fail = False
        while True:
            backups = await self._get_backup_diverse_routes()
            if not backups:
                break
            backup = backups[0]
            b_model = str(backup.get("model") or "").strip()
            div = str(backup.get("diversity_satisfied") or "").strip()
            tag = f", {div}" if div else ""
            self._log_once(
                ("switch", str(active_route.get("model") or "").lower(), b_model.lower()),
                f"[{self.log_prefix}] switching to secondary diverse candidate: model={b_model} ({backup.get('source')}{tag})",
            )
            res, b_err, b_tripped = await self._try_route(
                prompt_text, schema, backup, timeout_sec, validate_fn, render_artifact_fn, on_headless_result,
            )
            if res is not None:
                return res
            if not b_tripped:
                self._emit(f"[{item_label}] secondary diverse {b_model} failed ({safe_err_reason(b_err)}); falling back to native inherit")
                logged_backup_fail = True
                break
        if not logged_backup_fail and self.breaker.is_tripped(active_route.get("model")):
            self._log_once(
                ("native", tuple(self.breaker.tripped_models())),
                f"[{self.log_prefix}] no healthy diverse headless candidate remaining (tripped: {', '.join(self.breaker.tripped_models())}); falling back to native inherit",
            )
        return None

    async def run(
        self,
        *,
        active_route,
        prompt_text,
        schema,
        timeout_sec,
        validate_fn,
        native_fn,
        render_artifact_fn=None,
        on_headless_result=None,
        item_label="stage",
        allow_secondary=True,
        route_label_map=None,
    ):
        async with self.semaphore:
            if active_route and active_route.get("enabled"):
                res, err, tripped = await self._try_route(
                    prompt_text, schema, active_route, timeout_sec, validate_fn, render_artifact_fn, on_headless_result,
                )
                if res is not None:
                    return res
                if tripped and allow_secondary and active_route.get("source") != "explicit":
                    res = await self._try_secondary_backups(
                        active_route, prompt_text, schema, timeout_sec, validate_fn, render_artifact_fn, on_headless_result, item_label,
                    )
                    if res is not None:
                        return res
                elif tripped:
                    self._log_once(
                        ("native-stage", item_label, str(active_route.get("model") or "").lower()),
                        f"[{item_label}] model {active_route['model']} circuit open; falling back to native inherit",
                    )
                else:
                    label_map = route_label_map or {}
                    label = label_map.get(active_route.get("source", ""), "cross-family")
                    self._emit(f"[{item_label}] {label} {active_route['model']} failed ({safe_err_reason(err)}); falling back to native inherit")
            return await native_fn()


async def run_headless_cross_family(prompt_text, schema, route, timeout_sec, validate_fn, render_artifact_fn=None, cwd=None, breaker=None):
    model_id = str((route or {}).get("model") or "").strip()
    if breaker is not None and breaker.is_tripped(model_id):
        return None, safe_err_reason(f"circuit open for {model_id}: {breaker.reason(model_id)}")
    stdout_s, err = await _exec_agy_headless(prompt_text, schema, route, timeout_sec, cwd=cwd)
    if err:
        if breaker is not None and is_quota_exhausted_error(err):
            breaker.trip(model_id, err)
        return None, err
    unwrapped, err = unwrap_agy_json(stdout_s)
    if err:
        if breaker is not None and is_quota_exhausted_error(err):
            breaker.trip(model_id, err)
        return None, err
    validated, err = validate_fn(unwrapped)
    if err:
        return None, err
    if render_artifact_fn is not None:
        ensure_artifact_file(validated["artifact_path"], render_artifact_fn(validated))
    return validated, None


async def record_orchestration_run(args_dict, payload, conversation_id=""):
    if not exec_cli_enabled(args_dict, conversation_id) or as_bool(args_dict.get("dry_run"), False):
        return
    bin_roots = [args_dict.get("project_root"), args_dict.get("cwd"), payload.get("project_root") if isinstance(payload, dict) else None]
    fyr_bin = resolve_bin("fyr", bin_roots)
    if not fyr_bin:
        return
    cmd = [fyr_bin, "metrics", "record-run", "--json-in"]
    fyr_home, home_err = normalize_fyr_home(args_dict.get("fyr_home"))
    if home_err:
        return
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        await run_subprocess_bounded(
            cmd,
            timeout_sec=PICK_TIMEOUT_SEC,
            env=headless_env(repo_root=bin_roots),
            stdin_bytes=json.dumps(payload).encode("utf-8"),
            capture_output=False,
        )
    except Exception:
        pass


def make_run_row(run_id, kind, status, units, failed, run_start, args_dict, route, verdict):
    row = {
        "id": run_id,
        "ts": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "kind": kind,
        "project_root": os.getcwd(),
        "status": status,
        "units": units,
        "defect_rounds": 0,
        "failed": failed,
        "duration_ms": max(0, int((time.monotonic() - run_start) * 1000)),
        "worker_model": str(args_dict.get("caller_model") or "").strip(),
        "judge_model": str(route.get("model") or "").strip() if route.get("enabled") else "",
        "verdict": verdict,
    }
    row["passed"] = units - failed
    return row


def routing_summary(route):
    summary = {k: route.get(k) for k in ("enabled", "model", "source", "reason")}
    summary["enabled"] = bool(summary["enabled"])
    for key in ("diversity_satisfied", "subfamily"):
        val = str(route.get(key) or "").strip()
        if val:
            summary[key] = val
    return summary


def routing_log_line(route):
    if route["enabled"]:
        div = str(route.get("diversity_satisfied") or "").strip()
        tag = f", {div}" if div else ""
        return f"Cross-family routing enabled: model={route['model']} ({route['source']}{tag})"
    return f"Cross-family routing fallback to native inherit: {route['reason']}"
