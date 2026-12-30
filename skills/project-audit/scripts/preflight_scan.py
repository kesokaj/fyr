#!/usr/bin/env python3
"""Deterministic, strictly read-only preflight scanner for project-audit.

Collects repository metrics, always-on AI context token budgets, file sprawl,
broken relative Markdown links, guardrail inventory, hygiene signals, additive
git deltas, read-only workspace fingerprints, and optional native static-tool
outputs saved as redacted evidence_id handles strictly outside the repo.
"""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import argparse
import hashlib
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
from urllib.parse import unquote

# In non-git mode, skip common generated/cache trees; in git mode skip only
# vendored/dependency directories so tracked build/dist/target code is visible.
NON_GIT_SKIP_DIRS = {
    ".git",
    "node_modules",
    "vendor",
    ".venv",
    "venv",
    "__pycache__",
    "dist",
    "build",
    "target",
    ".next",
    ".cache",
    "coverage",
}
GIT_SKIP_DIRS = {".git", "node_modules", "vendor"}

SOURCE_EXTS = {
    ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
    ".rs", ".java", ".kt", ".kts", ".rb", ".cs", ".cpp", ".cc", ".c",
    ".h", ".hpp", ".sh", ".bash", ".zsh", ".sql", ".html", ".css", ".scss",
    ".swift", ".php", ".dart", ".vue", ".svelte", ".ex", ".exs", ".scala",
    ".lua", ".zig", ".proto", ".graphql", ".gql", ".tf", ".hcl",
}

NON_SOURCE_COMMON_EXTS = {
    ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf",
    ".xml", ".csv", ".tsv", ".lock", ".sum", ".mod", ".png", ".jpg", ".jpeg",
    ".gif", ".webp", ".svg", ".ico", ".pdf", ".woff", ".woff2", ".ttf", ".zip",
    ".gz", ".tar", ".map", ".env", ".example", ".gitignore", ".dockerignore",
}

BINARY_MAGICS = (
    b"\x7fELF",            # ELF
    b"\xcf\xfa\xed\xfe",   # Mach-O 64 LE
    b"\xfe\xed\xfa\xcf",   # Mach-O 64 BE
    b"\xce\xfa\xed\xfe",   # Mach-O 32 LE
    b"\xca\xfe\xba\xbe",   # Mach-O universal
    b"MZ",                 # PE/COFF
)

TODO_RE = re.compile(r"\b(TODO|FIXME|HACK|XXX|NotImplementedError)\b")
PLACEHOLDER_ANGLE_RE = re.compile(r"<[^<>\s\x00]+>")
MD_REF_DEF_RE = re.compile(r"^\s*\[([^\]]+)\]:\s*(\S+)")
SHA_RE = re.compile(r"^[0-9a-fA-F]{7,64}\Z")
SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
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
GIT_FILTER_KEY_RE = r"^filter\..*\.(clean|smudge|process)$"
MAX_REDACT_FILE_BYTES = 64 * 1024
MAX_REDACT_LINES = 200
MAX_REDACT_LINE_LEN = 512

