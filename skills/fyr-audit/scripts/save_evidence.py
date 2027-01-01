#!/usr/bin/env python3
"""Helper to persist redacted evidence handles and state files outside the repo.

Using --write-state for coverage-ledger.json / findings.json / invariants.md
keeps strictly read-only audits separate from editor/code-edit hooks while
enforcing 0700/0600 permissions, ADR-505 path refusals, and secret redaction.
"""

from __future__ import annotations

import sys

sys.dont_write_bytecode = True

import argparse
import json
import os
import re
import stat
from datetime import datetime, timezone
from pathlib import Path

_SCRIPT_DIR = Path(__file__).resolve().parent
if Path(__file__).parent.is_symlink() or (_SCRIPT_DIR / "audit_guard.py").is_symlink():
  raise SystemExit('{"error": "Refusing symlinked audit_guard.py"}')
if str(_SCRIPT_DIR) not in sys.path:
  sys.path.insert(0, str(_SCRIPT_DIR))
import audit_guard  # noqa: E402

SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
VALID_AUTHORITIES = {
    "static-read",
    "static-tool",
    "fixture-test",
    "live-runtime",
    "live-data",
}


MAX_PAYLOAD_BYTES = 16 * 1024 * 1024
_READ_CHUNK_BYTES = 65536


def _fail(msg: str, patterns: list[re.Pattern[str]] | None = None) -> int:
  active = audit_guard.BUILTIN_REDACT_PATTERNS if patterns is None else patterns
  print(json.dumps(audit_guard.redact_obj({"error": msg}, active)))
  return 2


def _read_stdin_bounded() -> tuple[str | None, str | None]:
  chunks: list[bytes] = []
  total = 0
  buf = getattr(sys.stdin, "buffer", None)
  try:
    while True:
      raw_chunk = buf.read(_READ_CHUNK_BYTES) if buf is not None else sys.stdin.read(_READ_CHUNK_BYTES)
      if not raw_chunk:
        break
      chunk = raw_chunk if isinstance(raw_chunk, bytes) else raw_chunk.encode("utf-8", errors="replace")
      total += len(chunk)
      if total > MAX_PAYLOAD_BYTES:
        return None, f"Stdin payload exceeds {MAX_PAYLOAD_BYTES} byte cap"
      chunks.append(chunk)
  except OSError as exc:
    return None, f"Cannot read stdin: {exc}"
  return b"".join(chunks).decode("utf-8", errors="replace"), None


def _read_payload(input_file: str | None) -> tuple[str | None, str | None]:
  if input_file is None:
    return _read_stdin_bounded()
  raw_path, exp_err = audit_guard._expand_tilde(input_file)
  if exp_err or raw_path is None:
    return None, f"Invalid --input-file {input_file!r}: {exp_err}"
  try:
    sym_err = audit_guard.reject_symlink_components(raw_path)
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --input-file {input_file!r}: {exc}"
  if sym_err:
    return None, sym_err
  flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
  try:
    fd = os.open(str(raw_path), flags)
  except OSError as exc:
    return None, f"Cannot open --input-file {input_file!r}: {exc}"
  try:
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode):
      return None, f"--input-file is not a regular file: {input_file!r}"
    if st.st_size > MAX_PAYLOAD_BYTES:
      return None, f"--input-file exceeds {MAX_PAYLOAD_BYTES} byte cap"
    chunks: list[bytes] = []
    total = 0
    while True:
      chunk = os.read(fd, _READ_CHUNK_BYTES)
      if not chunk:
        break
      total += len(chunk)
      if total > MAX_PAYLOAD_BYTES:
        return None, f"--input-file exceeds {MAX_PAYLOAD_BYTES} byte cap"
      chunks.append(chunk)
    return b"".join(chunks).decode("utf-8", errors="replace"), None
  except OSError as exc:
    return None, f"Cannot read --input-file {input_file!r}: {exc}"
  finally:
    os.close(fd)


def _redact_state_payload(name: str, raw: str, patterns: list[re.Pattern[str]]) -> str:
  if name.lower().endswith(".json"):
    try:
      parsed = json.loads(raw)
      return json.dumps(audit_guard.redact_obj(parsed, patterns), indent=2) + "\n"
    except (ValueError, RecursionError):
      pass
  return audit_guard.redact_text(raw, patterns)


def _write_state_file(
    state_dir: Path, name: str, raw: str, patterns: list[re.Pattern[str]]
) -> int:
  raw_out = state_dir / name
  if raw_out.is_symlink():
    return _fail(f"Refusing symlinked state file: {raw_out}", patterns)
  out_path = raw_out.resolve()
  if not audit_guard._is_relative_to(out_path, state_dir):
    return _fail(f"State path escapes state_dir: {name!r}", patterns)
  clean = _redact_state_payload(name, raw, patterns)
  size, write_err = audit_guard.write_private_text(out_path, clean)
  if write_err:
    return _fail(write_err, patterns)
  print(json.dumps({"state_file": name, "path": str(out_path), "bytes": size}))
  return 0


