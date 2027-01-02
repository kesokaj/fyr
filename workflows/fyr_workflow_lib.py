"""Shared facade library for fyr workflow scripts (loads cohesive fyr_wf_* sibling helpers)."""

import importlib.util
import os
import sys
import types

sys.dont_write_bytecode = True


def _os_ancestor_symlinks():
    if sys.platform != "darwin":
        return set()
    allowed = set()
    try:
        for name in os.listdir("/"):
            entry = os.path.join("/", name)
            if os.path.islink(entry) and os.readlink(entry).lstrip("/").startswith("private/"):
                allowed.add(entry)
    except OSError:
        pass
    return allowed


def _is_realpath_clean(path):
    if not path or not isinstance(path, str) or any(ord(ch) < 32 or ord(ch) == 127 for ch in path):
        return False
    if not os.path.isabs(path):
        return False
    os_allowed = _os_ancestor_symlinks()
    parts = [p for p in path.split(os.sep) if p and p != "."]
    cur = os.sep
    for idx, part in enumerate(parts):
        if part == "..":
            cur = os.path.dirname(cur)
            continue
        cur = os.path.join(cur, part)
        if os.path.islink(cur) and (idx == len(parts) - 1 or cur not in os_allowed):
            return False
    if os.path.islink(cur):
        return False
    ap, rp = os.path.abspath(path), os.path.realpath(path)
    if rp == ap:
        return True
    for root_link in os_allowed:
        if ap.startswith(root_link + os.sep) and rp == os.path.realpath(root_link) + ap[len(root_link):]:
            return True
    return False


def _load_sibling_module(mod_name, file_name):
    sys.dont_write_bytecode = True
    src_file = globals().get("__file__") or ""
    if not src_file or not os.path.isabs(src_file) or not _is_realpath_clean(src_file):
        raise ImportError(f"refusing unverified workflow library path: {src_file!r}")
    sib_path = os.path.join(os.path.dirname(os.path.abspath(src_file)), file_name)
    if os.path.lexists(sib_path) and not _is_realpath_clean(sib_path):
        raise ImportError(f"refusing symlinked workflow helper: {sib_path}")
    if not _is_realpath_clean(sib_path) or not os.path.isfile(sib_path):
        raise ImportError(f"missing workflow helper: {sib_path}")
    spec = importlib.util.spec_from_file_location(mod_name, sib_path)
    if spec is None or spec.loader is None:
        raise ImportError(f"cannot load workflow helper: {sib_path}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


_mod_redact_pem = _load_sibling_module("fyr_wf_redact_pem", "fyr_wf_redact_pem.py")
_mod_redact_scan = _load_sibling_module("fyr_wf_redact_scan", "fyr_wf_redact_scan.py")
_mod_redact_kv = _load_sibling_module("fyr_wf_redact_kv", "fyr_wf_redact_kv.py")
_mod_redact_kv._bind_deps(_mod_redact_scan)
_mod_redact = _load_sibling_module("fyr_wf_redact", "fyr_wf_redact.py")
_mod_redact._bind_deps(_mod_redact_pem, _mod_redact_scan, _mod_redact_kv)
_mod_env = _load_sibling_module("fyr_wf_env", "fyr_wf_env.py")
_mod_env._bind_deps(_mod_redact)
_mod_routing = _load_sibling_module("fyr_wf_routing", "fyr_wf_routing.py")
_mod_routing._bind_deps(_mod_redact, _mod_env)
_mod_artifacts = _load_sibling_module("fyr_wf_artifacts", "fyr_wf_artifacts.py")
_mod_artifacts._bind_deps(_mod_redact)
_mod_headless = _load_sibling_module("fyr_wf_headless", "fyr_wf_headless.py")
_mod_headless._bind_deps(_mod_redact, _mod_env, _mod_routing, _mod_artifacts)
_mod_shards = _load_sibling_module("fyr_wf_shards", "fyr_wf_shards.py")
_mod_shards._bind_deps(_mod_redact, _mod_env)

_REEXPORT_SKIP = frozenset({"_bind_deps", "_unbound_dep", "datetime", "timezone"})


def _reexport_from(mod):
    ns = globals()
    for name, val in vars(mod).items():
        if name.startswith("__") or name in _REEXPORT_SKIP or isinstance(val, types.ModuleType):
            continue
        if name in ns:
            continue
        ns[name] = val


for _m in (_mod_redact_pem, _mod_redact_scan, _mod_redact_kv, _mod_redact, _mod_env, _mod_routing, _mod_artifacts, _mod_headless, _mod_shards):
    _reexport_from(_m)


def ensure_artifact_file(artifact_rel, body, extra_patterns=()):
    return _mod_artifacts.ensure_artifact_file(
        artifact_rel,
        body,
        extra_patterns=extra_patterns,
        _open_dir_fd=_open_agents_dir_fd,
        _write_temp=_write_temp_artifact,
    )


async def run_subprocess_bounded(
    cmd,
    *,
    timeout_sec,
    env=None,
    cwd=None,
    stdin_bytes=None,
    capture_output=True,
    max_stdout_bytes=None,
    max_stderr_bytes=None,
):
    return await _mod_headless.run_subprocess_bounded(
        cmd,
        timeout_sec=timeout_sec,
        env=env,
        cwd=cwd,
        stdin_bytes=stdin_bytes,
        capture_output=capture_output,
        max_stdout_bytes=MAX_HEADLESS_OUTPUT_BYTES if max_stdout_bytes is None else max_stdout_bytes,
        max_stderr_bytes=MAX_HEADLESS_STDERR_BYTES if max_stderr_bytes is None else max_stderr_bytes,
    )


async def _exec_agy_headless(prompt_text, schema, route, timeout_sec, cwd=None):
    return await _mod_headless._exec_agy_headless(
        prompt_text,
        schema,
        route,
        timeout_sec,
        cwd=cwd,
        max_prompt_bytes=MAX_HEADLESS_PROMPT_BYTES,
        max_stdout_bytes=MAX_HEADLESS_OUTPUT_BYTES,
        max_stderr_bytes=MAX_HEADLESS_STDERR_BYTES,
        timeout_grace_sec=_HEADLESS_TIMEOUT_GRACE_SEC,
    )


async def record_orchestration_run(args_dict, payload, conversation_id=""):
    return await _mod_headless.record_orchestration_run(
        args_dict,
        payload,
        conversation_id=conversation_id,
        pick_timeout_sec=PICK_TIMEOUT_SEC,
        max_stdout_bytes=MAX_HEADLESS_OUTPUT_BYTES,
        max_stderr_bytes=MAX_HEADLESS_STDERR_BYTES,
    )
