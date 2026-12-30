"""Diff-weighted and security-weighted file sharding helpers for fyr release workflows."""

import os
import re
import stat
import subprocess
import sys

sys.dont_write_bytecode = True

SHARD_FILE_THRESHOLD = 20
SHARD_BYTE_THRESHOLD = 96 * 1024
MAX_RELEASE_SHARDS = 6
LARGE_TEST_FILE_LINES = 400
TEST_FILE_DIFF_FLOOR = 1024
TEST_FILE_DIFF_CAP = 24 * 1024
SECURITY_ROUTINE_TEST_CAP = 512
SECURITY_SENSITIVE_TEST_RE = re.compile(
    r"(?:redact|guard|isolate|creds|auth|secret|security|confinement|landlock|seatbelt)",
    re.IGNORECASE,
)


def _unbound_dep(name):
    def _fail(*_args, **_kwargs):
        raise RuntimeError(f"fyr_wf_shards dependency {name!r} called before _bind_deps()")
    return _fail


_has_control_chars = _unbound_dep("_has_control_chars")
resolve_bin = _unbound_dep("resolve_bin")
headless_env = _unbound_dep("headless_env")


def _bind_deps(redact_mod, env_mod):
    global _has_control_chars, resolve_bin, headless_env
    _has_control_chars = redact_mod._has_control_chars
    resolve_bin = env_mod.resolve_bin
    headless_env = env_mod.headless_env


def valid_git_ref(ref):
    if not isinstance(ref, str) or not re.match(r"^[A-Za-z0-9][A-Za-z0-9._/~^-]{0,127}\Z", ref):
        return False
    if ref.endswith(("/", ".", ".lock")) or ".." in ref or any(tok in ref for tok in ("@{", "\\", "//")):
        return False
    return not any(not seg or seg.startswith(".") or seg.endswith(".lock") for seg in ref.split("/"))


def git_safe_flags():
    return (
        "--no-optional-locks", "--no-pager",
        "-c", "core.fsmonitor=false", "-c", "diff.ignoreSubmodules=all", "-c", "status.submoduleSummary=false",
        "-c", "diff.relative=false", "-c", "log.showSignature=false", "-c", "gpg.program=", "-c", "gpg.ssh.program=",
    )


def is_safe_changed_path(path):
    return isinstance(path, str) and bool(path) and not _has_control_chars(path)


def sanitize_unsafe_path(raw_entry):
    if isinstance(raw_entry, bytes):
        try:
            text = raw_entry.decode("utf-8")
        except UnicodeDecodeError:
            return "".join(chr(b) if 0x20 <= b <= 0x7E else f"\\x{b:02x}" for b in raw_entry)
    else:
        text = str(raw_entry)
    return "".join(f"\\x{ord(ch):02x}" if (ord(ch) < 0x20 or ord(ch) == 0x7F) else ch for ch in text)


def dir_bucket(path):
    parts = [p for p in str(path or "").replace("\\", "/").split("/") if p]
    if len(parts) >= 3:
        return f"{parts[0]}/{parts[1]}"
    return parts[0] if len(parts) == 2 else "root"


def is_test_file(path):
    base = os.path.basename(str(path or "").replace("\\", "/")).lower()
    return bool(base) and (
        (base.startswith("test_") and base.endswith(".py"))
        or base.endswith(("_test.go", "_test.py", ".test.ts", ".test.tsx", ".test.js", ".test.jsx", ".spec.ts", ".spec.tsx", ".spec.js", ".spec.jsx"))
    )


def is_security_sensitive_test(path):
    return is_test_file(path) and bool(SECURITY_SENSITIVE_TEST_RE.search(str(path or "").replace("\\", "/")))


def _open_confined_rel_parent(path):
    if not isinstance(path, str) or not path or os.path.isabs(path) or any(ch in path for ch in ("\x00", "\r", "\n", "\\")):
        return None, ""
    raw_parts = path.split("/")
    parts = [p for p in raw_parts if p and p != "."]
    if ".." in raw_parts or not parts:
        return None, ""
    dflags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | getattr(os, "O_NOFOLLOW", 0)
    try:
        cur_fd = os.open(".", dflags)
    except OSError:
        return None, ""
    for seg in parts[:-1]:
        try:
            nxt_fd = os.open(seg, dflags, dir_fd=cur_fd)
        except OSError:
            os.close(cur_fd)
            return None, ""
        os.close(cur_fd)
        cur_fd = nxt_fd
    return cur_fd, parts[-1]


