"""Bounded subprocess execution, headless agy failover runner, and metrics helpers for fyr workflows."""

import asyncio
from datetime import datetime, timezone
import json
import os
import re
import signal
import sys
import time

sys.dont_write_bytecode = True

MAX_HEADLESS_PROMPT_BYTES = 120 * 1024
MAX_HEADLESS_OUTPUT_BYTES = 4 * 1024 * 1024
MAX_HEADLESS_STDERR_BYTES = 1 * 1024 * 1024
DEFAULT_MAX_CONCURRENCY = 4
_HEADLESS_TIMEOUT_GRACE_SEC = 15
_TERM_GRACE_SEC = 0.5
_POST_KILL_WAIT_SEC = 5.0
PICK_TIMEOUT_SEC = 15
_MODEL_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}\Z")


def _unbound_dep(name):
    def _fail(*_args, **_kwargs):
        raise RuntimeError(f"fyr_wf_headless dependency {name!r} called before _bind_deps()")
    return _fail


_has_control_chars = _unbound_dep("_has_control_chars")
as_bool = _unbound_dep("as_bool")
safe_err_reason = _unbound_dep("safe_err_reason")
safe_cli_tail = _unbound_dep("safe_cli_tail")
headless_env = _unbound_dep("headless_env")
normalize_fyr_home = _unbound_dep("normalize_fyr_home")
resolve_bin = _unbound_dep("resolve_bin")
is_quota_exhausted_error = _unbound_dep("is_quota_exhausted_error")
ModelCircuitBreaker = _unbound_dep("ModelCircuitBreaker")
exec_cli_enabled = _unbound_dep("exec_cli_enabled")
resolve_fallback_diverse_routes = _unbound_dep("resolve_fallback_diverse_routes")
valid_model_id = _unbound_dep("valid_model_id")
ensure_artifact_file = _unbound_dep("ensure_artifact_file")


def _bind_deps(redact_mod, env_mod, routing_mod, artifacts_mod):
    global _has_control_chars, as_bool, safe_err_reason, safe_cli_tail
    global headless_env, normalize_fyr_home, resolve_bin
    global PICK_TIMEOUT_SEC, is_quota_exhausted_error, ModelCircuitBreaker
    global exec_cli_enabled, resolve_fallback_diverse_routes, valid_model_id, ensure_artifact_file
    _has_control_chars = redact_mod._has_control_chars
    as_bool = redact_mod.as_bool
    safe_err_reason = redact_mod.safe_err_reason
    safe_cli_tail = redact_mod.safe_cli_tail
    headless_env = env_mod.headless_env
    normalize_fyr_home = env_mod.normalize_fyr_home
    resolve_bin = env_mod.resolve_bin
    PICK_TIMEOUT_SEC = routing_mod.PICK_TIMEOUT_SEC
    is_quota_exhausted_error = routing_mod.is_quota_exhausted_error
    ModelCircuitBreaker = routing_mod.ModelCircuitBreaker
    exec_cli_enabled = routing_mod.exec_cli_enabled
    resolve_fallback_diverse_routes = routing_mod.resolve_fallback_diverse_routes
    valid_model_id = routing_mod.valid_model_id
    ensure_artifact_file = artifacts_mod.ensure_artifact_file


def strip_json_fences(text):
    s = str(text or "").strip()
    if s.startswith("```"):
        s = re.sub(r"^```[A-Za-z0-9_-]*\s*", "", s)
        s = re.sub(r"\s*```\s*$", "", s)
    return s.strip()


def unwrap_agy_json(raw_stdout):
    trimmed = str(raw_stdout or "").strip()
    if not trimmed:
        return None, "empty headless output"
    try:
        parsed = json.loads(trimmed)
    except ValueError:
        try:
            parsed = json.loads(strip_json_fences(trimmed))
        except ValueError as exc:
            return None, safe_err_reason(f"invalid JSON output: {exc}")
    if not isinstance(parsed, dict):
        return None, "headless JSON root is not an object"
    if not any(k in parsed for k in ("conversation_id", "response", "error", "structured_output", "denied_actions")):
        return parsed, None
    if str(parsed.get("error") or "").strip():
        return None, safe_err_reason(f"agy error: {str(parsed.get('error')).strip()}")
    status = str(parsed.get("status") or "").strip()
    if status and status.upper() != "SUCCESS":
        return None, safe_err_reason(f"agy status {status}")
    denied = parsed.get("denied_actions")
    if isinstance(denied, list) and denied:
        return None, f"headless agy had {len(denied)} denied tool action(s)"
    if isinstance(parsed.get("structured_output"), dict):
        return parsed["structured_output"], None
    resp = strip_json_fences(parsed.get("response") or "")
    if resp:
        try:
            inner = json.loads(resp)
        except ValueError as exc:
            return None, safe_err_reason(f"invalid JSON in response: {exc}")
        if isinstance(inner, dict):
            return inner, None
    return None, "missing structured_output in agy envelope"


