package fyr

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorkflowArtifactDirFDAndTierAliasParity(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	const pyHardeningTest = `
import ast, errno, importlib.util, json, os, stat, sys
sys.dont_write_bytecode = True
lib_path, base = sys.argv[1:3]

with open(lib_path, "r", encoding="utf-8") as fh:
    lib_src = fh.read()
lib_tree = ast.parse(lib_src, lib_path)
fns = {n.name: n for n in lib_tree.body if isinstance(n, ast.FunctionDef)}

# 1. AST checks: pinned dir_fd/src_dir_fd/dst_dir_fd, zero bare open(), zero string-path dir lookups.
required_fns = (
    "ensure_artifact_file",
    "_write_temp_artifact",
    "_place_artifact_atomic",
    "_ensure_agents_gc_marker_fd",
    "ensure_agents_gc_marker",
)
for name in required_fns:
    assert name in fns, f"missing function {name}"
    for node in ast.walk(fns[name]):
        if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id == "open":
            raise AssertionError(f"{name} must not call bare open()")

def _attr_chain(expr):
    parts = []
    cur = expr
    while isinstance(cur, ast.Attribute):
        parts.append(cur.attr)
        cur = cur.value
    if isinstance(cur, ast.Name):
        parts.append(cur.id)
        return ".".join(reversed(parts))
    return ""

single_dir_fd_ops = {"os.open", "os.lstat", "os.unlink", "os.mkdir"}
dual_dir_fd_ops = {"os.link", "os.replace"}
banned_path_ops = {"os.path.islink", "os.path.isdir", "os.path.lexists"}

for name in ("ensure_artifact_file", "_write_temp_artifact", "_place_artifact_atomic"):
    fn = fns[name]
    seen_dir_fd = False
    seen_src_dst = False
    called_names = set()
    for node in ast.walk(fn):
        if not isinstance(node, ast.Call):
            continue
        if isinstance(node.func, ast.Name):
            called_names.add(node.func.id)
        chain = _attr_chain(node.func)
        kw_names = {kw.arg for kw in node.keywords if kw.arg}
        assert chain not in banned_path_ops, f"{name} must not use string-path check {chain}"
        if chain in single_dir_fd_ops:
            assert "dir_fd" in kw_names, f"{name} call to {chain} missing dir_fd="
            seen_dir_fd = True
        if chain in dual_dir_fd_ops:
            assert {"src_dir_fd", "dst_dir_fd"}.issubset(kw_names), (
                f"{name} call to {chain} missing src_dir_fd=/dst_dir_fd="
            )
            seen_src_dst = True
    assert seen_dir_fd, f"{name} must perform dir_fd-pinned os.* operations"
    if name == "_place_artifact_atomic":
        assert seen_src_dst, "_place_artifact_atomic must use src_dir_fd/dst_dir_fd on link/replace"
    if name == "ensure_artifact_file":
        assert "_open_agents_dir_fd" in called_names, "ensure_artifact_file must call _open_agents_dir_fd"
        assert "_ensure_agents_gc_marker_fd" in called_names, "ensure_artifact_file must call _ensure_agents_gc_marker_fd"
        assert "ensure_agents_gc_marker" not in called_names, "ensure_artifact_file must not reopen path via ensure_agents_gc_marker"

spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

def _in_dir(path, fn):
    orig = os.getcwd()
    try:
        os.chdir(path)
        return fn()
    finally:
        os.chdir(orig)

def _no_tmp(agents_dir):
    tmps = [f for f in os.listdir(agents_dir) if f.endswith(".tmp")]
    assert not tmps, f"leftover .tmp files in {agents_dir}: {tmps}"

# 2. Functional: initial creation writes 0600 artifact + 0600 .fyr-gc.json with single agents_fd and zero .tmp/FD leaks.
ws_init = os.path.join(base, "ws-init")
os.makedirs(ws_init, exist_ok=True)
real_open_agents = wf._open_agents_dir_fd
real_close = os.close
opened_fds, closed_fds = [], []
def _track_open_agents(root):
    fd = real_open_agents(root)
    if fd is not None:
        opened_fds.append(fd)
    return fd
def _track_close(fd):
    if fd in opened_fds:
        closed_fds.append(fd)
    return real_close(fd)
wf._open_agents_dir_fd = _track_open_agents
os.close = _track_close
try:
    _in_dir(ws_init, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-init.md", "initial body\n"))
finally:
    wf._open_agents_dir_fd = real_open_agents
    os.close = real_close

assert len(opened_fds) == 1, f"expected 1 _open_agents_dir_fd call, got {opened_fds}"
assert closed_fds == opened_fds, f"agents_fd leak/mismatch: opened={opened_fds} closed={closed_fds}"
agents_init = os.path.join(ws_init, ".agents", "scratch", "agents")
art_init = os.path.join(agents_init, "builder-init.md")
marker_init = os.path.join(agents_init, ".fyr-gc.json")
assert stat.S_IMODE(os.stat(art_init).st_mode) == 0o600
assert stat.S_IMODE(os.stat(marker_init).st_mode) == 0o600
with open(art_init, "r", encoding="utf-8") as fh:
    assert fh.read() == "initial body\n"
with open(marker_init, "r", encoding="utf-8") as fh:
    doc = json.load(fh)
assert doc["version"] == 1 and doc["mode"] == "children" and doc["producer"] == "agents"
_no_tmp(agents_init)

# 3. Functional: preserves non-empty existing artifact, replaces 0-byte existing regular artifact, zero .tmp leftovers.
_in_dir(ws_init, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-init.md", "OVERWRITE\n"))
with open(art_init, "r", encoding="utf-8") as fh:
    assert fh.read() == "initial body\n", "clobbered non-empty existing artifact"
_no_tmp(agents_init)

art_empty = os.path.join(agents_init, "builder-empty.md")
with open(art_empty, "w", encoding="utf-8") as fh:
    pass
_in_dir(ws_init, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-empty.md", "filled\n"))
with open(art_empty, "r", encoding="utf-8") as fh:
    assert fh.read() == "filled\n"
assert stat.S_IMODE(os.stat(art_empty).st_mode) == 0o600
_no_tmp(agents_init)

# 4. Functional: closes agents_fd cleanly when an internal write error occurs.
ws_err = os.path.join(base, "ws-err")
os.makedirs(ws_err, exist_ok=True)
err_opened, err_closed = [], []
real_write_tmp = wf._write_temp_artifact
def _track_open_err(root):
    fd = real_open_agents(root)
    if fd is not None:
        err_opened.append(fd)
    return fd
def _track_close_err(fd):
    if fd in err_opened:
        err_closed.append(fd)
    return real_close(fd)
wf._open_agents_dir_fd = _track_open_err
os.close = _track_close_err
wf._write_temp_artifact = lambda *a, **kw: (_ for _ in ()).throw(OSError("boom"))
try:
    _in_dir(ws_err, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-err.md", "body\n"))
finally:
    wf._open_agents_dir_fd = real_open_agents
    os.close = real_close
    wf._write_temp_artifact = real_write_tmp
assert len(err_opened) == 1 and err_closed == err_opened, f"error-path fd leak: {err_opened} vs {err_closed}"

# 5. Functional: refuses symlinked .agents, scratch, agents, and target without modifying outside victims.
for kind in ("agents_root", "scratch", "agents_dir", "target"):
    ws = os.path.join(base, f"ws-sym-{kind}")
    victim_dir = os.path.join(base, f"victim-dir-{kind}")
    victim_file = os.path.join(base, f"victim-file-{kind}.md")
    os.makedirs(ws, exist_ok=True)
    os.makedirs(victim_dir, exist_ok=True)
    with open(victim_file, "w", encoding="utf-8") as fh:
        fh.write("SAFE_VICTIM\n")
    if kind == "agents_root":
        os.symlink(victim_dir, os.path.join(ws, ".agents"))
    elif kind == "scratch":
        os.makedirs(os.path.join(ws, ".agents"), exist_ok=True)
        os.symlink(victim_dir, os.path.join(ws, ".agents", "scratch"))
    elif kind == "agents_dir":
        os.makedirs(os.path.join(ws, ".agents", "scratch"), exist_ok=True)
        os.symlink(victim_dir, os.path.join(ws, ".agents", "scratch", "agents"))
    else:
        adir = os.path.join(ws, ".agents", "scratch", "agents")
        os.makedirs(adir, exist_ok=True)
        os.symlink(victim_file, os.path.join(adir, "builder-sym.md"))
    _in_dir(ws, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-sym.md", "ATTACK\n"))
    assert os.listdir(victim_dir) == [], f"{kind}: wrote inside outside victim dir"
    with open(victim_file, "r", encoding="utf-8") as fh:
        assert fh.read() == "SAFE_VICTIM\n", f"{kind}: modified outside victim file"
    if kind == "target":
        _no_tmp(os.path.join(ws, ".agents", "scratch", "agents"))

# 6. Functional: EPERM fallback on os.link uses dir_fd os.replace safely and preserves non-empty/symlink targets.
ws_eperm = os.path.join(base, "ws-eperm")
os.makedirs(ws_eperm, exist_ok=True)
real_link = os.link
def _eperm_link(*a, **kw):
    raise OSError(errno.EPERM, "hardlink disallowed")
os.link = _eperm_link
try:
    _in_dir(ws_eperm, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-ep.md", "ep-body\n"))
    _in_dir(ws_eperm, lambda: wf.ensure_artifact_file(".agents/scratch/agents/builder-ep.md", "CLOBBER\n"))
    agents_ep = os.path.join(ws_eperm, ".agents", "scratch", "agents")
    ep_victim = os.path.join(base, "ep-victim.md")
    with open(ep_victim, "w", encoding="utf-8") as fh:
        fh.write("EP_VICTIM\n")
    os.symlink(ep_victim, os.path.join(agents_ep, "builder-ep-sym.md"))
    ep_fd = wf._open_agents_dir_fd(ws_eperm)
    assert ep_fd is not None
    try:
        ep_tmp = wf._write_temp_artifact(ep_fd, "builder-ep-sym.md", "ATTACK\n")
        wf._place_artifact_atomic(ep_fd, ep_tmp, "builder-ep-sym.md")
    finally:
        os.close(ep_fd)
finally:
    os.link = real_link
with open(os.path.join(agents_ep, "builder-ep.md"), "r", encoding="utf-8") as fh:
    assert fh.read() == "ep-body\n"
with open(ep_victim, "r", encoding="utf-8") as fh:
    assert fh.read() == "EP_VICTIM\n"
_no_tmp(agents_ep)

# 7. Functional: rejects unsafe relative paths and control characters.
ws_bad = os.path.join(base, "ws-bad")
os.makedirs(ws_bad, exist_ok=True)
for bad_rel in ("../escape.md", ".agents/scratch/agents/../escape.md", ".agents/scratch/agents/a\x00b.md", ".agents/scratch/agents/a\nb.md"):
    _in_dir(ws_bad, lambda r=bad_rel: wf.ensure_artifact_file(r, "bad\n"))
assert not os.path.exists(os.path.join(base, "escape.md"))
assert not os.path.exists(os.path.join(ws_bad, ".agents", "scratch", "escape.md"))

# 8. is_tier_alias parity (matches internal/models/policy_eval.go:policyNormalizeModelID).
for alias in ("models/ pro", "models/\tflash", "models/auto", "  MODELS/   Pro  ", "pro", "flash", "auto"):
    assert wf.is_tier_alias(alias) is True, f"expected is_tier_alias({alias!r}) is True"
for non_alias in ("models/ gemini-4-neon-high", "gemini-4-neon-high", "models/", "", None):
    assert wf.is_tier_alias(non_alias) is False, f"expected is_tier_alias({non_alias!r}) is False"
assert wf.valid_model_id("models/ pro") == ""
assert wf.valid_model_id("models/\tflash") == ""
`
	if out, err := exec.Command("python3", "-B", "-c", pyHardeningTest, absLib, base).CombinedOutput(); err != nil {
		t.Fatalf("TestWorkflowArtifactDirFDAndTierAliasParity failed: %v\n%s", err, out)
	}
}