def safe_regular_file_stat(path):
    pfd, leaf = _open_confined_rel_parent(path)
    if pfd is None:
        return None
    try:
        st = os.lstat(leaf, dir_fd=pfd)
        return st if stat.S_ISREG(st.st_mode) and not stat.S_ISLNK(st.st_mode) else None
    except OSError:
        return None
    finally:
        os.close(pfd)


def file_lines_exceed(path, threshold):
    pfd, leaf = _open_confined_rel_parent(path)
    if pfd is None:
        return False
    fd = None
    try:
        fd = os.open(leaf, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0), dir_fd=pfd)
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            return False
        with os.fdopen(fd, "rb") as fh:
            fd = None
            return any(lines > threshold for lines, _ in enumerate(fh, 1))
    except OSError:
        return False
    finally:
        if fd is not None:
            os.close(fd)
        os.close(pfd)


def diff_byte_weights(base_ref, head_ref, paths):
    git_bin = resolve_bin("git") if (paths and valid_git_ref(base_ref) and valid_git_ref(head_ref)) else ""
    if not git_bin:
        return {}
    cmd = [
        git_bin, *git_safe_flags(), "-c", "core.quotePath=false",
        "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames",
        "--src-prefix=a/", "--dst-prefix=b/", f"{base_ref}..{head_ref}", "--",
    ]
    try:
        proc = subprocess.run(cmd, capture_output=True, timeout=20, check=False, env=headless_env())
    except (OSError, subprocess.SubprocessError):
        return {}
    if proc.returncode != 0:
        return {}
    header_map = {b"diff --git a/" + p.encode("utf-8") + b" b/" + p.encode("utf-8") + b"\n": p for p in paths}
    weights, cur = {}, None
    for line in proc.stdout.splitlines(keepends=True):
        cur = header_map.get(line) if line.startswith(b"diff --git ") else cur
        if cur is not None:
            weights[cur] = weights.get(cur, 0) + len(line)
    return weights


def file_byte_weight(path, diff_bytes=None, *, large_test_lines=LARGE_TEST_FILE_LINES, test_floor=TEST_FILE_DIFF_FLOOR, test_cap=TEST_FILE_DIFF_CAP):
    st = safe_regular_file_stat(path)
    disk_size = st.st_size if st is not None else 0
    if isinstance(diff_bytes, dict) and path in diff_bytes:
        raw = max(0, int(diff_bytes[path]))
        if is_test_file(path) and file_lines_exceed(path, int(large_test_lines)):
            return max(int(test_floor), min(raw, int(test_cap))) if raw > 0 else 0
        return raw
    return disk_size


def security_file_byte_weight(path, diff_bytes=None, *, routine_test_cap=SECURITY_ROUTINE_TEST_CAP):
    st = safe_regular_file_stat(path)
    disk_size = st.st_size if st is not None else 0
    raw = max(0, int(diff_bytes[path])) if (isinstance(diff_bytes, dict) and path in diff_bytes) else disk_size
    if is_test_file(path) and not is_security_sensitive_test(path):
        return min(raw, int(routine_test_cap)) if raw > 0 else 0
    return raw


def _split_bucket_chunks(bucket, bfiles, weights, counts, lim, blim):
    chunks, cur_files, cur_bytes, cur_count = [], [], 0, 0
    for path in bfiles:
        sz, cnt = weights[path], counts[path]
        if sz > blim:
            if cur_files:
                chunks.append((bucket, cur_files, cur_bytes, cur_count))
                cur_files, cur_bytes, cur_count = [], 0, 0
            chunks.append((bucket, [path], sz, cnt))
            continue
        if cur_files and (cur_count + cnt > lim or cur_bytes + sz > blim):
            chunks.append((bucket, cur_files, cur_bytes, cur_count))
            cur_files, cur_bytes, cur_count = [], 0, 0
        cur_files.append(path)
        cur_bytes += sz
        cur_count += cnt
    if cur_files:
        chunks.append((bucket, cur_files, cur_bytes, cur_count))
    return chunks


def _merge_excess_bins(bins, max_shards):
    while max_shards >= 1 and len(bins) > max_shards:
        best_pair = None
        for i in range(len(bins)):
            for j in range(i + 1, len(bins)):
                key = (bins[i]["bytes"] + bins[j]["bytes"], bins[i]["count"] + bins[j]["count"], len(bins[i]["files"]) + len(bins[j]["files"]), i, j)
                if best_pair is None or key < best_pair[0]:
                    best_pair = (key, i, j)
        _, i, j = best_pair
        dst, src = bins[i], bins.pop(j)
        dst["labels"].extend(lbl for lbl in src["labels"] if lbl not in dst["labels"])
        dst["files"].extend(src["files"])
        dst["bytes"] += src["bytes"]
        dst["count"] += src["count"]
        dst["solo"] = dst["solo"] or src["solo"]