class _StreamOverflowError(Exception):
    def __init__(self, stream_name, limit_bytes):
        self.stream_name = stream_name
        self.limit_bytes = limit_bytes
        super().__init__(f"{stream_name} exceeded {limit_bytes} byte cap")


def _signal_process_group(proc, sig):
    pid = getattr(proc, "pid", None)
    if os.name == "posix" and pid and sig is not None and hasattr(os, "killpg"):
        try:
            os.killpg(pid, sig)
            return
        except ProcessLookupError:
            if proc.returncode is not None:
                return
        except PermissionError:
            pass
    try:
        if sig == getattr(signal, "SIGTERM", None) and hasattr(proc, "terminate"):
            proc.terminate()
        else:
            proc.kill()
    except OSError:
        pass


def _pgroup_alive(pid):
    if os.name != "posix" or not pid or not hasattr(os, "killpg"):
        return False
    try:
        os.killpg(pid, 0)
        return True
    except ProcessLookupError:
        return False
    except PermissionError:
        return False


async def _terminate_process_group(proc, grace_sec=_TERM_GRACE_SEC, wait_sec=_POST_KILL_WAIT_SEC):
    if proc is None:
        return
    pid = getattr(proc, "pid", None)
    if proc.stdin is not None:
        try:
            proc.stdin.close()
        except OSError:
            pass
    sigterm = getattr(signal, "SIGTERM", None)
    deadline = time.monotonic() + max(0.0, float(grace_sec))
    if sigterm is not None and (proc.returncode is None or _pgroup_alive(pid)):
        _signal_process_group(proc, sigterm)
        if proc.returncode is None:
            try:
                await asyncio.wait_for(proc.wait(), timeout=max(0.0, deadline - time.monotonic()))
            except asyncio.TimeoutError:
                pass
        while _pgroup_alive(pid) and time.monotonic() < deadline:
            await asyncio.sleep(min(0.05, max(0.0, deadline - time.monotonic())))
    if proc.returncode is None or _pgroup_alive(pid):
        _signal_process_group(proc, getattr(signal, "SIGKILL", None))
    if proc.returncode is None:
        try:
            await asyncio.wait_for(proc.wait(), timeout=wait_sec)
        except asyncio.TimeoutError:
            pass


async def _read_stream_capped(stream, limit_bytes, stream_name):
    if stream is None:
        return b""
    chunks, total = [], 0
    while True:
        chunk = await stream.read(65536)
        if not chunk:
            break
        total += len(chunk)
        if total > limit_bytes:
            raise _StreamOverflowError(stream_name, limit_bytes)
        chunks.append(chunk)
    return b"".join(chunks)


async def _write_stdin_bytes(proc, data):
    if proc.stdin is None:
        return
    try:
        if data:
            proc.stdin.write(data)
            await proc.stdin.drain()
    except OSError:
        pass
    finally:
        try:
            proc.stdin.close()
            if hasattr(proc.stdin, "wait_closed"):
                await proc.stdin.wait_closed()
        except OSError:
            pass


async def _cancel_and_cleanup(tasks, proc):
    for task in tasks:
        if not task.done():
            task.cancel()
    await _terminate_process_group(proc)
    await asyncio.gather(*tasks, return_exceptions=True)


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
    out_cap = MAX_HEADLESS_OUTPUT_BYTES if max_stdout_bytes is None else int(max_stdout_bytes)
    err_cap = MAX_HEADLESS_STDERR_BYTES if max_stderr_bytes is None else int(max_stderr_bytes)
    kwargs = {
        "stdin": asyncio.subprocess.PIPE if stdin_bytes is not None else None,
        "stdout": asyncio.subprocess.PIPE if capture_output else asyncio.subprocess.DEVNULL,
        "stderr": asyncio.subprocess.PIPE if capture_output else asyncio.subprocess.DEVNULL,
        "env": env,
        "cwd": cwd,
    }
    if os.name == "posix":
        kwargs["start_new_session"] = True
    try:
        proc = await asyncio.create_subprocess_exec(*cmd, **kwargs)
    except OSError as exc:
        return b"", b"", None, "spawn", str(exc)
    tasks = []
    if stdin_bytes is not None:
        tasks.append(asyncio.create_task(_write_stdin_bytes(proc, stdin_bytes)))
    stdout_task = asyncio.create_task(_read_stream_capped(proc.stdout, out_cap, "stdout")) if capture_output else None
    stderr_task = asyncio.create_task(_read_stream_capped(proc.stderr, err_cap, "stderr")) if capture_output else None
    if stdout_task is not None:
        tasks.append(stdout_task)
    if stderr_task is not None:
        tasks.append(stderr_task)
    tasks.append(asyncio.create_task(proc.wait()))
    try:
        await asyncio.wait_for(asyncio.gather(*tasks), timeout=timeout_sec)
    except asyncio.TimeoutError:
        await _cancel_and_cleanup(tasks, proc)
        return b"", b"", None, "timeout", f"timed out after {timeout_sec}s"
    except _StreamOverflowError as exc:
        await _cancel_and_cleanup(tasks, proc)
        return b"", b"", None, f"overflow_{exc.stream_name}", str(exc)
    except BaseException:
        await _cancel_and_cleanup(tasks, proc)
        raise
    stdout_b = stdout_task.result() if stdout_task is not None else b""
    stderr_b = stderr_task.result() if stderr_task is not None else b""
    return stdout_b, stderr_b, proc.returncode, None, None