def _write_evidence_file(
    state_dir: Path, args: argparse.Namespace, raw: str, patterns: list[re.Pattern[str]]
) -> int:
  ev_dir = state_dir / "evidence"
  ev_dir_err = audit_guard.ensure_secure_dir(ev_dir)
  if ev_dir_err:
    return _fail(ev_dir_err, patterns)
  raw_out = ev_dir / f"{args.evidence_id}.txt"
  if raw_out.is_symlink():
    return _fail(f"Refusing symlinked evidence file: {raw_out}", patterns)
  out_path = raw_out.resolve()
  if not audit_guard._is_relative_to(out_path, ev_dir.resolve()):
    return _fail(f"Evidence path escapes evidence dir: {args.evidence_id!r}", patterns)

  safe_id = audit_guard.sanitize_header_value(args.evidence_id, patterns)
  safe_kind = audit_guard.sanitize_header_value(args.kind, patterns)
  safe_auth = audit_guard.sanitize_header_value(args.authority, patterns)
  safe_sha = audit_guard.sanitize_header_value(args.head_sha, patterns)
  safe_cmd = audit_guard.sanitize_header_value(args.command, patterns)
  clean_body = audit_guard.redact_text(raw, patterns)
  header = (
      f"evidence_id: {safe_id}\n"
      f"evidence_kind: {safe_kind}\n"
      f"authority: {safe_auth}\n"
      f"head_sha: {safe_sha}\n"
      f"command: {safe_cmd}\n"
      f"captured_at: {datetime.now(timezone.utc).isoformat()}\n"
      "---\n"
  )
  size, write_err = audit_guard.write_private_text(out_path, header + clean_body)
  if write_err:
    return _fail(write_err, patterns)
  print(json.dumps({
      "evidence_id": args.evidence_id,
      "evidence_kind": args.kind,
      "authority": args.authority,
      "path": str(out_path),
      "bytes": size,
  }))
  return 0


def _parse_args() -> argparse.Namespace:
  parser = argparse.ArgumentParser(description="Save redacted evidence handle or state file")
  parser.add_argument("--state-dir", required=True)
  parser.add_argument("--root", default=None, help="Audited repository root for ADR-505 containment check (defaults to cwd)")
  parser.add_argument("--home", default=None, help="Optional home directory for ADR-505 config-root refusal checks")
  parser.add_argument("--id", default=None, dest="evidence_id", help="Evidence ID under evidence/<id>.txt")
  parser.add_argument("--write-state", default=None, help="State filename directly under state_dir (e.g. findings.json)")
  parser.add_argument("--authority", default=None, choices=sorted(VALID_AUTHORITIES))
  parser.add_argument("--kind", default="raw", choices=["raw", "summary"], help="Whether payload is verbatim raw output or a summary")
  parser.add_argument("--command", default=None)
  parser.add_argument("--head-sha", default="unknown")
  parser.add_argument("--redact-file", default=None)
  parser.add_argument("--input-file", default=None, help="Read content from file instead of stdin")
  return parser.parse_args()


def _validate_target_args(args: argparse.Namespace) -> str | None:
  if args.write_state:
    name = args.write_state.strip()
    if not SAFE_ID_RE.match(name) or ".." in name or "/" in name:
      return f"Invalid state filename: {name!r}"
    return None
  if not args.authority or not args.command:
    return "--authority and --command are required with --id"
  if not SAFE_ID_RE.match(args.evidence_id) or ".." in args.evidence_id:
    return f"Invalid evidence_id: {args.evidence_id!r}"
  for field_name, field_val in (
      ("--id", args.evidence_id),
      ("--command", args.command),
      ("--head-sha", args.head_sha),
      ("--authority", args.authority),
      ("--kind", args.kind),
  ):
    hdr_err = audit_guard.validate_header_field(field_name, field_val)
    if hdr_err:
      return hdr_err
  return None


def main() -> int:
  os.umask(0o077)
  args = _parse_args()
  if bool(args.evidence_id) == bool(args.write_state):
    return _fail("Specify exactly one of --id or --write-state")

  patterns, _, redact_err = audit_guard.load_redact_patterns(args.redact_file)
  if redact_err or patterns is None:
    return _fail(redact_err or "Invalid --redact-file")

  home_dir, home_err = audit_guard.resolve_home_dir(args.home)
  if home_err or home_dir is None:
    return _fail(home_err or f"Invalid --home {args.home!r}", patterns)
  if args.root is not None:
    root_path, root_err = audit_guard.resolve_root_dir(args.root)
    if root_err or root_path is None:
      return _fail(root_err or f"Invalid --root {args.root!r}", patterns)
  else:
    root_path = Path.cwd().resolve()
  state_dir, state_err = audit_guard.validate_state_dir(
      args.state_dir, home_dir, root=root_path, explicit_home=args.home is not None
  )
  if state_err or state_dir is None:
    return _fail(state_err or "Invalid --state-dir", patterns)

  target_err = _validate_target_args(args)
  if target_err:
    return _fail(target_err, patterns)

  raw, read_err = _read_payload(args.input_file)
  if read_err or raw is None:
    return _fail(read_err or "Failed to read input payload", patterns)

  dir_err = audit_guard.ensure_secure_dir(state_dir)
  if dir_err:
    return _fail(dir_err, patterns)

  if args.write_state:
    return _write_state_file(state_dir, args.write_state.strip(), raw, patterns)
  return _write_evidence_file(state_dir, args, raw, patterns)


if __name__ == "__main__":
  sys.exit(main())
