#!/usr/bin/env python3
"""Zero-dependency mechanical validator for project-audit ledgers and findings.

Enforces:
- Malformed-JSON safety (returns structured errors, never tracebacks)
- repo_root & audited_sha parity across ledger, findings, and --root
- Strict anchor verification (file inside --root, real int line within file bounds,
  optional +-2 line snippet match)
- Strict verdict exclusivity:
  * confirmed: priority (P0/P1/P2/Skip), finite confidence 80..100, valid
    evidence_authority, required safe evidence_id for non-static-read authority,
    and full metadata (effort/blast_radius/concrete_fix for P0-P2; rationale for Skip)
  * needs_validation: priority and severity MUST be absent/null, unresolved_question required
  * rejected: disproved_reason required
  * resolved: resolved_sha required
- Mechanical read-only workspace fingerprint check against preflight-summary.json
- Secret/denylist redaction scan across <state_dir>
- Optional --digest output for low-token repeat runs
"""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import argparse
import hashlib
import json
import math
import os
import re
import shutil
import stat
import subprocess
from pathlib import Path
from typing import Any

VALID_GRADES = {"A", "B", "C", "D", "F", "N/A"}
VALID_STATUSES = {"planned", "covered", "blocked", "deferred", "disabled"}
VALID_VERDICTS = {"confirmed", "needs_validation", "rejected", "resolved"}
VALID_PRIORITIES = {"P0", "P1", "P2", "Skip"}
VALID_EFFORTS = {"S", "M", "L"}
VALID_AUTHORITIES = {
    "static-read",
    "static-tool",
    "fixture-test",
    "live-runtime",
    "live-data",
}
VALID_VERIFIED_BY = {"hunter", "disprover"}
VALID_MODES = {"full", "diff", "workflow"}
SHA_RE = re.compile(r"^[0-9a-fA-F]{7,64}\Z")
SAFE_EVIDENCE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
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


def _error_envelope(
    errors: list[str],
    warnings: list[str] | None = None,
    counts: dict[str, int] | None = None,
) -> dict[str, Any]:
  return {
      "ok": False,
      "error": errors[0] if errors else "Validation failed",
      "error_count": len(errors),
      "errors": errors,
      "warnings": [] if warnings is None else warnings,
      "counts": {} if counts is None else counts,
  }


def _emit_json(
    payload: dict[str, Any],
    patterns: list[re.Pattern[str]],
    *,
    indent: int | None = None,
) -> None:
  print(json.dumps(redact_obj(payload, patterns), indent=indent))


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


def discover_git_filter_overrides(
    git_bin: str, cwd: Path, env: dict[str, str], timeout: int = 15
) -> tuple[list[str], str | None]:
  try:
    proc = subprocess.run(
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
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=env,
    )
  except (OSError, subprocess.TimeoutExpired) as exc:
    return [], f"git filter config discovery failed: {exc}"
  if proc.returncode == 1:
    return [], None
  if proc.returncode != 0:
    return [], f"git filter config discovery failed (rc={proc.returncode}): {proc.stderr.strip()}"
  overrides: list[str] = []
  seen_prefixes: set[str] = set()
  for key in sorted(set(k.strip() for k in proc.stdout.split("\x00") if k.strip())):
    if "=" in key or "\n" in key or "\r" in key:
      return [], f"Refusing unsafe git filter config key: {key!r}"
    overrides.extend(["-c", f"{key}="])
    prefix = key.rsplit(".", 1)[0]
    if prefix not in seen_prefixes:
      seen_prefixes.add(prefix)
      overrides.extend(["-c", f"{prefix}.required=false"])
  return overrides, None


def git_run(args: list[str], cwd: Path, timeout: int = 20) -> tuple[int, str]:
  git_bin = resolve_host_tool("git", _git_forbidden_bases(cwd))
  if not git_bin:
    return 127, ""
  env = sanitized_git_env()
  extra_flags: list[str] = []
  if args and args[0] in {"status", "diff"}:
    extra_flags, ferr = discover_git_filter_overrides(
        git_bin, cwd, env, timeout=min(timeout, 15)
    )
    if ferr:
      return 128, ""
  try:
    proc = subprocess.run(
        [git_bin, *GIT_SAFE_FLAGS, *extra_flags, *args],
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=env,
    )
    return proc.returncode, proc.stdout
  except (OSError, subprocess.TimeoutExpired):
    return 127, ""


