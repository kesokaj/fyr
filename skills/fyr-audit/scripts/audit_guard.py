#!/usr/bin/env python3
"""Shared ADR-505 confinement, hardened git, redaction, and private IO guards."""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import os
import re
import secrets
import shutil
import stat
import subprocess
from pathlib import Path
from typing import Any

MAX_REDACT_FILE_BYTES = 64 * 1024
MAX_REDACT_LINES = 200
MAX_REDACT_LINE_CHARS = 512

_PEM_BEG = "-----BEG" + "IN "
_PEM_END = "-----E" + "ND "
_PRIV_KEY = "PRIV" + "ATE KEY"

KEY_BLOCK_OPEN_RE = re.compile(
    _PEM_BEG + r"(?:(?:[A-Z0-9 ]+ )?" + _PRIV_KEY + r"(?: BLOCK)?)" + r"-----"
)
KEY_BLOCK_CLOSE_RE = re.compile(
    _PEM_END + r"(?:(?:[A-Z0-9 ]+ )?" + _PRIV_KEY + r"(?: BLOCK)?)" + r"-----"
)

_ASSIGN_KEY = (
    r"(?:[A-Za-z0-9_]*_)?"
    + r"(?:pass" + r"(?:word|wd|phrase)"
    + r"|api[_-]?" + r"key"
    + r"|tok" + r"en"
    + r"|(?:client_|app_)?" + r"sec" + r"ret"
    + r"|p" + r"wd)"
)
SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:"
    + _ASSIGN_KEY
    + r"|(?:[A-Za-z0-9_]*_)?(?:auth" + r"(?:orization)?|priv" + r"ate[_-]?key))$"
)

