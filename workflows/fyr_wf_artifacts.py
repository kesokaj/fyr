"""Dir-fd pinned artifact persistence, secret scrubbing, and GC marker helpers for fyr workflows."""

from datetime import datetime, timezone
import errno
import json
import os
import re
import secrets
import stat
import sys

sys.dont_write_bytecode = True

_SAFE_ARTIFACT_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*\.md\Z")
_GC_MARKER_FILE = ".fyr-gc.json"
_GC_MARKER_MAX_BYTES = 8192
_GC_MARKER_KEYS = frozenset({"version", "mode", "producer", "created_at", "ttl", "owner_pid", "strip_paths"})
_GC_TTL_RE = re.compile(r"^(?:0|[0-9]+d|(?:[0-9]+(?:\.[0-9]+)?(?:ns|us|µs|ms|s|m|h))+)\Z")
_MAX_ARTIFACT_SCRUB_BYTES = 8 * 1024 * 1024
_TRUNCATED_SCRUB_BANNER = "\n\n[TRUNCATED: artifact exceeded 8 MiB scrub cap; unscrubbed tail dropped]\n"


def _unbound_dep(name):
    def _fail(*_args, **_kwargs):
        raise RuntimeError(f"fyr_wf_artifacts dependency {name!r} called before _bind_deps()")
    return _fail


_has_control_chars = _unbound_dep("_has_control_chars")
redact_text = _unbound_dep("redact_text")
safe_err_reason = _unbound_dep("safe_err_reason")
safe_slug = _unbound_dep("safe_slug")


def _bind_deps(redact_mod):
    global _has_control_chars, redact_text, safe_err_reason, safe_slug
    _has_control_chars = redact_mod._has_control_chars
    redact_text = redact_mod.redact_text
    safe_err_reason = redact_mod.safe_err_reason
    safe_slug = redact_mod.safe_slug


def safe_artifact_rel(candidate, default_rel):
    if not isinstance(candidate, str) or any(ch in candidate for ch in ("\x00", "\r", "\n")):
        return default_rel
    cand = candidate.strip().replace("\\", "/")
    if not cand:
        return default_rel
    norm = os.path.normpath(cand)
    base = os.path.basename(norm)
    if os.path.dirname(norm) == ".agents/scratch/agents" and _SAFE_ARTIFACT_NAME_RE.match(base) and ".." not in base:
        return norm
    return default_rel


def _write_temp_artifact(agents_fd, base_name, body):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    tmp_name = f".{base_name}.{os.getpid()}.{os.urandom(6).hex()}.tmp"
    fd = os.open(tmp_name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | nofollow, 0o600, dir_fd=agents_fd)
    try:
        if hasattr(os, "fchmod"):
            os.fchmod(fd, 0o600)
        fh = os.fdopen(fd, "w", encoding="utf-8")
    except Exception:
        os.close(fd)
        try:
            os.unlink(tmp_name, dir_fd=agents_fd)
        except OSError:
            pass
        raise
    try:
        with fh:
            fh.write(body)
    except Exception:
        try:
            os.unlink(tmp_name, dir_fd=agents_fd)
        except OSError:
            pass
        raise
    return tmp_name


def _read_fd_bounded(fd, max_bytes):
    chunks = []
    total = 0
    while total < max_bytes:
        chunk = os.read(fd, min(65536, max_bytes - total))
        if not chunk:
            break
        chunks.append(chunk)
        total += len(chunk)
    return b"".join(chunks)