def detect_git_top(root: Path) -> Path | None:
  rc, out = git_run(["rev-parse", "--show-toplevel"], root, timeout=15)
  top = out.rstrip("\r\n")
  if rc == 0 and top:
    return Path(top).resolve()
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

  repo_bases = _git_forbidden_bases(root)
  if root.is_dir():
    resolved_top = git_top if git_top is not None else detect_git_top(root)
    if resolved_top is not None and resolved_top not in repo_bases:
      repo_bases.append(resolved_top)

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
) -> tuple[list[re.Pattern[str]], Path | None, str | None]:
  patterns = list(BUILTIN_SECRET_PATTERNS)
  if redact_file is None:
    return patterns, None, None
  raw_bytes, resolved, read_err = _read_regular_file_nofollow(
      redact_file, "--redact-file", max_bytes=MAX_REDACT_FILE_BYTES
  )
  if read_err or raw_bytes is None:
    return [], None, read_err or f"Cannot read --redact-file {redact_file!r}"
  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return [], None, f"--redact-file exceeds {MAX_REDACT_LINES} line limit ({len(lines)} lines)"
  for idx, raw_line in enumerate(lines, start=1):
    if len(raw_line) > MAX_REDACT_LINE_LEN:
      return [], None, f"--redact-file line {idx} exceeds {MAX_REDACT_LINE_LEN} char limit"
    line = raw_line.strip()
    if not line or line.startswith("#"):
      continue
    patterns.append(re.compile(re.escape(line)))
  return patterns, resolved, None


def load_json_dict(path: Path, label: str) -> tuple[dict[str, Any] | None, str | None]:
  if path.is_symlink():
    return None, f"Refusing symlinked {label}: {path}"
  if not path.is_file():
    return None, f"Missing {label}: {path}"
  try:
    raw = path.read_text(encoding="utf-8", errors="replace")
    data = json.loads(raw)
  except (OSError, ValueError) as exc:
    return None, f"Invalid JSON in {label}: {exc}"
  if not isinstance(data, dict):
    return None, f"{label} root must be a JSON object, got {type(data).__name__}"
  return data, None


def is_strict_int(val: Any) -> bool:
  return type(val) is int  # excludes bool (subclass of int)


def is_strict_number(val: Any) -> bool:
  return type(val) in (int, float) and math.isfinite(val)


def check_file_anchor(root: Path, anchor: Any) -> str | None:
  if not isinstance(anchor, dict):
    return f"anchor must be an object, got {type(anchor).__name__}"
  rel_path = anchor.get("file")
  if not isinstance(rel_path, str) or not rel_path.strip():
    return "missing or non-string anchor 'file'"
  if "\x00" in rel_path:
    return f"invalid anchor 'file' containing NUL byte: {rel_path!r}"
  line = anchor.get("line")
  if not is_strict_int(line) or line < 1:
    return f"anchor 'line' must be a positive integer for {rel_path}, got {line!r}"

  try:
    resolved_root = root.resolve()
    full = (root / rel_path).resolve()
    try:
      full.relative_to(resolved_root)
    except ValueError:
      return f"path escapes repo root: {rel_path}"
    if not full.exists():
      return f"file does not exist: {rel_path}"
    if not full.is_file():
      return f"anchor path is not a regular file: {rel_path}"
  except (OSError, ValueError) as exc:
    return f"invalid anchor path {rel_path!r}: {exc}"

  try:
    lines = full.read_text(encoding="utf-8", errors="replace").splitlines()
  except OSError as exc:
    return f"cannot read {rel_path}: {exc}"
  total = len(lines)
  if total == 0:
    return f"cannot anchor line {line} in empty file: {rel_path}"
  if line > total:
    return f"line {line} exceeds {rel_path} length ({total} lines)"

  snippet = anchor.get("snippet")
  if snippet is not None:
    if not isinstance(snippet, str) or not snippet.strip():
      return f"anchor 'snippet' must be a non-empty string for {rel_path}:{line}"
    lo = max(0, line - 3)
    hi = min(total, line + 2)
    window = "\n".join(lines[lo:hi])
    if snippet.strip() not in window:
      return f"snippet {snippet.strip()[:60]!r} not found within +-2 lines of {rel_path}:{line}"
  return None


