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
SAFE_EVIDENCE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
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


def git_run(args: list[str], cwd: Path, timeout: int = 20) -> tuple[int, str]:
  try:
    proc = subprocess.run(
        [*GIT_SAFE_PREFIX, *args],
        cwd=str(cwd),
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
        check=False,
        env=sanitized_git_env(),
    )
    return proc.returncode, proc.stdout
  except (OSError, subprocess.TimeoutExpired):
    return 127, ""


def detect_git_top(root: Path) -> Path | None:
  rc, out = git_run(["rev-parse", "--show-toplevel"], root, timeout=15)
  if rc == 0 and out.strip():
    return Path(out.strip()).resolve()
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
    root: Path,
) -> tuple[Path | None, str | None]:
  raw_path = Path(raw_state_dir).expanduser()
  repo_bases = [root.resolve()]
  if root.is_dir():
    git_top = detect_git_top(root)
    if git_top is not None and git_top not in repo_bases:
      repo_bases.append(git_top)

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


def load_redact_patterns(
    redact_file: str | None,
) -> tuple[list[re.Pattern[str]], Path | None, str | None]:
  patterns = list(BUILTIN_SECRET_PATTERNS)
  if not redact_file:
    return patterns, None, None
  rp = Path(redact_file).expanduser()
  if rp.is_symlink():
    return [], None, f"Refusing symlinked --redact-file: {redact_file!r}"
  try:
    st = rp.stat()
  except OSError as exc:
    return [], None, f"Cannot read --redact-file {redact_file!r}: {exc}"
  if not rp.is_file():
    return [], None, f"--redact-file is not a regular file: {redact_file!r}"
  if st.st_size > MAX_REDACT_FILE_BYTES:
    return [], None, f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte limit ({st.st_size} bytes)"
  try:
    raw_bytes = rp.read_bytes()
  except OSError as exc:
    return [], None, f"Cannot read --redact-file {redact_file!r}: {exc}"
  if len(raw_bytes) > MAX_REDACT_FILE_BYTES:
    return [], None, f"--redact-file exceeds {MAX_REDACT_FILE_BYTES} byte limit"
  lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
  if len(lines) > MAX_REDACT_LINES:
    return [], None, f"--redact-file exceeds {MAX_REDACT_LINES} line limit ({len(lines)} lines)"
  for idx, raw_line in enumerate(lines, start=1):
    line = raw_line.strip()
    if not line or line.startswith("#"):
      continue
    if len(line) > MAX_REDACT_LINE_LEN:
      return [], None, f"--redact-file line {idx} exceeds {MAX_REDACT_LINE_LEN} char limit"
    patterns.append(re.compile(re.escape(line)))
  return patterns, rp.resolve(), None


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
  line = anchor.get("line")
  if not is_strict_int(line) or line < 1:
    return f"anchor 'line' must be a positive integer for {rel_path}, got {line!r}"

  full = (root / rel_path).resolve()
  try:
    full.relative_to(root.resolve())
  except ValueError:
    return f"path escapes repo root: {rel_path}"
  if not full.exists():
    return f"file does not exist: {rel_path}"
  if not full.is_file():
    return f"anchor path is not a regular file: {rel_path}"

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

  ledger_root = data.get("repo_root")
  if not isinstance(ledger_root, str) or not ledger_root.strip():
    errors.append("coverage-ledger.json 'repo_root' must be a non-empty string")
  elif Path(ledger_root).expanduser().resolve() != root.resolve():
    errors.append(
        f"coverage-ledger.json repo_root={ledger_root!r} does not match --root={str(root)!r}"
    )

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

  f_root = data.get("repo_root")
  if not isinstance(f_root, str) or not f_root.strip():
    errors.append("findings.json 'repo_root' must be a non-empty string")
  elif Path(f_root).expanduser().resolve() != root.resolve():
    errors.append(
        f"findings.json repo_root={f_root!r} does not match --root={str(root)!r}"
    )

  f_sha = data.get("audited_sha")
  if ledger_sha and f_sha != ledger_sha:
    errors.append(
        f"SHA mismatch: findings.json audited_sha={f_sha!r} != ledger last_audited_sha={ledger_sha!r}"
    )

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
    root: Path, state_dir: Path, ledger_path: Path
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
  if not fp.get("tracked_untracked_sha256"):
    errors.append("Corrupt preflight-summary.json: missing tracked_untracked_sha256")
    return errors, warnings

  rc_sha, cur_sha_raw = git_run(["rev-parse", "HEAD"], root)
  cur_sha = cur_sha_raw.strip() if rc_sha == 0 else None
  if fp.get("head_sha") and rc_sha != 0:
    errors.append("Read-only fingerprint check failed: git rev-parse HEAD failed")
    return errors, warnings
  if fp.get("head_sha") and cur_sha != fp.get("head_sha"):
    errors.append(
        f"Read-only violation: HEAD changed during audit ({fp.get('head_sha')} -> {cur_sha})"
    )

  rc_st, out = git_run(["status", "--porcelain", "--ignored", "-z"], root)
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

  if fp.get("worktree_diff_sha256"):
    rc_diff, diff_out = git_run(["diff", "--no-ext-diff", "--no-textconv", "HEAD"], root)
    if rc_diff != 0:
      errors.append("Read-only fingerprint check failed: git diff HEAD failed")
    else:
      cur_diff = hashlib.sha256(diff_out.encode("utf-8", errors="replace")).hexdigest()
      if cur_diff != fp.get("worktree_diff_sha256"):
        errors.append(
            "Read-only violation: working-tree diff contents changed since preflight scan (edit inside dirty tracked file)"
        )

  if fp.get("untracked_contents_sha256"):
    ut_hasher = hashlib.sha256()
    for rel in sorted(ut_paths):
      p = root / rel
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
  all_patterns = [PEM_BEGIN_RE, *patterns]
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
      if not fp.is_file():
        continue
      if redact_resolved and fp.resolve() == redact_resolved:
        continue
      try:
        raw_bytes = fp.read_bytes()
      except OSError as exc:
        errors.append(f"Unreadable file in state_dir ({rel}): {exc}")
        continue
      if is_binary_bytes(raw_bytes):
        continue
      text = raw_bytes.decode("utf-8", errors="replace")
      for idx, pat in enumerate(all_patterns):
        if pat.search(text):
          errors.append(f"Redaction failure: sensitive pattern #{idx + 1} matched in {rel}")
  return errors


