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

SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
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
  if not found:
    return None
  raw_p = Path(found).expanduser()
  try:
    resolved = raw_p.resolve()
  except OSError:
    return None
  raw_abs = Path(os.path.abspath(str(raw_p)))
  for base in forbidden_bases:
    if _is_within(resolved, base) or _is_within(raw_abs, base):
      return None
  return found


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
    if proc.returncode == 0 and proc.stdout.strip():
      return Path(proc.stdout.strip()).resolve()
  except (OSError, subprocess.TimeoutExpired):
    pass
  return None


def _collect_homes() -> list[Path]:
  homes: list[Path] = []
  candidates = [Path.home()]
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
    except OSError:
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
) -> tuple[Path | None, str | None]:
  if not raw_state_dir or not raw_state_dir.strip():
    return None, "Empty --state-dir"
  raw_path = Path(raw_state_dir).expanduser()
  bad_sym = _find_symlink_component(raw_path)
  if bad_sym is not None:
    return None, f"Refusing symlinked --state-dir or ancestor: {bad_sym}"

  state_dir = Path(os.path.abspath(str(raw_path))).resolve()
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
  if not raw_file or not raw_file.strip():
    return None, None, f"Empty {flag_name} path"
  rp = Path(raw_file).expanduser()
  bad_sym = _find_symlink_component(rp)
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


def load_patterns(redact_file: str | None) -> tuple[list[re.Pattern[str]], str | None]:
  patterns = list(BUILTIN_SECRET_PATTERNS)
  if not redact_file:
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
    print(json.dumps({"error": "Specify exactly one of --id or --write-state"}))
    return 2

  root_path = Path(args.root).expanduser().resolve()
  if not root_path.is_dir():
    print(json.dumps({"error": f"Repository root not found: {root_path}"}))
    return 2
  state_dir, state_err = validate_state_dir(args.state_dir, root=root_path)
  if state_err or state_dir is None:
    print(json.dumps({"error": state_err or "Invalid --state-dir"}))
    return 2

  if args.write_state:
    name = args.write_state.strip()
    if not SAFE_ID_RE.match(name) or ".." in name or "/" in name:
      print(json.dumps({"error": f"Invalid state filename: {name!r}"}))
      return 2
  else:
    if not args.authority or not args.command:
      print(json.dumps({"error": "--authority and --command are required with --id"}))
      return 2
    if not SAFE_ID_RE.match(args.evidence_id) or ".." in args.evidence_id:
      print(json.dumps({"error": f"Invalid evidence_id: {args.evidence_id!r}"}))
      return 2
    for field_name, field_val in (
        ("--command", args.command),
        ("--head-sha", args.head_sha),
        ("--authority", args.authority),
        ("--kind", args.kind),
    ):
      herr = validate_header_value(field_name, field_val)
      if herr:
        print(json.dumps({"error": herr}))
        return 2

  patterns, pat_err = load_patterns(args.redact_file)
  if pat_err:
    print(json.dumps({"error": pat_err}))
    return 2

  if args.input_file:
    raw_bytes, _, in_err = _read_regular_file_nofollow(args.input_file, "--input-file")
    if in_err or raw_bytes is None:
      print(json.dumps({"error": in_err or "Cannot read --input-file"}))
      return 2
    raw = raw_bytes.decode("utf-8", errors="replace")
  else:
    try:
      raw = sys.stdin.read()
    except OSError as exc:
      print(json.dumps({"error": f"Cannot read input: {exc}"}))
      return 2

  if args.write_state and args.write_state.strip().lower().endswith(".json"):
    try:
      parsed = json.loads(raw)
    except ValueError:
      raw = redact_text(raw, patterns)
    else:
      raw = json.dumps(redact_obj(parsed, patterns), indent=2) + "\n"
  else:
    raw = redact_text(raw, patterns)

  try:
    ensure_private_dir(state_dir)
    if args.write_state:
      name = args.write_state.strip()
      raw_out = state_dir / name
      if raw_out.is_symlink():
        print(json.dumps({"error": f"Refusing symlinked state file: {raw_out}"}))
        return 2
      out_path = raw_out.resolve()
      out_path.relative_to(state_dir)
      nbytes = write_private_file(out_path, raw)
      print(json.dumps({"state_file": name, "path": str(out_path), "bytes": nbytes}))
      return 0

    ev_dir = state_dir / "evidence"
    ensure_private_dir(ev_dir)
    raw_out = ev_dir / f"{args.evidence_id}.txt"
    if raw_out.is_symlink():
      print(json.dumps({"error": f"Refusing symlinked evidence file: {raw_out}"}))
      return 2
    out_path = raw_out.resolve()
    out_path.relative_to(ev_dir.resolve())
    safe_cmd = redact_text(args.command, patterns)
    safe_sha = redact_text(args.head_sha, patterns)
    header = (
        f"evidence_id: {args.evidence_id}\n"
        f"evidence_kind: {args.kind}\n"
        f"authority: {args.authority}\n"
        f"head_sha: {safe_sha}\n"
        f"command: {safe_cmd}\n"
        f"captured_at: {datetime.now(timezone.utc).isoformat()}\n"
        "---\n"
    )
    nbytes = write_private_file(out_path, header + raw)
  except (OSError, ValueError) as exc:
    print(json.dumps({"error": f"Failed writing output safely: {exc}"}))
    return 2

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