def check_evidence_id(state_dir: Path, ev_id: Any) -> tuple[str | None, str | None]:
  """Return (error, evidence_kind)."""
  if not isinstance(ev_id, str) or not SAFE_EVIDENCE_ID_RE.match(ev_id) or ".." in ev_id:
    return (
        f"invalid evidence_id {ev_id!r} (must match ^[A-Za-z0-9][A-Za-z0-9._-]{{0,127}}$ with no '..')",
        None,
    )
  raw_ev_dir = state_dir / "evidence"
  if raw_ev_dir.is_symlink():
    return f"Refusing symlinked evidence directory: {raw_ev_dir}", None
  ev_dir = raw_ev_dir.resolve()
  raw_ev_file = ev_dir / f"{ev_id}.txt"
  if raw_ev_file.is_symlink():
    return f"Refusing symlinked evidence file: {ev_id!r}", None
  ev_file = raw_ev_file.resolve()
  try:
    ev_file.relative_to(ev_dir)
  except ValueError:
    return f"evidence_id escapes evidence directory: {ev_id!r}", None
  if not ev_file.is_file():
    return f"evidence_id {ev_id!r} not found at {ev_file}", None
  ev_kind = None
  try:
    for line in ev_file.read_text(encoding="utf-8", errors="replace").splitlines()[:10]:
      if line == "---":
        break
      if line.startswith("evidence_kind:"):
        ev_kind = line.split(":", 1)[1].strip()
  except OSError as exc:
    return f"cannot read evidence_id {ev_id!r}: {exc}", None
  return None, ev_kind


def _check_repo_root(label: str, raw_root: Any, root: Path) -> str | None:
  if not isinstance(raw_root, str) or not raw_root.strip():
    return f"{label} 'repo_root' must be a non-empty string"
  parsed, err = _normalize_path(raw_root)
  if err or parsed is None:
    return f"{label} invalid repo_root={raw_root!r}: {err}"
  try:
    expected = root.resolve()
  except (OSError, ValueError, RuntimeError) as exc:
    return f"{label} invalid repo_root={raw_root!r}: {exc}"
  if parsed != expected:
    return f"{label} repo_root={raw_root!r} does not match --root={str(root)!r}"
  return None


def validate_ledger(
    root: Path, ledger_path: Path
) -> tuple[list[str], set[str], str | None]:
  errors: list[str] = []
  surface_ids: set[str] = set()
  data, err = load_json_dict(ledger_path, "coverage-ledger.json")
  if err or data is None:
    return [err or "unreadable ledger"], surface_ids, None

  for key in ("repo_root", "last_audited_sha", "surfaces", "residual_unknowns"):
    if key not in data:
      errors.append(f"coverage-ledger.json missing required top-level key '{key}'")

  if root_err := _check_repo_root("coverage-ledger.json", data.get("repo_root"), root):
    errors.append(root_err)

  ledger_sha = data.get("last_audited_sha")
  if ledger_sha is not None and (not isinstance(ledger_sha, str) or not ledger_sha.strip()):
    errors.append("coverage-ledger.json 'last_audited_sha' must be a non-empty string or null")

  surfaces = data.get("surfaces")
  if not isinstance(surfaces, list) or not surfaces:
    errors.append("coverage-ledger.json 'surfaces' must be a non-empty list")
  else:
    for idx, s in enumerate(surfaces):
      if not isinstance(s, dict):
        errors.append(f"surface[{idx}] must be an object, got {type(s).__name__}")
        continue
      sid = s.get("id")
      if not isinstance(sid, str) or not sid.strip():
        errors.append(f"surface[{idx}] missing non-empty string 'id'")
        sid = f"index[{idx}]"
      else:
        surface_ids.add(sid)
      st = s.get("status")
      gr = s.get("quality_grade")
      if st not in VALID_STATUSES:
        errors.append(f"surface {sid}: invalid status {st!r}")
      if gr not in VALID_GRADES:
        errors.append(f"surface {sid}: invalid quality_grade {gr!r}")
      if st == "covered" and gr == "N/A":
        errors.append(f"surface {sid}: covered surface cannot have quality_grade 'N/A'")

  unknowns = data.get("residual_unknowns")
  if not isinstance(unknowns, list) or len(unknowns) == 0 or not all(
      isinstance(u, str) and u.strip() for u in unknowns
  ):
    errors.append(
        "coverage-ledger.json 'residual_unknowns' must be a non-empty list of non-empty strings"
    )

  return errors, surface_ids, ledger_sha if isinstance(ledger_sha, str) else None


def _preflight_head_sha(state_dir: Path) -> tuple[str | None, bool | None]:
  """Return (head_sha, is_git) from preflight-summary.json if readable."""
  pf_path = state_dir / "preflight-summary.json"
  if pf_path.is_symlink() or not pf_path.is_file():
    return None, None
  pf, err = load_json_dict(pf_path, "preflight-summary.json")
  if err or not pf:
    return None, None
  fp = pf.get("workspace_fingerprint")
  is_git = (
      fp.get("is_git")
      if isinstance(fp, dict) and isinstance(fp.get("is_git"), bool)
      else None
  )
  git_info = pf.get("git")
  for cand in (
      pf.get("head_sha"),
      fp.get("head_sha") if isinstance(fp, dict) else None,
      git_info.get("head_sha") if isinstance(git_info, dict) else None,
  ):
    if isinstance(cand, str) and cand.strip():
      return cand.strip(), is_git
  return None, is_git


