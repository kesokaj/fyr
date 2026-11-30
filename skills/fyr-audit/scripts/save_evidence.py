#!/usr/bin/env python3
"""Helper to persist redacted evidence handles and state files outside the repo.

Using --write-state for coverage-ledger.json / findings.json / invariants.md
keeps strictly read-only audits separate from editor/code-edit hooks while
enforcing umask 0077, ADR-505 path refusals, and automatic secret redaction.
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
BUILTIN_REDACT = [
    re.compile(
        r"-----BEG" + r"IN [A-Z0-9 ]+ PRIV" + r"ATE KEY-----[\s\S]*?"
        + r"-----END [A-Z0-9 ]+ PRIV" + r"ATE KEY-----"
    ),
    re.compile(r"\bAI" + r"za[0-9A-Za-z\-_]{30,50}\b"),
    re.compile(r"\bgh" + r"[pousr]_[A-Za-z0-9_]{20,}\b"),
    re.compile(r"\bsk" + r"-[A-Za-z0-9\-_]{20,}\b"),
    re.compile(r"\bAK" + r"IA[0-9A-Z]{16}\b"),
    re.compile(r"(?i)\b(authorization\s*:\s*bearer\s+)[A-Za-z0-9._\-~+/]+=*"),
]


def detect_git_top(root: Path) -> Path | None:
  try:
    proc = subprocess.run(
        ["git", "--no-optional-locks", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel"],
        cwd=str(root),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=15,
        check=False,
    )
    if proc.returncode == 0 and proc.stdout.strip():
      return Path(proc.stdout.strip()).resolve()
  except (OSError, subprocess.TimeoutExpired):
    pass
  return None


def validate_state_dir(
    raw_state_dir: str,
    home_dir: Path,
    root: Path | None = None,
) -> tuple[Path | None, str | None]:
  raw_path = Path(raw_state_dir).expanduser()
  if raw_path.is_symlink():
    return None, f"Refusing symlinked --state-dir: {raw_path}"
  state_dir = raw_path.resolve()

  bases: list[Path] = []
  if root is not None:
    resolved_root = root.resolve()
    bases.append(resolved_root)
    if resolved_root.is_dir():
      git_top = detect_git_top(resolved_root)
      if git_top is not None and git_top not in bases:
        bases.append(git_top)
  for forbidden_base in bases:
    try:
      state_dir.relative_to(forbidden_base)
      return None, (
          f"Refusing --state-dir inside audited repository: "
          f"{state_dir} is inside {forbidden_base}"
      )
    except ValueError:
      pass

  homes = [home_dir.resolve()]
  real_home = Path.home().resolve()
  if real_home not in homes:
    homes.append(real_home)
  for h in homes:
    fyr_cfg = (h / ".config" / "fyr").resolve()
    if state_dir == fyr_cfg:
      return None, f"Refusing --state-dir equal to fyr config directory: {state_dir}"
    agy_cfg = (h / ".gemini" / "config").resolve()
    try:
      state_dir.relative_to(agy_cfg)
      return None, f"Refusing --state-dir targeting Antigravity config directory: {state_dir}"
    except ValueError:
      pass

  return state_dir, None


def load_patterns(redact_file: str | None) -> list[re.Pattern[str]]:
  patterns = list(BUILTIN_REDACT)
  if redact_file:
    rp = Path(redact_file).expanduser()
    if rp.is_file():
      for line in rp.read_text(encoding="utf-8", errors="replace").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
          continue
        try:
          patterns.append(re.compile(line))
        except re.error:
          patterns.append(re.compile(re.escape(line)))
  return patterns


def main() -> int:
  os.umask(0o077)
  parser = argparse.ArgumentParser(description="Save redacted evidence handle or state file")
  parser.add_argument("--state-dir", required=True)
  parser.add_argument("--root", default=None, help="Optional audited repository root for ADR-505 containment check")
  parser.add_argument("--home", default=None, help="Optional home directory for ADR-505 config-root refusal checks")
  parser.add_argument("--id", default=None, dest="evidence_id", help="Evidence ID under evidence/<id>.txt")
  parser.add_argument("--write-state", default=None, help="State filename directly under state_dir (e.g. findings.json)")
  parser.add_argument("--authority", default=None, choices=sorted(VALID_AUTHORITIES))
  parser.add_argument("--kind", default="raw", choices=["raw", "summary"], help="Whether payload is verbatim raw output or a summary")
  parser.add_argument("--command", default=None)
  parser.add_argument("--head-sha", default="unknown")
  parser.add_argument("--redact-file", default=None)
  parser.add_argument("--input-file", default=None, help="Read content from file instead of stdin")
  args = parser.parse_args()

  if bool(args.evidence_id) == bool(args.write_state):
    print(json.dumps({"error": "Specify exactly one of --id or --write-state"}))
    return 2

  home_dir = Path(args.home).expanduser().resolve() if args.home else Path.home().resolve()
  root_path = Path(args.root).expanduser().resolve() if args.root else None
  state_dir, state_err = validate_state_dir(args.state_dir, home_dir, root=root_path)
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

  patterns = load_patterns(args.redact_file)
  raw = (
      Path(args.input_file).read_text(encoding="utf-8", errors="replace")
      if args.input_file
      else sys.stdin.read()
  )
  for pat in patterns:
    raw = pat.sub("[REDACTED]", raw)

  state_dir.mkdir(parents=True, exist_ok=True)

  if args.write_state:
    name = args.write_state.strip()
    raw_out = state_dir / name
    if raw_out.is_symlink():
      print(json.dumps({"error": f"Refusing symlinked state file: {raw_out}"}))
      return 2
    out_path = raw_out.resolve()
    try:
      out_path.relative_to(state_dir)
    except ValueError:
      print(json.dumps({"error": f"State path escapes state_dir: {name!r}"}))
      return 2
    out_path.write_text(raw, encoding="utf-8", errors="replace")
    print(json.dumps({"state_file": name, "path": str(out_path), "bytes": out_path.stat().st_size}))
    return 0

  ev_dir = state_dir / "evidence"
  if ev_dir.is_symlink():
    print(json.dumps({"error": f"Refusing symlinked evidence directory: {ev_dir}"}))
    return 2
  ev_dir.mkdir(parents=True, exist_ok=True)
  raw_out = ev_dir / f"{args.evidence_id}.txt"
  if raw_out.is_symlink():
    print(json.dumps({"error": f"Refusing symlinked evidence file: {raw_out}"}))
    return 2
  out_path = raw_out.resolve()
  try:
    out_path.relative_to(ev_dir.resolve())
  except ValueError:
    print(json.dumps({"error": f"Evidence path escapes evidence dir: {args.evidence_id!r}"}))
    return 2
  header = (
      f"evidence_id: {args.evidence_id}\n"
      f"evidence_kind: {args.kind}\n"
      f"authority: {args.authority}\n"
      f"head_sha: {args.head_sha}\n"
      f"command: {args.command}\n"
      f"captured_at: {datetime.now(timezone.utc).isoformat()}\n"
      "---\n"
  )
  out_path.write_text(header + raw, encoding="utf-8", errors="replace")
  print(json.dumps({
      "evidence_id": args.evidence_id,
      "evidence_kind": args.kind,
      "authority": args.authority,
      "path": str(out_path),
      "bytes": out_path.stat().st_size,
  }))
  return 0


if __name__ == "__main__":
  sys.exit(main())
