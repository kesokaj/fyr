"""Strict HOME expansion, binary isolation, and headless environment helpers for fyr workflows."""

import os
import shutil
import sys

sys.dont_write_bytecode = True

_has_control_chars = lambda s: any(ord(ch) < 32 or ord(ch) == 127 for ch in s)


def _bind_deps(redact_mod):
    global _has_control_chars
    _has_control_chars = redact_mod._has_control_chars


def _env_home(env=None):
    src = os.environ if env is None else env
    raw = src.get("HOME")
    if not isinstance(raw, str) or _has_control_chars(raw):
        return ""
    home = raw.strip()
    return os.path.abspath(home) if home and not home.startswith("-") and os.path.isabs(home) else ""


def expand_home_path(raw, env=None):
    """Expand only '~' or '~/...' via validated $HOME; reject '~otheruser' and invalid/unset $HOME."""
    if not isinstance(raw, str) or _has_control_chars(raw):
        return None
    s = raw.strip()
    if not s:
        return None
    if not s.startswith("~"):
        return s
    if s != "~" and not s.startswith(("~/", "~" + os.sep)):
        return None
    home = _env_home(env)
    if not home:
        return None
    rest = s[2:].lstrip("/" + os.sep) if len(s) > 1 else ""
    return os.path.join(home, rest) if rest else home


def _normalize_bin_roots(raw_root):
    if raw_root is None:
        return []
    if isinstance(raw_root, (list, tuple, set)):
        return list(raw_root)
    return [raw_root]


def _excluded_bin_bases(roots, env=None):
    """Return workspace roots and enclosing git-repo bases excluded from binary lookup.

    Raises ValueError if any non-empty root is non-string, contains control
    characters, or fails strict expand_home_path so untrusted-repo binary
    isolation always fails closed instead of silently skipping tainted roots.

    Note: if $HOME/.git exists (a dotfiles repository in $HOME), walking upward
    from any workspace under $HOME adds $HOME to excluded git-repo bases and
    intentionally excludes binaries under $HOME (such as ~/.local/bin/{fyr,agy})
    for untrusted-repo binary isolation.
    """
    bases = set()
    for r in roots:
        if r is None:
            continue
        if not isinstance(r, str) or _has_control_chars(r):
            raise ValueError("invalid root for binary isolation")
        if not r.strip():
            continue
        exp = expand_home_path(r, env=env)
        if not exp:
            raise ValueError("invalid root for binary isolation")
        for start in (os.path.abspath(exp), os.path.realpath(exp)):
            bases.add(start)
            cur = start
            while True:
                if os.path.lexists(os.path.join(cur, ".git")):
                    bases.add(cur)
                    bases.add(os.path.realpath(cur))
                parent = os.path.dirname(cur)
                if parent == cur:
                    break
                cur = parent
    return bases


def _find_excluded_base(path, bases, check_contains=False):
    if not path:
        return ""
    ordered = sorted(bases, key=len, reverse=True)
    for cand in (os.path.abspath(path), os.path.realpath(path)):
        for base in ordered:
            try:
                cp = os.path.commonpath([cand, base])
                if cp == base or (check_contains and cp == cand):
                    return base
            except ValueError:
                continue
    return ""


def _format_excluded_bin_reason(name, cand, base):
    has_git = os.path.lexists(os.path.join(base, ".git")) or os.path.lexists(os.path.join(os.path.realpath(base), ".git"))
    home_abs = _env_home(os.environ)
    home_real = os.path.realpath(home_abs) if home_abs else ""
    if has_git and home_real and os.path.realpath(base) == home_real:
        return f"{name} binary excluded by git-repo isolation ($HOME/.git encloses {cand})"
    if has_git:
        return f"{name} binary excluded by git-repo isolation (enclosing git repo {base})"
    return f"{name} binary excluded by workspace/git-repo isolation ({base})"


def resolve_bin_with_reason(name, root=None):
    """Resolve an executable on PATH or ~/.local/bin, returning (path, reason)."""
    if not isinstance(name, str) or not name or _has_control_chars(name) or os.sep in name or "/" in name:
        return None, f"invalid binary name {name!r}"
    roots = _normalize_bin_roots(root)
    try:
        roots.append(os.getcwd())
    except OSError:
        pass
    try:
        bases = _excluded_bin_bases(roots)
    except ValueError:
        return None, "invalid root for binary isolation"
    found = shutil.which(name)
    if found:
        if not os.path.isabs(found):
            return None, f"{name} binary excluded (non-absolute PATH entry: {found})"
        base = _find_excluded_base(found, bases)
        return (None, _format_excluded_bin_reason(name, found, base)) if base else (found, "")
    home_abs = _env_home(os.environ)
    if home_abs:
        cand = os.path.join(home_abs, ".local", "bin", name)
        if os.path.isfile(cand) and os.access(cand, os.X_OK):
            base = _find_excluded_base(cand, bases)
            return (None, _format_excluded_bin_reason(name, cand, base)) if base else (cand, "")
    return None, f"{name} binary not found on PATH"


def resolve_bin(name, root=None):
    """Resolve an executable on PATH or ~/.local/bin, excluding repo/workspace trees."""
    path, _ = resolve_bin_with_reason(name, root=root)
    return path