def _validate_full_mode_sha(
    f_sha: Any,
    ledger_sha: str | None,
    pf_head_sha: str | None,
) -> list[str]:
  if pf_head_sha:
    errs: list[str] = []
    if not isinstance(ledger_sha, str) or not SHA_RE.match(ledger_sha):
      errs.append(
          f"coverage-ledger.json 'last_audited_sha' must be a valid SHA in full mode for a git repo, got {ledger_sha!r}"
      )
    if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
      errs.append(
          f"findings.json 'audited_sha' must be a valid SHA in full mode for a git repo, got {f_sha!r}"
      )
    if errs:
      return errs
    if f_sha != ledger_sha:
      errs.append(
          f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
      )
    if ledger_sha != pf_head_sha:
      errs.append(
          f"SHA mismatch (full mode): ledger last_audited_sha={ledger_sha!r} != preflight head_sha={pf_head_sha!r}"
      )
    if f_sha != pf_head_sha:
      errs.append(
          f"SHA mismatch (full mode): findings.json audited_sha={f_sha!r} != preflight head_sha={pf_head_sha!r}"
      )
    return errs
  if ledger_sha and f_sha != ledger_sha:
    return [
        f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
    ]
  if not ledger_sha and f_sha is not None:
    if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
      return [
          f"findings.json 'audited_sha' must be null or a valid SHA in full mode, got {f_sha!r}"
      ]
    return [
        f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
    ]
  return []


def _validate_audited_sha(
    data: dict[str, Any], state_dir: Path, ledger_sha: str | None
) -> list[str]:
  raw_mode = data.get("mode")
  if raw_mode is None:
    mode = "full"
  elif isinstance(raw_mode, str) and raw_mode in VALID_MODES:
    mode = raw_mode
  else:
    return [
        f"findings.json 'mode' must be one of {sorted(VALID_MODES)}, got {raw_mode!r}"
    ]

  f_sha = data.get("audited_sha")
  pf_head_sha, pf_is_git = _preflight_head_sha(state_dir)
  if mode == "full":
    return _validate_full_mode_sha(f_sha, ledger_sha, pf_head_sha)

  if pf_head_sha:
    if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
      return [
          f"findings.json 'audited_sha' must be a valid SHA in {mode} mode, got {f_sha!r}"
      ]
    if f_sha != pf_head_sha:
      return [
          f"SHA mismatch ({mode} mode): findings.json audited_sha={f_sha!r} != preflight head_sha={pf_head_sha!r}"
      ]
    return []

  if pf_is_git is False:
    if f_sha is not None and (not isinstance(f_sha, str) or not SHA_RE.match(f_sha)):
      return [
          f"findings.json 'audited_sha' must be null or a valid SHA in {mode} mode, got {f_sha!r}"
      ]
    return []

  if not isinstance(f_sha, str) or not SHA_RE.match(f_sha):
    return [
        f"findings.json 'audited_sha' must be a non-empty valid SHA in {mode} mode, got {f_sha!r}"
    ]
  return []