def _scrub_existing_artifact_fd(agents_fd, base_name, extra_patterns=()):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    ro_flags = os.O_RDONLY | nofollow | getattr(os, "O_NONBLOCK", 0)
    try:
        ex_fd = os.open(base_name, ro_flags, dir_fd=agents_fd)
    except OSError:
        return False
    existing_raw = None
    dev_ino = None
    oversized = False
    try:
        st = os.fstat(ex_fd)
        if not stat.S_ISREG(st.st_mode) or st.st_size <= 0:
            return False
        dev_ino = (st.st_dev, st.st_ino)
        oversized = st.st_size > _MAX_ARTIFACT_SCRUB_BYTES
        read_limit = (_MAX_ARTIFACT_SCRUB_BYTES + 4096) if oversized else (_MAX_ARTIFACT_SCRUB_BYTES + 1)
        existing_raw = _read_fd_bounded(ex_fd, read_limit)
        if len(existing_raw) > _MAX_ARTIFACT_SCRUB_BYTES:
            oversized = True
    finally:
        os.close(ex_fd)
    banner_bytes = len(_TRUNCATED_SCRUB_BANNER.encode("utf-8"))
    cap = max(0, _MAX_ARTIFACT_SCRUB_BYTES - banner_bytes)
    raw_text = existing_raw.decode("utf-8", errors="replace")
    scrubbed = redact_text(raw_text, extra_patterns)
    if oversized:
        scrubbed_b = scrubbed.rstrip("\r\n").encode("utf-8")
        if len(scrubbed_b) > cap:
            cut = scrubbed_b[:cap]
            nl = cut.rfind(b"\n")
            if nl > 0 and cap - nl <= 4096:
                cut = cut[:nl]
            else:
                rb = cut.rfind(b"[REDACTED")
                if rb >= 0 and b"]" not in cut[rb:]:
                    cut = cut[:rb]
            scrubbed = cut.decode("utf-8", errors="ignore").rstrip("\r\n")
        else:
            scrubbed = scrubbed_b.decode("utf-8")
        scrubbed += _TRUNCATED_SCRUB_BANNER
    if oversized or scrubbed != raw_text:
        scrub_tmp = _write_temp_artifact(agents_fd, base_name, scrubbed)
        try:
            st2 = os.lstat(base_name, dir_fd=agents_fd)
            if not stat.S_ISREG(st2.st_mode) or (st2.st_dev, st2.st_ino) != dev_ino:
                os.unlink(scrub_tmp, dir_fd=agents_fd)
                return True
            os.replace(scrub_tmp, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
        except OSError:
            try:
                os.unlink(scrub_tmp, dir_fd=agents_fd)
            except OSError:
                pass
    return True


def _place_artifact_atomic(agents_fd, tmp_name, base_name, extra_patterns=()):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    moved = False
    try:
        try:
            os.link(tmp_name, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
            return
        except FileExistsError:
            pass
        except OSError as exc:
            if exc.errno not in (errno.EPERM, errno.EOPNOTSUPP, errno.EXDEV):
                raise
            try:
                os.lstat(base_name, dir_fd=agents_fd)
            except FileNotFoundError:
                os.replace(tmp_name, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
                moved = True
                return
        ro_flags = os.O_RDONLY | nofollow | getattr(os, "O_NONBLOCK", 0)
        try:
            ex_fd = os.open(base_name, ro_flags, dir_fd=agents_fd)
        except OSError:
            return
        try:
            st = os.fstat(ex_fd)
            if not stat.S_ISREG(st.st_mode):
                return
            has_content = st.st_size > 0
        finally:
            os.close(ex_fd)
        if has_content:
            _scrub_existing_artifact_fd(agents_fd, base_name, extra_patterns=extra_patterns)
            return
        os.replace(tmp_name, base_name, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
        moved = True
    finally:
        if not moved:
            try:
                os.unlink(tmp_name, dir_fd=agents_fd)
            except OSError:
                pass


def scrub_artifact_file(artifact_rel, extra_patterns=()):
    if not isinstance(artifact_rel, str) or not artifact_rel or any(ch in artifact_rel for ch in ("\x00", "\r", "\n")):
        return
    base = os.path.realpath(os.getcwd())
    agents_dir = os.path.join(base, ".agents", "scratch", "agents")
    full_path = os.path.normpath(os.path.join(base, artifact_rel))
    base_name = os.path.basename(full_path)
    if os.path.dirname(full_path) != agents_dir or not _SAFE_ARTIFACT_NAME_RE.match(base_name) or ".." in base_name:
        return
    agents_fd = None
    try:
        agents_fd = _open_agents_dir_fd(base, create=False)
        if agents_fd is None:
            return
        _scrub_existing_artifact_fd(agents_fd, base_name, extra_patterns=extra_patterns)
    except OSError:
        return
    finally:
        if agents_fd is not None:
            try:
                os.close(agents_fd)
            except OSError:
                pass


def ensure_artifact_file(artifact_rel, body, extra_patterns=(), *, _open_dir_fd=None, _write_temp=None):
    if not isinstance(artifact_rel, str) or not artifact_rel or any(ch in artifact_rel for ch in ("\x00", "\r", "\n")):
        return
    base = os.path.realpath(os.getcwd())
    agents_dir = os.path.join(base, ".agents", "scratch", "agents")
    full_path = os.path.normpath(os.path.join(base, artifact_rel))
    base_name = os.path.basename(full_path)
    if os.path.dirname(full_path) != agents_dir or not _SAFE_ARTIFACT_NAME_RE.match(base_name) or ".." in base_name:
        return
    redacted_body = redact_text(body, extra_patterns)
    agents_fd = None
    try:
        agents_fd = _open_dir_fd(base) if _open_dir_fd is not None else _open_agents_dir_fd(base)
        if agents_fd is None:
            return
        try:
            st = os.lstat(base_name, dir_fd=agents_fd)
        except FileNotFoundError:
            st = None
        if st is not None and stat.S_ISLNK(st.st_mode):
            return
        tmp_name = _write_temp(agents_fd, base_name, redacted_body) if _write_temp is not None else _write_temp_artifact(agents_fd, base_name, redacted_body)
        _place_artifact_atomic(agents_fd, tmp_name, base_name, extra_patterns=extra_patterns)
        _ensure_agents_gc_marker_fd(agents_fd)
    except OSError:
        return
    finally:
        if agents_fd is not None:
            try:
                os.close(agents_fd)
            except OSError:
                pass


def _step_no_symlink_dir_fd(parent_fd, name, mode, create=True):
    dir_flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        st = os.lstat(name, dir_fd=parent_fd)
    except FileNotFoundError:
        if not create:
            return None
        try:
            os.mkdir(name, mode, dir_fd=parent_fd)
        except FileExistsError:
            pass
        st = os.lstat(name, dir_fd=parent_fd)
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISDIR(st.st_mode):
        return None
    fd = os.open(name, dir_flags, dir_fd=parent_fd)
    try:
        fst = os.fstat(fd)
        if not stat.S_ISDIR(fst.st_mode) or (fst.st_dev, fst.st_ino) != (st.st_dev, st.st_ino):
            os.close(fd)
            return None
        return fd
    except OSError:
        os.close(fd)
        return None


def _open_subdir_chain_fd(root, segments, create=True):
    if not isinstance(root, str) or not root.strip() or _has_control_chars(root):
        return None
    base = os.path.abspath(root.strip())
    dir_flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        st = os.lstat(base)
        if stat.S_ISLNK(st.st_mode) or not stat.S_ISDIR(st.st_mode):
            return None
        cur_fd = os.open(base, dir_flags)
    except OSError:
        return None
    ok = False
    try:
        fst = os.fstat(cur_fd)
        if stat.S_ISDIR(fst.st_mode) and (fst.st_dev, fst.st_ino) == (st.st_dev, st.st_ino):
            ok = True
    except OSError:
        return None
    finally:
        if not ok:
            try:
                os.close(cur_fd)
            except OSError:
                pass
    if not ok:
        return None
    for seg, mode in segments:
        try:
            nxt = _step_no_symlink_dir_fd(cur_fd, seg, mode, create=create)
        except OSError:
            nxt = None
        finally:
            try:
                os.close(cur_fd)
            except OSError:
                pass
        if nxt is None:
            return None
        cur_fd = nxt
    return cur_fd


def _open_scratch_dir_fd(root, create=True):
    return _open_subdir_chain_fd(root, ((".agents", 0o755), ("scratch", 0o755)), create=create)


def _open_agents_dir_fd(root, create=True):
    return _open_subdir_chain_fd(root, ((".agents", 0o755), ("scratch", 0o755), ("agents", 0o700)), create=create)


def _valid_agents_gc_marker_doc(doc):
    if not isinstance(doc, dict) or not set(doc).issubset(_GC_MARKER_KEYS):
        return False
    ver = doc.get("version")
    if not (isinstance(ver, int) and not isinstance(ver, bool)) or ver != 1 or doc.get("mode") != "children":
        return False
    for key in ("producer", "created_at", "ttl"):
        val = doc.get(key)
        if not isinstance(val, str) or not val.strip() or _has_control_chars(val):
            return False
    if not _GC_TTL_RE.match(doc["ttl"]):
        return False
    ts = doc["created_at"]
    if "T" not in ts and "t" not in ts:
        return False
    try:
        dt = datetime.fromisoformat(ts[:-1] + "+00:00" if ts.endswith(("Z", "z")) else ts)
    except ValueError:
        return False
    if dt.tzinfo is None:
        return False
    pid = doc.get("owner_pid", 0)
    if not (isinstance(pid, int) and not isinstance(pid, bool)) or pid < 0:
        return False
    if "strip_paths" in doc:
        strip = doc["strip_paths"]
        if not isinstance(strip, list) or not all(isinstance(s, str) for s in strip):
            return False
    return True


def _agents_gc_marker_status(agents_fd):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    ro_flags = os.O_RDONLY | nofollow | getattr(os, "O_NONBLOCK", 0)
    try:
        st = os.lstat(_GC_MARKER_FILE, dir_fd=agents_fd)
    except FileNotFoundError:
        return "missing"
    except OSError:
        return "invalid"
    if stat.S_ISLNK(st.st_mode) or not stat.S_ISREG(st.st_mode) or st.st_size > _GC_MARKER_MAX_BYTES:
        return "invalid"
    try:
        fd = os.open(_GC_MARKER_FILE, ro_flags, dir_fd=agents_fd)
    except OSError:
        return "invalid"
    chunks, total = [], 0
    try:
        fst = os.fstat(fd)
        if not stat.S_ISREG(fst.st_mode) or fst.st_size > _GC_MARKER_MAX_BYTES:
            return "invalid"
        while total <= _GC_MARKER_MAX_BYTES:
            buf = os.read(fd, _GC_MARKER_MAX_BYTES + 1 - total)
            if not buf:
                break
            chunks.append(buf)
            total += len(buf)
    except OSError:
        return "invalid"
    finally:
        os.close(fd)
    if total > _GC_MARKER_MAX_BYTES:
        return "invalid"
    try:
        doc = json.loads(b"".join(chunks).decode("utf-8"))
    except (UnicodeDecodeError, ValueError):
        return "invalid"
    return "valid" if _valid_agents_gc_marker_doc(doc) else "invalid"


def _place_marker_no_clobber(agents_fd, tmp_name):
    moved = False
    try:
        try:
            os.link(tmp_name, _GC_MARKER_FILE, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
            return True
        except FileExistsError:
            return _agents_gc_marker_status(agents_fd) == "valid"
        except OSError as exc:
            if exc.errno not in (errno.EPERM, errno.EOPNOTSUPP, errno.EXDEV):
                return False
            try:
                os.lstat(_GC_MARKER_FILE, dir_fd=agents_fd)
                return _agents_gc_marker_status(agents_fd) == "valid"
            except FileNotFoundError:
                os.replace(tmp_name, _GC_MARKER_FILE, src_dir_fd=agents_fd, dst_dir_fd=agents_fd)
                moved = True
                return True
    except OSError:
        return False
    finally:
        if not moved:
            try:
                os.unlink(tmp_name, dir_fd=agents_fd)
            except OSError:
                pass


def _write_agents_gc_marker_atomic(agents_fd, payload):
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    tmp_name = f".fyr-gc.{os.getpid()}.{os.urandom(6).hex()}.tmp"
    try:
        tfd = os.open(tmp_name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | nofollow, 0o600, dir_fd=agents_fd)
    except OSError:
        return False
    wrote = False
    try:
        try:
            if hasattr(os, "fchmod"):
                os.fchmod(tfd, 0o600)
            data = payload.encode("utf-8")
            written = 0
            while written < len(data):
                n = os.write(tfd, data[written:])
                if n <= 0:
                    raise OSError("short write")
                written += n
            if hasattr(os, "fsync"):
                os.fsync(tfd)
            wrote = True
        finally:
            os.close(tfd)
        return _place_marker_no_clobber(agents_fd, tmp_name)
    except OSError:
        return False
    finally:
        if not wrote:
            try:
                os.unlink(tmp_name, dir_fd=agents_fd)
            except OSError:
                pass


def _ensure_agents_gc_marker_fd(agents_fd):
    status = _agents_gc_marker_status(agents_fd)
    if status == "valid":
        return True
    if status != "missing":
        return False
    payload = json.dumps(
        {
            "version": 1,
            "mode": "children",
            "producer": "agents",
            "created_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
            "ttl": "7d",
            "owner_pid": 0,
        },
        indent=2,
    ) + "\n"
    return _write_agents_gc_marker_atomic(agents_fd, payload)


def ensure_agents_gc_marker(root="."):
    agents_fd = _open_agents_dir_fd(root)
    if agents_fd is None:
        return False
    try:
        return _ensure_agents_gc_marker_fd(agents_fd)
    finally:
        os.close(agents_fd)


def close_fd_quiet(fd):
    if fd is not None:
        try:
            os.close(fd)
        except OSError:
            pass


def _is_safe_scratch_name(fname):
    return isinstance(fname, str) and bool(re.match(r"^[A-Za-z0-9][A-Za-z0-9._-]*\Z", fname)) and ".." not in fname


def unlink_scratch_file_fd(scratch_fd, fname, dev_ino):
    if scratch_fd is None or not _is_safe_scratch_name(fname):
        return
    try:
        st = os.lstat(fname, dir_fd=scratch_fd)
        if stat.S_ISREG(st.st_mode) and not stat.S_ISLNK(st.st_mode) and (dev_ino is None or (st.st_dev, st.st_ino) == dev_ino):
            os.unlink(fname, dir_fd=scratch_fd)
    except OSError:
        pass


def write_scratch_file_fd(prefix, ext, text, *, label="scratch file", base=None, rand_hex_fn=None, open_flags=None):
    try:
        root = os.path.realpath(os.getcwd() if base is None else base)
    except OSError as exc:
        return None, "", "", None, safe_err_reason(f"cannot resolve workspace root: {exc}")
    scratch_fd = _open_scratch_dir_fd(root, create=True)
    if scratch_fd is None:
        return None, "", "", None, "refusing symlink or invalid scratch dir: .agents/scratch"
    req_flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
    flags = req_flags if open_flags is None else (open_flags | req_flags)
    ok, created, fd, fname, path, dev_ino = False, False, None, "", "", None
    hex_fn = secrets.token_hex if rand_hex_fn is None else rand_hex_fn
    try:
        for attempt in range(3):
            fname = f"{prefix}-{os.getpid()}-{hex_fn(4)}{ext}"
            if not _is_safe_scratch_name(fname):
                return None, "", "", None, f"refusing unsafe {label} name: {safe_err_reason(fname)}"
            path = f".agents/scratch/{fname}"
            try:
                fd, created = os.open(fname, flags, 0o600, dir_fd=scratch_fd), True
                break
            except FileExistsError:
                st = os.lstat(fname, dir_fd=scratch_fd)
                if stat.S_ISLNK(st.st_mode) or not stat.S_ISREG(st.st_mode):
                    return None, "", "", None, f"refusing symlink {label}: {path}"
                if attempt == 2:
                    return None, "", "", None, f"{label} contention: {path}"
        fst = os.fstat(fd)
        if not stat.S_ISREG(fst.st_mode):
            return None, "", "", None, f"refusing non-regular {label}: {path}"
        dev_ino = (fst.st_dev, fst.st_ino)
        if hasattr(os, "fchmod"):
            os.fchmod(fd, 0o600)
        fh, fd = os.fdopen(fd, "w", encoding="utf-8"), None
        with fh:
            fh.write(text)
        ok = True
        return scratch_fd, fname, path, dev_ino, ""
    except OSError as exc:
        return None, "", "", None, safe_err_reason(f"{label} write failed: {exc}")
    finally:
        close_fd_quiet(fd)
        if not ok:
            if created:
                unlink_scratch_file_fd(scratch_fd, fname, dev_ino)
            close_fd_quiet(scratch_fd)


def write_wave_manifest_fd(phase_slug, entries, *, base=None, rand_hex_fn=None):
    if not isinstance(entries, list) or not entries:
        return None, "", "", None, "wave manifest requires at least one entry"
    slug = safe_slug(phase_slug, "wave")[:32]
    payload = json.dumps({"entries": entries}, indent=2) + "\n"
    return write_scratch_file_fd(f"wave-manifest-{slug}", ".json", payload, label="wave manifest", base=base, rand_hex_fn=rand_hex_fn)


def unlink_wave_manifest_fd(scratch_fd, fname, dev_ino):
    if scratch_fd is not None:
        if dev_ino is not None:
            unlink_scratch_file_fd(scratch_fd, fname, dev_ino)
        close_fd_quiet(scratch_fd)