def _is_clean_dir_under(cand, anchor):
    if not cand or not os.path.isabs(cand) or _has_control_chars(cand):
        return False
    if os.path.islink(cand) or not os.path.isdir(cand):
        return False
    if anchor:
        if os.path.islink(anchor) or not os.path.isdir(anchor):
            return False
        cur, stop = os.path.abspath(cand), os.path.abspath(anchor)
        while True:
            if os.path.islink(cur):
                return False
            if cur == stop:
                break
            parent = os.path.dirname(cur)
            if parent == cur:
                return False
            cur = parent
        try:
            if os.path.commonpath([os.path.realpath(cand), os.path.realpath(anchor)]) != os.path.realpath(anchor):
                return False
        except ValueError:
            return False
    return True


def _candidate_tool_dirs(env):
    cands, home_abs = [], _env_home(env)
    raw_gopath = env.get("GOPATH")
    if isinstance(raw_gopath, str) and raw_gopath.strip():
        for entry in raw_gopath.split(os.pathsep):
            part = entry.strip()
            if not part or _has_control_chars(part):
                continue
            from_home = part == "~" or part.startswith(("~/", "~" + os.sep))
            if from_home:
                if not home_abs:
                    continue
                rest = part[2:].lstrip("/" + os.sep) if len(part) > 1 else ""
                part = os.path.join(home_abs, rest) if rest else home_abs
            if os.path.isabs(part):
                norm = os.path.abspath(part)
                cands.append((os.path.join(norm, "bin"), home_abs if from_home else norm))
    elif home_abs:
        cands.append((os.path.join(home_abs, "go", "bin"), home_abs))
    cands.append(("/usr/local/go/bin", ""))
    if home_abs:
        cands.append((os.path.join(home_abs, ".local", "bin"), home_abs))
    return cands


def headless_env(base_env=None, repo_root=None, isolate_git_config=True):
    src = os.environ if base_env is None else base_env
    env = {k: v for k, v in src.items() if not k.startswith("GIT_")}
    roots = _normalize_bin_roots(repo_root)
    try:
        cwd_now = os.getcwd()
        if cwd_now not in roots:
            roots.append(cwd_now)
    except OSError:
        pass
    try:
        excluded = _excluded_bin_bases(roots, env=src)
    except ValueError:
        env.pop("PATH", None)
        if isolate_git_config:
            env["GIT_CONFIG_GLOBAL"] = os.devnull
            env["GIT_CONFIG_NOSYSTEM"] = "1"
        env["GIT_TERMINAL_PROMPT"] = "0"
        env["GIT_NO_LAZY_FETCH"] = "1"
        env["PYTHONDONTWRITEBYTECODE"] = "1"
        return env
    cur_path = str(env.get("PATH") or "")
    parts, seen, seen_real = [], set(), set()
    for p in (cur_path.split(os.pathsep) if cur_path else []):
        if not p or _has_control_chars(p) or not os.path.isabs(p):
            continue
        if _find_excluded_base(p, excluded, check_contains=True):
            continue
        if p not in seen:
            parts.append(p)
            seen.add(p)
            if os.path.isdir(p):
                seen_real.add(os.path.realpath(p))
    for cand, anchor in _candidate_tool_dirs(env):
        if not _is_clean_dir_under(cand, anchor) or _find_excluded_base(cand, excluded, check_contains=True):
            continue
        cand_abs, cand_real = os.path.abspath(cand), os.path.realpath(cand)
        if cand_abs not in seen and cand_real not in seen_real:
            parts.append(cand_abs)
            seen.add(cand_abs)
            seen_real.add(cand_real)
    if parts:
        env["PATH"] = os.pathsep.join(parts)
    else:
        env.pop("PATH", None)
    if isolate_git_config:
        env["GIT_CONFIG_GLOBAL"] = os.devnull
        env["GIT_CONFIG_NOSYSTEM"] = "1"
    env["GIT_TERMINAL_PROMPT"] = "0"
    env["GIT_NO_LAZY_FETCH"] = "1"
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    return env


def normalize_fyr_home(raw):
    if raw is None:
        return "", None
    if not isinstance(raw, str) or _has_control_chars(raw):
        return None, "invalid fyr_home"
    fyr_home = raw.strip()
    if not fyr_home:
        return "", None
    if fyr_home.startswith("-"):
        return None, "invalid fyr_home"
    if fyr_home == "~" or fyr_home.startswith(("~/", "~" + os.sep)):
        raw_home = os.environ.get("HOME", "")
        if _has_control_chars(raw_home):
            return None, "invalid fyr_home"
        home_env = raw_home.strip()
        if not home_env:
            return None, "cannot expand ~ in fyr_home: HOME is unset or empty"
        if home_env.startswith("-") or not os.path.isabs(home_env):
            return None, "invalid fyr_home"
        rest = fyr_home[2:].lstrip("/" + os.sep) if len(fyr_home) > 1 else ""
        expanded = os.path.join(home_env, rest) if rest else home_env
    elif fyr_home.startswith("~"):
        return None, "invalid fyr_home"
    else:
        expanded = fyr_home
    if _has_control_chars(expanded) or expanded.startswith("-"):
        return None, "invalid fyr_home"
    return expanded, None