async def _exec_agy_headless(
    prompt_text,
    schema,
    route,
    timeout_sec,
    cwd=None,
    *,
    max_prompt_bytes=None,
    max_stdout_bytes=None,
    max_stderr_bytes=None,
    timeout_grace_sec=None,
):
    prompt_cap = MAX_HEADLESS_PROMPT_BYTES if max_prompt_bytes is None else int(max_prompt_bytes)
    if len(prompt_text.encode("utf-8")) >= prompt_cap:
        cap_label = "120 KiB" if prompt_cap == MAX_HEADLESS_PROMPT_BYTES else f"{prompt_cap} B"
        return None, f"headless prompt exceeds {cap_label} safety cap"
    if not isinstance(route, dict):
        return None, "invalid agy route"
    agy_bin = route.get("agy_bin")
    if not isinstance(agy_bin, str) or not os.path.isabs(agy_bin) or _has_control_chars(agy_bin):
        return None, "invalid agy binary path"
    model_id = route.get("model")
    if (
        not isinstance(model_id, str)
        or model_id != model_id.strip()
        or _has_control_chars(model_id)
        or not _MODEL_ID_RE.fullmatch(model_id)
        or not valid_model_id(model_id)
    ):
        return None, "invalid agy model id"
    # Security note: `agy -p` passes prompt_text via argv because `agy --input-format text`
    # does not read prompts from stdin (`stream-json` requires `--output-format stream-json`
    # and changes the wire contract). On Linux hosts mounted with `/proc` hidepid=0, argv
    # is readable via `/proc/<pid>/cmdline`, so callers MUST redact secrets from prompt_text
    # before invoking `_exec_agy_headless`.
    cmd = [
        agy_bin, "-p", prompt_text, "--model", model_id,
        "--disable-slash-commands", "--output-format", "json",
        "--json-schema", json.dumps(schema), "--print-timeout", f"{timeout_sec}s",
    ]
    run_cwd = None
    if cwd is not None:
        if not isinstance(cwd, str) or _has_control_chars(cwd):
            return None, "invalid headless cwd"
        cand = cwd.strip()
        if cand and os.path.isdir(cand):
            run_cwd = cand
    grace = _HEADLESS_TIMEOUT_GRACE_SEC if timeout_grace_sec is None else timeout_grace_sec
    stdout_b, stderr_b, rc, err_kind, err_detail = await run_subprocess_bounded(
        cmd,
        timeout_sec=timeout_sec + grace,
        env=headless_env(repo_root=run_cwd),
        cwd=run_cwd,
        capture_output=True,
        max_stdout_bytes=max_stdout_bytes,
        max_stderr_bytes=max_stderr_bytes,
    )
    if err_kind == "spawn":
        return None, safe_err_reason(f"spawn agy failed: {err_detail}")
    if err_kind == "timeout":
        return None, f"headless agy timed out after {timeout_sec}s"
    if err_kind == "overflow_stdout":
        return None, "headless output exceeded 4 MiB cap"
    if err_kind == "overflow_stderr":
        return None, "headless stderr exceeded 1 MiB cap"
    stdout_s = stdout_b.decode("utf-8", errors="replace")
    stderr_s = stderr_b.decode("utf-8", errors="replace").strip()
    if rc != 0:
        tail = safe_cli_tail(stderr_s, stdout_s, rc)
        return None, safe_err_reason(f"headless agy failed ({tail})")
    return stdout_s, None


