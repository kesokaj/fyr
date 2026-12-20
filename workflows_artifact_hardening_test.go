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

art_path = os.path.join(os.path.dirname(os.path.abspath(lib_path)), "fyr_wf_artifacts.py")
with open(art_path, "r", encoding="utf-8") as fh:
    lib_src = fh.read()
lib_tree = ast.parse(lib_src, art_path)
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

func TestWorkflowNativeArtifactScrubAndAuditReadCap(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	absReview, err := filepath.Abs("workflows/review_parallel.py")
	if err != nil {
		t.Fatal(err)
	}
	absRelease, err := filepath.Abs("workflows/release_gate.py")
	if err != nil {
		t.Fatal(err)
	}
	absAudit, err := filepath.Abs("workflows/audit_parallel.py")
	if err != nil {
		t.Fatal(err)
	}
	absPhase, err := filepath.Abs("workflows/phase_loop.py")
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()

	const pyScrubTest = `
import ast, importlib.util, os, stat, sys
sys.dont_write_bytecode = True
lib_path, review_path, release_path, audit_path, phase_path, base = sys.argv[1:7]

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

# 1. AST: scrub_artifact_file, _scrub_existing_artifact_fd, and ensure_artifact_file avoid bare open(), banned string-path ops, and os.umask.
art_path = os.path.join(os.path.dirname(os.path.abspath(lib_path)), "fyr_wf_artifacts.py")
lib_tree = ast.parse(open(art_path, encoding="utf-8").read(), art_path)
lib_fns = {n.name: n for n in lib_tree.body if isinstance(n, ast.FunctionDef)}
banned_ops = {"os.path.islink", "os.path.isdir", "os.path.lexists", "os.umask"}
for name in ("scrub_artifact_file", "_scrub_existing_artifact_fd", "ensure_artifact_file"):
    assert name in lib_fns, f"missing {name}"
    for node in ast.walk(lib_fns[name]):
        if isinstance(node, ast.Call):
            if isinstance(node.func, ast.Name):
                assert node.func.id != "open", f"{name} must not call bare open()"
            assert _attr_chain(node.func) not in banned_ops, f"{name} used banned op {_attr_chain(node.func)}"

# 2. AST: review_parallel.py, release_gate.py, and phase_loop.py call _wf.scrub_artifact_file in finally blocks.
for wf_path, want_count in ((review_path, 2), (release_path, 1), (phase_path, 2)):
    src = open(wf_path, encoding="utf-8").read()
    tree = ast.parse(src, wf_path, feature_version=(3, 10)) if hasattr(ast, "parse") else ast.parse(src, wf_path)
    finally_calls = 0
    for node in ast.walk(tree):
        if isinstance(node, ast.Try) and node.finalbody:
            for sub in node.finalbody:
                for call in ast.walk(sub):
                    if isinstance(call, ast.Call) and _attr_chain(call.func) == "_wf.scrub_artifact_file":
                        finally_calls += 1
    assert finally_calls >= want_count, f"{wf_path}: expected >= {want_count} finally scrub calls, got {finally_calls}"

# 3. Functional: scrub_artifact_file redacts secrets, ignores missing dirs, skips symlinks, and truncates-and-scrubs > 8 MiB files fail-closed.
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

secret_tok = "".join(["gh", "p_", "A" * 36])
goc_tok = "".join(["GOC", "SPX-", "AbCdEfGhIjKlMnOpQrStUvWxYz12"])

ws_empty = os.path.join(base, "ws-empty")
os.makedirs(ws_empty, exist_ok=True)
_in_dir(ws_empty, lambda: wf.scrub_artifact_file(".agents/scratch/agents/reviewer-empty.md"))
assert not os.path.exists(os.path.join(ws_empty, ".agents")), "scrub_artifact_file must not create missing .agents dir"

ws = os.path.join(base, "ws-scrub")
adir = os.path.join(ws, ".agents", "scratch", "agents")
os.makedirs(adir, exist_ok=True)
art = os.path.join(adir, "reviewer-native.md")
with open(art, "w", encoding="utf-8") as fh:
    fh.write(f"finding token={secret_tok} client={goc_tok}\n")
_in_dir(ws, lambda: wf.scrub_artifact_file(".agents/scratch/agents/reviewer-native.md"))
body = open(art, encoding="utf-8").read()
assert secret_tok not in body and goc_tok not in body and "[REDACTED]" in body, f"not scrubbed: {body!r}"
assert stat.S_IMODE(os.stat(art).st_mode) == 0o600
assert [f for f in os.listdir(adir) if f.endswith(".tmp")] == []

# Symlink target untouched.
victim = os.path.join(base, "victim.md")
with open(victim, "w", encoding="utf-8") as fh:
    fh.write(f"keep {secret_tok}\n")
os.symlink(victim, os.path.join(adir, "reviewer-link.md"))
_in_dir(ws, lambda: wf.scrub_artifact_file(".agents/scratch/agents/reviewer-link.md"))
assert secret_tok in open(victim, encoding="utf-8").read(), "symlink victim was modified"

# Oversized (> _MAX_ARTIFACT_SCRUB_BYTES) file must NOT silently skip scrubbing: truncate-and-scrub fail-closed.
assert wf._mod_artifacts._MAX_ARTIFACT_SCRUB_BYTES == 8 * 1024 * 1024
orig_cap = wf._mod_artifacts._MAX_ARTIFACT_SCRUB_BYTES
wf._mod_artifacts._MAX_ARTIFACT_SCRUB_BYTES = 4096
try:
    big_art = os.path.join(adir, "reviewer-big.md")
    tail_tok = "".join(["gh", "p_", "Z" * 36])
    tok_lbl = "to" + "ken="
    with open(big_art, "wb") as fh:
        fh.write(("prefix " + tok_lbl + secret_tok + "\n").encode("utf-8"))
        fh.write(b"x" * 5000)
        fh.write(("\ntail " + tok_lbl + tail_tok + "\n").encode("utf-8"))
    _in_dir(ws, lambda: wf.scrub_artifact_file(".agents/scratch/agents/reviewer-big.md"))
    big_st = os.stat(big_art)
    assert big_st.st_size <= 4096, f"oversized artifact not capped: {big_st.st_size}"
    assert stat.S_IMODE(big_st.st_mode) == 0o600
    big_body = open(big_art, encoding="utf-8").read()
    assert secret_tok not in big_body, "oversized artifact leaked prefix secret"
    assert tail_tok not in big_body, "oversized artifact leaked tail secret"
    assert "[REDACTED]" in big_body and "[TRUNCATED:" in big_body, f"oversized artifact missing redaction/truncation markers: {big_body[:120]!r} ... {big_body[-160:]!r}"
    # Second scrub is idempotent (size <= cap so no duplicate banner).
    _in_dir(ws, lambda: wf.scrub_artifact_file(".agents/scratch/agents/reviewer-big.md"))
    assert open(big_art, encoding="utf-8").read() == big_body, "second scrub of truncated artifact was not idempotent"
    # ensure_artifact_file on a pre-existing > cap artifact also truncates and scrubs fail-closed.
    big_pre = os.path.join(adir, "reviewer-big-pre.md")
    with open(big_pre, "wb") as fh:
        fh.write(("pre " + tok_lbl + secret_tok + "\n").encode("utf-8"))
        fh.write(b"y" * 5000)
    _in_dir(ws, lambda: wf.ensure_artifact_file(".agents/scratch/agents/reviewer-big-pre.md", "fallback\n"))
    pre_body = open(big_pre, encoding="utf-8").read()
    assert secret_tok not in pre_body and "[REDACTED]" in pre_body and "[TRUNCATED:" in pre_body
    assert os.stat(big_pre).st_size <= 4096
    # Quoted secret straddling the truncation boundary (cap) must be redacted BEFORE slicing, never leaked as a partial prefix.
    straddle = os.path.join(adir, "reviewer-straddle.md")
    banner_len = len(wf._mod_artifacts._TRUNCATED_SCRUB_BANNER.encode("utf-8"))
    cap = 4096 - banner_len
    key_lbl = "api" + "_key="
    straddle_val = "SuperSecretBoundaryValue9876543210"
    pad_len = cap - len(key_lbl) - 12
    with open(straddle, "wb") as fh:
        fh.write(b"a" * (pad_len - 1) + b" ")
        fh.write((key_lbl + '"' + straddle_val + '"\n').encode("utf-8"))
        fh.write(b"z" * 1000)
    _in_dir(ws, lambda: wf.scrub_artifact_file(".agents/scratch/agents/reviewer-straddle.md"))
    straddle_body = open(straddle, encoding="utf-8").read()
    assert "SuperSecret" not in straddle_body and straddle_val not in straddle_body, f"boundary-straddling secret leaked: {straddle_body[-180:]!r}"
    assert "[TRUNCATED:" in straddle_body and os.stat(straddle).st_size <= 4096
    assert [f for f in os.listdir(adir) if f.endswith(".tmp")] == []
finally:
    wf._mod_artifacts._MAX_ARTIFACT_SCRUB_BYTES = orig_cap

# 4. audit_parallel.py: dead fallback tables removed, delegates to _wf, _read_regular_text caps at 8 MiB.
audit_src = open(audit_path, encoding="utf-8").read()
audit_tree = ast.parse(audit_src, audit_path)
top_names = set()
for node in audit_tree.body:
    if isinstance(node, ast.FunctionDef):
        top_names.add(node.name)
    elif isinstance(node, ast.Assign):
        for tgt in node.targets:
            if isinstance(tgt, ast.Name):
                top_names.add(tgt.id)
for dead in ("_FENCE", "_PEM_OPEN_RE", "_PEM_CLOSE_RE", "_ASSIGN_KEY", "_SENSITIVE_KEY_RE", "_REDACT_PATTERNS", "_redact_key_blocks"):
    assert dead not in top_names, f"dead fallback symbol {dead} still in audit_parallel.py"

keep_fns = {"_fence_data", "_redact_text", "_redact_value", "_read_regular_text"}
keep_vars = {"_MAX_ARTIFACT_READ_BYTES"}
extract_body = []
for node in audit_tree.body:
    if isinstance(node, (ast.Import, ast.ImportFrom)):
        extract_body.append(node)
    elif isinstance(node, ast.FunctionDef) and node.name in keep_fns:
        extract_body.append(node)
    elif isinstance(node, ast.Assign) and any(isinstance(t, ast.Name) and t.id in keep_vars for t in node.targets):
        extract_body.append(node)
ns = {"_wf": wf}
exec(compile(ast.Module(body=extract_body, type_ignores=[]), audit_path, "exec"), ns)

redacted = ns["_redact_text"](f"secret={goc_tok}")
assert goc_tok not in redacted and "[REDACTED]" in redacted, f"audit _redact_text missed GOCSPX: {redacted!r}"
fenced = ns["_fence_data"]("lbl", "payload")
assert "BEGIN UNTRUSTED DATA (lbl)" in fenced and "payload" in fenced

small_f = os.path.join(base, "small.md")
with open(small_f, "w", encoding="utf-8") as fh:
    fh.write("hello\n")
txt, dev_ino = ns["_read_regular_text"](small_f)
assert txt == "hello\n" and dev_ino is not None

big_f = os.path.join(base, "big.md")
with open(big_f, "wb") as fh:
    fh.truncate(8 * 1024 * 1024 + 1)
txt_big, dev_big = ns["_read_regular_text"](big_f)
assert txt_big is None and dev_big is None, f"expected (None, None) for >8 MiB file, got ({type(txt_big)}, {dev_big})"
`
	if out, err := exec.Command("python3", "-B", "-c", pyScrubTest, absLib, absReview, absRelease, absAudit, absPhase, base).CombinedOutput(); err != nil {
		t.Fatalf("TestWorkflowNativeArtifactScrubAndAuditReadCap failed: %v\n%s", err, out)
	}
}
