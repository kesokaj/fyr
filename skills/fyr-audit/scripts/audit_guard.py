#!/usr/bin/env python3
"""Shared ADR-505 confinement, hardened git, redaction, and private IO guards."""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import os
import re
import shutil
import stat
import subprocess
import tempfile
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
    + r"|tok" + r"en)"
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
        + r"er\s+[A-Za-z0-9._\-~+/]+=*"
    ),
    re.compile(r"\bey" + r"J[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{3,}\.[A-Za-z0-9_\-]{8,}"),
    re.compile(r"[A-Za-z][A-Za-z0-9+.\-]*:" + r"//[^/\s:@\"'<>]*:[^/\s@\"'<>]+@"),
    re.compile(
        r"(?i)(?<![A-Za-z0-9_])"
        + _ASSIGN_KEY
        + r"\s*=\s*"
        + r"(?:\"[^\"\n]{3,}\"|'[^'\n]{3,}'|(?!(?:true|false|null|none)\b)[A-Za-z0-9._\-+/@]{4,})"
    ),
    re.compile(
        r"(?i)(?<![A-Za-z0-9_])[\"']"
        + _ASSIGN_KEY
        + r"[\"']\s*:\s*[\"'](?!\[REDACTED\])[^\"'\n]{4,}[\"']"
    ),
]

GITLEAKS_EXTRA_PATTERNS: list[re.Pattern[str]] = [
    re.compile(r"(?im)^(\s*(?:Finding|Sec" + r"ret)\s*:\s*).+$"),
]


def redact_key_blocks(text: str) -> str:
  """Linear line-state redactor for PEM and PGP key blocks (no quadratic regex)."""
  if "-----" not in text:
    return text
  out: list[str] = []
  in_block = False
  for line in text.splitlines(keepends=True):
    eol = "\r\n" if line.endswith("\r\n") else ("\n" if line.endswith("\n") else "")
    if in_block:
      if KEY_BLOCK_CLOSE_RE.search(line):
        in_block = False
      continue
    if KEY_BLOCK_OPEN_RE.search(line):
      out.append("[REDACTED]" + eol)
      if not KEY_BLOCK_CLOSE_RE.search(line):
        in_block = True
      continue
    out.append(line)
  return "".join(out)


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
    return {
        (redact_text(k, patterns) if isinstance(k, str) else k): redact_obj(v, patterns)
        for k, v in obj.items()
    }
  return obj


def find_secret_matches(text: str, patterns: list[re.Pattern[str]]) -> list[int]:
  hits: list[int] = []
  if "-----" in text and KEY_BLOCK_OPEN_RE.search(text):
    hits.append(1)
  for idx, pat in enumerate(patterns, start=2):
    if pat.search(text):
      hits.append(idx)
  return hits


def validate_header_field(name: str, value: str) -> str | None:
  if "\r" in value or "\n" in value or "\x00" in value:
    return f"Header field {name!r} must not contain CR, LF, or NUL"
  return None


def sanitize_header_value(value: str, patterns: list[re.Pattern[str]]) -> str:
  cleaned = re.sub(r"[\r\n\x00]+", " ", value).strip()
  return re.sub(r"[\r\n\x00]+", " ", redact_text(cleaned, patterns))


def _read_redact_file_bytes(raw_path: Path, label: str) -> tuple[bytes | None, str | None]:
  sym_err = reject_symlink_components(raw_path)
  if sym_err:
    return None, sym_err
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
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
  if not redact_file.strip():
    return None, None, "Empty --redact-file path"
  raw_path = Path(redact_file).expanduser()
  raw_bytes, read_err = _read_redact_file_bytes(raw_path, redact_file)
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
  return patterns, raw_path.resolve(), None


