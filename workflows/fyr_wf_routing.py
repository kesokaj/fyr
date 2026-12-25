"""Model family classification, policy checks, and cross-family routing helpers for fyr workflows."""

import json
import os
import re
import subprocess
import sys

sys.dont_write_bytecode = True

MODEL_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}\Z")
_TIER_ALIASES = frozenset({"pro", "flash", "flash_lite", "flash-lite", "auto", "inherit"})
_MODEL_SIZE_TOK_RE = re.compile(r"^\d+(?:\.\d+)?(?:[bkm])?\Z")
_EFFORT_SUFFIXES = ("-xhigh", "-max", "-high", "-medium", "-low", "-minimal")
_PICK_ROLE_RE = re.compile(r"^[a-z][a-z0-9_-]{0,31}\Z")
_PANEL_MODEL_RE = re.compile(r"^panel:(?:2/3|3/3)\Z")
_HALT_CODE_RE = re.compile(r"^[A-Za-z0-9_.:-]{1,64}\Z")
PICK_TIMEOUT_SEC = 15
_QUOTA_EXHAUSTED_RE = re.compile(
    r"(?i)(?:\b(?:resource_exhausted|too many requests|usage limit reached|quota exceeded|rate[ _-]?limit(?:ed)?)\b"
    r"|(?:http|status|code|error_code)[\"':\s=]+429\b)"
)

def _unbound_dep(name):
    def _fail(*_args, **_kwargs):
        raise RuntimeError(f"fyr_wf_routing dependency {name!r} called before _bind_deps()")
    return _fail


_has_control_chars = _unbound_dep("_has_control_chars")
as_bool = _unbound_dep("as_bool")
safe_err_reason = _unbound_dep("safe_err_reason")
safe_cli_tail = _unbound_dep("safe_cli_tail")
headless_env = _unbound_dep("headless_env")
normalize_fyr_home = _unbound_dep("normalize_fyr_home")
resolve_bin = _unbound_dep("resolve_bin")
resolve_bin_with_reason = _unbound_dep("resolve_bin_with_reason")


def _bind_deps(redact_mod, env_mod):
    global _has_control_chars, as_bool, safe_err_reason, safe_cli_tail
    global headless_env, normalize_fyr_home, resolve_bin, resolve_bin_with_reason
    _has_control_chars = redact_mod._has_control_chars
    as_bool = redact_mod.as_bool
    safe_err_reason = redact_mod.safe_err_reason
    safe_cli_tail = redact_mod.safe_cli_tail
    headless_env = env_mod.headless_env
    normalize_fyr_home = env_mod.normalize_fyr_home
    resolve_bin = env_mod.resolve_bin
    resolve_bin_with_reason = env_mod.resolve_bin_with_reason


def is_quota_exhausted_error(err_text):
    return bool(err_text and _QUOTA_EXHAUSTED_RE.search(str(err_text)))


class ModelCircuitBreaker:
    """In-memory per-model circuit breaker shared across parallel workflow stages."""

    def __init__(self):
        self._tripped = {}

    @staticmethod
    def _key(model_id):
        return str(model_id or "").strip().lower()

    def is_tripped(self, model_id):
        key = self._key(model_id)
        return bool(key and key in self._tripped)

    def reason(self, model_id):
        return self._tripped.get(self._key(model_id), "")

    def trip(self, model_id, reason):
        key = self._key(model_id)
        if not key:
            return False
        first = key not in self._tripped
        if first:
            self._tripped[key] = safe_err_reason(reason)
        return first

    def tripped_models(self):
        return sorted(self._tripped)


def normalize_family(raw):
    f = str(raw or "").strip().lower()
    if f in ("gemini", "google"):
        return "gemini"
    if f in ("anthropic", "claude"):
        return "anthropic"
    if f in ("other", "openai", "gpt"):
        return "other"
    return ""


def model_family(model_id):
    m = str(model_id or "").strip().lower()
    if m.startswith("models/"):
        m = m[7:]
    if m.startswith("gemini") or "gemini" in m:
        return "gemini"
    if m.startswith("claude") or "claude" in m or "anthropic" in m:
        return "anthropic"
    return "other" if m else ""