PEM_BEGIN_RE = re.compile(
    r"-----BEG" + r"IN (?:[A-Z0-9 ]+ )?PRIV" + r"ATE KEY(?: BLOCK)?-----"
)
PEM_END_RE = re.compile(
    r"-----E" + r"ND (?:[A-Z0-9 ]+ )?PRIV" + r"ATE KEY(?: BLOCK)?-----"
)
GITLEAKS_LINE_RE = re.compile(r"(?im)^(\s*(?:Finding|Sec" + r"ret)\s*:\s*).+$")
_JSON_KV_KEY = (
    r"(?:[A-Za-z0-9_]*_)?"
    + r"(?:"
    + r"pass" + r"(?:word|wd|phrase)"
    + r"|api[_-]?" + r"key"
    + r"|tok" + r"en"
    + r"|(?:client_|app_)?" + r"sec" + r"ret"
    + r"|p" + r"wd"
    + r")"
)
SENSITIVE_KEY_RE = re.compile(
    r"(?i)^(?:"
    + _JSON_KV_KEY
    + r"|(?:[A-Za-z0-9_]*_)?(?:auth" + r"(?:orization)?|priv" + r"ate[_-]?key))$"
)
BUILTIN_SECRET_PATTERNS = [
    re.compile(r"\bAI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(r"\bya" + r"29\.[0-9A-Za-z._\-]{10,}"),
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
    re.compile(r"\bey" + r"J[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{3,}\.[A-Za-z0-9_-]{8,}"),
    re.compile(
        r"[A-Za-z][A-Za-z0-9+.\-]*:"
        + r"//[^/\s:@\"'<>]*:(?!\[REDACTED\]@)[^/\s@\"'<>]+@"
    ),
    re.compile(
        r"(?i)(?<![A-Za-z0-9_])"
        + _JSON_KV_KEY
        + r"\s*(?<![=!<>])=(?!=)\s*(?!\"\[REDACTED\]\"|'\[REDACTED\]'|\[REDACTED\](?![^\s,;\"']))"
        + r"(?:\"[^\"\n]{3,}\"|'[^'\n]{3,}'|(?:\[REDACTED\])?(?!(?:true|false|null|none)\b)[A-Za-z0-9._\-+/@]{4,})"
    ),
    re.compile(
        r"(?i)(?<![A-Za-z0-9_])[\"']"
        + _JSON_KV_KEY
        + r"[\"']\s*:\s*[\"'](?!\[REDACTED\][\"'])[^\"'\n]{4,}[\"']"
    ),
]

MAX_LIST = 25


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


def run_cmd(
    cmd: list[str],
    cwd: Path,
    timeout: int = 25,
    extra_env: dict[str, str] | None = None,
    base_env: dict[str, str] | None = None,
) -> tuple[int, str, str]:
  env = base_env.copy() if base_env is not None else os.environ.copy()
  if extra_env:
    env.update(extra_env)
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


def discover_git_filter_overrides(
    git_bin: str, cwd: Path, env: dict[str, str], timeout: int = 15
) -> tuple[list[str], str | None]:
  rc, out, err = run_cmd(
      [
          git_bin,
          "--no-optional-locks",
          "config",
          "--includes",
          "--name-only",
          "-z",
          "--get-regexp",
          GIT_FILTER_KEY_RE,
      ],
      cwd=cwd,
      timeout=timeout,
      base_env=env,
  )
  if rc == 1:
    return [], None
  if rc != 0:
    return [], f"git filter config discovery failed (rc={rc}): {err.strip()}"
  overrides: list[str] = []
  seen_prefixes: set[str] = set()
  for key in sorted(set(k.strip() for k in out.split("\x00") if k.strip())):
    if "=" in key or "\n" in key or "\r" in key:
      return [], f"Refusing unsafe git filter config key: {key!r}"
    overrides.extend(["-c", f"{key}="])
    prefix = key.rsplit(".", 1)[0]
    if prefix not in seen_prefixes:
      seen_prefixes.add(prefix)
      overrides.extend(["-c", f"{prefix}.required=false"])
  return overrides, None


def git_cmd(args: list[str], cwd: Path, timeout: int = 25) -> tuple[int, str, str]:
  git_bin = resolve_host_tool("git", _git_forbidden_bases(cwd))
  if not git_bin:
    return 127, "", "Refusing repo-local or missing git binary"
  env = sanitized_git_env()
  extra_flags: list[str] = []
  if args and args[0] in {"status", "diff"}:
    extra_flags, ferr = discover_git_filter_overrides(
        git_bin, cwd, env, timeout=min(timeout, 15)
    )
    if ferr:
      return 128, "", ferr
  return run_cmd(
      [git_bin, *GIT_SAFE_FLAGS, *extra_flags, *args],
      cwd=cwd,
      timeout=timeout,
      base_env=env,
  )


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
    git_top: Path | None = None,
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

  repo_bases = _git_forbidden_bases(root, [git_top] if git_top is not None else None)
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


def redact_pem_blocks(text: str) -> str:
  if "-----" not in text:
    return text
  out: list[str] = []
  in_pem = False
  for line in text.splitlines(keepends=True):
    eol = "\r\n" if line.endswith("\r\n") else ("\n" if line.endswith("\n") else "")
    body = line[:-len(eol)] if eol else line
    started_in_pem = in_pem
    pos = 0
    emitted: list[str] = []
    while pos <= len(body):
      if in_pem:
        m_end = PEM_END_RE.search(body, pos)
        if not m_end:
          break
        in_pem = False
        pos = m_end.end()
        continue
      m_beg = PEM_BEGIN_RE.search(body, pos)
      if not m_beg:
        tail = body[pos:]
        if tail or not started_in_pem:
          emitted.append(tail)
        break
      emitted.append(body[pos:m_beg.start()])
      emitted.append("[REDACTED]")
      in_pem = True
      pos = m_beg.end()
    joined = "".join(emitted)
    if not started_in_pem or joined.strip():
      out.append(joined + eol)
  return PEM_END_RE.sub("[REDACTED]", "".join(out))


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


def load_redact_patterns(
    redact_file: str | None,
) -> tuple[list[re.Pattern[str]], str | None]:
  patterns = list(BUILTIN_SECRET_PATTERNS)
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
  out = redact_pem_blocks(text)
  for pat in patterns:
    out = pat.sub("[REDACTED]", out)
  return out


def redact_obj(obj: Any, patterns: list[re.Pattern[str]]) -> Any:
  if isinstance(obj, str):
    return redact_text(obj, patterns)
  if isinstance(obj, list):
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


def _clean_header_field(val: str) -> str:
  return re.sub(r"[\r\n\x00]+", " ", val).strip()


def save_evidence(
    evidence_dir: Path,
    evidence_id: str,
    authority: str,
    command: str,
    content: str,
    summary: str,
    head_sha: str | None,
    redact_patterns: list[re.Pattern[str]],
) -> dict[str, Any]:
  if not SAFE_ID_RE.match(evidence_id) or ".." in evidence_id:
    raise ValueError(f"Invalid evidence_id: {evidence_id!r}")
  ensure_private_dir(evidence_dir)
  path = evidence_dir / f"{evidence_id}.txt"
  clean_content = redact_text(content, redact_patterns)
  clean_summary = redact_text(summary, redact_patterns)
  safe_cmd = redact_text(_clean_header_field(command), redact_patterns)
  safe_sha = redact_text(_clean_header_field(head_sha or "unknown"), redact_patterns)
  safe_auth = _clean_header_field(authority)
  header = (
      f"evidence_id: {evidence_id}\n"
      f"evidence_kind: raw\n"
      f"authority: {safe_auth}\n"
      f"head_sha: {safe_sha}\n"
      f"command: {safe_cmd}\n"
      f"captured_at: {datetime.now(timezone.utc).isoformat()}\n"
      "---\n"
  )
  nbytes = write_private_file(path, header + clean_content)
  return {
      "evidence_id": evidence_id,
      "authority": safe_auth,
      "path": str(path),
      "bytes": nbytes,
      "summary": clean_summary,
  }


def detect_git_root(root: Path) -> tuple[bool, Path | None, str | None]:
  rc, out, err = git_cmd(["rev-parse", "--show-toplevel"], root)
  top = out.rstrip("\r\n")
  if rc == 0 and top:
    return True, Path(top).resolve(), None
  cur = root.resolve()
  has_git_marker = False
  for _ in range(64):
    if (cur / ".git").exists():
      has_git_marker = True
      break
    if cur.parent == cur:
      break
    cur = cur.parent
  if has_git_marker:
    return True, None, f"git rev-parse failed (rc={rc}): {err.strip()}"
  return False, None, None


def _safe_git_repo_file(
    root: Path, root_resolved: Path, rel_path: Path
) -> Path | None:
  parts = rel_path.parts
  if not parts or rel_path.is_absolute() or ".." in parts:
    return None
  cur = root
  try:
    for part in parts[:-1]:
      if part == ".":
        continue
      cur = cur / part
      if cur.is_symlink():
        return None
    full = root / rel_path
    if full.is_symlink() or not full.is_file():
      return None
    resolved_full = full.resolve()
  except (OSError, ValueError, RuntimeError):
    return None
  if not _is_within(resolved_full, root_resolved):
    return None
  return full


def enumerate_files(root: Path, is_git: bool) -> tuple[list[Path], int, str | None]:
  """Enumerate repository files once. Fails closed on git errors inside a repo."""
  if is_git:
    rc, out, err = git_cmd(
        ["ls-files", "-z", "--cached", "--others", "--exclude-standard"], root
    )
    if rc != 0:
      return [], 0, f"git ls-files failed (rc={rc}): {err.strip()}"
    try:
      root_resolved = root.resolve()
    except (OSError, ValueError, RuntimeError) as exc:
      return [], 0, f"failed resolving repo root: {exc}"
    files: list[Path] = []
    skipped = 0
    for rel in sorted(set(p for p in out.split("\0") if p)):
      rel_path = Path(rel)
      if any(part in GIT_SKIP_DIRS for part in rel_path.parts):
        skipped += 1
        continue
      full = _safe_git_repo_file(root, root_resolved, rel_path)
      if full is not None:
        files.append(full)
    return files, skipped, None

  files = []
  skipped = 0
  for dirpath, dirnames, filenames in os.walk(root):
    kept = []
    for d in sorted(dirnames):
      if d in NON_GIT_SKIP_DIRS:
        skipped += 1
      else:
        kept.append(d)
    dirnames[:] = kept
    for fname in sorted(filenames):
      p = Path(dirpath) / fname
      if p.is_file() and not p.is_symlink():
        files.append(p)
  return files, skipped, None


def compute_workspace_fingerprint(
    root: Path, is_git: bool, head_sha: str | None, git_top: Path | None = None
) -> dict[str, Any]:
  if not is_git:
    return {"is_git": False, "head_sha": None}
  rc, out, err = git_cmd(["status", "--porcelain", "-uall", "--ignored", "-z"], root)
  if rc != 0:
    return {"is_git": True, "head_sha": head_sha, "error": f"git status failed (rc={rc}): {err.strip()}"}
  tracked_or_untracked: list[str] = []
  untracked_paths: list[str] = []
  ignored: list[str] = []
  for entry in out.split("\0"):
    if not entry:
      continue
    if entry.startswith("!! "):
      ignored.append(entry)
    else:
      tracked_or_untracked.append(entry)
      if entry.startswith("?? "):
        untracked_paths.append(entry[3:])
  tu_hash = hashlib.sha256("\0".join(sorted(tracked_or_untracked)).encode("utf-8")).hexdigest()
  ig_hash = hashlib.sha256("\0".join(sorted(ignored)).encode("utf-8")).hexdigest()

  # Hash working-tree diff content (catches mutations inside already-dirty tracked files)
  rc_diff, diff_out, diff_err = git_cmd(["diff", "--no-ext-diff", "--no-textconv", "HEAD"], root)
  if head_sha and rc_diff != 0:
    return {"is_git": True, "head_sha": head_sha, "error": f"git diff HEAD failed (rc={rc_diff}): {diff_err.strip()}"}
  diff_hash = (
      hashlib.sha256(diff_out.encode("utf-8", errors="replace")).hexdigest()
      if rc_diff == 0
      else None
  )
  # Hash untracked non-ignored file contents (catches edits inside already-untracked WIP files)
  untracked_base = git_top or root
  ut_hasher = hashlib.sha256()
  for rel in sorted(untracked_paths):
    p = untracked_base / rel
    ut_hasher.update(rel.encode("utf-8", errors="replace") + b"\0")
    if p.is_file() and not p.is_symlink():
      try:
        ut_hasher.update(p.read_bytes())
      except OSError:
        ut_hasher.update(b"<unreadable>")
    ut_hasher.update(b"\0")

  return {
      "is_git": True,
      "head_sha": head_sha,
      "tracked_untracked_sha256": tu_hash,
      "tracked_untracked_count": len(tracked_or_untracked),
      "worktree_diff_sha256": diff_hash,
      "untracked_contents_sha256": ut_hasher.hexdigest(),
      "ignored_sha256": ig_hash,
      "ignored_count": len(ignored),
  }


def collect_git_info(
    root: Path,
    state_dir: Path,
    is_git: bool,
    mode: str,
    evidence_dir: Path,
    redact_patterns: list[re.Pattern[str]],
) -> tuple[dict[str, Any], str | None]:
  info: dict[str, Any] = {"is_git": is_git}
  if not is_git:
    return info, None

  rc_sha, sha_out, sha_err = git_cmd(["rev-parse", "HEAD"], root)
  info["head_sha"] = sha_out.strip() if rc_sha == 0 else None
  if rc_sha != 0:
    info["head_error"] = sha_err.strip()

  rc_br, br_out, _ = git_cmd(["rev-parse", "--abbrev-ref", "HEAD"], root)
  info["branch"] = br_out.strip() if rc_br == 0 else None

  rc_st, st_out, st_err = git_cmd(["status", "--short"], root)
  if rc_st != 0:
    return info, f"git status failed (rc={rc_st}): {st_err.strip()}"
  dirty = [line for line in st_out.splitlines() if line.strip()]
  info["dirty_count"] = len(dirty)
  info["dirty_sample"] = dirty[:MAX_LIST]

  rc_log, log_out, log_err = git_cmd(
      ["log", "-n", "15", "--pretty=format:%h %ad %s", "--date=short"], root
  )
  if rc_log == 0:
    info["recent_commits"] = [l for l in log_out.splitlines() if l.strip()]
  else:
    info["recent_commits_error"] = log_err.strip()

  if mode == "diff":
    rc_d, d_names, _ = git_cmd(["diff", "--no-ext-diff", "--no-textconv", "--name-only", "HEAD"], root)
    rc_s, d_stat, _ = git_cmd(["diff", "--no-ext-diff", "--no-textconv", "--stat", "HEAD"], root)
    changed = [l.strip() for l in d_names.splitlines() if l.strip()] if rc_d == 0 else []
    info["diff_changed_files_count"] = len(changed)
    info["diff_changed_files"] = changed[:MAX_LIST]
    if rc_s == 0:
      info["diff_stat_handle"] = save_evidence(
          evidence_dir,
          "diff-stat",
          "static-tool",
          "git diff --no-ext-diff --no-textconv --stat HEAD",
          d_stat or "(no diff vs HEAD)",
          f"{len(changed)} modified file(s) vs HEAD",
          info.get("head_sha"),
          redact_patterns,
      )

  ledger_path = state_dir / "coverage-ledger.json"
  if ledger_path.is_symlink():
    return info, f"Refusing symlinked coverage-ledger.json: {ledger_path}"
  if ledger_path.exists():
    try:
      ledger = json.loads(ledger_path.read_text(encoding="utf-8", errors="replace"))
      if not isinstance(ledger, dict):
        info["previous_ledger_error"] = "Prior coverage-ledger.json is not a JSON object"
      else:
        prior_root = ledger.get("repo_root")
        if prior_root is not None:
          if not isinstance(prior_root, str) or not prior_root.strip():
            return info, "Prior coverage-ledger.json 'repo_root' must be a non-empty string"
          parsed_prior, prior_err = _normalize_path(prior_root)
          if prior_err or parsed_prior is None:
            return info, f"Prior coverage-ledger.json invalid repo_root={prior_root!r}: {prior_err}"
          if parsed_prior != root.resolve():
            return info, (
                f"state_dir collision: prior ledger repo_root={prior_root!r} "
                f"does not match --root={str(root)!r}"
            )
        prev_sha = ledger.get("last_audited_sha")
        info["previous_audited_sha"] = prev_sha
        if prev_sha and info["head_sha"] and prev_sha != info["head_sha"]:
          if not isinstance(prev_sha, str) or not SHA_RE.match(prev_sha):
            info["delta_error"] = f"Invalid previous_audited_sha format: {prev_sha!r}"
          else:
            rc_d, diff_out, diff_err = git_cmd(
                [
                    "diff",
                    "--no-ext-diff",
                    "--no-textconv",
                    "--name-only",
                    "--end-of-options",
                    f"{prev_sha}..HEAD",
                ],
                root,
            )
            if rc_d == 0:
              changed = [l.strip() for l in diff_out.splitlines() if l.strip()]
              info["changed_since_last_audit_count"] = len(changed)
              info["changed_since_last_audit"] = changed[:MAX_LIST]
            else:
              info["delta_error"] = (
                  f"Unable to compute delta from {prev_sha}..HEAD (rc={rc_d}): "
                  f"{diff_err.strip()}"
              )
    except (OSError, ValueError, TypeError, AttributeError) as exc:
      info["previous_ledger_error"] = f"Unreadable prior coverage-ledger.json: {exc}"

  return info, None


def collect_context_tax(root: Path, files: list[Path]) -> dict[str, Any]:
  root_always_on_paths = {
      "AGENTS.md",
      "GEMINI.md",
      "CLAUDE.md",
      ".cursorrules",
      ".windsurfrules",
      ".github/copilot-instructions.md",
  }
  nested_instruction_names = {"AGENTS.md", "GEMINI.md", "CLAUDE.md"}

  always_on_candidates: list[Path] = []
  nested_candidates: list[Path] = []
  on_demand_seen: set[Path] = set()

  for path in files:
    rel_path = path.relative_to(root)
    rel = rel_path.as_posix()
    parts = rel_path.parts
    if rel in root_always_on_paths:
      always_on_candidates.append(path)
    elif (
        rel.startswith((".agents/rules/", "_agents/rules/", ".claude/rules/"))
        and path.suffix == ".md"
    ) or (rel.startswith(".cursor/rules/") and path.suffix in {".md", ".mdc"}):
      always_on_candidates.append(path)
    elif (
        rel.startswith((".agents/skills/", "_agents/skills/", ".claude/skills/"))
        and path.suffix == ".md"
    ) or (len(parts) == 3 and parts[0] == "skills" and parts[2] == "SKILL.md"):
      try:
        on_demand_seen.add(path.resolve())
      except (OSError, ValueError, RuntimeError):
        on_demand_seen.add(path)
    elif path.name in nested_instruction_names and "/" in rel:
      nested_candidates.append(path)

  always_on = []
  total_bytes = 0
  total_lines = 0
  for p in sorted(set(always_on_candidates)):
    try:
      raw = p.read_text(encoding="utf-8", errors="replace")
    except OSError:
      continue
    b = len(raw.encode("utf-8"))
    lines = raw.count("\n") + (1 if raw and not raw.endswith("\n") else 0)
    est_tokens = b // 4
    total_bytes += b
    total_lines += lines
    rel = p.relative_to(root).as_posix()
    flags = []
    if rel in root_always_on_paths and lines > 150:
      flags.append("exceeds_150_line_map_budget")
    if est_tokens > 2000:
      flags.append("exceeds_2000_token_file_budget")
    caps_shouts = len(re.findall(r"\b(ALWAYS|NEVER|MUST|MANDATORY|CRITICAL)\b", raw))
    if caps_shouts >= 8:
      flags.append(f"heavy_caps_directives({caps_shouts})")
    always_on.append({
        "path": rel,
        "lines": lines,
        "bytes": b,
        "est_tokens": (
            est_tokens
        ),
        "flags": flags,
    })

  nested_info = []
  for p in sorted(set(nested_candidates))[:MAX_LIST]:
    try:
      b = p.stat().st_size
    except OSError:
      continue
    nested_info.append({
        "path": p.relative_to(root).as_posix(),
        "bytes": b,
        "est_tokens": b // 4,
    })

  return {
      "always_on_files": always_on[:MAX_LIST],
      "always_on_files_count": len(always_on),
      "always_on_total_lines": total_lines,
      "always_on_total_bytes": total_bytes,
      "always_on_est_tokens": (
          total_bytes // 4
      ),
      "exceeds_6000_token_total_budget": (
          (total_bytes // 4) > 6000
      ),
      "nested_context_files_count": len(nested_candidates),
      "nested_context_files": nested_info,
      "on_demand_skill_files_count": len(on_demand_seen),
  }


def _find_closing_backticks(line: str, start: int, tick_len: int) -> int:
  n = len(line)
  j = start
  while j < n:
    if line[j] == "`":
      end = j
      while end < n and line[end] == "`":
        end += 1
      if end - j == tick_len:
        return j
      j = end
    else:
      j += 1
  return -1


def _strip_md_comments_and_code(
    line: str, in_comment: bool = False
) -> tuple[str, bool]:
  """Strip HTML comments and inline code spans in one linear pass."""
  out: list[str] = []
  failed_ticks: set[int] = set()
  i = 0
  n = len(line)
  while i < n:
    if in_comment:
      end = line.find("-->", i)
      if end == -1:
        return "".join(out), True
      in_comment = False
      i = end + 3
      continue
    if line[i] == "\\" and i + 1 < n:
      out.append(line[i : i + 2])
      i += 2
      continue
    if line.startswith("<!--", i):
      out.append(" ")
      if line.startswith("<!-->", i):
        i += 5
      elif line.startswith("<!--->", i):
        i += 6
      else:
        in_comment = True
        i += 4
      continue
    if line[i] == "`":
      end = i
      while end < n and line[end] == "`":
        end += 1
      tick_len = end - i
      close = -1 if tick_len in failed_ticks else _find_closing_backticks(line, end, tick_len)
      if close != -1:
        out.append(" ")
        i = close + tick_len
      else:
        failed_ticks.add(tick_len)
        out.append(line[i:end])
        i = end
      continue
    out.append(line[i])
    i += 1
  return "".join(out), in_comment


def _is_placeholder_md_target(target: str) -> bool:
  if "\x00" in target or "%00" in target.lower():
    return False
  stem = target.split("#", 1)[0].split("?", 1)[0]
  return bool(PLACEHOLDER_ANGLE_RE.search(stem))


def extract_inline_md_targets(line: str) -> list[str]:
  """Parse Markdown link targets supporting balanced parentheses and <angle> syntax."""
  stripped, _ = _strip_md_comments_and_code(line)
  targets: list[str] = []
  i = 0
  n = len(stripped)
  while i < n:
    idx = stripped.find("](", i)
    if idx == -1:
      break
    j = idx + 2
    while j < n and stripped[j] in " \t":
      j += 1
    if j >= n:
      break
    if stripped[j] == "<":
      end = stripped.find(">", j + 1)
      if (
          end != -1
          and "<" not in stripped[j + 1 : end]
          and end + 1 < n
          and stripped[end + 1] in ") \t"
      ):
        cand = stripped[j + 1 : end].strip()
        if cand and not _is_placeholder_md_target(cand):
          targets.append(cand)
        i = end + 1
        continue
    depth = 0
    start = j
    while j < n:
      ch = stripped[j]
      if ch == "\\" and j + 1 < n:
        j += 2
        continue
      if ch == "(":
        depth += 1
      elif ch == ")":
        if depth == 0:
          break
        depth -= 1
      elif ch in " \t" and depth == 0:
        break
      j += 1
    if j > start:
      cand = stripped[start:j].strip()
      if cand and not _is_placeholder_md_target(cand):
        targets.append(cand)
    i = j + 1
  return targets


_VENDORED_SKILL_NAME_RE = re.compile(r"^[a-z0-9][a-z0-9_-]*\Z")
_VENDORED_TABLE_SEP_RE = re.compile(r"^\|(?:[\s:-]+\|)+[ \t]*\Z")
_VENDORED_MD_MAX_BYTES = 256 * 1024


def load_vendored_fork_skills(root: Path) -> frozenset[str]:
  """Parse regular symlink-free <root>/skills/VENDORED.md ## Forks column 1."""
  dir_flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
  file_flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  dir_fd = -1
  fd = -1
  try:
    dir_fd = os.open(str(root / "skills"), dir_flags)
    fd = os.open("VENDORED.md", file_flags, dir_fd=dir_fd)
    st_file = os.fstat(fd)
    if not stat.S_ISREG(st_file.st_mode) or st_file.st_size > _VENDORED_MD_MAX_BYTES:
      return frozenset()
    chunks: list[bytes] = []
    total = 0
    while total <= _VENDORED_MD_MAX_BYTES:
      chunk = os.read(fd, 65536)
      if not chunk:
        break
      chunks.append(chunk)
      total += len(chunk)
    if total > _VENDORED_MD_MAX_BYTES:
      return frozenset()
  except OSError:
    return frozenset()
  finally:
    for h in (fd, dir_fd):
      if h >= 0:
        try:
          os.close(h)
        except OSError:
          pass
  return _parse_vendored_fork_skills(b"".join(chunks).decode("utf-8", errors="replace"))


def _normalize_atx_heading_title(raw: str) -> str:
  t = raw.rstrip(" \t")
  no_hash = t.rstrip("#")
  if len(no_hash) < len(t) and (not no_hash or no_hash[-1] in " \t"):
    t = no_hash
  return t.strip().lower()


def _parse_vendored_fork_skills(text: str) -> frozenset[str]:
  forks: set[str] = set()
  in_forks = False
  seen_separator = False
  fence_char = ""
  fence_len = 0
  for line in text.splitlines():
    s = line.lstrip()
    m_fence = re.match(r"^(`{3,}|~{3,})", s)
    if m_fence:
      seen_separator = False
      marker = m_fence.group(1)
      if not fence_char:
        fence_char, fence_len = marker[0], len(marker)
      elif marker[0] == fence_char and len(marker) >= fence_len and s[len(marker):].strip() == "":
        fence_char, fence_len = "", 0
      continue
    if fence_char:
      continue
    m_head = re.match(r"^(#{1,6})(?:[ \t]+(.*))?\Z", s)
    if m_head:
      seen_separator = False
      level = len(m_head.group(1))
      title = _normalize_atx_heading_title(m_head.group(2) or "")
      if level == 2 and title == "forks":
        in_forks = True
      elif level <= 2:
        in_forks = False
      continue
    if not in_forks:
      continue
    if not s.startswith("|"):
      seen_separator = False
      continue
    parts = s.split("|")
    if len(parts) < 3:
      seen_separator = False
      continue
    if _VENDORED_TABLE_SEP_RE.match(s) and all("-" in cell for cell in parts[1:-1]):
      seen_separator = True
      continue
    if not seen_separator:
      continue
    col1 = parts[1].strip()
    if len(col1) >= 2 and col1.startswith("`") and col1.endswith("`"):
      col1 = col1[1:-1].strip()
    if _VENDORED_SKILL_NAME_RE.match(col1):
      forks.add(col1)
  return frozenset(forks)


def _is_vendored_fork_reference(
    rel: str, vendored_fork_skills: set[str] | frozenset[str]
) -> bool:
  if not vendored_fork_skills:
    return False
  parts = rel.split("/")
  return (
      len(parts) >= 4
      and parts[0] == "skills"
      and parts[1] in vendored_fork_skills
      and parts[2] == "references"
  )


def check_markdown_links(
    root: Path,
    path: Path,
    text: str,
    vendored_fork_skills: set[str] | frozenset[str] | None = None,
) -> list[dict[str, Any]]:
  broken: list[dict[str, Any]] = []
  rel = path.relative_to(root).as_posix()
  if vendored_fork_skills is None:
    vendored_fork_skills = load_vendored_fork_skills(root)
  if _is_vendored_fork_reference(rel, vendored_fork_skills):
    return broken
  fence_char = ""
  fence_len = 0
  in_html_comment = False

  for lineno, line in enumerate(text.splitlines(), start=1):
    if not in_html_comment:
      s = line.lstrip()
      m_fence = re.match(r"^(`{3,}|~{3,})", s)
      if m_fence:
        marker = m_fence.group(1)
        if not fence_char:
          fence_char, fence_len = marker[0], len(marker)
        elif marker[0] == fence_char and len(marker) >= fence_len and s[len(marker):].strip() == "":
          fence_char, fence_len = "", 0
        continue
      if fence_char:
        continue

    stripped_line, in_html_comment = _strip_md_comments_and_code(
        line, in_html_comment
    )
    if not stripped_line.strip():
      continue

    candidates = extract_inline_md_targets(stripped_line)
    m_ref = MD_REF_DEF_RE.match(stripped_line)
    if m_ref:
      t = m_ref.group(2).strip()
      if t.startswith("<") and t.endswith(">") and "<" not in t[1:-1]:
        t = t[1:-1]
      candidates.append(t)

    for raw_target in candidates:
      target = raw_target.strip()
      if not target or target.startswith(("#", "http://", "https://", "mailto:", "file://")) or "://" in target:
        continue
      clean = unquote(target.split("#", 1)[0].split("?", 1)[0])
      if not clean:
        continue
      if "\x00" in clean:
        broken.append({"doc": rel, "line": lineno, "target": target, "reason": "invalid_target"})
        continue
      if _is_placeholder_md_target(clean):
        continue
      root_resolved = root.resolve()
      if clean.startswith("/"):
        candidate = Path(os.path.normpath(str(root_resolved / clean.lstrip("/"))))
      else:
        candidate = Path(os.path.normpath(str(path.parent / clean)))
      if not _is_within(candidate, root_resolved):
        broken.append({"doc": rel, "line": lineno, "target": target, "reason": "escapes_repo_root"})
        continue
      try:
        resolved = candidate.resolve()
        if not _is_within(resolved, root_resolved):
          broken.append({"doc": rel, "line": lineno, "target": target, "reason": "escapes_repo_root"})
          continue
        if resolved.exists():
          continue
      except (OSError, ValueError):
        broken.append({"doc": rel, "line": lineno, "target": target, "reason": "invalid_target"})
        continue
      broken.append({"doc": rel, "line": lineno, "target": target})
  return broken


def is_test_file(rel: str, name: str) -> bool:
  lname = name.lower()
  lrel = f"/{rel.lower()}"
  return (
      "_test." in lname
      or ".test." in lname
      or ".spec." in lname
      or "_spec." in lname
      or lname.startswith("test_")
      or name.endswith(("Test.java", "Tests.java", "Test.kt", "Tests.kt", "Test.swift", "Tests.swift"))
      or "/tests/" in lrel
      or "/__tests__/" in lrel
      or "/spec/" in lrel
  )


def collect_code_and_docs(root: Path, files: list[Path]) -> dict[str, Any]:
  ext_counts: dict[str, int] = {}
  unrecognized_exts: dict[str, int] = {}
  large_source_files: list[dict[str, Any]] = []
  large_blobs: list[dict[str, Any]] = []
  todo_by_dir: dict[str, int] = {}
  broken_md_links: list[dict[str, Any]] = []
  md_count = 0
  test_count = 0
  total_source_files = 0
  total_source_lines = 0
  vendored_fork_skills = load_vendored_fork_skills(root)

  for path in files:
    rel = path.relative_to(root).as_posix()
    ext = path.suffix.lower()
    try:
      size = path.stat().st_size
    except OSError:
      continue

    if size > 100_000 and ext not in {".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf"}:
      large_blobs.append({"path": rel, "bytes": size})

    if ext == ".md":
      md_count += 1
      try:
        text = path.read_text(encoding="utf-8", errors="replace")
      except OSError:
        continue
      broken_md_links.extend(
          check_markdown_links(root, path, text, vendored_fork_skills=vendored_fork_skills)
      )

    if ext in SOURCE_EXTS:
      total_source_files += 1
      ext_counts[ext] = ext_counts.get(ext, 0) + 1
      if is_test_file(rel, path.name):
        test_count += 1
      if size <= 1_500_000:
        try:
          text = path.read_text(encoding="utf-8", errors="replace")
        except OSError:
          continue
        lines = text.count("\n") + (1 if text and not text.endswith("\n") else 0)
        total_source_lines += lines
        if lines > 400:
          large_source_files.append({"path": rel, "lines": lines, "bytes": size})
        todos = len(TODO_RE.findall(text))
        if todos:
          top_dir = rel.split("/", 1)[0] if "/" in rel else "."
          todo_by_dir[top_dir] = todo_by_dir.get(top_dir, 0) + todos
    elif ext and ext not in NON_SOURCE_COMMON_EXTS:
      unrecognized_exts[ext] = unrecognized_exts.get(ext, 0) + 1

  large_source_files.sort(key=lambda x: x["lines"], reverse=True)
  large_blobs.sort(key=lambda x: x["bytes"], reverse=True)

  depth = "small"
  if total_source_lines > 25_000 or total_source_files > 120:
    depth = "large"
  elif total_source_lines > 4_000 or total_source_files > 25:
    depth = "medium"

  return {
      "total_source_files": total_source_files,
      "total_source_lines": total_source_lines,
      "recommended_adaptive_depth": depth,
      "languages_by_ext": dict(sorted(ext_counts.items(), key=lambda kv: kv[1], reverse=True)),
      "unrecognized_ext_counts": dict(
          sorted(unrecognized_exts.items(), key=lambda kv: kv[1], reverse=True)[:10]
      ),
      "test_file_count": test_count,
      "files_over_400_loc_count": len(large_source_files),
      "files_over_400_loc": large_source_files[:MAX_LIST],
      "large_non_image_blobs_over_100kb_count": len(large_blobs),
      "large_non_image_blobs_over_100kb": large_blobs[:MAX_LIST],
      "markdown_files_count": md_count,
      "broken_relative_md_links_count": len(broken_md_links),
      "broken_relative_md_links": broken_md_links[:MAX_LIST],
      "todo_fixme_hack_by_dir": dict(
          sorted(todo_by_dir.items(), key=lambda kv: kv[1], reverse=True)[:MAX_LIST]
      ),
  }


def detect_root_binaries(root: Path) -> list[str]:
  """Detect compiled binaries at repo root regardless of .gitignore via magic bytes."""
  found: list[str] = []
  try:
    for entry in sorted(os.scandir(root), key=lambda e: e.name):
      if not entry.is_file(follow_symlinks=False):
        continue
      try:
        with open(entry.path, "rb") as fh:
          head = fh.read(4)
        if any(head.startswith(m) for m in BINARY_MAGICS):
          found.append(entry.name)
      except OSError:
        continue
  except OSError:
    pass
  return found[:MAX_LIST]


def collect_guardrails(root: Path, files: list[Path]) -> dict[str, Any]:
  buckets: dict[str, list[str]] = {
      "ci_workflows": [],
      "git_hooks": [],
      "linters_and_configs": [],
      "verification_scripts": [],
      "schema_specs": [],
      "manifests": [],
      "override_files": [],
  }

  config_names = {
      ".golangci.yml", ".golangci.yaml", "ruff.toml", ".ruff.toml",
      "pyproject.toml", ".eslintrc", ".eslintrc.json", ".eslintrc.js",
      "eslint.config.js", "eslint.config.mjs", "tsconfig.json",
      ".pre-commit-config.yaml", "Makefile", "Justfile", "biome.json",
  }
  manifest_names = {
      "go.mod", "package.json", "pyproject.toml", "requirements.txt",
      "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts",
      "Gemfile", "Package.swift", "pubspec.yaml", "composer.json",
      "mix.exs", "Dockerfile", "docker-compose.yml", "docker-compose.yaml",
  }
  ci_exact = {
      ".gitlab-ci.yml", "Jenkinsfile", ".circleci/config.yml", "azure-pipelines.yml",
  }

  for path in files:
    rel = path.relative_to(root).as_posix()
    name = path.name
    lname = name.lower()
    if (
        (rel.startswith(".github/workflows/") and path.suffix in {".yml", ".yaml"})
        or rel in ci_exact
        or rel.startswith(".buildkite/")
    ):
      buckets["ci_workflows"].append(rel)
    if rel.startswith((".husky/", ".githooks/")) or name == ".pre-commit-config.yaml":
      buckets["git_hooks"].append(rel)
    if name in config_names:
      buckets["linters_and_configs"].append(rel)
    if name in manifest_names:
      buckets["manifests"].append(rel)
    if (
        rel in {"scripts/check.sh", "scripts/test.sh", "scripts/verify.sh", "check.sh"}
        or (rel.startswith("scripts/") and ("check" in lname or "test" in lname) and path.suffix in {".sh", ".py"})
        or ("consistency" in lname and lname.startswith("test_"))
    ):
      buckets["verification_scripts"].append(rel)
    if (
        "openapi" in lname
        or "swagger" in lname
        or path.suffix in {".proto", ".graphql", ".gql"}
        or lname == "schema.sql"
    ):
      buckets["schema_specs"].append(rel)
    if rel in {".agents/audit.md", "_agents/audit.md"}:
      buckets["override_files"].append(rel)

  git_hooks_dir = root / ".git" / "hooks"
  if git_hooks_dir.is_dir():
    for hook in sorted(git_hooks_dir.iterdir()):
      if hook.is_file() and not hook.name.endswith(".sample"):
        buckets["git_hooks"].append(f".git/hooks/{hook.name}")

  result: dict[str, Any] = {}
  for k, vals in buckets.items():
    result[f"{k}_count"] = len(vals)
    result[k] = vals[:MAX_LIST]
  root_bins = detect_root_binaries(root)
  result["dist_or_binaries_count"] = len(root_bins)
  result["dist_or_binaries"] = root_bins
  return result


def run_native_tools(
    root: Path,
    files: list[Path],
    evidence_dir: Path,
    head_sha: str | None,
    redact_patterns: list[re.Pattern[str]],
    git_top: Path | None = None,
) -> dict[str, Any]:
  tools_run: list[dict[str, Any]] = []
  tools_missing: list[str] = []
  forbidden_bases = [root.resolve()]
  if git_top is not None and git_top.resolve() not in forbidden_bases:
    forbidden_bases.append(git_top.resolve())

  go_dirs = sorted({p.parent for p in files if p.name == "go.mod"})[:5]
  py_dirs = sorted({
      p.parent for p in files
      if p.name in {"pyproject.toml", "requirements.txt", "ruff.toml", ".ruff.toml"}
  })[:5]
  ts_dirs = sorted({p.parent for p in files if p.name == "tsconfig.json"})[:5]
  js_files = [p for p in files if p.suffix in {".js", ".mjs", ".cjs"}][:50]
  sh_files = [p for p in files if p.suffix == ".sh"][:50]

  def record_tool(
      ev_id: str,
      cmd: list[str],
      cwd: Path,
      rc: int,
      out: str,
      err: str,
      is_leak_scanner: bool = False,
  ) -> None:
    combined = (out + ("\n" + err if err else "")).strip()
    if is_leak_scanner and combined:
      combined = GITLEAKS_LINE_RE.sub(r"\1[REDACTED]", combined)
    lines = [l for l in combined.splitlines() if l.strip()]
    status = "ok" if rc == 0 else ("tool_error" if rc in {124, 127} else "findings")
    if is_leak_scanner:
      summary = f"status={status}, exit={rc}, lines={len(lines)} (details redacted)"
    else:
      summary = f"cwd={cwd.relative_to(root).as_posix() or '.'}, status={status}, exit={rc}, lines={len(lines)}"
    handle = save_evidence(
        evidence_dir,
        ev_id,
        "static-tool",
        " ".join(cmd),
        combined or "(no output)",
        summary,
        head_sha,
        redact_patterns,
    )
    handle["exit_code"] = rc
    handle["status"] = status
    handle["cwd"] = cwd.relative_to(root).as_posix()
    tools_run.append(handle)

  if go_dirs:
    go_bin = resolve_host_tool("go", forbidden_bases)
    if go_bin:
      for idx, d in enumerate(go_dirs):
        cmd = [go_bin, "vet", "./..."]
        rc, out, err = run_cmd(
            cmd, d, timeout=30,
            extra_env={
                "GOPROXY": "off",
                "GOSUMDB": "off",
                "CGO_ENABLED": "0",
                "GOWORK": "off",
                "GOFLAGS": "-mod=readonly",
                "GOTOOLCHAIN": "local",
            },
        )
        suffix = f"-{idx}" if len(go_dirs) > 1 else ""
        record_tool(f"native-go_vet{suffix}", ["go", "vet", "./..."], d, rc, out, err)
    else:
      tools_missing.append("go (stack-native)")

  if py_dirs:
    ruff_bin = resolve_host_tool("ruff", forbidden_bases)
    if ruff_bin:
      for idx, d in enumerate(py_dirs):
        cmd = [ruff_bin, "check", "--no-fix", "--no-cache", "."]
        rc, out, err = run_cmd(cmd, d, timeout=30)
        suffix = f"-{idx}" if len(py_dirs) > 1 else ""
        record_tool(f"native-ruff_check{suffix}", ["ruff", "check", "--no-fix", "--no-cache", "."], d, rc, out, err)
    else:
      tools_missing.append("ruff (stack-native)")

  if ts_dirs:
    tsc_bin = resolve_host_tool("tsc", forbidden_bases)
    if tsc_bin:
      for idx, d in enumerate(ts_dirs):
        cmd = [tsc_bin, "--noEmit", "--incremental", "false", "--composite", "false"]
        rc, out, err = run_cmd(cmd, d, timeout=30)
        suffix = f"-{idx}" if len(ts_dirs) > 1 else ""
        record_tool(f"native-tsc_noemit{suffix}", ["tsc", "--noEmit", "--incremental", "false", "--composite", "false"], d, rc, out, err)
    else:
      tools_missing.append("tsc (stack-native)")

  if js_files:
    node_bin = resolve_host_tool("node", forbidden_bases)
    if node_bin:
      failures: list[str] = []
      for jf in js_files:
        rc, out, err = run_cmd([node_bin, "--check", "--", str(jf)], root, timeout=10)
        if rc != 0:
          failures.append(f"{jf.relative_to(root).as_posix()}: {(err or out).strip()}")
      record_tool(
          "native-node_check",
          f"node --check ({len(js_files)} files)".split(),
          root,
          1 if failures else 0,
          "\n".join(failures) or f"OK: {len(js_files)} JS file(s) parsed cleanly",
          "",
      )
    else:
      tools_missing.append("node (stack-native)")

  if sh_files:
    shellcheck_bin = resolve_host_tool("shellcheck", forbidden_bases)
    if shellcheck_bin:
      cmd = [shellcheck_bin, "-S", "warning", "--", *[str(p.relative_to(root)) for p in sh_files]]
      rc, out, err = run_cmd(cmd, root, timeout=30)
      record_tool("native-shellcheck", ["shellcheck", "-S", "warning", f"({len(sh_files)} files)"], root, rc, out, err)
    else:
      tools_missing.append("shellcheck (optional)")

  gitleaks_bin = resolve_host_tool("gitleaks", forbidden_bases)
  if gitleaks_bin:
    cmd = [gitleaks_bin, "detect", "--no-git", "--redact", "--no-banner"]
    rc, out, err = run_cmd(cmd, root, timeout=30)
    record_tool("native-gitleaks_detect", ["gitleaks", "detect", "--no-git", "--redact", "--no-banner"], root, rc, out, err, is_leak_scanner=True)
  else:
    tools_missing.append("gitleaks (optional)")

  return {"tools_run": tools_run, "tools_missing_fallback": tools_missing}


def main() -> int:
  os.umask(0o077)
  parser = argparse.ArgumentParser(description="Strictly read-only preflight scanner")
  parser.add_argument("--root", required=True, help="Repository root path")
  parser.add_argument(
      "--state-dir",
      default=None,
      help="Directory strictly outside --root for evidence handles and ledgers",
  )
  parser.add_argument(
      "--mode",
      default="full",
      choices=["full", "diff", "workflow"],
      help="Audit mode",
  )
  parser.add_argument(
      "--native-tools",
      action="store_true",
      help="Run detected read-only native static analyzers",
  )
  parser.add_argument(
      "--redact-file",
      default=None,
      help="Optional file with one fixed literal per line to redact from evidence",
  )
  args = parser.parse_args()

  root, root_err = _normalize_path(args.root)
  if root_err or root is None:
    return _fail(f"Invalid --root {args.root!r}: {root_err or 'invalid path'}")
  if not root.is_dir():
    return _fail(f"Repository root not found: {root}")

  redact_patterns, pat_err = load_redact_patterns(args.redact_file)
  if pat_err:
    return _fail(pat_err)

  is_git, git_top, git_detect_err = detect_git_root(root)
  if git_detect_err:
    return _fail(git_detect_err, redact_patterns)

  if args.state_dir is not None:
    raw_state_dir = args.state_dir
  elif os.environ.get("PROJECT_AUDIT_STATE_DIR"):
    raw_state_dir = os.environ["PROJECT_AUDIT_STATE_DIR"]
  else:
    slug = re.sub(r"[^a-zA-Z0-9._-]+", "-", root.name).strip("-") or "repo"
    h = hashlib.sha1(str(root).encode("utf-8")).hexdigest()[:8]
    xdg = os.environ.get("XDG_CACHE_HOME", "")
    if xdg.strip():
      xdg_path, xdg_err = _expand_tilde(xdg)
      if xdg_err or xdg_path is None:
        return _fail(f"Invalid XDG_CACHE_HOME {xdg!r}: {xdg_err}", redact_patterns)
      cache_base = xdg_path / "project-audit"
    else:
      if _has_control_chars(xdg):
        return _fail(f"Invalid XDG_CACHE_HOME {xdg!r}: contains control character", redact_patterns)
      env_home, home_err = _valid_env_home()
      if home_err or env_home is None:
        return _fail(f"Invalid HOME: {home_err}", redact_patterns)
      cache_base = Path(env_home) / ".cache" / "project-audit"
    raw_state_dir = str(cache_base / f"{slug}-{h}")

  state_dir, state_err = validate_state_dir(raw_state_dir, root=root, git_top=git_top)
  if state_err or state_dir is None:
    return _fail(state_err or "Invalid --state-dir", redact_patterns)

  evidence_dir = state_dir / "evidence"
  try:
    ensure_private_dir(state_dir)
    ensure_private_dir(evidence_dir)
  except OSError as exc:
    return _fail(f"Cannot prepare state_dir safely: {exc}", redact_patterns)

  files, skipped_count, enum_err = enumerate_files(root, is_git)
  if enum_err:
    return _fail(enum_err, redact_patterns)

  git_info, git_err = collect_git_info(
      root, state_dir, is_git, args.mode, evidence_dir, redact_patterns
  )
  if git_err:
    return _fail(git_err, redact_patterns)

  head_sha = git_info.get("head_sha")
  fingerprint = compute_workspace_fingerprint(root, is_git, head_sha, git_top=git_top)
  context_tax = collect_context_tax(root, files)
  guardrails = collect_guardrails(root, files)

  if args.mode == "workflow":
    code_docs: dict[str, Any] = {"skipped_in_workflow_mode": True}
    native: dict[str, Any] = {
        "tools_run": [],
        "tools_missing_fallback": ["skipped in workflow mode"],
    }
  else:
    code_docs = collect_code_and_docs(root, files)
    native = (
        run_native_tools(root, files, evidence_dir, head_sha, redact_patterns, git_top=git_top)
        if args.native_tools
        else {
            "tools_run": [],
            "tools_missing_fallback": ["native tools not requested (--native-tools)"],
        }
    )

  payload = {
      "scanned_at": datetime.now(timezone.utc).isoformat(),
      "repo_root": str(root),
      "git_toplevel": str(git_top) if git_top else None,
      "state_dir": str(state_dir),
      "mode": args.mode,
      "skipped_files_count": skipped_count,
      "workspace_fingerprint": fingerprint,
      "git": git_info,
      "context_tax": context_tax,
      "code_and_docs": code_docs,
      "guardrails": guardrails,
      "native_tools": native,
  }

  summary_path = state_dir / "preflight-summary.json"
  redacted_payload = redact_obj(payload, redact_patterns)
  try:
    write_private_file(summary_path, json.dumps(redacted_payload, indent=2))
  except OSError as exc:
    return _fail(f"Failed writing preflight-summary.json: {exc}", redact_patterns)

  # Compact digest on stdout (<= 2 KB) so preflight itself doesn't waste tokens
  digest = {
      "state_dir": str(state_dir),
      "preflight_summary_path": str(summary_path),
      "mode": args.mode,
      "head_sha": head_sha,
      "dirty_count": git_info.get("dirty_count", 0),
      "delta_error": git_info.get("delta_error"),
      "changed_since_last_audit_count": git_info.get("changed_since_last_audit_count"),
      "workspace_fingerprint": fingerprint,
      "always_on_est_tokens": (
          context_tax["always_on_est_tokens"]
      ),
      "always_on_flags": [
          f"{f['path']}:{','.join(f['flags'])}"
          for f in context_tax["always_on_files"]
          if f["flags"]
      ],
      "source_files": code_docs.get("total_source_files"),
      "source_lines": code_docs.get("total_source_lines"),
      "recommended_adaptive_depth": code_docs.get("recommended_adaptive_depth"),
      "files_over_400_loc_count": code_docs.get("files_over_400_loc_count"),
      "broken_md_links_count": code_docs.get("broken_relative_md_links_count"),
      "guardrails_counts": {
          k: v for k, v in guardrails.items() if k.endswith("_count")
      },
      "native_tools_run": [
          {"evidence_id": t["evidence_id"], "status": t["status"], "summary": t["summary"]}
          for t in native["tools_run"]
      ],
      "native_tools_missing": native["tools_missing_fallback"],
  }
  print(json.dumps(redact_obj(digest, redact_patterns), indent=2))
  return 0


if __name__ == "__main__":
  sys.exit(main())