def git_run(args: list[str], cwd: Path, timeout: int = 25) -> tuple[int, str, str]:
  """Run git with stripped GIT_* env and hardened config flags."""
  env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
  env["GIT_TERMINAL_PROMPT"] = "0"
  env["GIT_NO_LAZY_FETCH"] = "1"
  safe_args = list(args)
  if safe_args and safe_args[0] == "diff":
    extras: list[str] = []
    if "--no-ext-diff" not in safe_args:
      extras.append("--no-ext-diff")
    if "--no-textconv" not in safe_args:
      extras.append("--no-textconv")
    if extras:
      safe_args = ["diff", *extras, *safe_args[1:]]
  cmd = [
      "git",
      "--no-optional-locks",
      "-c", "core.fsmonitor=false",
      "-c", "diff.external=",
      "-c", "core.hooksPath=/dev/null",
      "-c", "log.showSignature=false",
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
  if rc == 0 and out.strip():
    return Path(out.strip()).resolve()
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
  for base in (Path(tempfile.gettempdir()), Path.home(), Path.cwd()):
    if not base.is_absolute():
      continue
    cur = Path(base.anchor)
    for part in base.parts[1:]:
      cur = cur / part
      if cur.is_symlink():
        allowed.add(cur)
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
  fyr_cfg = (base_home / ".config" / "fyr").resolve()
  if _is_relative_to(state_dir, fyr_cfg):
    rel = state_dir.relative_to(fyr_cfg)
    if not allow_audit_subdir:
      return f"Refusing --state-dir inside {label} fyr config directory: {state_dir}"
    if len(rel.parts) < 2 or rel.parts[0] != "audit":
      return (
          f"Refusing --state-dir under fyr config outside audit/<subdir>: {state_dir}"
      )
  gemini_dir = (base_home / ".gemini").resolve()
  if _is_relative_to(state_dir, gemini_dir):
    return f"Refusing --state-dir targeting {label} .gemini directory: {state_dir}"
  old_cfg = (base_home / ".config" / "sh-agent").resolve()
  if _is_relative_to(state_dir, old_cfg):
    return f"Refusing --state-dir targeting {label} legacy config directory: {state_dir}"
  return None


def validate_state_dir(
    raw_state_dir: str,
    home_dir: Path,
    root: Path | None,
    git_top: Path | None = None,
    explicit_home: bool = False,
) -> tuple[Path | None, str | None]:
  if not raw_state_dir or not raw_state_dir.strip():
    return None, "Empty --state-dir"
  raw_path = Path(raw_state_dir).expanduser()
  sym_err = reject_symlink_components(raw_path)
  if sym_err:
    return None, sym_err
  state_dir = raw_path.resolve()

  bases: list[Path] = []
  if root is not None:
    resolved_root = root.resolve()
    bases.append(resolved_root)
    if git_top is None and resolved_root.is_dir():
      git_top = detect_git_top(resolved_root)
  if git_top is not None:
    resolved_top = git_top.resolve()
    if resolved_top not in bases:
      bases.append(resolved_top)
  for forbidden_base in bases:
    if _is_relative_to(state_dir, forbidden_base):
      return None, (
          f"Refusing --state-dir inside audited repository: "
          f"{state_dir} is inside {forbidden_base}"
      )

  home_resolved = home_dir.resolve()
  real_home = Path.home().resolve()
  err = _check_home_confinement(state_dir, home_resolved, allow_audit_subdir=True, label="home")
  if err:
    return None, err
  if explicit_home and home_resolved != real_home:
    err = _check_home_confinement(
        state_dir, real_home, allow_audit_subdir=False, label="real-home"
    )
    if err:
      return None, err
  elif home_resolved != real_home:
    err = _check_home_confinement(
        state_dir, real_home, allow_audit_subdir=True, label="real-home"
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


def write_private_text(path: Path, content: str) -> tuple[int, str | None]:
  flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | getattr(os, "O_NOFOLLOW", 0)
  try:
    fd = os.open(str(path), flags, 0o600)
  except OSError as exc:
    return 0, f"Cannot open {path} for private write: {exc}"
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
    return os.fstat(fd).st_size, None
  except OSError as exc:
    return 0, f"Failed writing {path}: {exc}"
  finally:
    os.close(fd)


def read_private_nonbinary(path: Path) -> tuple[str | None, bool, str | None]:
  """Read a regular non-symlink file; returns (text, is_binary, error)."""
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
  try:
    fd = os.open(str(path), flags)
  except OSError as exc:
    return None, False, str(exc)
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, True, None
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
  if b"\x00" in raw[:8192]:
    return None, True, None
  return raw.decode("utf-8", errors="replace"), False, None


def is_inside_repo(bin_path: str, root: Path, git_top: Path | None) -> bool:
  resolved = Path(bin_path).resolve()
  bases = [root.resolve()]
  if git_top is not None:
    bases.append(git_top.resolve())
  return any(_is_relative_to(resolved, b) for b in bases)


def resolve_external_tool(
    name: str, root: Path, git_top: Path | None
) -> tuple[str | None, bool]:
  """Resolve tool via PATH and refuse binaries inside root or git_top."""
  found = shutil.which(name)
  if not found:
    return None, False
  if is_inside_repo(found, root, git_top):
    return None, True
  return found, False
