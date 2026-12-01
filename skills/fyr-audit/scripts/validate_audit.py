#!/usr/bin/env python3
"""Zero-dependency mechanical validator for fyr-audit ledgers and findings.

Enforces:
- Malformed-JSON safety (returns structured errors, never tracebacks)
- repo_root & audited_sha parity across ledger, findings, and --root
- Strict anchor verification (file inside --root, real int line within bounds,
  optional +-2 line snippet match)
- Strict verdict exclusivity:
  * confirmed: priority (P0/P1/P2/Skip), finite confidence 80..100, valid
    evidence_authority, required safe evidence_id for non-static-read authority,
    and full metadata (effort/blast_radius/concrete_fix for P0-P2; rationale for Skip)
  * needs_validation: priority and severity MUST be absent/null, unresolved_question required
  * rejected: disproved_reason required
  * resolved: resolved_sha required
- Optional --reaudit top-level previous_findings[] validation ({id, was, now, evidence}
  with now in {fixed, partly, open, struck})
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
from pathlib import Path
from typing import Any

_SCRIPT_DIR = Path(__file__).resolve().parent
if Path(__file__).parent.is_symlink() or (_SCRIPT_DIR / "audit_guard.py").is_symlink():
  raise SystemExit('{"error": "Refusing symlinked audit_guard.py"}')
if str(_SCRIPT_DIR) not in sys.path:
  sys.path.insert(0, str(_SCRIPT_DIR))
import audit_guard  # noqa: E402

VALID_GRADES = {"A", "B", "C", "D", "F", "N/A"}
VALID_STATUSES = {"planned", "covered", "blocked", "deferred", "disabled"}
VALID_VERDICTS = {"confirmed", "needs_validation", "rejected", "resolved"}
VALID_PRIORITIES = {"P0", "P1", "P2", "Skip"}
VALID_EFFORTS = {"S", "M", "L"}
VALID_REAUDIT_STATUSES = {"fixed", "partly", "open", "struck"}
VALID_AUTHORITIES = {
    "static-read",
    "static-tool",
    "fixture-test",
    "live-runtime",
    "live-data",
}
VALID_VERIFIED_BY = {"hunter", "disprover"}
VALID_MODES = {"full", "diff", "workflow"}
SHA_RE = re.compile(r"^[0-9a-fA-F]{7,64}$")
SAFE_EVIDENCE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")


def default_state_dir(root: Path, home_dir: Path) -> Path:
  slug = re.sub(r"[^a-zA-Z0-9._-]+", "-", root.name).strip("-") or "repo"
  h = hashlib.sha1(str(root).encode("utf-8")).hexdigest()[:8]
  return home_dir / ".config" / "fyr" / "audit" / f"{slug}-{h}"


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


def _has_control_chars(value: str) -> bool:
  return any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in value)


def _valid_env_home() -> tuple[str | None, str | None]:
  env_home = os.environ.get("HOME", "")
  if _has_control_chars(env_home):
    return None, "Invalid HOME environment variable"
  stripped_env = env_home.strip()
  if not stripped_env:
    return None, "HOME is unset or empty"
  if stripped_env.startswith(("-", "~")):
    return None, f"Invalid HOME {env_home!r}"
  return stripped_env, None


def _expand_tilde(raw_path: str) -> tuple[Path | None, str | None]:
  """Expand '~' or '~/...' using validated HOME; reject ~otheruser and control chars."""
  if _has_control_chars(raw_path):
    return None, "contains control character"
  stripped = raw_path.strip()
  if not stripped:
    return None, "path is empty"
  if stripped.startswith("~"):
    if stripped != "~" and not stripped.startswith(("~/", "~" + os.sep)):
      return None, "~user expansion is disallowed"
    env_home, err = _valid_env_home()
    if err or env_home is None:
      return None, err or "HOME is unset or empty"
    rest = stripped[2:].lstrip("/" + os.sep) if len(stripped) > 1 else ""
    return (Path(env_home) / rest if rest else Path(env_home)), None
  return Path(stripped), None


def _normalize_path(
    raw_path: str, *, reject_leading_dash: bool = False
) -> tuple[Path | None, str | None]:
  cand, err = _expand_tilde(raw_path)
  if err or cand is None:
    return None, err or "invalid path"
  if reject_leading_dash and raw_path.strip().startswith("-"):
    return None, "must not start with '-'"
  try:
    return cand.resolve(), None
  except (OSError, ValueError, RuntimeError) as exc:
    return None, str(exc)


def _resolve_root_dir(raw_root: str) -> tuple[Path | None, str | None]:
  resolved, err = _normalize_path(raw_root)
  if err or resolved is None:
    return None, f"Invalid --root {raw_root!r}: {err}"
  return resolved, None


def _resolve_home_dir(raw_home: str | None) -> tuple[Path | None, str | None]:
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


def validate_previous_findings(prev_items: Any) -> tuple[list[str], int]:
  errors: list[str] = []
  valid_count = 0
  if prev_items is None:
    return errors, valid_count
  if not isinstance(prev_items, list):
    return ["findings.json 'previous_findings' must be a list when present"], 0
  seen_prev: set[str] = set()
  for idx, item in enumerate(prev_items):
    if not isinstance(item, dict):
      errors.append(f"previous_findings[{idx}] must be an object, got {type(item).__name__}")
      continue
    pid = item.get("id")
    if not isinstance(pid, str) or not pid.strip():
      errors.append(f"previous_findings[{idx}] missing non-empty string 'id'")
      label = f"previous_findings[{idx}]"
    else:
      label = f"previous_findings[{pid}]"
      if pid in seen_prev:
        errors.append(f"Duplicate previous_findings id: {pid}")
      seen_prev.add(pid)
    for req_key in ("was", "evidence"):
      val = item.get(req_key)
      if not isinstance(val, str) or not val.strip():
        errors.append(f"{label}: missing non-empty string '{req_key}'")
    now_val = item.get("now")
    if not isinstance(now_val, str) or now_val not in VALID_REAUDIT_STATUSES:
      errors.append(
          f"{label}: invalid 'now' status {now_val!r} "
          f"(must be one of {sorted(VALID_REAUDIT_STATUSES)})"
      )
    else:
      valid_count += 1
  return errors, valid_count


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
      "previous_findings": 0,
  }
  data, err = load_json_dict(findings_path, "findings.json")
  if err or data is None:
    return [err or "unreadable findings"], warnings, counts, None

  if root_err := _check_repo_root("findings.json", data.get("repo_root"), root):
    errors.append(root_err)

  errors.extend(_validate_audited_sha(data, state_dir, ledger_sha))

  prev_errors, prev_count = validate_previous_findings(data.get("previous_findings"))
  errors.extend(prev_errors)
  counts["previous_findings"] = prev_count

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
    root: Path,
    state_dir: Path,
    ledger_path: Path,
    git_top: Path | None = None,
) -> tuple[list[str], list[str]]:
  errors: list[str] = []
  warnings: list[str] = []
  preflight_path = state_dir / "preflight-summary.json"
  if preflight_path.is_symlink():
    errors.append(f"Refusing symlinked preflight-summary.json: {preflight_path}")
    return errors, warnings
  if not preflight_path.is_file():
    errors.append(
        f"Missing preflight-summary.json in {state_dir} "
        "(cannot verify read-only fingerprint; pass --skip-fingerprint to waive)"
    )
    return errors, warnings
  pf, err = load_json_dict(preflight_path, "preflight-summary.json")
  if err or not pf:
    errors.append(
        f"Invalid preflight-summary.json (cannot verify read-only fingerprint): {err}"
    )
    return errors, warnings

  if root_err := _check_repo_root("preflight-summary.json", pf.get("repo_root"), root):
    errors.append(root_err)
    return errors, warnings

  fp = pf.get("workspace_fingerprint")
  if not isinstance(fp, dict) or not isinstance(fp.get("is_git"), bool):
    errors.append("Corrupt preflight-summary.json: missing valid workspace_fingerprint")
    return errors, warnings
  if fp.get("error"):
    errors.append(f"preflight workspace_fingerprint recorded error: {fp.get('error')}")
    return errors, warnings
  if not fp.get("is_git"):
    if audit_guard.find_git_ancestor(root) is not None:
      errors.append(
          "preflight workspace_fingerprint reports is_git=false inside a git repository"
      )
    return errors, warnings
  if not isinstance(fp.get("tracked_untracked_sha256"), str) or not fp.get("tracked_untracked_sha256"):
    errors.append("Corrupt preflight-summary.json: missing tracked_untracked_sha256")
    return errors, warnings
  if not isinstance(fp.get("untracked_contents_sha256"), str) or not fp.get("untracked_contents_sha256"):
    errors.append("Corrupt preflight-summary.json: missing untracked_contents_sha256")
    return errors, warnings

  rc_sha, cur_sha_raw, err_sha = audit_guard.git_run(
      ["rev-parse", "HEAD"], root, timeout=20, git_top=git_top
  )
  cur_sha = cur_sha_raw.strip() if rc_sha == 0 else None
  if fp.get("head_sha") and rc_sha != 0:
    errors.append(
        f"Read-only fingerprint check failed: git rev-parse HEAD failed (rc={rc_sha}): {err_sha.strip()}"
    )
    return errors, warnings
  if cur_sha != fp.get("head_sha"):
    errors.append(
        f"Read-only violation: HEAD changed during audit ({fp.get('head_sha')} -> {cur_sha})"
    )

  rc_st, out, err_st = audit_guard.git_run(
      ["status", "--porcelain", "-uall", "--ignored", "-z"],
      root,
      timeout=20,
      git_top=git_top,
  )
  if rc_st != 0:
    errors.append(
        f"Read-only fingerprint check failed: git status failed (rc={rc_st}): {err_st.strip()}"
    )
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
      rc_diff, diff_out, err_diff = audit_guard.git_run(
          ["diff", "--no-ext-diff", "--no-textconv", "HEAD"],
          root,
          timeout=20,
          git_top=git_top,
      )
      if rc_diff != 0:
        errors.append(
            f"Read-only fingerprint check failed: git diff HEAD failed (rc={rc_diff}): {err_diff.strip()}"
        )
      else:
        cur_diff = hashlib.sha256(diff_out.encode("utf-8", errors="replace")).hexdigest()
        if cur_diff != fp.get("worktree_diff_sha256"):
          errors.append(
              "Read-only violation: working-tree diff contents changed since preflight scan (edit inside dirty tracked file)"
          )

  untracked_base = git_top or audit_guard.detect_git_top(root) or root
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


CORE_AUDIT_TEXT_EXTS = {".json", ".md", ".txt", ".log"}


def _is_core_audit_file(rel: str, suffix: str) -> bool:
  return (rel.startswith("evidence/") and suffix == ".txt") or suffix in CORE_AUDIT_TEXT_EXTS


def scan_state_dir_redaction(
    state_dir: Path,
    patterns: list[re.Pattern[str]],
    redact_resolved: Path | None,
) -> list[str]:
  errors: list[str] = []
  if not state_dir.is_dir():
    return errors
  for dirpath, dirnames, filenames in os.walk(state_dir, followlinks=False):
    cur_dir = Path(dirpath)
    kept_dirs: list[str] = []
    for dname in sorted(dirnames):
      dpath = cur_dir / dname
      if dpath.is_symlink():
        rel = dpath.relative_to(state_dir).as_posix()
        errors.append(f"Refusing symlinked directory inside state_dir: {rel}")
      else:
        kept_dirs.append(dname)
    dirnames[:] = kept_dirs

    for fname in sorted(filenames):
      fpath = cur_dir / fname
      rel = fpath.relative_to(state_dir).as_posix()
      if fpath.is_symlink():
        errors.append(f"Refusing symlinked file inside state_dir: {rel}")
        continue
      if redact_resolved and fpath.resolve() == redact_resolved:
        continue
      text, has_nul, read_err = audit_guard.read_private_nonbinary(fpath)
      if read_err:
        errors.append(f"Redaction scan unreadable file {rel}: {read_err}")
        continue
      if text is None:
        continue
      in_pyc = rel == "pyc" or rel.startswith("pyc/")
      if has_nul:
        if in_pyc and fpath.suffix.lower() == ".pyc":
          continue
        if not _is_core_audit_file(rel, fpath.suffix.lower()):
          errors.append(f"Unexpected binary file inside state_dir: {rel}")
      for hit in audit_guard.find_secret_matches(text, patterns):
        errors.append(f"Redaction failure: sensitive pattern #{hit} matched in {rel}")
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
    patterns: list[re.Pattern[str]],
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
  prev_lines: list[str] = []
  prev_raw = findings_data.get("previous_findings")
  if isinstance(prev_raw, list):
    for pf in prev_raw:
      if isinstance(pf, dict):
        prev_lines.append(f"{pf.get('id', '?')} | {pf.get('now', '?')} | {pf.get('was', '')}")
  out: dict[str, Any] = {"digest": lines, "rejected": rejected}
  if prev_lines:
    out["previous_findings"] = prev_lines
  _emit_json(out, patterns, indent=2)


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
  print(json.dumps(audit_guard.redact_obj(payload, patterns), indent=indent))


def _prepare_redact_patterns(
    raw_redact_file: str | None,
) -> tuple[list[re.Pattern[str]] | None, Path | None, str | None]:
  if raw_redact_file is None:
    return list(audit_guard.BUILTIN_REDACT_PATTERNS), None, None
  expanded, err = _expand_tilde(raw_redact_file)
  if err or expanded is None:
    return None, None, f"Invalid --redact-file {raw_redact_file!r}: {err}"
  try:
    return audit_guard.load_redact_patterns(str(expanded))
  except (OSError, ValueError, RuntimeError) as exc:
    return None, None, f"Invalid --redact-file {raw_redact_file!r}: {exc}"


def _resolve_state_dir(
    args: argparse.Namespace,
    root: Path,
    home_dir: Path,
    git_top: Path | None,
) -> tuple[Path | None, str | None]:
  if args.state_dir is not None:
    raw_state_dir = args.state_dir
  elif os.environ.get("FYR_AUDIT_STATE_DIR"):
    raw_state_dir = os.environ["FYR_AUDIT_STATE_DIR"]
  else:
    raw_state_dir = str(default_state_dir(root, home_dir))
  expanded, err = _expand_tilde(raw_state_dir)
  if err or expanded is None:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {err}"
  try:
    return audit_guard.validate_state_dir(
        str(expanded),
        home_dir,
        root=root,
        git_top=git_top,
        explicit_home=args.home is not None,
    )
  except (OSError, ValueError, RuntimeError) as exc:
    return None, f"Invalid --state-dir {raw_state_dir!r}: {exc}"


def _parse_args() -> argparse.Namespace:
  parser = argparse.ArgumentParser(description="Validate fyr-audit JSON artifacts")
  parser.add_argument("--root", required=True, help="Audited repository root")
  parser.add_argument("--state-dir", default=None, help="Audit state directory")
  parser.add_argument(
      "--home",
      default=None,
      help="Optional home directory for default state-dir derivation",
  )
  parser.add_argument(
      "--redact-file",
      default=None,
      help="Optional file with one sensitive fixed literal per line to check across state_dir",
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
  return parser.parse_args()


def _run_validation_checks(
    root: Path,
    state_dir: Path,
    git_top: Path | None,
    skip_fingerprint: bool,
    patterns: list[re.Pattern[str]],
    redact_resolved: Path | None,
) -> tuple[list[str], list[str], list[str], dict[str, int], dict[str, Any] | None]:
  ledger_errors, surface_ids, ledger_sha = validate_ledger(
      root, state_dir / "coverage-ledger.json"
  )
  finding_errors, finding_warnings, counts, findings_data = validate_findings(
      root, state_dir, state_dir / "findings.json", surface_ids, ledger_sha
  )
  fp_errors, fp_warnings = (
      ([], [])
      if skip_fingerprint
      else verify_readonly_fingerprint(
          root, state_dir, state_dir / "coverage-ledger.json", git_top=git_top
      )
  )
  redact_errors = scan_state_dir_redaction(state_dir, patterns, redact_resolved)
  all_errors = ledger_errors + finding_errors + fp_errors + redact_errors
  all_warnings = finding_warnings + fp_warnings
  return all_errors, all_warnings, redact_errors, counts, findings_data


def main() -> int:
  os.umask(0o077)
  args = _parse_args()
  builtin_patterns = audit_guard.BUILTIN_REDACT_PATTERNS

  root, root_err = _resolve_root_dir(args.root)
  if root_err or root is None:
    _emit_json(_error_envelope([root_err or f"Invalid --root {args.root!r}"]), builtin_patterns)
    return 1

  home_dir, home_err = _resolve_home_dir(args.home)
  if home_err or home_dir is None:
    _emit_json(_error_envelope([home_err or f"Invalid --home {args.home!r}"]), builtin_patterns)
    return 2

  patterns, redact_resolved, redact_err = _prepare_redact_patterns(args.redact_file)
  if redact_err or patterns is None:
    _emit_json(_error_envelope([redact_err or "Invalid --redact-file"]), builtin_patterns)
    return 2

  git_top = audit_guard.detect_git_top(root) if root.is_dir() else None
  state_dir, state_err = _resolve_state_dir(args, root, home_dir, git_top)
  if state_err or state_dir is None:
    _emit_json(_error_envelope([state_err or "Invalid --state-dir"]), patterns)
    return 2

  all_errors, all_warnings, redact_errors, counts, findings_data = _run_validation_checks(
      root, state_dir, git_top, args.skip_fingerprint, patterns, redact_resolved
  )
  if args.digest:
    digest_errors = _digest_blocking_errors(root, state_dir, findings_data, redact_errors)
    if digest_errors:
      _emit_json(_error_envelope(digest_errors), patterns, indent=2)
      return 1
    print_digest(findings_data, patterns)
    return 0

  result: dict[str, Any] = {
      "ok": len(all_errors) == 0,
      "counts": counts,
      "error_count": len(all_errors),
      "errors": all_errors,
      "warnings": all_warnings,
  }
  if all_errors:
    result["error"] = all_errors[0]
  _emit_json(result, patterns, indent=2)
  return 0 if result["ok"] else 1


if __name__ == "__main__":
  sys.exit(main())