def validate_findings(
    root: Path,
    state_dir: Path,
    findings_path: Path,
    surface_ids: set[str],
    ledger_sha: str | None,
) -> tuple[list[str], list[str], dict[str, int], dict[str, Any] | None]:
  errors: list[str] = []
  warnings: list[str] = []
  counts = {
      "confirmed": 0,
      "needs_validation": 0,
      "rejected": 0,
      "resolved": 0,
      "P0": 0,
      "P1": 0,
      "P2": 0,
      "Skip": 0,
  }
  data, err = load_json_dict(findings_path, "findings.json")
  if err or data is None:
    return [err or "unreadable findings"], warnings, counts, None

  if root_err := _check_repo_root("findings.json", data.get("repo_root"), root):
    errors.append(root_err)

  errors.extend(_validate_audited_sha(data, state_dir, ledger_sha))

  items = data.get("findings")
  if not isinstance(items, list):
    return errors + ["findings.json 'findings' must be a list"], warnings, counts, data

  seen_ids: set[str] = set()
  for idx, f in enumerate(items):
    if not isinstance(f, dict):
      errors.append(f"findings[{idx}] must be an object, got {type(f).__name__}")
      continue

    fid = f.get("id")
    if not isinstance(fid, str) or not fid.strip():
      errors.append(f"findings[{idx}] missing non-empty string 'id'")
      fid = f"index[{idx}]"
    else:
      if fid in seen_ids:
        errors.append(f"Duplicate finding id: {fid}")
      seen_ids.add(fid)

    surf = f.get("surface")
    if surface_ids and (not isinstance(surf, str) or surf not in surface_ids):
      errors.append(f"{fid}: surface {surf!r} not declared in coverage-ledger.json")

    verdict = f.get("verdict")
    if verdict not in VALID_VERDICTS:
      errors.append(f"{fid}: invalid verdict {verdict!r}")
      continue
    counts[verdict] += 1

    if verdict == "confirmed":
      priority = f.get("priority")
      if priority not in VALID_PRIORITIES:
        errors.append(f"{fid}: confirmed finding has invalid priority {priority!r}")
      else:
        counts[priority] += 1

      conf = f.get("confidence")
      if not is_strict_number(conf) or conf < 80 or conf > 100:
        errors.append(
            f"{fid}: confirmed finding must have finite confidence 80..100, got {conf!r}"
        )

      auth = f.get("evidence_authority")
      if auth not in VALID_AUTHORITIES:
        errors.append(f"{fid}: invalid evidence_authority {auth!r}")

      if not isinstance(f.get("title"), str) or not f["title"].strip():
        errors.append(f"{fid}: confirmed finding missing non-empty 'title'")

      vby = f.get("verified_by")
      if vby is not None and vby not in VALID_VERIFIED_BY:
        errors.append(f"{fid}: invalid verified_by {vby!r}")

      if priority == "Skip":
        rationale = f.get("rationale") or f.get("evidence_summary")
        if not isinstance(rationale, str) or not rationale.strip():
          errors.append(f"{fid}: Skip finding requires 'rationale' or 'evidence_summary'")
        if f.get("effort") is not None and f.get("effort") not in VALID_EFFORTS:
          errors.append(f"{fid}: invalid effort {f.get('effort')!r}")
        anchors = f.get("anchors")
        if anchors is not None:
          if not isinstance(anchors, list):
            errors.append(f"{fid}: anchors must be a list when present")
          else:
            for a in anchors:
              aerr = check_file_anchor(root, a)
              if aerr:
                errors.append(f"{fid}: anchor error: {aerr}")
      else:
        if f.get("effort") not in VALID_EFFORTS:
          errors.append(f"{fid}: invalid effort {f.get('effort')!r}")
        for req_str in ("evidence_summary", "blast_radius", "concrete_fix"):
          val = f.get(req_str)
          if not isinstance(val, str) or not val.strip():
            errors.append(f"{fid}: confirmed {priority} finding missing '{req_str}'")

        ev_id = f.get("evidence_id")
        if auth in VALID_AUTHORITIES and auth != "static-read":
          if not ev_id:
            errors.append(
                f"{fid}: authority {auth!r} requires a retained 'evidence_id' handle"
            )
          else:
            eerr, ev_kind = check_evidence_id(state_dir, ev_id)
            if eerr:
              errors.append(f"{fid}: {eerr}")
            elif ev_kind == "summary" and priority in {"P0", "P1"}:
              warnings.append(
                  f"{fid}: {priority} finding uses summary-only evidence handle {ev_id!r}; prefer raw stdout + exact command/SQL"
              )
        elif ev_id is not None:
          eerr, _ = check_evidence_id(state_dir, ev_id)
          if eerr:
            errors.append(f"{fid}: {eerr}")

        anchors = f.get("anchors")
        if not isinstance(anchors, list) or not anchors:
          errors.append(f"{fid}: confirmed {priority} finding requires at least one anchor")
        else:
          for a in anchors:
            aerr = check_file_anchor(root, a)
            if aerr:
              errors.append(f"{fid}: anchor error: {aerr}")

    elif verdict == "needs_validation":
      if f.get("priority") is not None or f.get("severity") is not None:
        errors.append(f"{fid}: needs_validation MUST NOT carry priority or severity")
      uq = f.get("unresolved_question")
      if not isinstance(uq, str) or not uq.strip():
        errors.append(f"{fid}: needs_validation requires non-empty 'unresolved_question'")

    elif verdict == "rejected":
      dr = f.get("disproved_reason")
      if not isinstance(dr, str) or not dr.strip():
        errors.append(f"{fid}: rejected finding requires non-empty 'disproved_reason'")

    elif verdict == "resolved":
      rsha = f.get("resolved_sha")
      if not isinstance(rsha, str) or not rsha.strip():
        errors.append(f"{fid}: resolved finding requires non-empty 'resolved_sha'")

  return errors, warnings, counts, data