def model_subfamily(model_id):
    low = str(model_id or "").strip().lower()
    if low.startswith("models/"):
        low = low[7:]
    if not low:
        return ""
    if "orchestrator" in low:
        return "orchestrator"
    stem = low
    for suf in _EFFORT_SUFFIXES:
        if stem.endswith(suf) and len(stem) > len(suf):
            stem = stem[:-len(suf)]
            break
    parts = [tok for tok in re.split(r"[-_]+", stem) if tok]
    kept = [
        tok for idx, tok in enumerate(parts)
        if not ((idx == 0 and tok in ("gemini", "claude")) or _MODEL_SIZE_TOK_RE.match(tok))
    ]
    return "-".join(kept) if kept else (model_family(low) or "other")


def is_tier_alias(raw):
    m = str(raw or "").strip().lower()
    if m.startswith("models/"):
        m = m[7:].strip()
    return m in _TIER_ALIASES


def valid_model_id(raw):
    if not isinstance(raw, str) or _has_control_chars(raw):
        return ""
    m = raw.strip()
    if not m or is_tier_alias(m) or not MODEL_ID_RE.fullmatch(m):
        return ""
    return m


_valid_model_id = valid_model_id


def resolve_caller_model(args_dict, caller_model=""):
    arg_cm = args_dict.get("caller_model") if isinstance(args_dict, dict) else ""
    for cand in (caller_model, arg_cm, os.environ.get("FYR_CALLER_MODEL")):
        valid = _valid_model_id(cand)
        if valid:
            return valid
    return ""


def resolve_caller_family(args_dict, caller_model=""):
    explicit_cm = _valid_model_id(caller_model)
    if explicit_cm:
        fam = model_family(explicit_cm)
        if fam:
            return fam
    fam = normalize_family(args_dict.get("caller_family") if isinstance(args_dict, dict) else "")
    if fam:
        return fam
    raw_model = resolve_caller_model(args_dict)
    if raw_model:
        fam = model_family(raw_model)
        if fam:
            return fam
    return "gemini"


def is_cross_family_model(model_id, caller_family="gemini", explicit_family=""):
    m = _valid_model_id(model_id)
    if not m:
        return False
    picked_fam = normalize_family(explicit_family) or model_family(m)
    caller_fam = normalize_family(caller_family) or "gemini"
    return bool(picked_fam and picked_fam != caller_fam)


def is_cross_subfamily_model(model_id, caller_model="", explicit_subfamily=""):
    m = _valid_model_id(model_id)
    cm = _valid_model_id(caller_model)
    if not m or not cm:
        return False
    picked_sub = str(explicit_subfamily or "").strip().lower() or model_subfamily(m)
    caller_sub = model_subfamily(cm)
    return bool(picked_sub and caller_sub and picked_sub != caller_sub)


def _runtime_flag_enabled(args_dict, key, conversation_id=""):
    raw = args_dict.get(key)
    if raw is None or (isinstance(raw, str) and not raw.strip()):
        return bool(str(conversation_id or "").strip()) and not os.environ.get("FYR_WORKFLOW_MOCKS")
    return as_bool(raw, False)


def exec_cli_enabled(args_dict, conversation_id=""):
    return _runtime_flag_enabled(args_dict, "exec_cli", conversation_id)


def cross_family_enabled(args_dict, conversation_id=""):
    return _runtime_flag_enabled(args_dict, "cross_family", conversation_id)


def make_route(enabled, model=None, source="fallback", reason="", agy_bin=None, diversity_satisfied="", subfamily=""):
    clean_reason = safe_err_reason(reason) if str(reason or "").strip() else ""
    res = {
        "enabled": enabled,
        "model": model,
        "source": source,
        "reason": clean_reason,
        "diversity_satisfied": str(diversity_satisfied or "").strip(),
        "subfamily": str(subfamily or "").strip(),
    }
    if agy_bin:
        res["agy_bin"] = agy_bin
    return res