BUILTIN_REDACT_PATTERNS: list[re.Pattern[str]] = [
    re.compile(r"\bAI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(r"\bya" + r"29\.[0-9A-Za-z\-_.]{10,}"),
    re.compile(r"\bgh" + r"[pousr]_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bgithub_" + r"pat_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bgl" + r"pat-[A-Za-z0-9\-_]{15,}\b"),
    re.compile(r"\bxo" + r"x[baprs]-[A-Za-z0-9\-]{10,}\b"),
    re.compile(r"\bsk" + r"-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(r"\b(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"),
    re.compile(
        r"(?i)\bauth" + r"orization[\"']?\s*[:=]\s*[\"']?bear"
        + r"er\s+(?!\[REDACTED\](?![^\s,;\"']))(?:\[REDACTED\])?[A-Za-z0-9._\-~+/]+=*"
    ),
    re.compile(r"\bey" + r"J[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{3,}\.[A-Za-z0-9_\-]{8,}"),
    re.compile(
        r"[A-Za-z][A-Za-z0-9+.\-]*:"
        + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"
    ),
    re.compile(
        r"(?i)(?<![A-Za-z0-9_])"
        + _ASSIGN_KEY
        + r"\s*=\s*(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        + r"(?:\"[^\"\n]{3,}\"|'[^'\n]{3,}'|(?:\[REDACTED\])?(?!(?:true|false|null|none)\b)[A-Za-z0-9._\-+/@]{4,})"
    ),
    re.compile(
        r"(?i)(?<![A-Za-z0-9_])[\"']"
        + _ASSIGN_KEY
        + r"[\"']\s*:\s*[\"'](?!\[REDACTED\][\"'])[^\"'\n]{4,}[\"']"
    ),
]

GITLEAKS_EXTRA_PATTERNS: list[re.Pattern[str]] = [
    re.compile(r"(?im)^(\s*(?:Finding|Sec" + r"ret)\s*:\s*).+$"),
]


def redact_key_blocks(text: str) -> str:
  """Linear state-machine redactor for PEM and PGP key blocks (no quadratic regex)."""
  if "-----" not in text:
    return text
  out: list[str] = []
  in_block = False
  for line in text.splitlines(keepends=True):
    eol = "\r\n" if line.endswith("\r\n") else ("\n" if line.endswith("\n") else "")
    body = line[:-len(eol)] if eol else line
    pos = 0
    parts: list[str] = []
    while pos < len(body):
      if in_block:
        m_end = KEY_BLOCK_CLOSE_RE.search(body, pos)
        if not m_end:
          break
        in_block = False
        pos = m_end.end()
        continue
      m_beg = KEY_BLOCK_OPEN_RE.search(body, pos)
      if not m_beg:
        parts.append(body[pos:])
        break
      if m_beg.start() > pos:
        parts.append(body[pos:m_beg.start()])
      parts.append("[REDACTED]")
      in_block = True
      pos = m_beg.end()
    if parts:
      out.append("".join(parts) + eol)
    elif not in_block and not body:
      out.append(eol)
  return KEY_BLOCK_CLOSE_RE.sub("[REDACTED]", "".join(out))


def redact_text(text: str, patterns: list[re.Pattern[str]]) -> str:
  out = redact_key_blocks(text)
  for pat in patterns:
    out = pat.sub("[REDACTED]", out)
  return out


def redact_obj(obj: Any, patterns: list[re.Pattern[str]]) -> Any:
  if isinstance(obj, str):
    return redact_text(obj, patterns)
  if isinstance(obj, list):
    return [redact_obj(item, patterns) for item in obj]
  if isinstance(obj, tuple):
    return [redact_obj(item, patterns) for item in obj]
  if isinstance(obj, dict):
    out: dict[Any, Any] = {}
    for k, v in obj.items():
      rk = redact_text(k, patterns) if isinstance(k, str) else k
      if (
          isinstance(k, str)
          and SENSITIVE_KEY_RE.match(k)
          and isinstance(v, str)
          and v
          and v != "[REDACTED]"
      ):
        rv: Any = "[REDACTED]"
      else:
        rv = redact_obj(v, patterns)
      if rk in out and type(out[rk]) is int and type(rv) is int:
        out[rk] = out[rk] + rv
      else:
        out[rk] = rv
    return out
  return obj


def find_secret_matches(text: str, patterns: list[re.Pattern[str]]) -> list[int]:
  variants = (
      [text, text.replace("\x00", ""), text.replace("\x00", " ")]
      if "\x00" in text
      else [text]
  )
  hits: list[int] = []
  if any(
      "-----" in v and (KEY_BLOCK_OPEN_RE.search(v) or KEY_BLOCK_CLOSE_RE.search(v))
      for v in variants
  ):
    hits.append(1)
  for idx, pat in enumerate(patterns, start=2):
    if any(pat.search(v) for v in variants):
      hits.append(idx)
  return hits


def validate_header_field(name: str, value: str) -> str | None:
  if "\r" in value or "\n" in value or "\x00" in value:
    return f"Header field {name!r} must not contain CR, LF, or NUL"
  return None


def sanitize_header_value(value: str, patterns: list[re.Pattern[str]]) -> str:
  cleaned = re.sub(r"[\r\n\x00]+", " ", value).strip()
  return re.sub(r"[\r\n\x00]+", " ", redact_text(cleaned, patterns))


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


def resolve_root_dir(raw_root: str) -> tuple[Path | None, str | None]:
  resolved, err = _normalize_path(raw_root)
  if err or resolved is None:
    return None, f"Invalid --root {raw_root!r}: {err}"
  return resolved, None


def resolve_home_dir(raw_home: str | None) -> tuple[Path | None, str | None]:
  if raw_home is not None:
    resolved, err = _normalize_path(raw_home, reject_leading_dash=True)
    if err or resolved is None:
      return None, f"Invalid --home {raw_home!r}: {err}"
  else:
    env_home, err = _valid_env_home()
    if err or env_home is None:
      return None, f"Invalid --home: {err}"
    resolved, err = _normalize_path(env_home, reject_leading_dash=True)
    if err or resolved is None:
      return None, f"Invalid --home: {err}"
  if resolved == Path(resolved.anchor):
    label = f"Invalid --home {raw_home!r}" if raw_home is not None else "Invalid --home"
    return None, f"{label}: cannot be filesystem root"
  return resolved, None


def _read_redact_file_bytes(raw_path: Path, label: str) -> tuple[bytes | None, str | None]:
  sym_err = reject_symlink_components(raw_path)
  if sym_err:
    return None, sym_err
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(raw_path), flags)
  except OSError as exc:
    return None, f"Cannot open --redact-file {label!r}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, f"--redact-file is not a regular file: {label!r}"
    if st.st_size > MAX_REDACT_FILE_BYTES:
      return None, f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte cap"
    chunks: list[bytes] = []
    total = 0
    while True:
      chunk = os.read(fd, 8192)
      if not chunk:
        break
      total += len(chunk)
      if total > MAX_REDACT_FILE_BYTES:
        return None, f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte cap"
      chunks.append(chunk)
    return b"".join(chunks), None
  except OSError as exc:
    return None, f"Cannot read --redact-file {label!r}: {exc}"
  finally:
    os.close(fd)


def load_redact_patterns(
    redact_file: str | None,
) -> tuple[list[re.Pattern[str]] | None, Path | None, str | None]:
  """Load built-in patterns plus literal-escaped entries from --redact-file."""
  patterns = list(BUILTIN_REDACT_PATTERNS)
  if redact_file is None:
    return patterns, None, None
  raw_path, exp_err = _expand_tilde(redact_file)
  if exp_err or raw_path is None:
    return None, None, f"Invalid --redact-file {redact_file!r}: {exp_err}"
  try:
    raw_bytes, read_err = _read_redact_file_bytes(raw_path, redact_file)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid --redact-file {redact_file!r}: {exc}"
  if read_err or raw_bytes is None:
    return None, None, read_err or "Cannot read --redact-file"

  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return None, None, f"--redact-file exceeds {MAX_REDACT_LINES} line cap"
  for lineno, line in enumerate(lines, start=1):
    if len(line) > MAX_REDACT_LINE_CHARS:
      return None, None, f"--redact-file line {lineno} exceeds {MAX_REDACT_LINE_CHARS} char cap"
    entry = line.strip()
    if not entry or entry.startswith("#"):
      continue
    patterns.append(re.compile(re.escape(entry)))
  try:
    resolved = raw_path.resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid --redact-file {redact_file!r}: {exc}"
  return patterns, resolved, None


def _hardened_git_env() -> dict[str, str]:
  env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
  env["GIT_CONFIG_GLOBAL"] = os.devnull
  env["GIT_CONFIG_NOSYSTEM"] = "1"
  env["GIT_TERMINAL_PROMPT"] = "0"
  env["GIT_NO_LAZY_FETCH"] = "1"
  return env


def find_git_ancestor(cwd: Path) -> Path | None:
  cur = cwd.resolve()
  for _ in range(64):
    if (cur / ".git").exists():
      return cur
    if cur.parent == cur:
      break
    cur = cur.parent
  return None


def _resolve_git_bin(
    cwd: Path, git_top: Path | None = None
) -> tuple[str | None, str | None]:
  effective_top = git_top if git_top is not None else find_git_ancestor(cwd)
  git_bin, in_repo = resolve_external_tool("git", cwd, effective_top)
  if git_bin:
    return git_bin, None
  if in_repo:
    return None, "Refusing repo-local git binary"
  return None, "git executable not found on PATH"


def _discover_git_filter_overrides(
    git_bin: str, cwd: Path, env: dict[str, str], timeout: int
) -> tuple[list[str] | None, int, str]:
  cfg_cmd = [
      git_bin, "--no-optional-locks", "config", "--includes",
      "--name-only", "-z", "--get-regexp", r"^filter\..*\.(clean|smudge|process)$",
  ]
  try:
    proc = subprocess.run(
        cfg_cmd, cwd=str(cwd), capture_output=True, encoding="utf-8",
        errors="replace", timeout=timeout, check=False, env=env,
    )
  except subprocess.TimeoutExpired:
    return None, 124, f"Timed out discovering git filters after {timeout}s"
  except OSError as exc:
    return None, 127, str(exc)
  if proc.returncode == 1:
    return [], 0, ""
  if proc.returncode != 0:
    return None, proc.returncode, (
        f"git filter config discovery failed (rc={proc.returncode}): {proc.stderr.strip()}"
    )
  overrides: list[str] = []
  seen_keys: set[str] = set()
  seen_prefixes: set[str] = set()
  for key in (entry.strip() for entry in proc.stdout.split("\x00") if entry.strip()):
    if "=" in key or "\n" in key or "\r" in key:
      return None, 128, f"Refusing unsafe git filter config key: {key!r}"
    if key not in seen_keys:
      seen_keys.add(key)
      overrides.extend(["-c", f"{key}="])
    prefix = key.rsplit(".", 1)[0]
    if prefix not in seen_prefixes:
      seen_prefixes.add(prefix)
      overrides.extend(["-c", f"{prefix}.required=false"])
  return overrides, 0, ""


def git_run(
    args: list[str],
    cwd: Path,
    timeout: int = 25,
    git_top: Path | None = None,
) -> tuple[int, str, str]:
  """Run git with stripped GIT_* env, external binary, and neutralized filters."""
  git_bin, bin_err = _resolve_git_bin(cwd, git_top=git_top)
  if bin_err or not git_bin:
    return 127, "", bin_err or "git executable not found"
  env = _hardened_git_env()
  safe_args = list(args)
  if safe_args and safe_args[0] == "diff":
    extras: list[str] = []
    if "--no-ext-diff" not in safe_args:
      extras.append("--no-ext-diff")
    if "--no-textconv" not in safe_args:
      extras.append("--no-textconv")
    if extras:
      safe_args = ["diff", *extras, *safe_args[1:]]
  filter_overrides: list[str] = []
  if safe_args and safe_args[0] not in {"config", "rev-parse"}:
    discovered, d_rc, d_err = _discover_git_filter_overrides(git_bin, cwd, env, timeout)
    if discovered is None:
      return d_rc, "", d_err
    filter_overrides = discovered
  cmd = [
      git_bin,
      "--no-optional-locks",
      "-c", "core.fsmonitor=false",
      "-c", "diff.external=",
      "-c", "core.hooksPath=/dev/null",
      "-c", "log.showSignature=false",
      "-c", "core.pager=cat",
      "-c", "status.submoduleSummary=false",
      "-c", "diff.ignoreSubmodules=all",
      *filter_overrides,
      *safe_args,
  ]
  try:
    proc = subprocess.run(
        cmd,
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=env,
    )
    return proc.returncode, proc.stdout, proc.stderr
  except subprocess.TimeoutExpired:
    return 124, "", f"Timed out after {timeout}s"
  except OSError as exc:
    return 127, "", str(exc)


def detect_git_top(root: Path) -> Path | None:
  rc, out, _ = git_run(["rev-parse", "--show-toplevel"], root, timeout=15)
  top = out.rstrip("\r\n")
  if rc == 0 and top:
    return Path(top).resolve()
  return None


def _is_relative_to(path: Path, base: Path) -> bool:
  try:
    path.relative_to(base)
    return True
  except ValueError:
    return False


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


def reject_symlink_components(raw_path: Path) -> str | None:
  os_allowed = _os_ancestor_symlinks()
  full = raw_path if raw_path.is_absolute() else (Path.cwd() / raw_path)
  parts = full.parts
  if not parts:
    return f"Invalid path: {raw_path}"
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
      return f"Refusing symlinked path component: {cur}"
  if cur.is_symlink():
    return f"Refusing symlinked path: {cur}"
  return None


def _check_home_confinement(
    state_dir: Path, base_home: Path, allow_audit_subdir: bool, label: str
) -> str | None:
  if _is_relative_to(base_home, state_dir):
    return f"Refusing --state-dir equal to or ancestor of {label} directory: {state_dir}"
  raw_fyr_cfg = base_home / ".config" / "fyr"
  raw_audit = raw_fyr_cfg / "audit"
  fyr_cfg = raw_fyr_cfg.resolve()
  if _is_relative_to(fyr_cfg, state_dir) or _is_relative_to(raw_fyr_cfg, state_dir):
    return f"Refusing --state-dir equal to or ancestor of {label} fyr config directory: {state_dir}"
  if _is_relative_to(state_dir, fyr_cfg):
    rel = state_dir.relative_to(fyr_cfg)
    if not allow_audit_subdir:
      return f"Refusing --state-dir inside {label} fyr config directory: {state_dir}"
    if raw_fyr_cfg.is_symlink() or raw_audit.is_symlink():
      return f"Refusing --state-dir inside {label} fyr config while audit/ is a symlink: {state_dir}"
    if len(rel.parts) != 2 or rel.parts[0] != "audit":
      return (
          f"Refusing --state-dir under fyr config outside audit/<subdir>: {state_dir}"
      )
  for raw_dir, desc in (
      (base_home / ".gemini", ".gemini directory"),
      (base_home / ".config" / "sh-agent", "legacy config directory"),
  ):
    resolved_dir = raw_dir.resolve()
    if (
        _is_relative_to(state_dir, resolved_dir)
        or _is_relative_to(resolved_dir, state_dir)
        or _is_relative_to(raw_dir, state_dir)
    ):
      return f"Refusing --state-dir targeting or enclosing {label} {desc}: {state_dir}"
  return None


def _check_repo_confinement(state_dir: Path, root: Path | None, git_top: Path | None) -> str | None:
  bases: list[Path] = []
  if root is not None:
    resolved_root = root.resolve()
    bases.append(resolved_root)
    if git_top is None and resolved_root.is_dir():
      git_top = detect_git_top(resolved_root) or find_git_ancestor(resolved_root)
  if git_top is not None:
    resolved_top = git_top.resolve()
    if resolved_top not in bases:
      bases.append(resolved_top)
  for base in bases:
    if _is_relative_to(state_dir, base):
      return f"Refusing --state-dir inside audited repository: {state_dir} is inside {base}"
    if _is_relative_to(base, state_dir):
      return f"Refusing --state-dir enclosing audited repository: {state_dir} is an ancestor of {base}"
  return None


def validate_state_dir(
    raw_state_dir: str,
    home_dir: Path,
    root: Path | None,
    git_top: Path | None = None,
    explicit_home: bool = False,
) -> tuple[Path | None, str | None]:
  raw_path, exp_err = _expand_tilde(raw_state_dir)
  if exp_err or raw_path is None:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exp_err}"
  try:
    sym_err = reject_symlink_components(raw_path)
    if sym_err:
      return None, sym_err
    state_dir = raw_path.resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"
  if state_dir == state_dir.parent:
    return None, f"Refusing filesystem root as --state-dir: {state_dir}"

  repo_err = _check_repo_confinement(state_dir, root, git_top)
  if repo_err:
    return None, repo_err

  home_resolved = home_dir.resolve()
  env_home_raw = os.environ.get("HOME", "")
  if env_home_raw and _has_control_chars(env_home_raw):
    return None, "Invalid HOME environment variable"
  try:
    real_home = Path.home().resolve()
  except (OSError, ValueError, RuntimeError):
    return None, "Unable to resolve real HOME directory"
  err = _check_home_confinement(state_dir, home_resolved, allow_audit_subdir=True, label="home")
  if err:
    return None, err
  if home_resolved != real_home:
    err = _check_home_confinement(
        state_dir, real_home, allow_audit_subdir=not explicit_home, label="real-home"
    )
    if err:
      return None, err
  return state_dir, None


def ensure_secure_dir(path: Path) -> str | None:
  sym_err = reject_symlink_components(path)
  if sym_err:
    return sym_err
  missing: list[Path] = []
  cur = path
  while not cur.exists() and not cur.is_symlink():
    missing.append(cur)
    if cur.parent == cur:
      break
    cur = cur.parent
  if cur.is_symlink():
    return f"Refusing symlinked directory component: {cur}"
  for d in reversed(missing):
    try:
      os.mkdir(d, 0o700)
    except FileExistsError:
      pass
    except OSError as exc:
      return f"Cannot create directory {d}: {exc}"
  flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
  try:
    fd = os.open(str(path), flags)
  except OSError as exc:
    return f"Refusing non-directory or symlinked path {path}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISDIR(st.st_mode):
      return f"Path is not a directory: {path}"
    if hasattr(os, "fchmod"):
      os.fchmod(fd, 0o700)
    else:
      os.chmod(path, 0o700)
  except OSError as exc:
    return f"Cannot enforce 0700 on {path}: {exc}"
  finally:
    os.close(fd)
  return None


def _open_private_temp(path: Path) -> tuple[int, Path | None, str | None]:
  flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
  for _ in range(5):
    cand = path.parent / f".{path.name}.tmp.{os.getpid()}.{secrets.token_hex(6)}"
    try:
      return os.open(str(cand), flags, 0o600), cand, None
    except FileExistsError:
      continue
    except OSError as exc:
      return -1, None, f"Cannot create temp file for {path}: {exc}"
  return -1, None, f"Cannot allocate unique temp file for {path}"


def write_private_text(path: Path, content: str) -> tuple[int, str | None]:
  sym_err = reject_symlink_components(path)
  if sym_err:
    return 0, sym_err
  fd, tmp_path, open_err = _open_private_temp(path)
  if open_err or fd < 0 or tmp_path is None:
    return 0, open_err or f"Cannot open temp file for {path}"
  try:
    try:
      if hasattr(os, "fchmod"):
        os.fchmod(fd, 0o600)
      data = content.encode("utf-8", errors="replace")
      view = memoryview(data)
      written = 0
      while written < len(data):
        n = os.write(fd, view[written:])
        if n <= 0:
          return 0, f"Short write to {path}"
        written += n
      size = os.fstat(fd).st_size
    finally:
      os.close(fd)
      fd = -1
    try:
      st = os.lstat(path)
      if stat.S_ISLNK(st.st_mode):
        return 0, f"Refusing symlinked destination: {path}"
      if not stat.S_ISREG(st.st_mode):
        return 0, f"Refusing non-regular destination: {path}"
    except FileNotFoundError:
      pass
    os.replace(str(tmp_path), str(path))
    tmp_path = None
    return size, None
  except OSError as exc:
    return 0, f"Failed writing {path}: {exc}"
  finally:
    if tmp_path is not None:
      try:
        os.unlink(str(tmp_path))
      except OSError:
        pass


def read_private_nonbinary(path: Path) -> tuple[str | None, bool, str | None]:
  """Read a regular non-symlink file; returns (text, has_nul, error)."""
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(path), flags)
  except OSError as exc:
    return None, False, str(exc)
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, False, f"Not a regular file: {path}"
    chunks: list[bytes] = []
    while True:
      chunk = os.read(fd, 65536)
      if not chunk:
        break
      chunks.append(chunk)
    raw = b"".join(chunks)
  except OSError as exc:
    return None, False, str(exc)
  finally:
    os.close(fd)
  has_nul = b"\x00" in raw
  return raw.decode("utf-8", errors="replace"), has_nul, None


def is_inside_repo(bin_path: str, root: Path, git_top: Path | None) -> bool:
  if (
      not bin_path
      or _has_control_chars(bin_path)
      or bin_path.startswith("~")
      or not os.path.isabs(bin_path)
  ):
    return True
  norm_abs = os.path.abspath(bin_path)
  raw_abs = Path(norm_abs)
  try:
    resolved = Path(bin_path).resolve()
    resolved_norm = raw_abs.resolve()
    bases = [root.resolve(), Path(os.path.abspath(str(root)))]
    if git_top is not None:
      bases.extend([git_top.resolve(), Path(os.path.abspath(str(git_top)))])
  except (OSError, ValueError, RuntimeError):
    return True
  candidates = (resolved, raw_abs, resolved_norm)
  return any(
      _is_relative_to(cand, b) for cand in candidates for b in bases
  )


def resolve_external_tool(
    name: str, root: Path, git_top: Path | None
) -> tuple[str | None, bool]:
  """Resolve tool via PATH and refuse relative, tilde, control-char, or repo-local binaries."""
  found = shutil.which(name)
  if not found:
    return None, False
  if (
      _has_control_chars(found)
      or found.startswith("~")
      or not os.path.isabs(found)
      or is_inside_repo(found, root, git_top)
  ):
    return None, True
  return os.path.abspath(found), False