def print_digest(findings_data: dict[str, Any] | None) -> None:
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
  print(json.dumps({"digest": lines, "rejected": rejected}, indent=2))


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

  root = Path(args.root).expanduser().resolve()
  state_dir, state_err = validate_state_dir(args.state_dir, root=root)
  if state_err or state_dir is None:
    msg = state_err or "Invalid --state-dir"
    print(json.dumps({"ok": False, "error": msg, "error_count": 1, "errors": [msg], "warnings": [], "counts": {}}))
    return 2

  redact_patterns, redact_resolved, pat_err = load_redact_patterns(args.redact_file)
  if pat_err:
    print(json.dumps({"ok": False, "error": pat_err, "error_count": 1, "errors": [pat_err], "warnings": [], "counts": {}}))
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
      else verify_readonly_fingerprint(root, state_dir, state_dir / "coverage-ledger.json")
  )
  redact_errors = scan_state_dir_redaction(state_dir, redact_patterns, redact_resolved)

  if args.digest:
    print_digest(findings_data)
    return 0

  all_errors = ledger_errors + finding_errors + fp_errors + redact_errors
  all_warnings = finding_warnings + fp_warnings
  result = {
      "ok": len(all_errors) == 0,
      "counts": counts,
      "error_count": len(all_errors),
      "errors": all_errors,
      "warnings": all_warnings,
  }
  print(json.dumps(result, indent=2))
  return 0 if result["ok"] else 1


if __name__ == "__main__":
  sys.exit(main())