def _pick_judge_model(fyr_bin, caller_fam, args_dict, role="judge", caller_model="", exclude_families=()):
    pick_role = str(role or "judge").strip().lower() or "judge"
    if not _PICK_ROLE_RE.fullmatch(pick_role):
        return None, safe_err_reason(f"invalid pick role {role!r}")
    cmd = [fyr_bin, "models", "--pick", pick_role, "--json", "--caller-family", caller_fam]
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    if eff_caller_model:
        cmd.extend(["--caller-model", eff_caller_model])
    for raw_fam in exclude_families or ():
        nfam = normalize_family(raw_fam)
        if nfam:
            cmd.extend(["--exclude-family", nfam])
    fyr_home, home_err = normalize_fyr_home(args_dict.get("fyr_home"))
    if home_err:
        return None, home_err
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        proc = subprocess.run(
            cmd, capture_output=True, text=True, timeout=PICK_TIMEOUT_SEC, check=False,
            env=headless_env(repo_root=[args_dict.get("project_root"), args_dict.get("cwd")]),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return None, safe_err_reason(f"fyr models --pick {pick_role} failed: {exc}")
    if proc.returncode != 0:
        tail = safe_cli_tail(proc.stderr, proc.stdout, proc.returncode)
        return None, safe_err_reason(f"fyr models --pick {pick_role}: {tail}")
    try:
        picked = json.loads(proc.stdout)
    except ValueError as exc:
        return None, safe_err_reason(f"invalid pick JSON: {exc}")
    if not isinstance(picked, dict):
        return None, "pick JSON was not an object"
    return picked, None


def _pick_judge_panel(fyr_bin, caller_fam, args_dict, role="judge", caller_model="", seats=3):
    pick_role = str(role or "judge").strip().lower() or "judge"
    if not _PICK_ROLE_RE.fullmatch(pick_role):
        return None, safe_err_reason(f"invalid pick role {role!r}")
    cmd = [fyr_bin, "models", "--pick", pick_role, "--panel", str(int(seats)), "--json", "--caller-family", caller_fam]
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    if eff_caller_model:
        cmd.extend(["--caller-model", eff_caller_model])
    fyr_home, home_err = normalize_fyr_home(args_dict.get("fyr_home"))
    if home_err:
        return None, home_err
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        proc = subprocess.run(
            cmd, capture_output=True, text=True, timeout=PICK_TIMEOUT_SEC, check=False,
            env=headless_env(repo_root=[args_dict.get("project_root"), args_dict.get("cwd")]),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return None, safe_err_reason(f"fyr models --pick {pick_role} --panel failed: {exc}")
    if proc.returncode != 0:
        tail = safe_cli_tail(proc.stderr, proc.stdout, proc.returncode)
        return None, safe_err_reason(f"fyr models --pick {pick_role} --panel: {tail}")
    try:
        picked = json.loads(proc.stdout)
    except ValueError as exc:
        return None, safe_err_reason(f"invalid panel pick JSON: {exc}")
    if not isinstance(picked, dict) or not isinstance(picked.get("seats"), list):
        return None, "panel pick JSON missing seats list"
    return picked, None


def _evaluate_picked_diversity(model_id, caller_fam, caller_model, picked):
    m = _valid_model_id(model_id)
    if not m:
        return False, "", ""
    picked_fam = str(picked.get("family") or "").strip()
    picked_sub = str(picked.get("subfamily") or "").strip().lower() or model_subfamily(m)
    raw_div = str(picked.get("diversity_satisfied") or "").strip().lower()
    if raw_div == "cross_family" and is_cross_family_model(m, caller_fam, picked_fam):
        return True, "cross_family", picked_sub
    if raw_div == "cross_subfamily":
        if bool(picked_sub) and (not caller_model or is_cross_subfamily_model(m, caller_model, picked_sub)):
            return True, "cross_subfamily", picked_sub
        same = bool(caller_model and picked_sub and picked_sub == model_subfamily(caller_model))
        return False, ("same_subfamily" if same else ""), picked_sub
    if raw_div in ("same_subfamily", "none"):
        return False, raw_div, picked_sub
    if is_cross_family_model(m, caller_fam, picked_fam):
        return True, "cross_family", picked_sub
    if is_cross_subfamily_model(m, caller_model, picked_sub):
        return True, "cross_subfamily", picked_sub
    same = bool(caller_model and picked_sub and picked_sub == model_subfamily(caller_model))
    return False, ("same_subfamily" if same else ""), picked_sub


def resolve_fallback_diverse_routes(args_dict, excluded_models=(), conversation_id="", role="judge", caller_model=""):
    """Resolve healthy secondary diverse headless routes excluding exhausted models."""
    if not cross_family_enabled(args_dict, conversation_id):
        return []
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    caller_fam = resolve_caller_family(args_dict, caller_model)
    bin_roots = [args_dict.get("project_root"), args_dict.get("cwd")]
    agy_bin = resolve_bin("agy", bin_roots)
    fyr_bin = resolve_bin("fyr", bin_roots)
    if not agy_bin or not fyr_bin:
        return []
    excl_set = {str(m or "").strip().lower() for m in (excluded_models or ()) if str(m or "").strip()}
    seen = set(excl_set)
    routes = []

    def _try_add(pick_obj, source):
        if not isinstance(pick_obj, dict):
            return
        model_id = _valid_model_id(pick_obj.get("model") or "")
        if not model_id or model_id.lower() in seen:
            return
        ok, div_sat, picked_sub = _evaluate_picked_diversity(model_id, caller_fam, eff_caller_model, pick_obj)
        if not ok:
            return
        seen.add(model_id.lower())
        reason = str(pick_obj.get("reason") or "").strip() or f"fallback diverse pick {model_id}"
        routes.append(make_route(
            True, model_id, source, reason, agy_bin,
            diversity_satisfied=div_sat, subfamily=picked_sub,
        ))

    panel, _ = _pick_judge_panel(fyr_bin, caller_fam, args_dict, role=role, caller_model=eff_caller_model, seats=3)
    if panel:
        for seat in panel.get("seats") or ():
            if isinstance(seat, dict):
                _try_add(seat.get("pick"), "fyr-models-panel-fallback")

    excl_fams = sorted({model_family(m) for m in excl_set if model_family(m)})
    if excl_fams:
        picked, _ = _pick_judge_model(
            fyr_bin, caller_fam, args_dict, role=role, caller_model=eff_caller_model, exclude_families=excl_fams,
        )
        if picked:
            _try_add(picked, "fyr-models-exclude-fallback")
    return routes


def check_model_policy(model_id, args_dict, fyr_bin=None):
    if not isinstance(model_id, str) or _has_control_chars(model_id):
        return False, "invalid", f"invalid model ID {safe_err_reason(model_id, max_len=80)!r}"
    m = model_id.strip()
    if not m or m.startswith("-"):
        return False, "invalid", f"invalid model ID {safe_err_reason(m, max_len=80)!r}"
    if is_tier_alias(m):
        return False, "tier_alias", f"bare tier alias {m!r} is forbidden; use a concrete model ID"
    if not MODEL_ID_RE.fullmatch(m):
        return False, "invalid", f"invalid model ID {safe_err_reason(m, max_len=80)!r}"
    args_d = args_dict if isinstance(args_dict, dict) else {}
    fyr_home, home_err = normalize_fyr_home(args_d.get("fyr_home"))
    if home_err:
        return False, "error", home_err
    bin_roots = [args_d.get("project_root"), args_d.get("cwd")]
    if not fyr_bin:
        fyr_bin, fyr_err = resolve_bin_with_reason("fyr", bin_roots)
        if not fyr_bin:
            return False, "error", fyr_err
    cmd = [fyr_bin, "models", "policy", "check", m, "--json"]
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    try:
        proc = subprocess.run(
            cmd, capture_output=True, text=True, timeout=PICK_TIMEOUT_SEC, check=False,
            env=headless_env(repo_root=bin_roots),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, "error", safe_err_reason(f"fyr models policy check {m} failed: {exc}")
    dec = None
    if proc.stdout.strip():
        try:
            dec = json.loads(proc.stdout)
        except ValueError:
            dec = None
    if isinstance(dec, dict):
        if proc.returncode == 0 and dec.get("allowed") is True:
            return True, "", ""
        if dec.get("allowed") is False:
            rule = str(dec.get("rule") or "policy_blocked").strip() or "policy_blocked"
            reason = str(dec.get("reason") or f"model {m!r} blocked by policy ({rule})").strip()
            return False, rule, safe_err_reason(reason)
    tail = safe_cli_tail(proc.stderr, proc.stdout, proc.returncode)
    return False, "error", safe_err_reason(f"fyr models policy check {m}: {tail}")


def resolve_cross_family_route(args_dict, conversation_id="", role="judge", caller_model=""):
    raw_cf = args_dict.get("cross_family")
    if not cross_family_enabled(args_dict, conversation_id):
        omitted = raw_cf is None or (isinstance(raw_cf, str) and not raw_cf.strip())
        return make_route(False, source="disabled", reason="default disabled (no CONVERSATION_ID)" if omitted else "cross_family=false")
    eff_caller_model = resolve_caller_model(args_dict, caller_model)
    caller_fam = resolve_caller_family(args_dict, caller_model)
    bin_roots = [args_dict.get("project_root"), args_dict.get("cwd")]
    agy_bin, agy_err = resolve_bin_with_reason("agy", bin_roots)
    explicit = str(args_dict.get("judge_model") or args_dict.get("model_override") or "").strip()
    if explicit:
        ok_pol, _, pol_reason = check_model_policy(explicit, args_dict)
        if not ok_pol:
            return make_route(False, None, "policy-blocked", pol_reason)
        explicit_sub = model_subfamily(explicit)
        if is_cross_family_model(explicit, caller_fam):
            div = "cross_family"
        elif is_cross_subfamily_model(explicit, eff_caller_model, explicit_sub):
            div = "cross_subfamily"
        else:
            same = bool(eff_caller_model and explicit_sub and explicit_sub == model_subfamily(eff_caller_model))
            return make_route(
                False, explicit, "fallback", f"explicit model {explicit!r} matches caller family/subfamily; using native inherit",
                diversity_satisfied="same_subfamily" if same else "", subfamily=explicit_sub,
            )
        if agy_bin:
            return make_route(True, explicit, "explicit", f"explicit model {explicit}", agy_bin, diversity_satisfied=div, subfamily=explicit_sub)
        return make_route(False, explicit, "fallback", agy_err, diversity_satisfied=div, subfamily=explicit_sub)
    fyr_bin, fyr_err = resolve_bin_with_reason("fyr", bin_roots)
    if not fyr_bin:
        return make_route(False, reason=fyr_err)
    picked, err = _pick_judge_model(fyr_bin, caller_fam, args_dict, role=role, caller_model=eff_caller_model)
    if err:
        return make_route(False, reason=err)
    model_id = str(picked.get("model") or "").strip()
    reason = str(picked.get("reason") or "").strip()
    fb_reason = str(picked.get("fallback_reason") or "").strip()
    ok, div_sat, picked_sub = _evaluate_picked_diversity(model_id, caller_fam, eff_caller_model, picked)
    if not ok:
        return make_route(
            False, model_id or None, f"fallback-{caller_fam}",
            fb_reason or reason or f"non-diverse pick {model_id!r}",
            diversity_satisfied=div_sat, subfamily=picked_sub,
        )
    if not agy_bin:
        return make_route(False, model_id, "fallback", agy_err, diversity_satisfied=div_sat, subfamily=picked_sub)
    return make_route(True, model_id, "fyr-models-pick", reason or f"picked {model_id}", agy_bin, diversity_satisfied=div_sat, subfamily=picked_sub)


def routing_summary(route):
    summary = {k: route.get(k) for k in ("enabled", "model", "source", "reason")}
    summary["enabled"] = bool(summary["enabled"])
    for key in ("diversity_satisfied", "subfamily"):
        val = str(route.get(key) or "").strip()
        if val:
            summary[key] = val
    return summary


def routing_log_line(route):
    if route["enabled"]:
        div = str(route.get("diversity_satisfied") or "").strip()
        tag = f", {div}" if div else ""
        return f"Cross-family routing enabled: model={route['model']} ({route['source']}{tag})"
    return f"Cross-family routing fallback to native inherit: {route['reason']}"


def valid_judge_model_label(raw):
    if not isinstance(raw, str) or _has_control_chars(raw):
        return ""
    m = raw.strip()
    return m if _PANEL_MODEL_RE.fullmatch(m) else valid_model_id(m)


def extract_gate_models(res):
    if not isinstance(res, dict):
        return "", ""
    jm = next((v for v in (valid_judge_model_label(res.get(k)) for k in ("judgeModel", "judge_model", "model")) if v), "")
    if not jm and isinstance(res.get("judgePanel"), dict):
        cons = str(res["judgePanel"].get("consensus") or "").strip()
        jm = valid_judge_model_label(f"panel:{cons}") if cons else ""
    wm = next((v for v in (valid_model_id(res.get(k)) for k in ("workerModel", "worker_model")) if v), "")
    return jm, wm


def observe_gate_models(obs_judge, obs_worker, slice_id, res):
    jm, wm = extract_gate_models(res)
    if jm and isinstance(obs_judge, dict):
        obs_judge[slice_id] = jm
    if wm and isinstance(obs_worker, dict):
        obs_worker[slice_id] = wm


def resolve_worker_model(args_dict, slices=(), observed=()):
    args_d = args_dict if isinstance(args_dict, dict) else {}
    cands = [
        *(observed or ()),
        *(s.get("worker_model") for s in (slices or ()) if isinstance(s, dict)),
        args_d.get("worker_model"),
        args_d.get("caller_model"),
        os.environ.get("FYR_WORKER_MODEL"),
        os.environ.get("FYR_CALLER_MODEL"),
    ]
    return next((m for m in (valid_model_id(c) for c in cands) if m), "")


def pick_role_model(args_dict, role="judge", caller_model=""):
    args_d = args_dict if isinstance(args_dict, dict) else {}
    fyr_bin = resolve_bin("fyr", [args_d.get("project_root"), args_d.get("cwd")])
    if not fyr_bin:
        return ""
    eff_caller = resolve_caller_model(args_d, caller_model)
    picked, _ = _pick_judge_model(fyr_bin, resolve_caller_family(args_d, eff_caller), args_d, role=role, caller_model=eff_caller)
    return valid_model_id(picked.get("model") or "") if isinstance(picked, dict) else ""


def _slice_panel_enabled(s, default_panel):
    raw = s.get("judge_panel")
    if raw is None or (isinstance(raw, str) and not raw.strip()):
        return default_panel
    return as_bool(raw, default_panel)


def resolve_phase_runtime_models(cfg, slices, observed_judges=(), observed_workers=(), allow_pick=False):
    cfg_d = cfg if isinstance(cfg, dict) else {}
    wm = resolve_worker_model(cfg_d, slices=slices, observed=observed_workers) or (pick_role_model(cfg_d, role="builder") if allow_pick else "")
    jm = next((v for v in (valid_judge_model_label(c) for c in (observed_judges or ())) if v), "") or valid_judge_model_label(cfg_d.get("judge_model"))
    cross_family = as_bool(cfg_d.get("cross_family"), True)
    check_intent = as_bool(cfg_d.get("check_intent"), False)
    wants_judge = cross_family and any(isinstance(s, dict) and (s.get("judge_criterion") or s.get("intent_criterion") or check_intent) for s in (slices or ()))
    if not jm and wants_judge and not check_intent:
        default_panel = as_bool(cfg_d.get("judge_panel"), False)
        panel_slices = [
            s for s in (slices or ())
            if isinstance(s, dict) and str(s.get("judge_criterion") or "").strip()
            and not str(s.get("intent_criterion") or "").strip() and _slice_panel_enabled(s, default_panel)
        ]
        if panel_slices:
            cons = str(panel_slices[0].get("panel_consensus") or cfg_d.get("panel_consensus") or "2/3").strip()
            jm = valid_judge_model_label(f"panel:{cons}")
    if not jm and allow_pick and wants_judge:
        jm = pick_role_model(cfg_d, role="judge", caller_model=wm)
    return wm, jm


_HALT_PREFIX_RULES = (
    ("out-of-lease edit", "LEASE_VIOLATION"), ("invalid branch ref", "INVALID_BRANCH"),
    ("builder blocked:", "BUILDER_BLOCKED"), ("builder exceeded call cap", "CALL_CAP"),
    ("stalled diff", "STALLED_DIFF"), ("repeating error_hash", "STUCK_LOOP"),
    ("fyr land failed", "LAND_FAIL"), ("final fyr verify failed", "VERIFY_FAIL"),
    ("native builder call failed", "BUILDER_ERROR"), ("native builder result invalid", "BUILDER_ERROR"),
    ("exec_cli disabled", "EXEC_CLI_DISABLED"), ("judge panel escalated", "JUDGE_PANEL_ESCALATE"),
)
_HALT_KEYWORD_RULES = (
    (("blocked by policy", "policy-blocked", "policy_blocked"), "POLICY_BLOCKED"),
    (("judge panel", "judge-panel", "panel exhausted", "panel split", "disagreement cap"), "JUDGE_PANEL_ESCALATE"),
    (("outside lease",), "LEASE_VIOLATION"), (("call cap",), "CALL_CAP"),
    (("stalled_diff", "unchanged commit"), "STALLED_DIFF"), (("stuck loop",), "STUCK_LOOP"),
)


def classify_phase_halt_code(reason, fallback=""):
    low = str(reason or "").strip().lower()
    fb = str(fallback or "").strip().upper()
    valid_fb = fb if _HALT_CODE_RE.fullmatch(fb) else ""
    if not low:
        return valid_fb
    if low == "builder blocked":
        return "BUILDER_BLOCKED"
    if low.startswith("failed after ") and "round(s)" in low:
        return "MAX_ROUNDS"
    for prefix, code in _HALT_PREFIX_RULES:
        if low.startswith(prefix):
            return code
    if valid_fb:
        return valid_fb
    for needles, code in _HALT_KEYWORD_RULES:
        if any(n in low for n in needles):
            return code
    return "ESCALATE"