def verify_readonly_fingerprint(
    root: Path, state_dir: Path, ledger_path: Path, git_top: Path | None = None
) -> tuple[list[str], list[str]]:
  errors: list[str] = []
  warnings: list[str] = []
  preflight_path = state_dir / "preflight-summary.json"
  if preflight_path.is_symlink():
    errors.append(f"Refusing symlinked preflight-summary.json: {preflight_path}")
    return errors, warnings
  if not preflight_path.is_file():
    errors.append(
        "Missing preflight-summary.json (run preflight_scan.py first or pass --skip-fingerprint)"
    )
    return errors, warnings
  pf, err = load_json_dict(preflight_path, "preflight-summary.json")
  if err or not pf:
    errors.append(f"Corrupt or unreadable preflight-summary.json: {err}")
    return errors, warnings

  if root_err := _check_repo_root("preflight-summary.json", pf.get("repo_root"), root):
    errors.append(root_err)
    return errors, warnings

  fp = pf.get("workspace_fingerprint")
  if not isinstance(fp, dict) or not isinstance(fp.get("is_git"), bool):
    errors.append("Corrupt preflight-summary.json: missing valid workspace_fingerprint")
    return errors, warnings
  if not fp.get("is_git"):
    if (root / ".git").exists() or detect_git_top(root) is not None:
      errors.append(
          "Read-only fingerprint mismatch: repository is a git checkout but preflight recorded is_git=false"
      )
    return errors, warnings
  if fp.get("error"):
    errors.append(f"Preflight workspace fingerprint failed: {fp.get('error')}")
    return errors, warnings
  if not isinstance(fp.get("tracked_untracked_sha256"), str) or not fp.get("tracked_untracked_sha256"):
    errors.append("Corrupt preflight-summary.json: missing tracked_untracked_sha256")
    return errors, warnings
  if not isinstance(fp.get("untracked_contents_sha256"), str) or not fp.get("untracked_contents_sha256"):
    errors.append("Corrupt preflight-summary.json: missing untracked_contents_sha256")
    return errors, warnings

  rc_sha, cur_sha_raw = git_run(["rev-parse", "HEAD"], root)
  cur_sha = cur_sha_raw.strip() if rc_sha == 0 else None
  if fp.get("head_sha") and rc_sha != 0:
    errors.append("Read-only fingerprint check failed: git rev-parse HEAD failed")
    return errors, warnings
  if cur_sha != fp.get("head_sha"):
    errors.append(
        f"Read-only violation: HEAD changed during audit ({fp.get('head_sha')} -> {cur_sha})"
    )

  rc_st, out = git_run(["status", "--porcelain", "-uall", "--ignored", "-z"], root)
  if rc_st != 0:
    errors.append("Read-only fingerprint check failed: could not recompute git status")
    return errors, warnings

  tu = [e for e in out.split("\0") if e and not e.startswith("!! ")]
  ut_paths = [e[3:] for e in tu if e.startswith("?? ")]
  ig = [e for e in out.split("\0") if e and e.startswith("!! ")]
  cur_tu = hashlib.sha256("\0".join(sorted(tu)).encode("utf-8")).hexdigest()
  cur_ig = hashlib.sha256("\0".join(sorted(ig)).encode("utf-8")).hexdigest()

  if cur_tu != fp.get("tracked_untracked_sha256"):
    errors.append(
        "Read-only violation: tracked or untracked workspace file list changed since preflight scan"
    )

  if fp.get("head_sha"):
    if not isinstance(fp.get("worktree_diff_sha256"), str) or not fp.get("worktree_diff_sha256"):
      errors.append("Corrupt preflight-summary.json: missing worktree_diff_sha256")
    else:
      rc_diff, diff_out = git_run(["diff", "--no-ext-diff", "--no-textconv", "HEAD"], root)
      if rc_diff != 0:
        errors.append("Read-only fingerprint check failed: git diff HEAD failed")
      else:
        cur_diff = hashlib.sha256(diff_out.encode("utf-8", errors="replace")).hexdigest()
        if cur_diff != fp.get("worktree_diff_sha256"):
          errors.append(
              "Read-only violation: working-tree diff contents changed since preflight scan (edit inside dirty tracked file)"
          )

  untracked_base = git_top or detect_git_top(root) or root
  ut_hasher = hashlib.sha256()
  for rel in sorted(ut_paths):
    p = untracked_base / rel
    ut_hasher.update(rel.encode("utf-8", errors="replace") + b"\0")
    if p.is_file() and not p.is_symlink():
      try:
        ut_hasher.update(p.read_bytes())
      except OSError:
        ut_hasher.update(b"<unreadable>")
    ut_hasher.update(b"\0")
  if ut_hasher.hexdigest() != fp.get("untracked_contents_sha256"):
    errors.append(
        "Read-only violation: untracked WIP file contents changed since preflight scan"
    )

  if fp.get("ignored_sha256") and cur_ig != fp.get("ignored_sha256"):
    warnings.append(
        "Ignored files inside the repository changed since preflight scan (verify no tool wrote caches/binaries)"
    )

  dirty_count = (pf.get("git") or {}).get("dirty_count", 0)
  if isinstance(dirty_count, int) and dirty_count > 0:
    ldata, _ = load_json_dict(ledger_path, "coverage-ledger.json")
    if ldata and "worktree_dirty_count" not in ldata:
      warnings.append(
          f"Repository had {dirty_count} uncommitted file(s) at preflight; record 'worktree_dirty_count': {dirty_count} in coverage-ledger.json"
      )
  return errors, warnings