def clamp_concurrency(raw, default=DEFAULT_MAX_CONCURRENCY, lo=1, hi=8):
    try:
        val = int(raw)
    except (TypeError, ValueError):
        return default
    return max(lo, min(hi, val))


class HeadlessFailoverRunner:
    """Bounded-concurrency headless runner with shared ModelCircuitBreaker and diverse failover."""

    def __init__(
        self,
        args_dict,
        *,
        conversation_id="",
        role="judge",
        caller_model="",
        max_concurrency=None,
        default_concurrency=DEFAULT_MAX_CONCURRENCY,
        log_fn=None,
        log_prefix="workflow",
        breaker=None,
        cwd=None,
    ):
        self.args_dict = args_dict if isinstance(args_dict, dict) else {}
        self.conversation_id = conversation_id
        self.role = role
        self.caller_model = caller_model
        raw_conc = self.args_dict.get("max_concurrency") if max_concurrency is None else max_concurrency
        self.max_concurrency = clamp_concurrency(raw_conc, default=default_concurrency)
        self.semaphore = asyncio.Semaphore(self.max_concurrency)
        self.breaker = breaker if breaker is not None else ModelCircuitBreaker()
        self.log_fn = log_fn
        self.log_prefix = log_prefix
        self.cwd = cwd
        self._fallback_lock = asyncio.Lock()
        self._fallback_cache = {"queried_for": None, "routes": []}
        self._logged_events = set()

    def _emit(self, message):
        if callable(self.log_fn):
            self.log_fn(message)

    def _log_once(self, key, message):
        if key not in self._logged_events:
            self._logged_events.add(key)
            self._emit(message)

    async def _get_backup_diverse_routes(self):
        tripped = tuple(self.breaker.tripped_models())
        if not tripped:
            return []
        async with self._fallback_lock:
            if self._fallback_cache["queried_for"] != tripped:
                self._fallback_cache["routes"] = await asyncio.to_thread(
                    resolve_fallback_diverse_routes,
                    self.args_dict,
                    excluded_models=tripped,
                    conversation_id=self.conversation_id,
                    role=self.role,
                    caller_model=self.caller_model,
                )
                self._fallback_cache["queried_for"] = tripped
            return [r for r in self._fallback_cache["routes"] if not self.breaker.is_tripped(r.get("model"))]

    async def _try_route(self, prompt_text, schema, candidate_route, timeout_sec, validate_fn, render_artifact_fn, on_headless_result):
        model_id = str(candidate_route.get("model") or "").strip()
        if self.breaker.is_tripped(model_id):
            return None, None, True
        art_cb = None
        if render_artifact_fn is not None and on_headless_result is None:
            src = candidate_route.get("source", "")
            art_cb = lambda result: render_artifact_fn(result, model_id, src)
        try:
            res, err = await run_headless_cross_family(
                prompt_text, schema, candidate_route, timeout_sec,
                validate_fn, art_cb, cwd=self.cwd, breaker=self.breaker,
            )
        except Exception as exc:
            res, err = None, safe_err_reason(exc)
        if res is not None:
            if callable(on_headless_result):
                on_headless_result(res, candidate_route)
            return res, None, False
        tripped_now = self.breaker.is_tripped(model_id)
        if tripped_now:
            self._log_once(
                ("trip", model_id.lower()),
                f"[{self.log_prefix}] model {model_id} hit quota/429 (circuit open; skipping for remaining stages): {safe_err_reason(err)}",
            )
        return None, err, tripped_now

    async def _try_secondary_backups(self, active_route, prompt_text, schema, timeout_sec, validate_fn, render_artifact_fn, on_headless_result, item_label):
        logged_backup_fail = False
        while True:
            backups = await self._get_backup_diverse_routes()
            if not backups:
                break
            backup = backups[0]
            b_model = str(backup.get("model") or "").strip()
            div = str(backup.get("diversity_satisfied") or "").strip()
            tag = f", {div}" if div else ""
            self._log_once(
                ("switch", str(active_route.get("model") or "").lower(), b_model.lower()),
                f"[{self.log_prefix}] switching to secondary diverse candidate: model={b_model} ({backup.get('source')}{tag})",
            )
            res, b_err, b_tripped = await self._try_route(
                prompt_text, schema, backup, timeout_sec, validate_fn, render_artifact_fn, on_headless_result,
            )
            if res is not None:
                return res
            if not b_tripped:
                self._emit(f"[{item_label}] secondary diverse {b_model} failed ({safe_err_reason(b_err)}); falling back to native inherit")
                logged_backup_fail = True
                break
        if not logged_backup_fail and self.breaker.is_tripped(active_route.get("model")):
            self._log_once(
                ("native", tuple(self.breaker.tripped_models())),
                f"[{self.log_prefix}] no healthy diverse headless candidate remaining (tripped: {', '.join(self.breaker.tripped_models())}); falling back to native inherit",
            )
        return None

    async def run(
        self,
        *,
        active_route,
        prompt_text,
        schema,
        timeout_sec,
        validate_fn,
        native_fn,
        render_artifact_fn=None,
        on_headless_result=None,
        item_label="stage",
        allow_secondary=True,
        route_label_map=None,
    ):
        async with self.semaphore:
            if active_route and active_route.get("enabled"):
                res, err, tripped = await self._try_route(
                    prompt_text, schema, active_route, timeout_sec, validate_fn, render_artifact_fn, on_headless_result,
                )
                if res is not None:
                    return res
                if tripped and allow_secondary and active_route.get("source") != "explicit":
                    res = await self._try_secondary_backups(
                        active_route, prompt_text, schema, timeout_sec, validate_fn, render_artifact_fn, on_headless_result, item_label,
                    )
                    if res is not None:
                        return res
                elif tripped:
                    self._log_once(
                        ("native-stage", item_label, str(active_route.get("model") or "").lower()),
                        f"[{item_label}] model {active_route['model']} circuit open; falling back to native inherit",
                    )
                else:
                    label_map = route_label_map or {}
                    label = label_map.get(active_route.get("source", ""), "cross-family")
                    self._emit(f"[{item_label}] {label} {active_route['model']} failed ({safe_err_reason(err)}); falling back to native inherit")
            return await native_fn()