def _pack_chunks_balanced(chunks, lim, blim, max_shards):
    indexed = sorted(enumerate(chunks), key=lambda item: (-item[1][2], -item[1][3], -len(item[1][1]), item[0]))
    bins = []
    for _, (bucket, cfiles, cbytes, ccount) in indexed:
        if cbytes > blim:
            bins.append({"labels": [bucket], "files": list(cfiles), "bytes": cbytes, "count": ccount, "solo": True})
            continue
        chosen = next((b for b in bins if not b["solo"] and bucket in b["labels"] and b["count"] + ccount <= lim and b["bytes"] + cbytes <= blim), None)
        if chosen is None:
            chosen = next((b for b in bins if not b["solo"] and b["count"] + ccount <= lim and b["bytes"] + cbytes <= blim), None)
        if chosen is None:
            bins.append({"labels": [bucket], "files": list(cfiles), "bytes": cbytes, "count": ccount, "solo": False})
        else:
            if bucket not in chosen["labels"]:
                chosen["labels"].append(bucket)
            chosen["files"].extend(cfiles)
            chosen["bytes"] += cbytes
            chosen["count"] += ccount
    _merge_excess_bins(bins, max_shards)
    for b in bins:
        b["files"].sort()
        b["labels"].sort()
    bins.sort(key=lambda b: b["files"][0])
    return [(b["labels"], b["files"]) for b in bins]


def _build_weighted_shards(files, weights_fn, counts_fn, lim, blim, mshards):
    unsafe = [sanitize_unsafe_path(f) for f in (files or []) if not is_safe_changed_path(f)]
    if unsafe:
        raise ValueError(f"unsafe changed path(s) cannot be sharded: {', '.join(unsafe[:5])}")
    ordered = sorted(set(files or []))
    if lim < 1 or blim < 1 or not ordered:
        return []
    weights = {p: weights_fn(p) for p in ordered}
    counts = {p: counts_fn(p) for p in ordered}
    if sum(counts.values()) <= lim and sum(weights.values()) <= blim:
        return []
    buckets = {}
    for path in ordered:
        buckets.setdefault(dir_bucket(path), []).append(path)
    chunks = []
    for bucket in sorted(buckets):
        chunks.extend(_split_bucket_chunks(bucket, buckets[bucket], weights, counts, lim, blim))
    packed = _pack_chunks_balanced(chunks, lim, blim, mshards)
    total = len(packed)
    return [
        {"index": idx, "total": total, "label": ", ".join(labels) if len(labels) <= 3 else f"{labels[0]}, {labels[1]} +{len(labels) - 2}", "files": sfiles}
        for idx, (labels, sfiles) in enumerate(packed, 1)
    ]


def build_file_shards(files, limit=None, byte_limit=None, diff_bytes=None, max_shards=None, *, large_test_lines=LARGE_TEST_FILE_LINES, test_floor=TEST_FILE_DIFF_FLOOR, test_cap=TEST_FILE_DIFF_CAP):
    return _build_weighted_shards(
        files,
        lambda p: file_byte_weight(p, diff_bytes=diff_bytes, large_test_lines=large_test_lines, test_floor=test_floor, test_cap=test_cap),
        lambda _p: 1,
        SHARD_FILE_THRESHOLD if limit is None else int(limit),
        SHARD_BYTE_THRESHOLD if byte_limit is None else int(byte_limit),
        MAX_RELEASE_SHARDS if max_shards is None else int(max_shards),
    )


def build_security_shards(files, limit=None, byte_limit=None, diff_bytes=None, max_shards=None, *, routine_test_cap=SECURITY_ROUTINE_TEST_CAP):
    return _build_weighted_shards(
        files,
        lambda p: security_file_byte_weight(p, diff_bytes=diff_bytes, routine_test_cap=routine_test_cap),
        lambda p: 0 if (is_test_file(p) and not is_security_sensitive_test(p)) else 1,
        SHARD_FILE_THRESHOLD if limit is None else int(limit),
        SHARD_BYTE_THRESHOLD if byte_limit is None else int(byte_limit),
        MAX_RELEASE_SHARDS if max_shards is None else int(max_shards),
    )