CORE_AUDIT_EXTS = {".json", ".md", ".txt", ".log"}


def _is_core_audit_file(rel: str, fp: Path) -> bool:
  ext = fp.suffix.lower()
  return (rel.startswith("evidence/") and ext == ".txt") or ext in CORE_AUDIT_EXTS


def is_binary_bytes(data: bytes) -> bool:
  sample = data[:8192]
  if b"\x00" in sample:
    return True
  for magic in (b"\x7fELF", b"\x89PNG\r\n\x1a\n", b"PK\x03\x04", b"\x1f\x8b", b"%PDF-"):
    if sample.startswith(magic):
      return True
  return False


def scan_state_dir_redaction(
    state_dir: Path,
    patterns: list[re.Pattern[str]],
    redact_resolved: Path | None,
) -> list[str]:
  all_patterns = [PEM_BEGIN_RE, PEM_END_RE, *patterns]
  errors: list[str] = []
  if not state_dir.is_dir():
    return errors

  for dirpath, dirnames, filenames in os.walk(state_dir, followlinks=False):
    kept_dirs: list[str] = []
    for d in sorted(dirnames):
      dp = Path(dirpath) / d
      if dp.is_symlink():
        rel_d = dp.relative_to(state_dir).as_posix()
        errors.append(f"Refusing symlinked directory in state_dir: {rel_d}")
      else:
        kept_dirs.append(d)
    dirnames[:] = kept_dirs

    for fname in sorted(filenames):
      fp = Path(dirpath) / fname
      rel = fp.relative_to(state_dir).as_posix()
      if fp.is_symlink():
        errors.append(f"Refusing symlinked file in state_dir: {rel}")
        continue
      if rel.startswith("pyc/") and fp.suffix.lower() == ".pyc":
        continue
      if redact_resolved and fp.resolve() == redact_resolved:
        continue
      flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
      try:
        fd = os.open(str(fp), flags)
      except OSError as exc:
        errors.append(f"Unreadable file in state_dir ({rel}): {exc}")
        continue
      try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode):
          errors.append(f"Refusing non-regular file in state_dir: {rel}")
          continue
        chunks: list[bytes] = []
        while True:
          chunk = os.read(fd, 65536)
          if not chunk:
            break
          chunks.append(chunk)
        raw_bytes = b"".join(chunks)
      except OSError as exc:
        errors.append(f"Unreadable file in state_dir ({rel}): {exc}")
        continue
      finally:
        os.close(fd)

      if not _is_core_audit_file(rel, fp) and is_binary_bytes(raw_bytes):
        errors.append(f"Unexpected binary file in state_dir: {rel}")
      decoded = raw_bytes.decode("utf-8", errors="replace")
      text_spaced = decoded.replace("\x00", " ")
      text_stripped = decoded.replace("\x00", "")
      for idx, pat in enumerate(all_patterns):
        if pat.search(text_spaced) or (
            text_stripped != text_spaced and pat.search(text_stripped)
        ):
          errors.append(f"Redaction failure: sensitive pattern #{idx + 1} matched in {rel}")
  return errors