async def run_headless_cross_family(prompt_text, schema, route, timeout_sec, validate_fn, render_artifact_fn=None, cwd=None, breaker=None):
    model_id = str((route or {}).get("model") or "").strip()
    if breaker is not None and breaker.is_tripped(model_id):
        return None, safe_err_reason(f"circuit open for {model_id}: {breaker.reason(model_id)}")
    stdout_s, err = await _exec_agy_headless(prompt_text, schema, route, timeout_sec, cwd=cwd)
    if err:
        if breaker is not None and is_quota_exhausted_error(err):
            breaker.trip(model_id, err)
        return None, err
    unwrapped, err = unwrap_agy_json(stdout_s)
    if err:
        if breaker is not None and is_quota_exhausted_error(err):
            breaker.trip(model_id, err)
        return None, err
    validated, err = validate_fn(unwrapped)
    if err:
        return None, err
    if render_artifact_fn is not None:
        ensure_artifact_file(validated["artifact_path"], render_artifact_fn(validated))
    return validated, None


async def record_orchestration_run(
    args_dict,
    payload,
    conversation_id="",
    *,
    pick_timeout_sec=None,
    max_stdout_bytes=None,
    max_stderr_bytes=None,
):
    if not exec_cli_enabled(args_dict, conversation_id) or as_bool(args_dict.get("dry_run"), False):
        return
    bin_roots = [args_dict.get("project_root"), args_dict.get("cwd"), payload.get("project_root") if isinstance(payload, dict) else None]
    fyr_bin = resolve_bin("fyr", bin_roots)
    if not fyr_bin:
        return
    cmd = [fyr_bin, "metrics", "record-run", "--json-in"]
    fyr_home, home_err = normalize_fyr_home(args_dict.get("fyr_home"))
    if home_err:
        return
    if fyr_home:
        cmd.append(f"--home={fyr_home}")
    timeout = PICK_TIMEOUT_SEC if pick_timeout_sec is None else pick_timeout_sec
    try:
        await run_subprocess_bounded(
            cmd,
            timeout_sec=timeout,
            env=headless_env(repo_root=bin_roots),
            stdin_bytes=json.dumps(payload).encode("utf-8"),
            capture_output=False,
            max_stdout_bytes=max_stdout_bytes,
            max_stderr_bytes=max_stderr_bytes,
        )
    except Exception:
        pass


def make_run_row(run_id, kind, status, units, failed, run_start, args_dict, route, verdict):
    row = {
        "id": run_id,
        "ts": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "kind": kind,
        "project_root": os.getcwd(),
        "status": status,
        "units": units,
        "defect_rounds": 0,
        "failed": failed,
        "duration_ms": max(0, int((time.monotonic() - run_start) * 1000)),
        "worker_model": str(args_dict.get("caller_model") or "").strip(),
        "judge_model": str(route.get("model") or "").strip() if route.get("enabled") else "",
        "verdict": verdict,
    }
    row["passed"] = units - failed
    return row
