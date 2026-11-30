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
import subprocess
from datetime import datetime, timezone
from pathlib import Path

SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
VALID_AUTHORITIES = {
    "static-read",
    "static-tool",
    "fixture-test",
    "live-runtime",
    "live-data",
}
GIT_SAFE_PREFIX = [
    "git",
    "--no-optional-locks",
    "-c", "core.fsmonitor=false",
    "-c", "diff.external=",
    "-c", "core.hooksPath=/dev/null",
    "-c", "log.showSignature=false",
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
BUILTIN_SECRET_PATTERNS = [
    re.compile(r"\bAI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(r"\bya" + r"29\.[0-9A-Za-z._\-]{20,}"),
    re.compile(r"\bgh" + r"[pousr]_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bgithub_" + r"pat_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bgl" + r"pat-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(r"\bxo" + r"x[baprs]-[A-Za-z0-9\-]{10,}\b"),
    re.compile(r"\bsk" + r"-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(r"\b(?:AK" + r"IA|AS" + r"IA)[0-9A-Z]{16}\b"),
    re.compile(
        r"(?i)\bauthoriz" + r"ation\s*:\s*bea" + r"rer\s+(?!\[REDACTED\])[A-Za-z0-9._\-~+/]+=*"
    ),
    re.compile(r"\bey" + r"J[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{3,}\.[A-Za-z0-9_-]{8,}\b"),
    re.compile(
        r"\b[a-zA-Z][a-zA-Z0-9+.\-]*:" + r"//[^/\s:@]*:(?!\[REDACTED\])[^/\s@]+@[^\s/\"']+"
    ),
    re.compile(
        r"(?i)\b(?:[A-Z0-9_]*_)?(?:"
        + r"pass" + r"word|pass" + r"wd|"
        + r"api_" + r"key|api-" + r"key|api" + r"key|"
        + r"access_" + r"tok" + r"en|auth_" + r"tok" + r"en|refresh_" + r"tok" + r"en|"
        + r"client_" + r"sec" + r"ret|"
        + r"tok" + r"en|sec" + r"ret"
        + r")\s*(?<![=!<>])=(?!=)\s*(?!['\"]?\[REDACTED\])(?:\"[^\"]{3,}\"|'[^']{3,}'|[^\s,;\"']{3,})"
    ),
]


def sanitized_git_env() -> dict[str, str]:
  env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
  env["GIT_TERMINAL_PROMPT"] = "0"
  env["GIT_NO_LAZY_FETCH"] = "1"
  return env


def detect_git_top(root: Path) -> Path | None:
  try:
    proc = subprocess.run(
        [*GIT_SAFE_PREFIX, "rev-parse", "--show-toplevel"],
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


def _is_within(path: Path, base: Path) -> bool:
  try:
    path.relative_to(base)
    return True
  except ValueError:
    return False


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


def _find_symlink_component(raw_path: Path, checked_roots: list[Path]) -> Path | None:
  cur = Path(raw_path.anchor) if raw_path.is_absolute() else Path.cwd()
  for part in raw_path.parts:
    if part == raw_path.anchor:
      continue
    cur = cur / part
    if part != ".." and cur.is_symlink():
      if len(cur.parts) > 2 or any(_is_within(cur, r) for r in checked_roots):
        return cur
  raw_abs = Path(os.path.abspath(str(raw_path)))
  if raw_abs.is_symlink():
    return raw_abs
  for anc in raw_abs.parents:
    if anc == anc.parent:
      break
    if anc.is_symlink():
      if len(anc.parts) > 2 or any(_is_within(anc, r) for r in checked_roots):
        return anc
  return None


def validate_state_dir(
    raw_state_dir: str,
    root: Path | None = None,
) -> tuple[Path | None, str | None]:
  raw_path = Path(raw_state_dir).expanduser()
  repo_bases: list[Path] = []
  if root is not None:
    resolved_root = root.resolve()
    repo_bases.append(resolved_root)
    if resolved_root.is_dir():
      git_top = detect_git_top(resolved_root)
      if git_top is not None and git_top not in repo_bases:
        repo_bases.append(git_top)
  else:
    cwd = Path.cwd().resolve()
    repo_bases.append(cwd)
    cwd_top = detect_git_top(cwd)
    if cwd_top is not None and cwd_top not in repo_bases:
      repo_bases.append(cwd_top)

  homes = _collect_homes()
  bad_sym = _find_symlink_component(raw_path, homes + repo_bases)
  if bad_sym is not None:
    return None, f"Refusing symlinked --state-dir or ancestor: {bad_sym}"

  state_dir = Path(os.path.abspath(str(raw_path))).resolve()
  for base in repo_bases:
    if _is_within(state_dir, base):
      return None, (
          f"Refusing --state-dir inside audited repository: "
          f"{state_dir} is inside {base}"
      )

  for h in homes:
    if _is_within(state_dir, (h / ".gemini").resolve()):
      return None, f"Refusing --state-dir inside sensitive Gemini directory: {state_dir}"
    if _is_within(state_dir, (h / ".config" / "sh-agent").resolve()):
      return None, f"Refusing --state-dir inside sensitive config directory: {state_dir}"
    fyr_dir = (h / ".config" / "fyr").resolve()
    fyr_audit_dir = (fyr_dir / "audit").resolve()
    if _is_within(state_dir, fyr_dir):
      if not (_is_within(state_dir, fyr_audit_dir) and state_dir != fyr_audit_dir):
        return None, (
            f"Refusing --state-dir inside protected fyr config directory "
            f"(only strict descendants of {fyr_audit_dir} are permitted): {state_dir}"
        )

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


def write_private_file(path: Path, text: str) -> int:
  if path.is_symlink():
    raise OSError(f"Refusing symlinked target file: {path}")
  flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | getattr(os, "O_NOFOLLOW", 0)
  fd = os.open(str(path), flags, 0o600)
  try:
    os.fchmod(fd, 0o600)
    data = text.encode("utf-8", errors="replace")
    with os.fdopen(fd, "wb") as fh:
      fd = -1
      fh.write(data)
    return len(data)
  finally:
    if fd >= 0:
      os.close(fd)


def redact_pem_blocks(text: str) -> str:
  if not PEM_BEGIN_RE.search(text):
    return text
  out: list[str] = []
  in_pem = False
  for line in text.splitlines(keepends=True):
    eol = "\n" if line.endswith("\n") else ""
    if not in_pem:
      pos = 0
      emitted: list[str] = []
      while True:
        m = PEM_BEGIN_RE.search(line, pos)
        if not m:
          emitted.append(line[pos:])
          break
        emitted.append(line[pos:m.start()])
        m_end = PEM_END_RE.search(line, m.end())
        if m_end:
          emitted.append("[REDACTED]")
          pos = m_end.end()
        else:
          emitted.append("[REDACTED]" + eol)
          in_pem = True
          break
      out.append("".join(emitted))
    else:
      m_end = PEM_END_RE.search(line)
      if m_end:
        in_pem = False
        suffix = line[m_end.end():]
        if suffix.strip():
          out.append(suffix)
  return "".join(out)


def load_patterns(redact_file: str | None) -> tuple[list[re.Pattern[str]], str | None]:
  patterns = list(BUILTIN_SECRET_PATTERNS)
  if not redact_file:
    return patterns, None
  rp = Path(redact_file).expanduser()
  if rp.is_symlink():
    return [], f"Refusing symlinked --redact-file: {redact_file!r}"
  try:
    st = rp.stat()
  except OSError as exc:
    return [], f"Cannot read --redact-file {redact_file!r}: {exc}"
  if not rp.is_file():
    return [], f"--redact-file is not a regular file: {redact_file!r}"
  if st.st_size > MAX_REDACT_FILE_BYTES:
    return [], f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte limit ({st.st_size} bytes)"
  try:
    raw_bytes = rp.read_bytes()
  except OSError as exc:
    return [], f"Cannot read --redact-file {redact_file!r}: {exc}"
  if len(raw_bytes) > MAX_REDACT_FILE_BYTES:
    return [], f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte limit"
  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return [], f"--redact-file exceeds {MAX_REDACT_LINES} line limit ({len(lines)} lines)"
  for idx, raw_line in enumerate(lines, start=1):
    line = raw_line.strip()
    if not line or line.startswith("#"):
      continue
    if len(line) > MAX_REDACT_LINE_LEN:
      return [], f"--redact-file line {idx} exceeds {MAX_REDACT_LINE_LEN} char limit"
    patterns.append(re.compile(re.escape(line)))
  return patterns, None


def redact_text(text: str, patterns: list[re.Pattern[str]]) -> str:
  out = redact_pem_blocks(text)
  for pat in patterns:
    out = pat.sub("[REDACTED]", out)
  return out


def validate_header_value(name: str, value: str) -> str | None:
  if "\r" in value or "\n" in value or "\x00" in value:
    return f"Invalid {name}: CR/LF/NUL control characters are forbidden in evidence headers"
  return None


def main() -> int:
  os.umask(0o077)
  parser = argparse.ArgumentParser(description="Save redacted evidence handle or state file")
  parser.add_argument("--state-dir", required=True)
  parser.add_argument("--root", default=None, help="Audited repository root for containment check")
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

  root_path = Path(args.root).expanduser().resolve() if args.root else None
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

  try:
    raw = (
        Path(args.input_file).read_text(encoding="utf-8", errors="replace")
        if args.input_file
        else sys.stdin.read()
    )
  except OSError as exc:
    print(json.dumps({"error": f"Cannot read input: {exc}"}))
    return 2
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