def _digest_blocking_errors(
    root: Path,
    state_dir: Path,
    findings_data: dict[str, Any] | None,
    redact_errors: list[str],
) -> list[str]:
  errors: list[str] = list(redact_errors)
  findings_path = state_dir / "findings.json"
  if findings_data is None:
    if findings_path.exists() or findings_path.is_symlink():
      errors.append(f"Unreadable or invalid findings.json in {state_dir}")
  elif err := _check_repo_root("findings.json", findings_data.get("repo_root"), root):
    errors.append(err)
  ledger_path = state_dir / "coverage-ledger.json"
  if ledger_path.exists() or ledger_path.is_symlink():
    ldata, lerr = load_json_dict(ledger_path, "coverage-ledger.json")
    if lerr:
      errors.append(lerr)
    elif ldata is not None:
      if err := _check_repo_root("coverage-ledger.json", ldata.get("repo_root"), root):
        errors.append(err)
  return errors


def print_digest(
    findings_data: dict[str, Any] | None,
    patterns: list[re.Pattern[str]] | None = None,
) -> None:
  if not findings_data or not isinstance(findings_data.get("findings"), list):
    return
  lines: list[str] = []
  rejected: list[str] = []
  for f in findings_data["findings"]:
    if not isinstance(f, dict):
      continue
    fid = f.get("id", "?")
    v = f.get("verdict", "?")
    pr = f.get("priority") or "-"
    title = f.get("title", "")
    anchors = f.get("anchors") or []
    a0 = (
        f"{anchors[0].get('file')}:{anchors[0].get('line')}"
        if anchors and isinstance(anchors[0], dict)
        else "-"
    )
    if v == "rejected":
      rejected.append(f"{fid} | {title} | reason: {f.get('disproved_reason', '')}")
    else:
      lines.append(f"{fid} | {v} | {pr} | {a0} | {title}")
  active = BUILTIN_SECRET_PATTERNS if patterns is None else patterns
  _emit_json({"digest": lines, "rejected": rejected}, active, indent=2)


def main() -> int:
  parser = argparse.ArgumentParser(description="Validate project-audit JSON artifacts")
  parser.add_argument("--root", required=True, help="Audited repository root")
  parser.add_argument("--state-dir", required=True, help="Audit state directory")
  parser.add_argument(
      "--redact-file",
      default=None,
      help="Optional file with one fixed literal per line to check across state_dir",
  )
  parser.add_argument(
      "--skip-fingerprint",
      action="store_true",
      help="Skip read-only workspace fingerprint comparison",
  )
  parser.add_argument(
      "--digest",
      action="store_true",
      help="Print compact findings + rejected digest instead of validation JSON",
  )
  args = parser.parse_args()

  root, root_err = _normalize_path(args.root)
  if root_err or root is None:
    msg = f"Invalid --root {args.root!r}: {root_err or 'invalid path'}"
    _emit_json(_error_envelope([msg]), BUILTIN_SECRET_PATTERNS)
    return 1

  redact_patterns, redact_resolved, pat_err = load_redact_patterns(args.redact_file)
  if pat_err:
    _emit_json(_error_envelope([pat_err]), BUILTIN_SECRET_PATTERNS)
    return 2

  git_top = detect_git_top(root) if root.is_dir() else None
  state_dir, state_err = validate_state_dir(args.state_dir, root=root, git_top=git_top)
  if state_err or state_dir is None:
    msg = state_err or "Invalid --state-dir"
    _emit_json(_error_envelope([msg]), redact_patterns)
    return 2

  ledger_errors, surface_ids, ledger_sha = validate_ledger(
      root, state_dir / "coverage-ledger.json"
  )
  finding_errors, finding_warnings, counts, findings_data = validate_findings(
      root, state_dir, state_dir / "findings.json", surface_ids, ledger_sha
  )
  fp_errors, fp_warnings = (
      ([], [])
      if args.skip_fingerprint
      else verify_readonly_fingerprint(
          root, state_dir, state_dir / "coverage-ledger.json", git_top=git_top
      )
  )
  redact_errors = scan_state_dir_redaction(state_dir, redact_patterns, redact_resolved)

  if args.digest:
    digest_errors = _digest_blocking_errors(root, state_dir, findings_data, redact_errors)
    if digest_errors:
      _emit_json(_error_envelope(digest_errors), redact_patterns, indent=2)
      return 1
    print_digest(findings_data, redact_patterns)
    return 0

  all_errors = ledger_errors + finding_errors + fp_errors + redact_errors
  all_warnings = finding_warnings + fp_warnings
  result: dict[str, Any] = {
      "ok": len(all_errors) == 0,
      "counts": counts,
      "error_count": len(all_errors),
      "errors": all_errors,
      "warnings": all_warnings,
  }
  if all_errors:
    result["error"] = all_errors[0]
  _emit_json(result, redact_patterns, indent=2)
  return 0 if result["ok"] else 1


if __name__ == "__main__":
  sys.exit(main())
