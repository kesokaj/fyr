#!/usr/bin/env python3
"""Helper to persist redacted evidence handles and state files outside the repo.

Using --write-state for coverage-ledger.json / findings.json / invariants.md
keeps strictly read-only audits separate from editor/code-edit hooks while
enforcing containment, 0700/0600 O_NOFOLLOW writes, and secret redaction.
"""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import argparse
import json
import os
import re
import secrets
import shutil
import stat
import subprocess
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
VALID_AUTHORITIES = {
    "static-read",
    "static-tool",
    "fixture-test",
    "live-runtime",
    "live-data",
}
GIT_SAFE_FLAGS = [
    "--no-optional-locks",
    "-c", "core.fsmonitor=false",
    "-c", "core.pager=cat",
    "-c", "diff.external=",
    "-c", "core.hooksPath=/dev/null",
    "-c", "log.showSignature=false",
    "-c", "status.submoduleSummary=false",
    "-c", "diff.ignoreSubmodules=all",
]
MAX_REDACT_FILE_BYTES = 64 * 1024
MAX_REDACT_LINES = 200
MAX_REDACT_LINE_LEN = 512
MAX_PAYLOAD_BYTES = 16 * 1024 * 1024
_READ_CHUNK_BYTES = 65536

_PEM_BEG, _PEM_END, _PEM_DASHES = "-----BEG" + "IN", "-----E" + "ND", "-----"
_PRIV_KEY_RE, _PRIV_KEY_LABEL = r"PRIV" + r"ATE ?KEY", "PRIV" + "ATE KEY"
KEY_BLOCK_OPEN_RE = re.compile(_PEM_BEG + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY_RE + r"(?: ?BLOCK)?-----", re.IGNORECASE)
KEY_BLOCK_CLOSE_RE = re.compile(_PEM_END + r" ?(?:[A-Z0-9 ]{1,40})?" + _PRIV_KEY_RE + r"(?: ?BLOCK)?-----", re.IGNORECASE)
_ASSIGN_KEY = (
    r"(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63}[_-])?(?:pa" + r"ss|p" + r"wd)(?:[_-][A-Za-z0-9_-]{0,63}|[0-9][A-Za-z0-9_-]{0,63})?"
    + r"|(?!oldp" + r"wd\b)(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:pa" + r"ss(?:word|wd|phrase)|p" + r"wd|(?:api|sec" + r"ret)[_ -]?key|(?:acc" + r"ess|acc" + r"ount|sto" + r"rage)[_ -]?key(?![_ -]name\b)|tok" + r"en|sec" + r"ret)[A-Za-z0-9_-]{0,63}"
)
SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:" + _ASSIGN_KEY + r"|(?:[A-Za-z0-9_][A-Za-z0-9_-]{0,63})?(?:auth" + r"(?:orization)?|priv" + r"ate[_ -]?key|(?:set[_-]?)?cook" + r"ie|creden" + r"tials?|bear" + r"er)(?:[_ -][A-Za-z0-9_-]{1,63})?)\Z"
)
_TOK_BOUNDARY = r"(?:(?<![A-Za-z0-9])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_WORD_BOUNDARY = r"(?:(?<![A-Za-z0-9_])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_FLAG_BOUNDARY = r"(?:(?<![A-Za-z0-9_-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_SCHEME_BOUNDARY = r"(?:(?<![A-Za-z0-9+.\-])|(?<=\\n)|(?<=\\r)|(?<=\\t))"
_CRED_ASSIGN_RE = re.compile(r"(?i)(?:^|[^A-Za-z0-9]|\\[nrt])(?P<flag>--)?(?P<qopen>[\"'])?(?P<key>" + _ASSIGN_KEY + r")(?P<qclose>[\"'])?[ \t]*(?P<sep>[:=]|[ \t])[ \t]*")
_AUTH_ASSIGN_RE = re.compile(r"(?i)" + _WORD_BOUNDARY + r"(?P<qopen>[\"'])?(?P<key>auth" + r"orization)(?P<qclose>[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_AUTH_SCHEMES = frozenset({"bear" + "er", "basic", "tok" + "en", "digest"})
_AUTH_SCHEME_RE = re.compile(r"^[A-Za-z0-9._\-]{1,64}\Z")
_KV_AUTH_RE = re.compile(r"(?i)(?P<qopen>[\"'])?(?P<key>_?au" + r"th|\.?dockerconfig" + r"json|creden" + r"tials?)(?P<qclose>[\"'])?[ \t]*(?P<sep>[:=])[ \t]*")
_B64_AUTH8_RE = re.compile(r"^[A-Za-z0-9+/=]{8,}\Z")
_B64_AUTH16_RE = re.compile(r"^[A-Za-z0-9+/]{16,}={0,2}\Z")
_CRED_VAL16_RE = re.compile(r"^[A-Za-z0-9+=_\-][A-Za-z0-9+/=_.\-]{15,}\Z")
_USER_CRED_VAL_RE = re.compile(r'^(?:\\)?(?:(?P<q>["\'])(?:[A-Za-z0-9_.][^\s:%"\']{0,63})?[:%]|(?:["\'][A-Za-z0-9_.][^\s:%"\']{0,63}["\']|(?:[A-Za-z0-9_.][^\s:%"\']{0,63})?["\']?)[:%])(?P<rest>.*)\Z')
_BUILTIN_PAT_SPECS: list[tuple[re.Pattern[str], tuple[str, ...], bool]] = [
    (re.compile(_TOK_BOUNDARY + r"AI" + r"za[0-9A-Za-z\-_]{30,50}\b"), ("AI" + "za",), False),
    (re.compile(_TOK_BOUNDARY + r"ya" + r"29\.[0-9A-Za-z\-_.]{10,}"), ("ya" + "29.",), False),
    (re.compile(_TOK_BOUNDARY + r"GOC" + r"SPX-[0-9A-Za-z\-_]{15,}\b"), ("GOC" + "SPX-",), False),
    (re.compile(_TOK_BOUNDARY + r"1/" + r"/0[A-Za-z0-9_\-]{20,}"), ("1/" + "/0",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:gh" + r"[pousr]_|github_" + r"pat_)[A-Za-z0-9_]{20,}\b"), ("gh", "github_" + "pat_"), False),
    (re.compile(_TOK_BOUNDARY + r"gl" + r"(?:pat|dt|rt|ptt)-[A-Za-z0-9_\-]{12,}\b"), ("gl",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:xo" + r"x(?:[baprs]|e-[0-9])|xap" + r"p-[0-9])-[A-Za-z0-9\-]{10,}"), ("xo", "xap"), False),
    (re.compile(_TOK_BOUNDARY + r"sk" + r"-(?:(?:ant|proj|svcacct|admin|None)-[A-Za-z0-9_\-]{8,}|[A-Za-z0-9\-_]{20,})\b"), ("sk" + "-",), False),
    (re.compile(_TOK_BOUNDARY + r"[sr]k" + r"_(?:live|test)_[A-Za-z0-9]{16,}\b"), ("k_",), False),
    (re.compile(_TOK_BOUNDARY + r"wh" + r"sec_[A-Za-z0-9]{16,}\b"), ("wh" + "sec_",), False),
    (re.compile(_TOK_BOUNDARY + r"py" + r"pi-[A-Za-z0-9\-_]{15,}\b"), ("py" + "pi-",), False),
    (re.compile(_TOK_BOUNDARY + r"AGE-" + r"SECRET-KEY-(?:PQ-)?1[0-9A-Z]{9,}\b"), ("AGE-",), False),
    (re.compile(_TOK_BOUNDARY + r"do" + r"[por]_v1_[A-Za-z0-9]{16,}\b"), ("_v1_",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:npm|hf)" + r"_[A-Za-z0-9]{20,}\b"), ("npm" + "_", "hf" + "_"), False),
    (re.compile(_TOK_BOUNDARY + r"dckr" + r"_(?:pat|oat)_[A-Za-z0-9_\-]{8,}"), ("dckr" + "_",), False),
    (re.compile(_TOK_BOUNDARY + r"(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"), ("AK" + "IA", "AS" + "IA"), False),
    (re.compile(_TOK_BOUNDARY + r"S" + r"G\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}\b"), ("S" + "G.",), False),
    (re.compile(_TOK_BOUNDARY + r"hv" + r"[sbr]\.[A-Za-z0-9_\-]{20,}\b"), ("hv",), False),
    (re.compile(_TOK_BOUNDARY + r"[A-Za-z0-9]{6,}\.at" + r"lasv1\.[A-Za-z0-9_=\-]{13,}"), (".at" + "lasv1.",), False),
    (re.compile(r"(?i)(?:https?://)?disc" + r"ord(?:app)?\.com[:.]?[0-9]*/api(?:/v[0-9]+)?/web" + r"hooks/[^\s\"'<>]*"), ("disc" + "ord",), True),
    (re.compile(r"(?i)(?:https?://[^:\s\"'<>]*)?(?:web" + r"hook\.office\.com/|/web" + r"hookb2/)[^\s\"'<>]*"), ("web" + "hook.office.com/", "/web" + "hookb2/"), True),
    (re.compile(r"(?i)[?&]si" + r"g=[A-Za-z0-9%_\-]{16,}"), ("si" + "g=",), True),
    (re.compile(r"(?i)(?:account" + r"key|sharedaccess" + r"key|storage_" + r"key|access_" + r"key)[ \t]*=[ \t]*(?!\"(?:\[REDACTED\]|)\"(?=$|[\s,;)\]}]|'(?:$|[\s,;)\]}]))|'(?:\[REDACTED\]|)'(?=$|[\s,;)\]}]|\"(?:$|[\s,;)\]}]))|\[REDACTED\](?![^\s,;)\"'\]}]))(?:\"(?:[^\"\\\r\n]|\\.)+\"|'(?:[^'\\\r\n]|\\.)+'|[^\s,;)\"'\]}]+)"), ("key",), True),
    (re.compile(r"(?i)" + _WORD_BOUNDARY + r"bear" + r"er\s+(?!\[REDACTED\](?![^\s,;)\"'\]}]|\"(?![\s,;)\]}]|$|'(?:$|[\s,;)\]}]))|'(?![\s,;)\]}]|$|\"(?:$|[\s,;)\]}]))|[ \t]+(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'|[A-Za-z0-9._\-~+/]{12,})))(?:\[REDACTED\](?:(?:[^\s,;)\"'\]}]|\"(?![\s,;)\]}]|$|'(?:$|[\s,;)\]}]))[^\"\r\n]*(?:\"|$)|'(?![\s,;)\]}]|$|\"(?:$|[\s,;)\]}]))[^'\r\n]*(?:'|$))+|[ \t]+(?:\"(?!\[REDACTED\]\")[^\"\r\n]+\"|'(?!\[REDACTED\]')[^'\r\n]+'|[A-Za-z0-9._\-~+/]{12,}=*))|[A-Za-z0-9._\-~+/]{12,}=*)"), ("bear" + "er",), True),
    (re.compile(r"(?i)(?:(?:\"(?:set-)?cook" + r"ie\"|'(?:set-)?cook" + r"ie')[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*(?:[,\]}]|\r|\n|$))[^\r\n]+|(?:set-)?cook" + r"ie[ \t]*:[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|null|\[REDACTED\])[ \t]*;?[ \t]*(?:\r|\n|$))[^\r\n]+|document\.cook" + r"ie[ \t]*=[ \t]*(?![ \t])(?!(?:\"(?:\[REDACTED\]|)\"|'(?:\[REDACTED\]|)'|`(?:\[REDACTED\]|)`|\[REDACTED\])[ \t]*(?:;|\r|\n|$))(?:\"(?:[^\"\\\r\n]|\\.)*(?:\"|\\?(?=[\r\n]|$))|'(?:[^'\\\r\n]|\\.)*(?:'|\\?(?=[\r\n]|$))|`(?:[^`\\\r\n]|\\.)*(?:`|\\?(?=[\r\n]|$))|[^\r\n;\"'`])+)"), ("cook" + "ie",), True),
    (re.compile(_TOK_BOUNDARY + r"ey" + r"J[A-Za-z0-9_\-]{8,}\.(?:[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*|[A-Za-z0-9_\-]*\.[A-Za-z0-9_\-]{8,})"), ("ey" + "J",), False),
    (re.compile(_SCHEME_BOUNDARY + r"[A-Za-z][A-Za-z0-9+.\-]{0,31}:" + r"//(?:[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@|(?!\[REDACTED\]@)[^/\s:@\"'<>]{16,}:?@)"), ("://",), False),
    (re.compile(r"(?i)\bht" + r"passwd\s+-[a-z]*b[a-z]*(?:\s+\S+)*"), ("ht" + "passwd",), True),
]
BUILTIN_REDACT_PATTERNS: list[re.Pattern[str]] = [spec[0] for spec in _BUILTIN_PAT_SPECS]
BUILTIN_SECRET_PATTERNS = [
    *BUILTIN_REDACT_PATTERNS,
]
_PAT_PREFILTER = {spec[0]: (spec[1], spec[2]) for spec in _BUILTIN_PAT_SPECS}

_MAX_ORPHAN_PEM_LOOKBACK_LINES = 128
_ORPHAN_PEM_CLOSE_SUFFIXES = ("KEY", "KEY BLOCK", "CERTIFICATE", "CERTIFICATE REQUEST", "PGP MESSAGE", "PGP SIGNATURE", "PKCS7", "X509 CRL", "CSR")
_PEM_HEADER_KEYS = frozenset({"proc-type", "dek-info", "content-domain", "key-info", "mic-info", "originator-id-asymmetric", "originator-id-symmetric", "originator-certificate", "issuer-certificate", "version", "comment", "messageid", "hash", "charset", "encryption"})
_B64_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/")
_HEX_LOWER_CHARS = frozenset("0123456789abcdef")
_PEM_NONE, _PEM_BLANK, _PEM_SHORT_TAIL, _PEM_HEADER, _PEM_BASE64 = 0, 1, 2, 3, 4
_PEM_CLOSE_CANDIDATE_RE = re.compile(_PEM_END + r"[^-\r\n]{1,64}(?:-----)?|(?:[\u2013\u2014\u2212]{1,5}[ \t]{0,4}|(?<![A-Za-z0-9]))E" + r"ND[A-Za-z0-9 ]{1,48}" + _PRIV_KEY_RE + r"(?: ?BLOCK)?(?:[ \t]{0,4}[\u2013\u2014\u2212]{1,5})?", re.IGNORECASE)
_NUMERIC_COUNT_PREFIXES = frozenset({"est", "always_on_est", "input", "output", "max", "min", "total", "actual", "cache", "cache_read", "cacheread", "cache_write", "cachewrite", "cached", "prompt", "completion", "context", "budget", "used", "limit", "num", "count", "window", "last_actual", "lastactual", "turn", "peak"})
_PROSE_COMPOUND_KEYS = frozenset({"must-pa" + "ss", "must_pa" + "ss", "fast-pa" + "ss", "smoke-pa" + "ss", "first-pa" + "ss", "second-pa" + "ss", "single-pa" + "ss", "multi-pa" + "ss"})
_NUMERIC_TOK_METRIC_KEYS = frozenset({"mean_tok" + "en_efficiency", "tok" + "en_efficiency", "tok" + "ens_in", "tok" + "ens_out", "tok" + "en_count", "tok" + "en_budget", "tok" + "en_limit"})
_CLI_FLAG_SPECS: tuple[tuple[tuple[str, ...], re.Pattern[str] | None, re.Pattern[str], str], ...] = (
    (
        ("ssh" + "pass", "my" + "sql", "maria" + "db", "lo" + "gin", "mon" + "go"),
        re.compile(r"(?i)\b(?:ssh" + r"pass|my" + r"sql\S*|maria" + r"db\S*|docker[^\S\n]+lo" + r"gin|podman[^\S\n]+lo" + r"gin|mon" + r"go(?:sh)?)\b"),
        re.compile(r"[^\S\n]-p[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("redis-",),
        re.compile(r"(?i)\bredis-" + r"cli\b"),
        re.compile(r"[^\S\n]-a[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("sql" + "cmd",),
        re.compile(r"(?i)\bsql" + r"cmd\b"),
        re.compile(r"[^\S\n]-P[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("ld" + "ap",),
        re.compile(r"(?i)\bld" + r"ap\w+\b"),
        re.compile(r"[^\S\n]-w[^\S\n]*(?=\S)"),
        "",
    ),
    (
        ("lf" + "tp",),
        re.compile(r"(?i)\blf" + r"tp\b"),
        re.compile(r"(?i)[^\S\n]-u[^\S\n]*[^\s,]+,(?=\S)"),
        "",
    ),
    (
        ("sto" + "repa" + "ss", "ke" + "ypa" + "ss"),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-(?:src|dest)?(?:sto" + r"re|ke" + r"y)pa" + r"ss[^\S\n]+(?=\S)"),
        "",
    ),
    (
        ("-b", "--cook" + "ie"),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-b|--cook" + r"ie)(?:[^\S\n]+|=)(?=\S)"),
        "cookie",
    ),
    (
        ("pa" + "ss:",),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"-pa" + r"ss(?:in|out|word)?[^\S\n]+(?=[\"']?pa" + r"ss:)"),
        "openssl",
    ),
    (
        ("-u", "--us" + "er"),
        None,
        re.compile(r"(?i)" + _FLAG_BOUNDARY + r"(?:-u(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"']))?|--us" + r"er(?:name)?(?:[^\S\n]+|=|[\"'][ \t]*,[ \t]*(?=[\"'])))(?=[\\\"'A-Za-z0-9_.:%])"),
        "userpass",
    ),
)
_JSON_FLOAT_RE = re.compile(r"^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\Z")
_BENIGN_BARE_LITERALS = frozenset({"true", "false", "null", "none"})


def _has_control_chars(value: str) -> bool:
  return any(
      ord(ch) < 0x20
      or ord(ch) == 0x7F
      or 0x80 <= ord(ch) <= 0x9F
      or ch in ("\u2028", "\u2029")
      for ch in value
  )


def _valid_env_home() -> tuple[str | None, str | None]:
  env_home = os.environ.get("HOME", "")
  if _has_control_chars(env_home):
    return None, "Invalid HOME environment variable"
  if not env_home.strip():
    return None, "HOME is unset or empty"
  if env_home.strip().startswith(("-", "~")):
    return None, f"Invalid HOME {env_home!r}"
  return env_home, None


def _expand_tilde(raw_path: str) -> tuple[Path | None, str | None]:
  """Expand '~' or '~/...' using validated HOME; reject ~otheruser and control chars."""
  if _has_control_chars(raw_path):
    return None, "contains control character"
  if raw_path.strip() == "":
    return None, "path is empty"
  if raw_path.startswith("~"):
    if raw_path != "~" and not raw_path.startswith(("~/", "~" + os.sep)):
      return None, "~user expansion is disallowed"
    env_home, err = _valid_env_home()
    if err or env_home is None:
      return None, err or "HOME is unset or empty"
    rest = raw_path[2:].lstrip("/" + os.sep) if len(raw_path) > 1 else ""
    return (Path(env_home) / rest if rest else Path(env_home)), None
  return Path(raw_path), None


def _normalize_path(
    raw_path: str, *, reject_leading_dash: bool = False
) -> tuple[Path | None, str | None]:
  cand, err = _expand_tilde(raw_path)
  if err or cand is None:
    return None, err or "invalid path"
  if reject_leading_dash and raw_path.lstrip().startswith("-"):
    return None, "must not start with '-'"
  try:
    return cand.resolve(), None
  except (OSError, ValueError, RuntimeError) as exc:
    return None, str(exc)


def _fail(msg: str, patterns: list[re.Pattern[str]] | None = None) -> int:
  active = BUILTIN_SECRET_PATTERNS if patterns is None else patterns
  print(json.dumps(redact_obj({"error": msg}, active)))
  return 2


def sanitized_git_env() -> dict[str, str]:
  env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
  env["GIT_CONFIG_GLOBAL"] = "/dev/null"
  env["GIT_CONFIG_NOSYSTEM"] = "1"
  env["GIT_TERMINAL_PROMPT"] = "0"
  env["GIT_NO_LAZY_FETCH"] = "1"
  return env


def _is_within(path: Path, base: Path) -> bool:
  try:
    path.relative_to(base)
    return True
  except ValueError:
    return False


def _git_forbidden_bases(cwd: Path, extra_bases: list[Path] | None = None) -> list[Path]:
  bases: list[Path] = []
  resolved = cwd.resolve()
  bases.append(resolved)
  cur = resolved
  for _ in range(64):
    if (cur / ".git").exists():
      if cur not in bases:
        bases.append(cur)
      break
    if cur.parent == cur:
      break
    cur = cur.parent
  if extra_bases:
    for b in extra_bases:
      rb = b.resolve()
      if rb not in bases:
        bases.append(rb)
  return bases


def resolve_host_tool(name: str, forbidden_bases: list[Path]) -> str | None:
  found = shutil.which(name)
  if (
      not found
      or _has_control_chars(found)
      or found.startswith("~")
      or not os.path.isabs(found)
  ):
    return None
  norm_abs = os.path.abspath(found)
  raw_abs = Path(norm_abs)
  try:
    resolved = Path(found).resolve()
    resolved_norm = raw_abs.resolve()
  except (OSError, ValueError, RuntimeError):
    return None
  candidates = (resolved, raw_abs, resolved_norm)
  for base in forbidden_bases:
    try:
      resolved_base = base.resolve()
    except (OSError, ValueError, RuntimeError):
      return None
    base_abs = Path(os.path.abspath(str(base)))
    if any(
        _is_within(cand, b)
        for cand in candidates
        for b in (resolved_base, base_abs)
    ):
      return None
  return norm_abs


def detect_git_top(root: Path) -> Path | None:
  git_bin = resolve_host_tool("git", _git_forbidden_bases(root))
  if not git_bin:
    return None
  try:
    proc = subprocess.run(
        [git_bin, *GIT_SAFE_FLAGS, "rev-parse", "--show-toplevel"],
        cwd=str(root),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=15,
        check=False,
        env=sanitized_git_env(),
    )
    top = proc.stdout.rstrip("\r\n")
    if proc.returncode == 0 and top:
      return Path(top).resolve()
  except (OSError, subprocess.TimeoutExpired):
    pass
  return None


def _collect_homes() -> list[Path]:
  homes: list[Path] = []
  candidates: list[Path] = []
  env_home = os.environ.get("HOME", "")
  if not _has_control_chars(env_home):
    try:
      candidates.append(Path.home())
    except (OSError, ValueError, RuntimeError):
      pass
  try:
    import pwd
    candidates.append(Path(pwd.getpwuid(os.getuid()).pw_dir))
  except Exception:
    pass
  for cand in candidates:
    try:
      resolved = cand.expanduser().resolve()
      if resolved not in homes:
        homes.append(resolved)
    except (OSError, ValueError, RuntimeError):
      pass
  return homes


def _os_ancestor_symlinks() -> set[Path]:
  """Collect OS-owned root symlink prefixes (e.g. /var -> /private/var on macOS)."""
  allowed: set[Path] = set()
  if sys.platform == "darwin":
    try:
      for entry in Path("/").iterdir():
        if entry.is_symlink() and os.readlink(entry).lstrip("/").startswith("private/"):
          allowed.add(entry)
    except OSError:
      pass
  return allowed


def _find_symlink_component(raw_path: Path) -> Path | None:
  os_allowed = _os_ancestor_symlinks()
  full = raw_path if raw_path.is_absolute() else (Path(os.getcwd()) / raw_path)
  parts = full.parts
  if not parts:
    return raw_path
  cur = Path(parts[0])
  for idx, part in enumerate(parts[1:], start=1):
    is_leaf = idx == len(parts) - 1
    if part == ".":
      continue
    if part == "..":
      cur = cur.parent
      continue
    cur = cur / part
    if cur.is_symlink() and (is_leaf or cur not in os_allowed):
      return cur
  norm = Path(os.path.abspath(str(full)))
  if norm.is_symlink():
    return norm
  for anc in norm.parents:
    if anc == anc.parent:
      break
    if anc.is_symlink() and anc not in os_allowed:
      return anc
  return None


def _check_home_state_dir(state_dir: Path, h: Path) -> str | None:
  if _is_within(h, state_dir):
    return f"Refusing --state-dir equal to or ancestor of home directory: {state_dir}"
  gemini_raw = h / ".gemini"
  for gd in (gemini_raw, gemini_raw.resolve()):
    if _is_within(state_dir, gd) or _is_within(gd, state_dir):
      return f"Refusing --state-dir inside sensitive Gemini directory: {state_dir}"
  old_raw = h / ".config" / "sh-agent"
  for oc in (old_raw, old_raw.resolve()):
    if _is_within(state_dir, oc) or _is_within(oc, state_dir):
      return f"Refusing --state-dir inside sensitive config directory: {state_dir}"
  fyr_raw = h / ".config" / "fyr"
  fyr_dir = fyr_raw.resolve()
  if _is_within(fyr_raw, state_dir) or _is_within(fyr_dir, state_dir):
    return f"Refusing --state-dir equal to or ancestor of fyr config directory: {state_dir}"
  if not (_is_within(state_dir, fyr_dir) or _is_within(state_dir, fyr_raw)):
    return None
  if _find_symlink_component(fyr_raw) is not None:
    return f"Refusing --state-dir inside symlinked fyr config directory: {state_dir}"
  raw_audit = fyr_dir / "audit"
  if raw_audit.is_symlink():
    return (
        f"Refusing --state-dir inside fyr config directory while "
        f"{raw_audit} is a symlink: {state_dir}"
    )
  try:
    rel = state_dir.relative_to(raw_audit)
  except ValueError:
    return (
        f"Refusing --state-dir inside protected fyr config directory "
        f"(only direct audit/<subdir> under {raw_audit} is permitted): {state_dir}"
    )
  if len(rel.parts) != 1:
    return (
        f"Refusing --state-dir inside protected fyr config directory "
        f"(exact depth audit/<subdir> required under {raw_audit}): {state_dir}"
    )
  return None


def validate_state_dir(
    raw_state_dir: str,
    root: Path,
) -> tuple[Path | None, str | None]:
  raw_path, exp_err = _expand_tilde(raw_state_dir)
  if exp_err or raw_path is None:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exp_err}"
  try:
    bad_sym = _find_symlink_component(raw_path)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"
  if bad_sym is not None:
    return None, f"Refusing symlinked --state-dir or ancestor: {bad_sym}"

  try:
    state_dir = Path(os.path.abspath(str(raw_path))).resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"
  if state_dir == state_dir.parent:
    return None, f"Refusing filesystem root as --state-dir: {state_dir}"

  repo_bases = _git_forbidden_bases(root)
  if root.is_dir():
    git_top = detect_git_top(root)
    if git_top is not None and git_top not in repo_bases:
      repo_bases.append(git_top)

  for base in repo_bases:
    if _is_within(state_dir, base):
      return None, (
          f"Refusing --state-dir inside audited repository: "
          f"{state_dir} is inside {base}"
      )
    if _is_within(base, state_dir):
      return None, (
          f"Refusing --state-dir equal to or ancestor of audited repository: "
          f"{state_dir} contains {base}"
      )

  for h in _collect_homes():
    err = _check_home_state_dir(state_dir, h)
    if err:
      return None, err
  return state_dir, None


def ensure_private_dir(path: Path) -> None:
  if path.is_symlink():
    raise OSError(f"Refusing symlinked directory: {path}")
  path.mkdir(mode=0o700, parents=True, exist_ok=True)
  flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
  dfd = os.open(str(path), flags)
  try:
    os.fchmod(dfd, 0o700)
  finally:
    os.close(dfd)


def _open_private_temp(path: Path) -> tuple[int, Path]:
  flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
  for _ in range(5):
    cand = path.parent / f".{path.name}.tmp.{os.getpid()}.{secrets.token_hex(6)}"
    try:
      return os.open(str(cand), flags, 0o600), cand
    except FileExistsError:
      continue
  raise OSError(f"Cannot allocate unique temp file for {path}")


def write_private_file(path: Path, text: str) -> int:
  bad_sym = _find_symlink_component(path)
  if bad_sym is not None:
    raise OSError(f"Refusing symlinked target or ancestor: {bad_sym}")
  fd, tmp_path = _open_private_temp(path)
  try:
    try:
      if hasattr(os, "fchmod"):
        os.fchmod(fd, 0o600)
      data = text.encode("utf-8", errors="replace")
      with os.fdopen(fd, "wb") as fh:
        fd = -1
        fh.write(data)
    finally:
      if fd >= 0:
        os.close(fd)
    try:
      st = os.lstat(path)
      if stat.S_ISLNK(st.st_mode):
        raise OSError(f"Refusing symlinked target file: {path}")
      if not stat.S_ISREG(st.st_mode):
        raise OSError(f"Refusing non-regular target file: {path}")
    except FileNotFoundError:
      pass
    os.replace(str(tmp_path), str(path))
    tmp_path = None
    return len(data)
  finally:
    if tmp_path is not None:
      try:
        os.unlink(str(tmp_path))
      except OSError:
        pass


def _is_json_metric_number(s: str) -> bool:
  if not s or len(s) > 24: return False
  if "." not in s and "e" not in s and "E" not in s: return len(s) <= 9 and s.isascii() and s.isdigit() and (len(s) == 1 or s[0] != "0")
  return bool(_JSON_FLOAT_RE.match(s))

def _is_numeric_token_metric_key(key: str) -> bool:
  norm = key.replace("-", "_")
  if norm in _NUMERIC_TOK_METRIC_KEYS: return True
  suffix = "tok" + "ens"
  return norm.endswith(suffix) and norm[:-len(suffix)].rstrip("_") in _NUMERIC_COUNT_PREFIXES

def _scan_quoted_value(s: str, val_start: int) -> tuple[str | None, int]:
  if val_start >= len(s) or s[val_start] not in ('"', "'"): return None, -1
  q, i = s[val_start], val_start + 1
  while i < len(s):
    ch = s[i]
    if ch in ("\n", "\r"): return None, -1
    if ch == "\\" and i + 1 < len(s) and s[i + 1] not in ("\n", "\r"): i += 2; continue
    if ch == q: return s[val_start + 1:i], i + 1
    i += 1
  return None, -1

def _advance_quote_state(s: str, pos: int, target: int, in_dq: bool, in_sq: bool) -> tuple[int, bool, bool]:
  while pos < target:
    ch = s[pos]
    if ch in ("\n", "\r"):
      in_dq = in_sq = False
    elif ch == "\\" and (in_dq or in_sq) and pos + 1 < target and s[pos + 1] not in ("\n", "\r"):
      pos += 2
      continue
    elif ch == '"' and not in_sq:
      if in_dq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum())):
        in_dq = not in_dq
    elif ch == "'" and not in_dq:
      if in_sq or pos == 0 or not s[pos - 1].isalnum() or (s[pos - 1] in "rRbBuUfF" and (pos == 1 or not s[pos - 2].isalnum())):
        in_sq = not in_sq
    pos += 1
  return pos, in_dq, in_sq


def _is_quoted_val_end(s: str, idx: int, val_q: str, in_dq: bool, in_sq: bool) -> bool:
  n = len(s)
  if idx >= n or s[idx] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}"):
    return True
  if (val_q != '"' and s[idx] == '"' and in_dq) or (val_q != "'" and s[idx] == "'" and in_sq):
    return idx + 1 >= n or s[idx + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")
  return False


def _trim_val_end(s: str, start: int, end: int, in_dq: bool, in_sq: bool) -> int:
  while end > start and (s[end - 1] in ",;)]}" or (s[end - 1] == '"' and in_dq) or (s[end - 1] == "'" and in_sq)) and not (s[end - 1] == "]" and s.endswith("[REDACTED]", start, end)):
    end -= 1
  return end


def _is_field_sep(s: str, i: int) -> bool:
  j, n = i + 1, len(s)
  if j >= n or s[j] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}"):
    return True
  limit = min(n, j + 64)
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


def _scan_compound_end(s: str, start: int, in_dq: bool, in_sq: bool, from_quoted: bool = False) -> int:
  i, n, unclosed_dq, unclosed_sq = start, len(s), False, False
  while i < n and s[i] not in (" ", "\t", "\n", "\f", "\r"):
    ch = s[i]
    if ch == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
      i += 2
      continue
    if ((ch == '"' and in_dq) or (ch == "'" and in_sq)) and (i + 1 >= n or s[i + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
      break
    if not from_quoted and ch in (",", ";") and 0 < i - start <= 24:
      pref = s[start:i]
      if (pref == "[REDACTED]" or pref.lower() in _BENIGN_BARE_LITERALS or _is_json_metric_number(pref)) and _is_field_sep(s, i):
        break
    if (ch == '"' and not in_dq and not unclosed_dq) or (ch == "'" and not in_sq and not unclosed_sq):
      _, qe = _scan_quoted_value(s, i)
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
      if not contr and (from_quoted or i == start or not s[i - 1].isalnum() or s.endswith("[REDACTED]", start, i) or (i + 1 < n and s[i + 1] not in (" ", "\t", "\n", "\r", ",", ";", ")", "]", "}"))):
        while i < n and s[i] not in ("\n", "\r"):
          if s[i] == "\\" and i + 1 < n and s[i + 1] not in ("\n", "\r"):
            i += 2
            continue
          if ((s[i] == '"' and in_dq) or (s[i] == "'" and in_sq)) and (i + 1 >= n or s[i + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
            break
          i += 1
        break
    i += 1
  return i


def _eval_cred_assign_match(s: str, m: re.Match[str], in_dq: bool = False, in_sq: bool = False) -> tuple[tuple[int, int] | None, int]:
  sep_start, sep_end = m.start("sep"), m.end("sep")
  sep, flag = s[sep_start:sep_end].strip(), m.group("flag") or ""
  if not sep and not flag:
    return None, sep_end
  if sep == "=":
    if sep_start > 0 and s[sep_start - 1] in "=!<>":
      return None, sep_end
    if sep_end < len(s) and s[sep_end] == "=":
      return None, sep_end + 1
  qopen, qclose = m.group("qopen"), m.group("qclose")
  key = m.group("key").lower()
  if " " in key and not (qopen and qopen == qclose):
    return None, sep_end
  if flag and key.endswith(("-file", "_file")):
    return None, sep_end
  span_start = m.start("flag") if flag else (m.start("qopen") if qopen and qopen == qclose else m.start("key"))
  val_start = m.end()
  quoted, q_end = _scan_quoted_value(s, val_start)
  if q_end >= 0 and quoted is not None:
    if _is_quoted_val_end(s, q_end, s[val_start], in_dq, in_sq):
      if not quoted or quoted == "[REDACTED]":
        return None, sep_end
      if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS:
        return None, sep_end
      if not flag and "api" not in key and _is_numeric_token_metric_key(key) and _is_json_metric_number(quoted):
        return None, sep_end
      return (span_start, q_end), q_end
    c_dq, c_sq = in_dq and s[val_start] != '"', in_sq and s[val_start] != "'"
    trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
    return (span_start, trim_end), trim_end
  end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
  bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
  v = s[val_start:bare_end]
  if not v or v == "[REDACTED]" or v.lower() in _BENIGN_BARE_LITERALS or (flag and not sep and v.startswith("-")):
    return None, sep_end
  if key.endswith(("account" + "key", "sharedaccess" + "key", "storage_" + "key", "access_" + "key")):
    return (span_start, bare_end), bare_end
  if ("pa" + "ss") in key or ("p" + "wd") in key or ("sec" + "ret") in key:
    if sep == ":" and not flag and key in _PROSE_COMPOUND_KEYS:
      return None, sep_end
    if len(v) >= 4:
      return (span_start, bare_end), bare_end
    raw_end = end
    while raw_end > val_start and (s[raw_end - 1] in ",;" or (s[raw_end - 1] == '"' and in_dq) or (s[raw_end - 1] == "'" and in_sq)):
      raw_end -= 1
    return ((span_start, raw_end), raw_end) if (raw_end - val_start) >= 4 else (None, sep_end)
  if not flag and "api" not in key and _is_numeric_token_metric_key(key) and _is_json_metric_number(v):
    return None, sep_end
  if len(v) >= 8 or (len(v) >= 6 and any("0" <= c <= "9" for c in v)):
    return (span_start, bare_end), bare_end
  return None, sep_end


def _find_cred_assign_spans(s: str) -> list[tuple[int, int]]:
  if ":" not in s and "=" not in s and "--" not in s:
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _CRED_ASSIGN_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    span, next_off = _eval_cred_assign_match(s, m, in_dq, in_sq)
    if span is not None:
      spans.append(span)
    off = next_off if next_off > off else max(m.end(), off + 1)
  return spans


def _is_clean_auth_redacted(val: str) -> bool:
  v = val.strip()
  if not v or v == "[REDACTED]":
    return True
  parts = v.split(None, 1)
  return len(parts) == 2 and parts[0].lower() in _AUTH_SCHEMES and parts[1].strip() == "[REDACTED]"


def _find_auth_spans(s: str) -> list[tuple[int, int]]:
  if "auth" not in s.lower():
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _AUTH_ASSIGN_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    sep, val_start = m.group("sep"), m.end()
    qopen, qclose = m.group("qopen"), m.group("qclose")
    span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
    if val_start >= n or s[val_start] in ("\n", "\r"):
      off = val_start + 1
      continue
    quoted, q_end = _scan_quoted_value(s, val_start)
    if q_end >= 0 and quoted is not None:
      if _is_quoted_val_end(s, q_end, s[val_start], in_dq, in_sq):
        if not _is_clean_auth_redacted(quoted):
          spans.append((span_start, q_end))
        off = q_end
        continue
      c_dq, c_sq = in_dq and s[val_start] != '"', in_sq and s[val_start] != "'"
      trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
      spans.append((span_start, trim_end))
      off = trim_end
      continue
    if sep == ":":
      end = val_start
      while end < n and s[end] not in ("\n", "\r"):
        if s[end] == "\\" and end + 1 < n and s[end + 1] not in ("\n", "\r"):
          end += 2
          continue
        if ((s[end] == '"' and in_dq) or (s[end] == "'" and in_sq)) and (end + 1 >= n or s[end + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
          break
        end += 1
      v = s[val_start:end].rstrip(" \t")
      if not _is_clean_auth_redacted(v):
        spans.append((span_start, val_start + len(v)))
      off = end
      continue
    end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
    first_tok = s[val_start:end]
    ws = end
    while ws < n and s[ws] in (" ", "\t"):
      ws += 1
    is_scheme = bool(_AUTH_SCHEME_RE.match(first_tok)) and first_tok.lower() not in _BENIGN_BARE_LITERALS
    if ws > end and ws < n and s[ws] not in ("\n", "\r") and (first_tok == "[REDACTED]" or is_scheme) and not ((s[ws] == '"' and in_dq) or (s[ws] == "'" and in_sq)):
      eol = ws
      while eol < n and s[eol] not in ("\n", "\r"):
        if s[eol] == "\\" and eol + 1 < n and s[eol + 1] not in ("\n", "\r"):
          eol += 2
          continue
        if ((s[eol] == '"' and in_dq) or (s[eol] == "'" and in_sq)) and (eol + 1 >= n or s[eol + 1] in (" ", "\t", "\n", "\f", "\r", ",", ";", ")", "]", "}")):
          break
        eol += 1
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


def _is_kv_auth_secret(key: str, qopen: str | None, qclose: str | None, sep: str, val_q: str, val: str, unclosed: bool = False) -> bool:
  if not val or val == "[REDACTED]":
    return False
  if val.startswith("[REDACTED]"):
    return True
  tok = val.split(None, 1)[0] if unclosed else val
  if key == "au" + "th" and qopen == '"' and qclose == '"' and sep == ":" and val_q == '"':
    return bool(_B64_AUTH8_RE.match(tok))
  if key.startswith("creden"):
    return bool(_CRED_VAL16_RE.match(tok))
  return bool(_B64_AUTH16_RE.match(tok))


def _find_kv_auth_spans(s: str) -> list[tuple[int, int]]:
  low = s.lower()
  if "au" + "th" not in low and "dockerconfig" + "json" not in low and "creden" + "tial" not in low:
    return []
  spans: list[tuple[int, int]] = []
  off, n, qpos, in_dq, in_sq = 0, len(s), 0, False, False
  while off < n:
    m = _KV_AUTH_RE.search(s, off)
    if m is None:
      break
    qpos, in_dq, in_sq = _advance_quote_state(s, qpos, m.end(), in_dq, in_sq)
    qopen, qclose, key, sep, val_start = m.group("qopen"), m.group("qclose"), m.group("key").lower(), m.group("sep"), m.end()
    span_start = m.start("qopen") if qopen and qopen == qclose else m.start("key")
    if val_start >= n or s[val_start] in ("\n", "\r"):
      off = val_start + 1
      continue
    quoted, q_end = _scan_quoted_value(s, val_start)
    if q_end >= 0 and quoted is not None:
      if _is_quoted_val_end(s, q_end, s[val_start], in_dq, in_sq):
        if _is_kv_auth_secret(key, qopen, qclose, sep, s[val_start], quoted, False):
          spans.append((span_start, q_end))
        off = q_end
        continue
      c_dq, c_sq = in_dq and s[val_start] != '"', in_sq and s[val_start] != "'"
      trim_end = _trim_val_end(s, q_end, _scan_compound_end(s, q_end, c_dq, c_sq, True), c_dq, c_sq)
      if quoted.startswith("[REDACTED]") or s[q_end:q_end + 1] in ('"', "'") or _is_kv_auth_secret(key, qopen, qclose, sep, s[val_start], quoted, False) or (not quoted and s[q_end:q_end + 1] != ">"):
        spans.append((span_start, trim_end))
      off = trim_end
      continue
    if s[val_start] in ('"', "'"):
      end = val_start + 1
      while end < n and s[end] not in ("\n", "\r"):
        end += 1
      inner = s[val_start + 1:end].rstrip(" \t")
      if _is_kv_auth_secret(key, qopen, qclose, sep, s[val_start], inner, True):
        spans.append((span_start, end))
      off = end
      continue
    end = _scan_compound_end(s, val_start, in_dq, in_sq, False)
    bare_end = _trim_val_end(s, val_start, end, in_dq, in_sq)
    v = s[val_start:bare_end]
    if _is_kv_auth_secret(key, qopen, qclose, sep, "", v, False):
      spans.append((span_start, bare_end))
    off = max(bare_end, m.end())
  return spans


def _is_cli_flag_secret(line: str, val_start: int, val_end: int, in_dq: bool, in_sq: bool, mode: str) -> bool:
  val = line[val_start:_trim_val_end(line, val_start, val_end, in_dq, in_sq)]
  if not val or val in ("[REDACTED]", '"[REDACTED]"', "'[REDACTED]'"):
    return False
  if not mode:
    return True
  if mode == "cookie":
    if "[REDACTED]" in val:
      return True
    parts = val.split("=")
    return len(parts) > 1 and any(parts[i].strip("\"' \t") and parts[i + 1].strip("\"' \t") for i in range(len(parts) - 1))
  if mode == "openssl":
    if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'") and val[1:6].lower() == "pa" + "ss:":
      return val[6:-1] != "[REDACTED]"
    if val[:5].lower() == "pa" + "ss:":
      return val[5:] != "[REDACTED]"
    return val[:6].lower() in ('"pa' + "ss:", "'pa" + "ss:")
  m = _USER_CRED_VAL_RE.match(val)
  if m is None:
    return False
  q, rest = m.group("q"), m.group("rest")
  if not rest:
    return False
  if q:
    return rest not in (q, "[REDACTED]" + q, "[REDACTED]\\" + q)
  return rest not in ("[REDACTED]", '"[REDACTED]"', "'[REDACTED]'")


def _find_cli_flag_secret_spans(s: str) -> list[tuple[int, int]]:
  spans: list[tuple[int, int]] = []
  off = 0
  for line in s.split("\n"):
    low = line.lower()
    for needles, tool_re, flag_re, mode in _CLI_FLAG_SPECS:
      if not any(nd in low for nd in needles):
        continue
      if mode == "cookie" and "=" not in line and "[REDACTED]" not in line:
        continue
      if mode == "userpass" and ":" not in line and "%" not in line:
        continue
      pos, qpos, in_dq, in_sq = 0, 0, False, False
      if tool_re is None:
        while pos < len(line):
          cand = flag_re.search(line, pos)
          if cand is None:
            break
          qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
          v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False)
          if _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode):
            end = _trim_val_end(line, cand.end(), v_end, in_dq, in_sq) if mode else v_end
            spans.append((off + cand.start(), off + end))
            pos = max(end, cand.end() + 1)
          else:
            pos = cand.end() if (mode == "cookie" and cand.end() < len(line) and line[cand.end()] == "-" and "=" not in line[cand.end():v_end]) else max(v_end, cand.end() + 1)
        continue
      while pos < len(line):
        tm = tool_re.search(line, pos)
        if tm is None:
          break
        fpos, fm, fm_end = tm.end(), None, -1
        while fpos < len(line):
          cand = flag_re.search(line, fpos)
          if cand is None:
            break
          qpos, in_dq, in_sq = _advance_quote_state(line, qpos, cand.end(), in_dq, in_sq)
          v_end = _scan_compound_end(line, cand.end(), in_dq, in_sq, False)
          if not _is_cli_flag_secret(line, cand.end(), v_end, in_dq, in_sq, mode):
            fpos = max(v_end, cand.end() + 1)
            continue
          fm, fm_end = cand, v_end
          break
        if fm is None:
          break
        cur_tm = tm
        while True:
          ntm = tool_re.search(line, cur_tm.end(), fm.start())
          if ntm is None:
            break
          cur_tm = ntm
        span_start, span_end, fpos = cur_tm.start(), fm_end, fm_end
        while fpos < len(line):
          nfm = flag_re.search(line, fpos)
          if nfm is None or tool_re.search(line, fpos, nfm.start()) is not None:
            break
          qpos, in_dq, in_sq = _advance_quote_state(line, qpos, nfm.end(), in_dq, in_sq)
          nv_end = _scan_compound_end(line, nfm.end(), in_dq, in_sq, False)
          if _is_cli_flag_secret(line, nfm.end(), nv_end, in_dq, in_sq, mode):
            span_end = nv_end
          fpos = max(nv_end, nfm.end() + 1)
        spans.append((off + span_start, off + span_end))
        pos = span_end
    off += len(line) + 1
  return spans

def _is_orphan_pem_close_match(s: str, start: int, end: int) -> bool:
  m = s[start:end]
  if KEY_BLOCK_CLOSE_RE.fullmatch(m): return True
  up = m.upper()
  bounded = up.startswith(_PEM_DASHES) and up.endswith(_PEM_DASHES)
  inner = up[len(_PEM_DASHES):-len(_PEM_DASHES)] if bounded else up.lstrip("-\u2013\u2014\u2212 \t").rstrip("-\u2013\u2014\u2212 \t")
  if not bounded and not up.startswith(_PEM_DASHES) and start > 0 and s[start - 1].isalnum() and m[0] not in "\u2013\u2014\u2212": return False
  if not inner.startswith("E" + "ND "): return False
  label = inner[4:].strip()
  if not label or not all((c.isascii() and c.isalnum()) or c == " " for c in label): return False
  if any(label == suf or label.endswith(" " + suf) for suf in (_PRIV_KEY_LABEL, _PRIV_KEY_LABEL + " BLOCK")): return True
  return bounded and any(label == suf or label.endswith(" " + suf) for suf in _ORPHAN_PEM_CLOSE_SUFFIXES)

def _find_orphan_close_matches(s: str, region_start: int, region_end: int) -> list[tuple[int, int]]:
  matches: list[tuple[int, int]] = []
  off = region_start
  while off < region_end:
    m = _PEM_CLOSE_CANDIDATE_RE.search(s, off, region_end)
    if m is None: break
    if _is_orphan_pem_close_match(s, m.start(), m.end()): matches.append((m.start(), m.end())); off = m.end()
    else: off = m.start() + 3
  return matches

def _is_pgp_checksum(s: str) -> bool: return len(s) == 5 and s[0] == "=" and all(c in _B64_CHARS for c in s[1:])

def _is_valid_b64(s: str) -> bool:
  stripped = s.rstrip("=")
  return len(s) - len(stripped) <= 2 and bool(stripped) and all(c in _B64_CHARS for c in stripped)

def _scan_b64_flags(s: str) -> tuple[bool, bool, bool, bool, bool, bool, bool, bool, bool, bool]:
  up = lo = in_up = mid_up = adj_up = dig = plus = slash = eq = up_after = prev_up = False
  for i, c in enumerate(s):
    is_up = "A" <= c <= "Z"
    if is_up:
      up, in_up = True, in_up or i > 0
      mid_up = mid_up or (i > 0 and s[i - 1] not in "/+")
      adj_up = adj_up or prev_up
      up_after = up_after or (i > 0 and ("a" <= s[i - 1] <= "z" or "0" <= s[i - 1] <= "9"))
    elif "a" <= c <= "z": lo = True
    elif "0" <= c <= "9": dig = True
    elif c == "+": plus = True
    elif c == "/": slash = True
    elif c == "=": eq = True
    prev_up = is_up
  return (up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after)

def _is_strong_pem_b64(s: str) -> bool:
  if _is_pgp_checksum(s): return True
  n = len(s)
  if n < 4 or not _is_valid_b64(s): return False
  up, lo, in_up, mid_up, adj_up, dig, plus, slash, eq, up_after = _scan_b64_flags(s)
  has_l = up or lo
  if s[0] == "/": return bool(up and lo and dig and (n >= 16 if eq else (n >= 48 and (plus or up_after))))
  if eq: return (n >= 16 and has_l) or (n >= 8 and up and lo and dig) or (not slash and not plus and (has_l or dig))
  if slash or plus: return bool(up and lo and (adj_up or mid_up) and (n >= 24 or (n >= 16 and n % 4 == 0 and dig)))
  if all(c in _HEX_LOWER_CHARS for c in s): return False
  if n >= 32: return has_l
  if n >= 16: return (up and lo) or (dig and has_l)
  if n >= 8: return (in_up and lo) or (dig and has_l)
  return n % 4 == 0 and up and lo and dig

def _classify_pem_line(raw: str) -> int:
  s = raw.replace("\x00", "").strip()
  if not s: return _PEM_BLANK
  if ":" in s:
    k, v = s.split(":", 1)
    if v.strip() and k.strip().lower() in _PEM_HEADER_KEYS: return _PEM_HEADER
  if _is_strong_pem_b64(s): return _PEM_BASE64
  if 4 <= len(s) <= 76 and _is_valid_b64(s):
    up, lo, _, _, _, dig, plus, slash, eq, up_after = _scan_b64_flags(s)
    has_l = up or lo
    if s[0] == "/":
      if eq and (has_l or dig): return _PEM_SHORT_TAIL
      if up and lo and dig and (s.count("/") == 1 or plus or (len(s) >= 16 and up_after)): return _PEM_SHORT_TAIL
    elif not (slash and (not has_l or (not up and s.count("/") >= 2))): return _PEM_SHORT_TAIL
  return _PEM_NONE

def _scan_orphan_pem_tail_idx(prev_lines: list[tuple[int, str]]) -> int:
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

def _has_matching_non_private_pem_open(s: str, c_start: int, c_end: int, min_offset: int) -> bool:
  tok = s[c_start:c_end]
  if KEY_BLOCK_CLOSE_RE.fullmatch(tok): return False
  up = tok.upper()
  if not up.startswith(_PEM_END.upper()) or not up.endswith(_PEM_DASHES) or c_start <= min_offset: return False
  label = up[len(_PEM_END):-len(_PEM_DASHES)].strip()
  return bool(label and _PRIV_KEY_LABEL not in label and (_PEM_BEG + " " + label + _PEM_DASHES).upper() in s[max(0, min_offset):c_start].upper())

def _prefixed_pem_line_start(seg: str) -> tuple[int, int]:
  eq_end = len(seg.rstrip(" \t\r\x00").rstrip("="))
  for delim in ('"', "'", ":", "="):
    idx = seg.rfind(delim, 0, eq_end if delim == "=" else len(seg))
    if idx >= 0:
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

def _orphan_pem_escaped_nl_start(s: str, m_start: int, min_offset: int) -> int:
  parts = s[min_offset:m_start].split("\\n")
  if len(parts) <= 1: return m_start
  prev_lines: list[tuple[int, str]] = []
  off = min_offset
  for seg in parts[:-1]: prev_lines.append((off, seg[:-2] if seg.endswith("\\r") else seg)); off += len(seg) + 2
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

def _orphan_pem_span_start(s: str, m_start: int, min_offset: int) -> int:
  nl = s.rfind("\n", min_offset, m_start)
  line_start = min_offset if nl < 0 else nl + 1
  prev_lines: list[tuple[int, str]] = []
  end = line_start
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

def _find_pem_spans(s: str) -> list[tuple[int, int]]:
  if _PEM_DASHES not in s and "key" not in s.lower(): return []
  spans: list[tuple[int, int]] = []
  pos, n = 0, len(s)
  while pos < n:
    m_open = KEY_BLOCK_OPEN_RE.search(s, pos)
    orphan_min = pos
    for c_start, c_end in _find_orphan_close_matches(s, pos, m_open.start() if m_open is not None else n):
      if not _has_matching_non_private_pem_open(s, c_start, c_end, orphan_min): spans.append((_orphan_pem_span_start(s, c_start, orphan_min), c_end))
      orphan_min = c_end
    if m_open is None: break
    m_close = KEY_BLOCK_CLOSE_RE.search(s, m_open.end())
    end = m_close.end() if m_close is not None else n
    spans.append((m_open.start(), end))
    pos = end
  return spans

def _apply_redaction_spans(s: str, spans: list[tuple[int, int]]) -> str:
  if not spans: return s
  merged: list[tuple[int, int]] = []
  for start, end in sorted(spans):
    if merged and start <= merged[-1][1]: merged[-1] = (merged[-1][0], max(merged[-1][1], end))
    else: merged.append((start, end))
  out: list[str] = []
  pos = 0
  for start, end in merged: out.extend((s[pos:start], "[REDACTED]")); pos = end
  out.append(s[pos:])
  return "".join(out)

def _pat_may_match(pat: re.Pattern[str], text: str, low_cache: list[str | None]) -> bool:
  spec = _PAT_PREFILTER.get(pat)
  if spec is None: return True
  needles, ci = spec
  if not ci: return any(n in text for n in needles)
  if low_cache[0] is None: low_cache[0] = text.lower()
  return any(n in low_cache[0] for n in needles)

def _find_secret_spans(s: str, patterns: list[re.Pattern[str]]) -> list[tuple[int, int]]:
  spans = _find_pem_spans(s) + _find_cred_assign_spans(s) + _find_auth_spans(s) + _find_kv_auth_spans(s) + _find_cli_flag_secret_spans(s)
  low_cache: list[str | None] = [None]
  for pat in patterns:
    if _pat_may_match(pat, s, low_cache):
      spans.extend((m.start(), m.end()) for m in pat.finditer(s) if m.start() < m.end())
  return spans

def redact_key_blocks(text: str) -> str:
  """Linear state-machine redactor for PEM/PGP key blocks and orphan PEM tails."""
  spans = _find_pem_spans(text)
  return _apply_redaction_spans(text, spans) if spans else text


def _read_regular_file_nofollow(
    raw_file: str,
    flag_name: str,
    max_bytes: int | None = None,
) -> tuple[bytes | None, Path | None, str | None]:
  rp, exp_err = _expand_tilde(raw_file)
  if exp_err or rp is None:
    return None, None, f"Invalid {flag_name} {raw_file!r}: {exp_err}"
  try:
    bad_sym = _find_symlink_component(rp)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid {flag_name} {raw_file!r}: {exc}"
  if bad_sym is not None:
    return None, None, f"Refusing symlinked {flag_name} or ancestor: {bad_sym}"
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(rp), flags)
  except OSError as exc:
    return None, None, f"Cannot read {flag_name} {raw_file!r}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, None, f"{flag_name} is not a regular file: {raw_file!r}"
    if max_bytes is not None and st.st_size > max_bytes:
      return None, None, f"{flag_name} exceeds {max_bytes} byte limit ({st.st_size} bytes)"
    chunks: list[bytes] = []
    total = 0
    while True:
      chunk = os.read(fd, 8192)
      if not chunk:
        break
      total += len(chunk)
      if max_bytes is not None and total > max_bytes:
        return None, None, f"{flag_name} exceeds {max_bytes} byte limit"
      chunks.append(chunk)
    return b"".join(chunks), rp.resolve(), None
  except OSError as exc:
    return None, None, f"Cannot read {flag_name} {raw_file!r}: {exc}"
  finally:
    os.close(fd)


def _read_stdin_bounded() -> tuple[str | None, str | None]:
  chunks: list[bytes] = []
  total = 0
  buf = getattr(sys.stdin, "buffer", None)
  try:
    while True:
      raw_chunk = buf.read(_READ_CHUNK_BYTES) if buf is not None else sys.stdin.read(_READ_CHUNK_BYTES)
      if not raw_chunk: break
      chunk = raw_chunk if isinstance(raw_chunk, bytes) else raw_chunk.encode("utf-8", errors="replace")
      total += len(chunk)
      if total > MAX_PAYLOAD_BYTES: return None, f"Stdin payload exceeds {MAX_PAYLOAD_BYTES} byte cap"
      chunks.append(chunk)
  except OSError as exc: return None, f"Cannot read stdin: {exc}"
  return b"".join(chunks).decode("utf-8", errors="replace"), None

def _read_payload(input_file: str | None) -> tuple[str | None, str | None]:
  if input_file is None: return _read_stdin_bounded()
  raw_path, exp_err = _expand_tilde(input_file)
  if exp_err or raw_path is None: return None, f"Invalid --input-file {input_file!r}: {exp_err}"
  try: bad_sym = _find_symlink_component(raw_path)
  except (OSError, ValueError, RuntimeError) as exc: return None, f"Invalid --input-file {input_file!r}: {exc}"
  if bad_sym is not None: return None, f"Refusing symlinked --input-file or ancestor: {bad_sym}"
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try: fd = os.open(str(raw_path), flags)
  except OSError as exc: return None, f"Cannot open --input-file {input_file!r}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode): return None, f"--input-file is not a regular file: {input_file!r}"
    if st.st_size > MAX_PAYLOAD_BYTES: return None, f"--input-file exceeds {MAX_PAYLOAD_BYTES} byte cap"
    chunks: list[bytes] = []
    total = 0
    while True:
      chunk = os.read(fd, _READ_CHUNK_BYTES)
      if not chunk: break
      total += len(chunk)
      if total > MAX_PAYLOAD_BYTES: return None, f"--input-file exceeds {MAX_PAYLOAD_BYTES} byte cap"
      chunks.append(chunk)
    return b"".join(chunks).decode("utf-8", errors="replace"), None
  except OSError as exc: return None, f"Cannot read --input-file {input_file!r}: {exc}"
  finally: os.close(fd)


def load_patterns(redact_file: str | None) -> tuple[list[re.Pattern[str]], str | None]:
  patterns = list(BUILTIN_REDACT_PATTERNS)
  if redact_file is None:
    return patterns, None
  raw_bytes, _, read_err = _read_regular_file_nofollow(
      redact_file, "--redact-file", max_bytes=MAX_REDACT_FILE_BYTES
  )
  if read_err or raw_bytes is None:
    return [], read_err or f"Cannot read --redact-file {redact_file!r}"
  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return [], f"--redact-file exceeds {MAX_REDACT_LINES} line limit ({len(lines)} lines)"
  for idx, raw_line in enumerate(lines, start=1):
    if len(raw_line) > MAX_REDACT_LINE_LEN:
      return [], f"--redact-file line {idx} exceeds {MAX_REDACT_LINE_LEN} char limit"
    line = raw_line.strip()
    if not line or line.startswith("#"):
      continue
    patterns.append(re.compile(re.escape(line)))
  return patterns, None


def redact_text(text: str, patterns: list[re.Pattern[str]]) -> str:
  out = redact_key_blocks(text)
  spans = _find_cred_assign_spans(out) + _find_auth_spans(out) + _find_kv_auth_spans(out) + _find_cli_flag_secret_spans(out)
  low_cache: list[str | None] = [None]
  for pat in patterns:
    if _pat_may_match(pat, out, low_cache):
      spans.extend((m.start(), m.end()) for m in pat.finditer(out) if m.start() < m.end())
  if "\x00" in out:
    idx_map = [i for i, ch in enumerate(out) if ch != "\x00"]
    nul_stripped = "".join(out[i] for i in idx_map)
    spans.extend((idx_map[s], idx_map[e - 1] + 1) for s, e in _find_secret_spans(nul_stripped, patterns) if s < e <= len(idx_map))
    spans.extend(_find_secret_spans(out.replace("\x00", " "), patterns))
  return _apply_redaction_spans(out, spans) if spans else out

def is_sensitive_unredacted_pair(key: Any, val: Any) -> bool:
  if not isinstance(key, str) or val is None or isinstance(val, bool) or val in ("", "[REDACTED]", [], (), {}):
    return False
  cands = (key, key.strip(), key.replace("\x00", ""), key.replace("\x00", "").strip(), key.replace("\x00", " ").strip()) if ("\x00" in key or key != key.strip()) else (key,)
  low = next((c.lower() for c in cands if c and SENSITIVE_KEY_RE.match(c)), "")
  if not low or low in _PROSE_COMPOUND_KEYS:
    return False
  if isinstance(val, str):
    return not ("api" not in low and _is_numeric_token_metric_key(low) and _is_json_metric_number(val))
  if isinstance(val, (int, float)):
    return not ("api" not in low and _is_numeric_token_metric_key(low) and _is_json_metric_number(str(val)))
  return True

def redact_obj(obj: Any, patterns: list[re.Pattern[str]]) -> Any:
  if isinstance(obj, str):
    return redact_text(obj, patterns)
  if not isinstance(obj, (list, tuple, dict)):
    return obj
  root_box: list[Any] = [None]
  stack: list[tuple[Any, Any, Any, bool, bool]] = [(root_box, 0, obj, False, False)]
  while stack:
    parent, slot, val, is_dict, raw_done = stack.pop()
    if raw_done:
      res: Any = val
    elif isinstance(val, str):
      res = redact_text(val, patterns)
    elif isinstance(val, (list, tuple)):
      res = [None] * len(val)
      for idx in range(len(val) - 1, -1, -1):
        stack.append((res, idx, val[idx], False, False))
    elif isinstance(val, dict):
      res = {}
      for k, v in reversed(list(val.items())):
        rk = redact_text(k, patterns) if isinstance(k, str) else k
        if is_sensitive_unredacted_pair(k, v):
          stack.append((res, rk, "[REDACTED]", True, True))
        else:
          stack.append((res, rk, v, True, False))
    else:
      res = val
    if is_dict:
      if slot in parent and type(parent[slot]) is int and type(res) is int:
        parent[slot] = parent[slot] + res
      else:
        parent[slot] = res
    else:
      parent[slot] = res
  return root_box[0]

def sanitize_header_value(value: str, patterns: list[re.Pattern[str]]) -> str:
  cleaned = re.sub(r"[\r\n\x00]+", " ", value).strip()
  return re.sub(r"[\r\n\x00]+", " ", redact_text(cleaned, patterns))

def _redact_state_payload(name: str, raw: str, patterns: list[re.Pattern[str]]) -> str:
  if name.lower().endswith(".json"):
    try: parsed = json.loads(raw); return json.dumps(redact_obj(parsed, patterns), indent=2) + "\n"
    except (ValueError, RecursionError): pass
  return redact_text(raw, patterns)


def validate_header_value(name: str, value: str) -> str | None:
  if "\r" in value or "\n" in value or "\x00" in value:
    return f"Invalid {name}: CR/LF/NUL control characters are forbidden in evidence headers"
  return None


def main() -> int:
  os.umask(0o077)
  parser = argparse.ArgumentParser(description="Save redacted evidence handle or state file")
  parser.add_argument("--state-dir", required=True)
  parser.add_argument("--root", required=True, help="Audited repository root for containment check")
  parser.add_argument("--id", default=None, dest="evidence_id", help="Evidence ID under evidence/<id>.txt")
  parser.add_argument("--write-state", default=None, help="State filename directly under state_dir (e.g. findings.json)")
  parser.add_argument("--authority", default=None, choices=sorted(VALID_AUTHORITIES))
  parser.add_argument("--kind", default="raw", choices=["raw", "summary"], help="Whether payload is verbatim raw output or a summary")
  parser.add_argument("--command", default=None)
  parser.add_argument("--head-sha", default="unknown")
  parser.add_argument("--redact-file", default=None, help="Optional file with one fixed literal per line to redact")
  parser.add_argument("--input-file", default=None, help="Read content from file instead of stdin")
  args = parser.parse_args()

  if bool(args.evidence_id) == bool(args.write_state):
    return _fail("Specify exactly one of --id or --write-state")

  patterns, pat_err = load_patterns(args.redact_file)
  if pat_err:
    return _fail(pat_err)

  root_path, root_err = _normalize_path(args.root)
  if root_err or root_path is None:
    return _fail(f"Invalid --root {args.root!r}: {root_err or 'invalid path'}", patterns)
  if not root_path.is_dir():
    return _fail(f"Repository root not found: {root_path}", patterns)
  state_dir, state_err = validate_state_dir(args.state_dir, root=root_path)
  if state_err or state_dir is None:
    return _fail(state_err or "Invalid --state-dir", patterns)

  if args.write_state:
    name = args.write_state.strip()
    if not SAFE_ID_RE.match(name) or ".." in name or "/" in name:
      return _fail(f"Invalid state filename: {name!r}", patterns)
  else:
    if not args.authority or not args.command:
      return _fail("--authority and --command are required with --id", patterns)
    if not SAFE_ID_RE.match(args.evidence_id) or ".." in args.evidence_id:
      return _fail(f"Invalid evidence_id: {args.evidence_id!r}", patterns)
    for field_name, field_val in (
        ("--id", args.evidence_id),
        ("--command", args.command),
        ("--head-sha", args.head_sha),
        ("--authority", args.authority),
        ("--kind", args.kind),
    ):
      herr = validate_header_value(field_name, field_val)
      if herr:
        return _fail(herr, patterns)

  raw, read_err = _read_payload(args.input_file)
  if read_err or raw is None:
    return _fail(read_err or "Failed to read input payload", patterns)

  if args.write_state:
    raw = _redact_state_payload(args.write_state.strip(), raw, patterns)
  else:
    raw = redact_text(raw, patterns)

  try:
    ensure_private_dir(state_dir)
    if args.write_state:
      name = args.write_state.strip()
      raw_out = state_dir / name
      if raw_out.is_symlink():
        return _fail(f"Refusing symlinked state file: {raw_out}", patterns)
      out_path = raw_out.resolve()
      out_path.relative_to(state_dir)
      nbytes = write_private_file(out_path, raw)
      print(json.dumps({"state_file": name, "path": str(out_path), "bytes": nbytes}))
      return 0

    ev_dir = state_dir / "evidence"
    ensure_private_dir(ev_dir)
    raw_out = ev_dir / f"{args.evidence_id}.txt"
    if raw_out.is_symlink():
      return _fail(f"Refusing symlinked evidence file: {raw_out}", patterns)
    out_path = raw_out.resolve()
    out_path.relative_to(ev_dir.resolve())
    safe_id = sanitize_header_value(args.evidence_id, patterns)
    safe_kind = sanitize_header_value(args.kind, patterns)
    safe_auth = sanitize_header_value(args.authority, patterns)
    safe_cmd = sanitize_header_value(args.command, patterns)
    safe_sha = sanitize_header_value(args.head_sha, patterns)
    header = (
        f"evidence_id: {safe_id}\n"
        f"evidence_kind: {safe_kind}\n"
        f"authority: {safe_auth}\n"
        f"head_sha: {safe_sha}\n"
        f"command: {safe_cmd}\n"
        f"captured_at: {datetime.now(timezone.utc).isoformat()}\n"
        "---\n"
    )
    nbytes = write_private_file(out_path, header + raw)
  except (OSError, ValueError) as exc:
    return _fail(f"Failed writing output safely: {exc}", patterns)

  print(json.dumps({
      "evidence_id": args.evidence_id,
      "evidence_kind": args.kind,
      "authority": args.authority,
      "path": str(out_path),
      "bytes": nbytes,
  }))
  return 0


if __name__ == "__main__":
  sys.exit(main())
