package fyr

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

type workflowAgentCall struct {
	AgentID        int            `json:"agent_id"`
	Turn           int            `json:"turn"`
	TypeName       string         `json:"type_name"`
	Role           string         `json:"role"`
	Model          string         `json:"model"`
	Workspace      string         `json:"workspace"`
	Prompt         string         `json:"prompt"`
	StandingPrompt string         `json:"standing_prompt,omitempty"`
	Schema         map[string]any `json:"schema,omitempty"`
}

type workflowRunResult struct {
	Prompts []string            `json:"prompts"`
	Calls   []workflowAgentCall `json:"calls"`
	Logs    []string            `json:"logs"`
	Output  map[string]any      `json:"output"`
}

const pyWorkflowHarness = `
import ast, asyncio, contextlib, io, json, os, sys

sys.dont_write_bytecode = True
script_path, args_json = sys.argv[1], sys.argv[2]
script_dir = os.path.dirname(os.path.abspath(script_path))
if not sys.path or sys.path[0] != script_dir:
    sys.path.insert(0, script_dir)
args = json.loads(args_json)
mocks = json.loads(os.environ.get("FYR_WORKFLOW_MOCKS", "{}") or "{}")
prompts = []
calls = []
logs = []
next_aid = [0]

def phase(_name): pass
def log(msg): logs.append(str(msg))

def _lookup_mock(type_name, role, turn):
    slice_id = ""
    if ":" in role:
        slice_id = role.split(":", 1)[1].strip().split(" ", 1)[0]
    for key in (
        f"{type_name}:{slice_id}:r{turn}" if slice_id else "",
        f"{type_name}:{slice_id}" if slice_id else "",
        f"{type_name}:r{turn}",
        type_name,
    ):
        if key and key in mocks:
            val = mocks[key]
            if isinstance(val, list):
                return val[min(turn - 1, len(val) - 1)] if val else {}
            return val
    return None

class _AgentHandle:
    def __init__(self, aid, prompt, schema, role, type_name, workspace, model):
        self.aid, self.prompt, self.schema = aid, prompt or "", schema
        self.role, self.type_name = role or "", type_name or "self"
        self.workspace, self.model = workspace or "inherit", model or ""
        self.turns, self._oneshot = 0, None

    async def _run(self, turn_prompt, schema=None):
        self.turns += 1
        p = turn_prompt if turn_prompt is not None else self.prompt
        prompts.append(p)
        calls.append({
            "agent_id": self.aid,
            "turn": self.turns,
            "type_name": self.type_name,
            "role": self.role,
            "model": self.model,
            "workspace": self.workspace,
            "prompt": p,
            "standing_prompt": self.prompt,
            "schema": schema if schema is not None else self.schema,
        })
        slice_id = self.role.split(":", 1)[1].strip().split(" ", 1)[0] if ":" in self.role else "s1"
        res = {
            "stage": self.type_name,
            "lens": "code-docs",
            "agent": self.type_name,
            "role": self.type_name,
            "slice_id": slice_id,
            "status": "DONE" if self.type_name == "builder" else "COMPLETE",
            "verdict": "CLEAR" if self.type_name == "security" else "APPROVE",
            "blocking": False,
            "high_findings": 0,
            "branch": "",
            "commit": "abc1234",
            "files_changed": [],
            "verify_ok": True,
            "tool_calls": 12,
            "artifact_path": ".agents/scratch/agents/mock.md",
            "not_examined": "none",
            "summary": "ok",
        }
        ov = _lookup_mock(self.type_name, self.role, self.turns)
        if isinstance(ov, dict):
            if "__raise__" in ov:
                raise RuntimeError(str(ov["__raise__"]))
            if "__raw__" in ov:
                return ov["__raw__"]
            for k, v in ov.items():
                if v is None:
                    res.pop(k, None)
                else:
                    res[k] = v
        return res

    def __call__(self, turn_prompt, schema=None):
        return self._run(turn_prompt, schema or self.schema)

    def __await__(self):
        if self._oneshot is None:
            self._oneshot = self._run(self.prompt, self.schema)
        return self._oneshot.__await__()

def agent(prompt=None, schema=None, role="", type_name="self", workspace="inherit", model=""):
    next_aid[0] += 1
    return _AgentHandle(next_aid[0], prompt, schema, role, type_name, workspace, model)

async def parallel(items, fn):
    return [await fn(item) for item in items]

with open(script_path, "r", encoding="utf-8") as f:
    src = f.read()

ns = {
    "__name__": "__main__",
    "args": args,
    "phase": phase,
    "log": log,
    "agent": agent,
    "parallel": parallel,
}
conv_id = os.environ.get("FYR_TEST_CONVERSATION_ID", "")
if conv_id:
    ns["CONVERSATION_ID"] = conv_id
flags = ast.PyCF_ALLOW_TOP_LEVEL_AWAIT
code = compile(src, script_path, "exec", flags=flags)
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    ret = eval(code, ns)
    if asyncio.iscoroutine(ret):
        asyncio.run(ret)

print(json.dumps({"prompts": prompts, "calls": calls, "logs": logs, "output": json.loads(buf.getvalue())}))
`

type workflowExecOpts struct {
	mocks          map[string]map[string]any
	rawMocks       map[string]any
	workDir        string
	pathPrefix     string
	homeDir        string
	conversationID string
	extraEnv       map[string]string
}

func runWorkflowScript(t *testing.T, script string, args map[string]any) workflowRunResult {
	return runWorkflowScriptWithOpts(t, script, args, workflowExecOpts{})
}

func runWorkflowScriptWithMocks(t *testing.T, script string, args map[string]any, mocks map[string]map[string]any) workflowRunResult {
	return runWorkflowScriptWithOpts(t, script, args, workflowExecOpts{mocks: mocks})
}

func overrideEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, drop := overrides[k]; drop {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func runWorkflowScriptWithOpts(t *testing.T, script string, args map[string]any, opts workflowExecOpts) workflowRunResult {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	absScript, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-B", "-c", pyWorkflowHarness, absScript, string(rawArgs))
	if opts.workDir != "" {
		cmd.Dir = opts.workDir
	}
	ov := map[string]string{
		"FYR_WORKFLOW_MOCKS":       "",
		"FYR_TEST_CONVERSATION_ID": opts.conversationID,
		"FYR_EVAL_MODEL":           "",
	}
	if opts.rawMocks != nil {
		rawMocks, err := json.Marshal(opts.rawMocks)
		if err != nil {
			t.Fatal(err)
		}
		ov["FYR_WORKFLOW_MOCKS"] = string(rawMocks)
	} else if opts.mocks != nil {
		rawMocks, err := json.Marshal(opts.mocks)
		if err != nil {
			t.Fatal(err)
		}
		ov["FYR_WORKFLOW_MOCKS"] = string(rawMocks)
	}
	if opts.pathPrefix != "" {
		ov["PATH"] = opts.pathPrefix + string(os.PathListSeparator) + os.Getenv("PATH")
	}
	if opts.homeDir != "" {
		ov["HOME"] = opts.homeDir
	}
	for k, v := range opts.extraEnv {
		ov[k] = v
	}
	cmd.Env = overrideEnv(os.Environ(), ov)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", script, err, out)
	}
	var res workflowRunResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output for %s: %v\n%s", script, err, out)
	}
	return res
}

func runWorkflowScriptExpectError(t *testing.T, script string, args map[string]any) string {
	t.Helper()
	return runWorkflowScriptExpectErrorInDir(t, script, args, "")
}

func runWorkflowScriptExpectErrorInDir(t *testing.T, script string, args map[string]any, workDir string) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	absScript, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-B", "-c", pyWorkflowHarness, absScript, string(rawArgs))
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = overrideEnv(os.Environ(), map[string]string{"FYR_WORKFLOW_MOCKS": "", "FYR_TEST_CONVERSATION_ID": "", "GIT_DIR": "", "GIT_WORK_TREE": ""})
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("%s unexpectedly succeeded:\n%s", script, out)
	}
	return string(out)
}

func writeFakeBin(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func assertSafeArtifactPrompt(t *testing.T, prompt string) {
	t.Helper()
	const marker = "at `.agents/scratch/agents/"
	idx := strings.Index(prompt, marker)
	if idx < 0 {
		t.Fatalf("prompt missing artifact marker %q:\n%s", marker, prompt)
	}
	rest := prompt[idx+len(marker):]
	end := strings.IndexAny(rest, "` \n")
	if end < 0 {
		end = len(rest)
	}
	rel := rest[:end]
	if strings.Contains(rel, "/") || strings.Contains(rel, "..") || !strings.HasSuffix(rel, ".md") {
		t.Fatalf("unsafe artifact filename %q in prompt", ".agents/scratch/agents/"+rel)
	}
}

func copyWorkflowLibToDir(t *testing.T, dstDir string) {
	t.Helper()
	libFiles, err := filepath.Glob(filepath.Join("workflows", "fyr_wf_*.py"))
	if err != nil {
		t.Fatal(err)
	}
	libFiles = append([]string{filepath.Join("workflows", "fyr_workflow_lib.py")}, libFiles...)
	for _, src := range libFiles {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dstDir, filepath.Base(src)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkflowScriptsSharedLibAndSyntax(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	// Verify ast.parse(..., mode='exec') succeeds on every workflows/*.py and fails on malformed syntax.
	scripts, err := filepath.Glob("workflows/*.py")
	if err != nil {
		t.Fatal(err)
	}
	if len(scripts) < 4 {
		t.Fatalf("expected >= 4 workflows/*.py including fyr_workflow_lib.py, got %v", scripts)
	}
	const pySyntaxCheck = `
import ast, sys
for p in sys.argv[1:]:
    with open(p, "r", encoding="utf-8") as fh:
        ast.parse(fh.read(), p, mode="exec")
try:
    ast.parse("def broken(:\n", "<bad>", mode="exec")
except SyntaxError:
    pass
else:
    raise AssertionError("ast.parse failed to reject malformed syntax")
`
	if out, err := exec.Command("python3", append([]string{"-B", "-c", pySyntaxCheck}, scripts...)...).CombinedOutput(); err != nil {
		t.Fatalf("ast.parse(mode='exec') check failed: %v\n%s", err, out)
	}

	// Verify release_gate.py, review_parallel.py, audit_parallel.py, and phase_loop.py delegate shared helpers to fyr_workflow_lib.
	for _, script := range []string{"workflows/release_gate.py", "workflows/review_parallel.py", "workflows/audit_parallel.py", "workflows/phase_loop.py"} {
		raw, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		if !strings.Contains(src, "fyr_workflow_lib") {
			t.Errorf("%s does not import shared module fyr_workflow_lib", script)
		}
		for _, dupDef := range []string{
			"def _resolve_cross_family_route(",
			"def _unwrap_agy_json(",
			"async def _record_orchestration_run(",
			"async def _run_headless_cross_family(",
			"def _normalize_fyr_home(",
			"def _resolve_bin(",
			"def _cli_env(",
		} {
			if strings.Contains(src, dupDef) {
				t.Errorf("%s still defines duplicated helper %q instead of using fyr_workflow_lib", script, dupDef)
			}
		}
	}

	// Verify installed ~/.gemini/config/workflows/ layout works via ScriptPath and inline execution
	// and never loads an untrusted cwd/workflows/fyr_workflow_lib.py or cwd/fyr_workflow_lib.py.
	homeDir := t.TempDir()
	instDir := filepath.Join(homeDir, ".gemini", "config", "workflows")
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyWorkflowLibToDir(t, instDir)
	for _, name := range []string{"release_gate.py", "review_parallel.py", "audit_parallel.py", "phase_loop.py"} {
		data, err := os.ReadFile(filepath.Join("workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(instDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	poisonWork := t.TempDir()
	if err := os.MkdirAll(filepath.Join(poisonWork, "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	poison := []byte("raise RuntimeError('cwd hijack loaded')\n")
	for _, p := range []string{
		filepath.Join(poisonWork, "fyr_workflow_lib.py"),
		filepath.Join(poisonWork, "workflows", "fyr_workflow_lib.py"),
	} {
		if err := os.WriteFile(p, poison, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("installed ScriptPath loads sibling lib and ignores cwd poison", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, filepath.Join(instDir, "release_gate.py"), map[string]any{
			"base_ref": "v0.1.0", "run_reviewer": true, "run_security": false, "run_verifier": false,
		}, workflowExecOpts{workDir: poisonWork, homeDir: homeDir})
		if res.Output["gate_verdict"] != "SHIP" {
			t.Fatalf("installed release_gate gate_verdict = %v, want SHIP", res.Output["gate_verdict"])
		}
		rev := runWorkflowScriptWithOpts(t, filepath.Join(instDir, "review_parallel.py"), map[string]any{
			"scope_text": "git diff HEAD", "lenses": []string{"code"},
		}, workflowExecOpts{workDir: poisonWork, homeDir: homeDir})
		if len(rev.Calls) != 1 || rev.Calls[0].TypeName != "reviewer" {
			t.Fatalf("installed review_parallel calls = %+v, want 1 reviewer call", rev.Calls)
		}
		aud := runWorkflowScriptWithOpts(t, filepath.Join(instDir, "audit_parallel.py"), map[string]any{
			"phase": "hunters",
			"lens_groups": []map[string]any{
				{"id": "g1", "agent": "reviewer", "lens_files": []string{"lenses/code.md"}, "scope_note": "core"},
			},
		}, workflowExecOpts{
			workDir: poisonWork,
			homeDir: homeDir,
			mocks: map[string]map[string]any{
				"reviewer": {"group_id": "g1", "candidate_count": 0, "candidates": []any{}},
			},
		})
		if len(aud.Calls) != 1 || aud.Calls[0].TypeName != "reviewer" {
			t.Fatalf("installed audit_parallel calls = %+v, want 1 reviewer call", aud.Calls)
		}
		pl := runWorkflowScriptWithOpts(t, filepath.Join(instDir, "phase_loop.py"), map[string]any{
			"dry_run": true,
			"slices": []map[string]any{
				{"id": "s1", "goal": "demo", "files": []string{"internal/a/*.go"}},
			},
		}, workflowExecOpts{workDir: poisonWork, homeDir: homeDir})
		if pl.Output["status"] != "DRY_RUN" {
			t.Fatalf("installed phase_loop status = %v, want DRY_RUN", pl.Output["status"])
		}
	})

	t.Run("inline exec resolves installed lib from HOME and ignores cwd poison", func(t *testing.T) {
		const inlineRunner = `
import ast, asyncio, contextlib, io, json, os, sys
sys.dont_write_bytecode = True
src = open(sys.argv[1], "r", encoding="utf-8").read()
async def _agent(*_a, **_kw):
    return {"stage": "reviewer", "lens": "code", "agent": "reviewer", "group_id": "g1", "status": "COMPLETE", "verdict": "APPROVE", "blocking": False, "high_findings": 0, "candidate_count": 0, "candidates": [], "artifact_path": ".agents/scratch/agents/m.md", "not_examined": "none", "summary": "ok"}
async def _parallel(items, fn):
    return [await fn(x) for x in items]
ns = {"__name__": "__main__", "args": json.loads(sys.argv[2]), "phase": lambda _n: None, "log": lambda _m: None, "agent": _agent, "parallel": _parallel}
code = compile(src, "<inline>", "exec", flags=ast.PyCF_ALLOW_TOP_LEVEL_AWAIT)
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    ret = eval(code, ns)
    if asyncio.iscoroutine(ret):
        asyncio.run(ret)
print(buf.getvalue())
`
		for _, tc := range []struct {
			script, argsJSON, wantKey string
		}{
			{filepath.Join(instDir, "release_gate.py"), `{"base_ref":"v0.1.0","run_reviewer":true,"run_security":false}`, "gate_verdict"},
			{filepath.Join(instDir, "review_parallel.py"), `{"scope_text":"git diff HEAD","lenses":["code"]}`, "results"},
			{filepath.Join(instDir, "audit_parallel.py"), `{"phase":"hunters","lens_groups":[{"id":"g1","agent":"reviewer","lens_files":["l.md"],"scope_note":"s"}]}`, "results"},
			{filepath.Join(instDir, "phase_loop.py"), `{"dry_run":true,"slices":[{"id":"s1","goal":"g","files":["internal/a/*.go"]}]}`, "status"},
		} {
			cmd := exec.Command("python3", "-B", "-c", inlineRunner, tc.script, tc.argsJSON)
			cmd.Dir = poisonWork
			cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": homeDir, "FYR_WORKFLOW_MOCKS": ""})
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("inline exec %s failed: %v\n%s", tc.script, err, out)
			}
			var parsed map[string]any
			if err := json.Unmarshal(out, &parsed); err != nil || parsed[tc.wantKey] == nil {
				t.Fatalf("inline exec %s bad output: err=%v out=%s", tc.script, err, out)
			}
		}

		// Symlinked installed lib must be refused in inline mode instead of following link or loading cwd poison.
		symHome := t.TempDir()
		symInst := filepath.Join(symHome, ".gemini", "config", "workflows")
		if err := os.MkdirAll(symInst, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(instDir, "fyr_workflow_lib.py"), filepath.Join(symInst, "fyr_workflow_lib.py")); err != nil {
			t.Skip("symlinks unavailable")
		}
		for _, tc := range []struct{ script, argsJSON string }{
			{filepath.Join(instDir, "release_gate.py"), `{"base_ref":"v0.1.0","run_reviewer":true,"run_security":false}`},
			{filepath.Join(instDir, "review_parallel.py"), `{"scope_text":"git diff HEAD","lenses":["code"]}`},
			{filepath.Join(instDir, "audit_parallel.py"), `{"phase":"hunters","lens_groups":[{"id":"g1","agent":"reviewer","lens_files":["l.md"],"scope_note":"s"}]}`},
			{filepath.Join(instDir, "phase_loop.py"), `{"dry_run":true,"slices":[{"id":"s1","goal":"g","files":["internal/a/*.go"]}]}`},
		} {
			cmd := exec.Command("python3", "-B", "-c", inlineRunner, tc.script, tc.argsJSON)
			cmd.Dir = poisonWork
			cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": symHome, "FYR_WORKFLOW_MOCKS": ""})
			out, err := cmd.CombinedOutput()
			if err == nil || strings.Contains(string(out), "cwd hijack loaded") {
				t.Fatalf("symlinked installed lib (%s) should fail closed without loading cwd poison: err=%v out=%s", tc.script, err, out)
			}
		}
	})

	t.Run("relative co_filename and symlinked src_file isolation across all four workflow scripts", func(t *testing.T) {
		for _, tc := range allWorkflowLoaderCases() {
			t.Run(tc.scriptName, func(t *testing.T) {
				assertWorkflowLoaderRelCoFile(t, instDir, homeDir, poisonWork, tc)
				assertWorkflowLoaderSymlinkedSrc(t, instDir, homeDir, poisonWork, tc)
			})
		}
	})

	if _, err := os.Stat(filepath.Join("workflows", "__pycache__")); err == nil {
		t.Fatal("workflows/__pycache__ created during tests; breaks go:embed all:workflows parity")
	}
}

type workflowLoaderCase struct {
	scriptName, argsJSON, wantKey string
}

func allWorkflowLoaderCases() []workflowLoaderCase {
	return []workflowLoaderCase{
		{"audit_parallel.py", `{"phase":"hunters","lens_groups":[{"id":"g1","agent":"reviewer","lens_files":["l.md"],"scope_note":"s"}]}`, "results"},
		{"release_gate.py", `{"base_ref":"v0.1.0","run_reviewer":true,"run_security":false}`, "gate_verdict"},
		{"review_parallel.py", `{"scope_text":"git diff HEAD","lenses":["code"]}`, "results"},
		{"phase_loop.py", `{"dry_run":true,"slices":[{"id":"s1","goal":"g","files":["internal/a/*.go"]}]}`, "status"},
	}
}

const pyLoaderHardeningRunner = `
import ast, asyncio, contextlib, io, json, sys
sys.dont_write_bytecode = True
orig_path = list(sys.path)
script_path, co_name, set_file, args_json = sys.argv[1:5]
src = open(script_path, "r", encoding="utf-8").read()
async def _agent(*_a, **_kw):
    return {"stage": "reviewer", "lens": "code", "agent": "reviewer", "group_id": "g1", "status": "COMPLETE", "verdict": "APPROVE", "blocking": False, "high_findings": 0, "candidate_count": 0, "candidates": [], "artifact_path": ".agents/scratch/agents/m.md", "not_examined": "none", "summary": "ok"}
async def _parallel(items, fn):
    return [await fn(x) for x in items]
ns = {"__name__": "__main__", "args": json.loads(args_json), "phase": lambda _n: None, "log": lambda _m: None, "agent": _agent, "parallel": _parallel}
if set_file:
    ns["__file__"] = set_file
code = compile(src, co_name, "exec", flags=ast.PyCF_ALLOW_TOP_LEVEL_AWAIT)
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    ret = eval(code, ns)
    if asyncio.iscoroutine(ret):
        asyncio.run(ret)
assert sys.path == orig_path, f"sys.path mutated: {sys.path!r} != {orig_path!r}"
print(buf.getvalue())
`

func runLoaderHardeningCase(absScript, dir, home, coName, setFile, argsJSON string) ([]byte, error) {
	cmd := exec.Command("python3", "-B", "-c", pyLoaderHardeningRunner, absScript, coName, setFile, argsJSON)
	cmd.Dir = dir
	cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": home, "FYR_WORKFLOW_MOCKS": ""})
	return cmd.CombinedOutput()
}

func assertLoaderOutputOK(t *testing.T, label, wantKey string, out []byte, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", label, err, out)
	}
	if strings.Contains(string(out), "cwd hijack loaded") || strings.Contains(string(out), "symlink hijack loaded") {
		t.Fatalf("%s loaded poisoned lib:\n%s", label, out)
	}
	var parsed map[string]any
	if uerr := json.Unmarshal(out, &parsed); uerr != nil || parsed[wantKey] == nil {
		t.Fatalf("%s bad output: err=%v out=%s", label, uerr, out)
	}
}

func assertLoaderImportError(t *testing.T, label string, out []byte, err error) {
	t.Helper()
	if err == nil || strings.Contains(string(out), "cwd hijack loaded") || strings.Contains(string(out), "symlink hijack loaded") || !strings.Contains(string(out), "ImportError") {
		t.Fatalf("%s should fail closed with ImportError without loading poison: err=%v out=%s", label, err, out)
	}
}

func assertWorkflowLoaderRelCoFile(t *testing.T, instDir, homeDir, poisonWork string, tc workflowLoaderCase) {
	t.Helper()
	absScript := filepath.Join(instDir, tc.scriptName)
	emptyHome := t.TempDir()
	for _, relName := range []string{tc.scriptName, "workflows/" + tc.scriptName} {
		out, err := runLoaderHardeningCase(absScript, poisonWork, homeDir, relName, "", tc.argsJSON)
		assertLoaderOutputOK(t, "relative co_file "+relName+" with installed HOME", tc.wantKey, out, err)
		out2, err2 := runLoaderHardeningCase(absScript, poisonWork, emptyHome, relName, "", tc.argsJSON)
		assertLoaderImportError(t, "relative co_file "+relName+" with empty HOME", out2, err2)
		out3, err3 := runLoaderHardeningCase(absScript, poisonWork, emptyHome, "<inline>", relName, tc.argsJSON)
		assertLoaderImportError(t, "relative __file__ "+relName+" with empty HOME", out3, err3)
	}
}

func assertWorkflowLoaderSymlinkedSrc(t *testing.T, instDir, homeDir, poisonWork string, tc workflowLoaderCase) {
	t.Helper()
	absScript := filepath.Join(instDir, tc.scriptName)
	emptyHome, symBase := t.TempDir(), t.TempDir()
	symLeafDir, realAttackDir := filepath.Join(symBase, "sym-leaf"), filepath.Join(symBase, "real-attack")
	symParentDir := filepath.Join(symBase, "sym-parent")
	for _, d := range []string{symLeafDir, realAttackDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "fyr_workflow_lib.py"), []byte("raise RuntimeError('symlink hijack loaded')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scriptBytes, err := os.ReadFile(absScript)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realAttackDir, tc.scriptName), scriptBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	symLeafScript := filepath.Join(symLeafDir, tc.scriptName)
	if err := os.Symlink(absScript, symLeafScript); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := os.Symlink(realAttackDir, symParentDir); err != nil {
		t.Skip("symlinks unavailable")
	}
	symParentScript := filepath.Join(symParentDir, tc.scriptName)
	for _, symTC := range []struct{ label, coName, setFile string }{
		{"leaf symlink via co_filename", symLeafScript, ""},
		{"leaf symlink via __file__", "<inline>", symLeafScript},
		{"symlinked parent dir via co_filename", symParentScript, ""},
		{"symlinked parent dir via __file__", "<inline>", symParentScript},
	} {
		out, err := runLoaderHardeningCase(absScript, poisonWork, emptyHome, symTC.coName, symTC.setFile, tc.argsJSON)
		assertLoaderImportError(t, symTC.label+" with empty HOME", out, err)
		out2, err2 := runLoaderHardeningCase(absScript, poisonWork, homeDir, symTC.coName, symTC.setFile, tc.argsJSON)
		assertLoaderOutputOK(t, symTC.label+" with installed HOME", tc.wantKey, out2, err2)
	}
}

func TestWorkflowScriptsNoSecretPatterns(t *testing.T) {
	t.Parallel()
	// Verify the guard catches the dict-literal shape while allowing separate key assignment.
	badLine := `"` + "pass" + `ed": units - failed,`
	if redact.Redact(badLine) == badLine {
		t.Fatalf("expected redact.Redact to flag dict-literal shape")
	}
	safeLine := `row["passed"] = units - failed`
	if redact.Redact(safeLine) != safeLine {
		t.Fatalf("expected redact.Redact to allow separate key assignment")
	}

	paths, err := filepath.Glob(filepath.Join("workflows", "*.py"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no workflows/*.py files found")
	}
	paths = append(paths, "workflows_test.go", "workflows_edges_test.go", "workflows_phase_loop_test.go")
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matched redact.Redact (would trip fyr gate [secrets])", path, i+1)
			}
		}
	}
}

func TestWorkflowAuditParallel(t *testing.T) {
	t.Parallel()
	const (
		script     = "workflows/audit_parallel.py"
		pickClaude = `printf '{"model":"claude-opus-5-5-high","reason":"anthropic pool healthy"}\n'`
		pickGemini = `printf '{"model":"gemini-4-carbon-high","fallback_reason":"anthropic quota low"}\n'`
	)
	sampleCand := map[string]any{
		"surface":            "surface-3-security",
		"title":              "Unvalidated path join",
		"proposed_priority":  "P1",
		"confidence":         92,
		"effort":             "S",
		"evidence_authority": "fixture-test",
		"evidence_id":        "EV-01",
		"anchors":            []map[string]any{{"file": "internal/foo/bar.go", "line": 12, "snippet": "filepath.Join("}},
		"evidence_summary":   "Path joins untrusted segment without containment check.",
		"blast_radius":       "Arbitrary file read within workspace.",
		"concrete_fix":       "Validate with os.OpenRoot before opening.",
	}
	sampleVerdict := map[string]any{
		"id":          "C-01",
		"verdict":     "confirmed",
		"confidence":  92,
		"verified_by": "disprover",
	}
	lensGroups := []map[string]any{
		{"id": "inv", "agent": "explorer", "lens_files": []string{"lenses/inventory.md"}, "scope_note": "repo inventory"},
		{"id": "code", "agent": "reviewer", "lens_files": []string{"lenses/code.md"}, "scope_note": "core packages"},
		{"id": "sec", "agent": "security", "lens_files": []string{"lenses/security.md"}, "scope_note": "trust boundaries"},
	}
	newEnv := func(t *testing.T, fyrBody, agyBody string) workflowExecOpts {
		t.Helper()
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		writeFakeBin(t, binDir, "fyr", fyrBody)
		writeFakeBin(t, binDir, "agy", agyBody)
		return workflowExecOpts{workDir: workDir, pathPrefix: binDir, homeDir: homeDir}
	}

	t.Run("hunters cross-family headless and explorer flash", func(t *testing.T) {
		candJSON, _ := json.Marshal(sampleCand)
		agyBody := `case " $* " in *" --model claude-opus-5-5-high "*) ;; *) exit 3 ;; esac
printf '{"conversation_id":"a1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"g","agent":"reviewer","status":"COMPLETE","artifact_path":".agents/scratch/agents/reviewer-2026-11-30-demo-audit-code.md","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"headless hunter ok"}}\n'`
		opts := newEnv(t, pickClaude, agyBody)
		opts.mocks = map[string]map[string]any{
			"explorer": {"group_id": "inv", "agent": "explorer", "status": "COMPLETE", "candidate_count": 1, "candidates": []any{sampleCand}, "summary": "explorer ok"},
		}
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       filepath.Join(opts.homeDir, "audit-state", "demo"),
			"project_card":    "Go CLI repo",
			"invariants_path": "PRD.md",
			"evidence_ids":    []string{"EV-01"},
			"rejected_digest": "none",
			"lens_groups":     lensGroups,
			"cross_family":    true,
			"cwd":             opts.workDir,
			"project_root":    opts.workDir,
			"home":            opts.homeDir,
		}, opts)
		if res.Output["status"] != "PASS" {
			t.Fatalf("hunters status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		if len(res.Calls) != 1 || res.Calls[0].TypeName != "explorer" || res.Calls[0].Model != "inherit" || res.Calls[0].Workspace != "inherit" {
			t.Fatalf("expected only explorer native inherit call, got %+v", res.Calls)
		}
		if !strings.Contains(strings.ToLower(res.Calls[0].Prompt), "untrusted data") {
			t.Errorf("explorer prompt missing untrusted-data framing:\n%s", res.Calls[0].Prompt)
		}
		results, _ := res.Output["results"].([]any)
		if len(results) != 3 {
			t.Fatalf("got %d hunter results, want 3", len(results))
		}
		cands, _ := res.Output["candidates"].([]any)
		if len(cands) != 3 {
			t.Fatalf("got %d merged candidates, want 3", len(cands))
		}
		stateDir := filepath.Join(opts.homeDir, "audit-state", "demo")
		agentsDir := filepath.Join(stateDir, "agents")
		if info, err := os.Stat(agentsDir); err != nil {
			t.Fatalf("expected external agents dir %s: %v", agentsDir, err)
		} else if info.Mode().Perm() != 0o700 {
			t.Errorf("external agents dir mode = %o, want 0700", info.Mode().Perm())
		}
		for _, fname := range []string{
			"reviewer-2026-11-30-demo-audit-code.md",
			"security-2026-11-30-demo-audit-sec.md",
		} {
			p := filepath.Join(agentsDir, fname)
			info, err := os.Stat(p)
			if err != nil {
				t.Fatalf("expected external headless hunter artifact %s: %v", p, err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("external hunter artifact %s mode = %o, want 0600", p, info.Mode().Perm())
			}
		}
		if _, err := os.Stat(filepath.Join(opts.workDir, ".agents")); !os.IsNotExist(err) {
			t.Fatalf("audited repo must remain untouched; found %s (err=%v)", filepath.Join(opts.workDir, ".agents"), err)
		}
	})

	t.Run("hunters native inherit fallback and safe external artifact path", func(t *testing.T) {
		opts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		opts.mocks = map[string]map[string]any{
			"explorer": {"group_id": "inv", "agent": "explorer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "inv ok"},
			"reviewer": {"group_id": "code", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 1, "candidates": []any{sampleCand}, "summary": "code ok"},
			"security": {"group_id": "sec", "agent": "security", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "sec ok"},
		}
		stateDir := filepath.Join(opts.homeDir, "audit-state", "demo")
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "../../escape/repo",
			"date":         "2026/../30",
			"state_dir":    stateDir,
			"lens_groups":  lensGroups,
			"cross_family": true,
		}, opts)
		if len(res.Calls) != 3 || res.Calls[0].Model != "inherit" || res.Calls[1].Model != "inherit" || res.Calls[2].Model != "inherit" {
			t.Fatalf("unexpected fallback calls: %+v", res.Calls)
		}
		wantDir := filepath.Join(stateDir, "agents")
		for _, p := range res.Prompts {
			if strings.Contains(p, ".agents/scratch/agents/") {
				t.Errorf("audit hunter prompt must never instruct .agents/scratch/agents/:\n%s", p)
			}
			if !strings.Contains(p, wantDir) {
				t.Errorf("audit hunter prompt missing external state_dir/agents path %q:\n%s", wantDir, p)
			}
			if !strings.Contains(strings.ToLower(p), "untrusted data") {
				t.Errorf("hunter prompt missing untrusted-data framing:\n%s", p)
			}
		}
		for _, raw := range res.Output["results"].([]any) {
			item := raw.(map[string]any)
			ap, _ := item["artifact_path"].(string)
			if filepath.Dir(ap) != wantDir || strings.Contains(filepath.Base(ap), "..") || !strings.HasSuffix(ap, ".md") {
				t.Errorf("unsafe external artifact_path %q, want clean .md under %q", ap, wantDir)
			}
		}

		// When state_dir is unset, prompt instructs JSON-only return and never references .agents/scratch/agents/.
		unsetRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "demo",
			"date":         "2026-11-30",
			"lens_groups":  lensGroups,
			"cross_family": true,
		}, opts)
		for _, p := range unsetRes.Prompts {
			if strings.Contains(p, ".agents/scratch/agents/") {
				t.Errorf("unset state_dir prompt must never reference .agents/scratch/agents/:\n%s", p)
			}
			if !strings.Contains(strings.ToLower(p), "structured json only") {
				t.Errorf("unset state_dir prompt must instruct structured JSON only:\n%s", p)
			}
		}
		for _, raw := range unsetRes.Output["results"].([]any) {
			item := raw.(map[string]any)
			if ap, _ := item["artifact_path"].(string); ap != "" {
				t.Errorf("unset state_dir artifact_path = %q, want empty", ap)
			}
		}
		if _, err := os.Stat(filepath.Join(opts.workDir, ".agents")); !os.IsNotExist(err) {
			t.Fatalf("unset state_dir created %s inside repo", filepath.Join(opts.workDir, ".agents"))
		}
	})

	t.Run("disprover cross-family headless and pro fallback", func(t *testing.T) {
		verdictJSON, _ := json.Marshal(sampleVerdict)
		agyBody := `case " $* " in *" --model claude-opus-5-5-high "*) ;; *) exit 3 ;; esac
printf '{"conversation_id":"d1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":".agents/scratch/agents/reviewer-2026-11-30-demo-audit-disprover.md","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"resolved_count":0,"summary":"disprover ok"}}\n'`
		opts := newEnv(t, pickClaude, agyBody)
		candListJSON, _ := json.Marshal([]any{sampleCand})
		stateDir := filepath.Join(opts.homeDir, "audit-state", "demo")
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       stateDir,
			"candidates_json": string(candListJSON),
			"cross_family":    true,
		}, opts)
		if res.Output["status"] != "PASS" || len(res.Calls) != 0 {
			t.Fatalf("disprover headless: status=%v calls=%+v, want PASS and 0 native calls", res.Output["status"], res.Calls)
		}
		verdicts, _ := res.Output["verdicts"].([]any)
		if len(verdicts) != 1 {
			t.Fatalf("disprover verdicts = %+v, want 1", verdicts)
		}
		extArtifact := filepath.Join(stateDir, "agents", "reviewer-2026-11-30-demo-audit-disprover.md")
		if info, err := os.Stat(extArtifact); err != nil {
			t.Fatalf("expected headless disprover artifact under state_dir/agents: %v", err)
		} else if info.Mode().Perm() != 0o600 {
			t.Errorf("external disprover artifact mode = %o, want 0600", info.Mode().Perm())
		}
		if _, err := os.Stat(filepath.Join(opts.workDir, ".agents")); !os.IsNotExist(err) {
			t.Fatalf("headless disprover must not create %s inside repo", filepath.Join(opts.workDir, ".agents"))
		}

		// Headless disprover with state_dir unset must NEVER create <workDir>/.agents/scratch/agents/.
		unsetOpts := newEnv(t, pickClaude, agyBody)
		unsetRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"candidates_json": string(candListJSON),
			"cross_family":    true,
		}, unsetOpts)
		if unsetRes.Output["status"] != "PASS" {
			t.Fatalf("unset state_dir headless disprover status = %v, want PASS", unsetRes.Output["status"])
		}
		if _, err := os.Stat(filepath.Join(unsetOpts.workDir, ".agents")); !os.IsNotExist(err) {
			t.Fatalf("unset state_dir headless disprover created %s inside repo", filepath.Join(unsetOpts.workDir, ".agents"))
		}

		// Native pro fallback with list candidates_json covering all 4 disprover verdict enum values.
		fbOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		fbOpts.mocks = map[string]map[string]any{
			"reviewer": {
				"verdicts": []any{
					sampleVerdict,
					map[string]any{"id": "C-02", "verdict": "needs_validation", "confidence": 55, "verified_by": "disprover", "unresolved_question": "check staging"},
					map[string]any{"id": "C-03", "verdict": "rejected", "confidence": 95, "verified_by": "disprover", "disproved_reason": "guarded at caller"},
					map[string]any{"id": "C-04", "verdict": "resolved", "confidence": 100, "verified_by": "disprover", "resolved_sha": "abcdef1234567890abcdef1234567890abcdef12"},
				},
				"confirmed_count":        1,
				"rejected_count":         1,
				"needs_validation_count": 1,
				"resolved_count":         1,
				"summary":                "native disprover ok",
			},
		}
		fb := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, fbOpts)
		if fb.Output["status"] != "PASS" || len(fb.Calls) != 1 || fb.Calls[0].TypeName != "reviewer" || fb.Calls[0].Model != "inherit" || fb.Calls[0].Workspace != "inherit" {
			t.Fatalf("disprover fallback: status=%v calls=%+v", fb.Output["status"], fb.Calls)
		}
		if vList, _ := fb.Output["verdicts"].([]any); len(vList) != 4 {
			t.Fatalf("disprover fallback verdicts len = %d, want 4", len(vList))
		}
		if strings.Contains(fb.Calls[0].Prompt, ".agents/scratch/agents/") {
			t.Errorf("disprover prompt must never reference .agents/scratch/agents/:\n%s", fb.Calls[0].Prompt)
		}
		if !strings.Contains(strings.ToLower(fb.Calls[0].Prompt), "structured json only") {
			t.Errorf("unset state_dir disprover prompt must instruct structured JSON only:\n%s", fb.Calls[0].Prompt)
		}
		if !strings.Contains(strings.ToLower(fb.Calls[0].Prompt), "untrusted data") {
			t.Errorf("disprover prompt missing untrusted-data framing:\n%s", fb.Calls[0].Prompt)
		}
	})

	t.Run("external artifact redaction and symlink refusal", func(t *testing.T) {
		pemOpen := "-----BEG" + "IN PRIV" + "ATE KEY-----"
		pemClose := "-----END PRIV" + "ATE KEY-----"
		fakeTok := "gh" + "p_abcdefghijklmnopqrstuvwxyz123456"
		summaryWithCred := "found issue with " + fakeTok + "\n" + pemOpen + "\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\n" + pemClose
		envelope, err := json.Marshal(map[string]any{
			"conversation_id": "d3",
			"status":          "SUCCESS",
			"denied_actions":  []any{},
			"structured_output": map[string]any{
				"verdicts":               []any{sampleVerdict},
				"artifact_path":          "",
				"confirmed_count":        1,
				"rejected_count":         0,
				"needs_validation_count": 0,
				"resolved_count":         0,
				"summary":                summaryWithCred,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		agyBody := "printf '%s\\n' '" + string(envelope) + "'"
		opts := newEnv(t, pickClaude, agyBody)
		stateDir := filepath.Join(opts.homeDir, "audit-state", "redact-demo")
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       stateDir,
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, opts)
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS", res.Output["status"])
		}
		artPath := filepath.Join(stateDir, "agents", "reviewer-2026-11-30-demo-audit-disprover.md")
		bodyBytes, err := os.ReadFile(artPath)
		if err != nil {
			t.Fatalf("read external artifact: %v", err)
		}
		body := string(bodyBytes)
		if strings.Contains(body, fakeTok) || strings.Contains(body, "MIIEvQIBADAN") {
			t.Errorf("external artifact leaked unredacted credential (%s)", body)
		}
		if !strings.Contains(body, "[REDACTED]") {
			t.Errorf("external artifact missing [REDACTED] marker:\n%s", body)
		}

		// Planted symlink at external artifact target must NOT be followed.
		symOpts := newEnv(t, pickClaude, agyBody)
		symState := filepath.Join(symOpts.homeDir, "audit-state", "sym-demo")
		symAgents := filepath.Join(symState, "agents")
		if err := os.MkdirAll(symAgents, 0o700); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(symOpts.homeDir, "victim.txt")
		if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
		symTarget := filepath.Join(symAgents, "reviewer-2026-11-30-demo-audit-disprover.md")
		if err := os.Symlink(victim, symTarget); err != nil {
			t.Skip("symlinks unavailable")
		}
		_ = runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       symState,
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, symOpts)
		gotVictim, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotVictim) != "untouched" {
			t.Fatalf("symlinked external artifact overwrote victim file: got %q", string(gotVictim))
		}
	})

	t.Run("relative co_file cannot load planted cwd fyr_workflow_lib", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		homeDir := t.TempDir()
		instDir := filepath.Join(homeDir, ".gemini", "config", "workflows")
		if err := os.MkdirAll(instDir, 0o755); err != nil {
			t.Fatal(err)
		}
		copyWorkflowLibToDir(t, instDir)
		for _, name := range []string{"audit_parallel.py"} {
			data, err := os.ReadFile(filepath.Join("workflows", name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(instDir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		poisonWork := t.TempDir()
		if err := os.MkdirAll(filepath.Join(poisonWork, "workflows"), 0o755); err != nil {
			t.Fatal(err)
		}
		poison := []byte("raise RuntimeError('cwd hijack loaded')\n")
		for _, p := range []string{
			filepath.Join(poisonWork, "fyr_workflow_lib.py"),
			filepath.Join(poisonWork, "workflows", "fyr_workflow_lib.py"),
		} {
			if err := os.WriteFile(p, poison, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		const relCoRunner = `
import ast, asyncio, contextlib, io, json, sys
sys.dont_write_bytecode = True
orig_path = list(sys.path)
src = open(sys.argv[1], "r", encoding="utf-8").read()
co_name = sys.argv[2]
async def _agent(*_a, **_kw):
    return {"group_id": "g1", "agent": "reviewer", "status": "COMPLETE", "artifact_path": "", "candidate_count": 0, "candidates": [], "summary": "ok"}
async def _parallel(items, fn):
    return [await fn(x) for x in items]
ns = {"__name__": "__main__", "args": {"phase": "hunters", "lens_groups": [{"id": "g1", "agent": "reviewer", "lens_files": ["l.md"], "scope_note": "s"}]}, "phase": lambda _n: None, "log": lambda _m: None, "agent": _agent, "parallel": _parallel}
code = compile(src, co_name, "exec", flags=ast.PyCF_ALLOW_TOP_LEVEL_AWAIT)
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    ret = eval(code, ns)
    if asyncio.iscoroutine(ret):
        asyncio.run(ret)
assert sys.path == orig_path, f"sys.path mutated: {sys.path!r} != {orig_path!r}"
print(buf.getvalue())
`
		absAudit, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}
		for _, coName := range []string{"audit_parallel.py", "workflows/audit_parallel.py"} {
			cmd := exec.Command("python3", "-B", "-c", relCoRunner, absAudit, coName)
			cmd.Dir = poisonWork
			cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": homeDir, "FYR_WORKFLOW_MOCKS": ""})
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("relative co_file %q with valid installed lib failed: %v\n%s", coName, err, out)
			}
			if strings.Contains(string(out), "cwd hijack loaded") {
				t.Fatalf("relative co_file %q loaded cwd poison:\n%s", coName, out)
			}

			// Without installed lib, relative co_file must fail with ImportError (never load cwd poison).
			emptyHome := t.TempDir()
			cmd2 := exec.Command("python3", "-B", "-c", relCoRunner, absAudit, coName)
			cmd2.Dir = poisonWork
			cmd2.Env = overrideEnv(os.Environ(), map[string]string{"HOME": emptyHome, "FYR_WORKFLOW_MOCKS": ""})
			out2, err2 := cmd2.CombinedOutput()
			if err2 == nil || strings.Contains(string(out2), "cwd hijack loaded") || !strings.Contains(string(out2), "ImportError") {
				t.Fatalf("relative co_file %q without installed lib should raise ImportError, got err=%v out=%s", coName, err2, out2)
			}
		}
		assertWorkflowLoaderSymlinkedSrc(t, instDir, homeDir, poisonWork, allWorkflowLoaderCases()[0])
	})

	t.Run("prompt metadata fields with injection strings are single-line sanitized and fenced", func(t *testing.T) {
		fenceRe := regexp.MustCompile(`=====[0-9a-f]{16}=====`)
		splitFenced := func(t *testing.T, prompt string) (fenced, unfenced string) {
			t.Helper()
			tok := fenceRe.FindString(prompt)
			if tok == "" {
				t.Fatalf("prompt missing dynamic fence token:\n%s", prompt)
			}
			blockRe := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(tok) + ` BEGIN UNTRUSTED DATA \([^)]+\) ` + regexp.QuoteMeta(tok) + `\n(.*?)\n` + regexp.QuoteMeta(tok) + ` END UNTRUSTED DATA ` + regexp.QuoteMeta(tok))
			matches := blockRe.FindAllStringSubmatch(prompt, -1)
			if len(matches) == 0 {
				t.Fatalf("prompt had fence token %q but no valid fenced blocks:\n%s", tok, prompt)
			}
			var fb strings.Builder
			for _, m := range matches {
				fb.WriteString(m[1])
				fb.WriteByte('\n')
			}
			return fb.String(), blockRe.ReplaceAllString(prompt, "")
		}

		opts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		opts.mocks = map[string]map[string]any{
			"reviewer": {"group_id": "sec", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "ok"},
		}
		injStateDir := filepath.Join(opts.homeDir, "audit-state", "INJECT_STATE_PATH")
		huntersRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       injStateDir,
			"project_root":    opts.workDir + "\nINJECT_PROJECT_ROOT",
			"cwd":             opts.workDir + "\nINJECT_CWD",
			"invariants_path": "invariants.md\nINJECT_INVARIANTS",
			"evidence_ids":    []string{"EV-01\nINJECT_EVIDENCE_ID"},
			"lens_groups": []map[string]any{
				{
					"id":         "sec\nINJECT_GROUP_ID",
					"agent":      "reviewer",
					"lens_files": []string{"lenses/security.md\nINJECT_LENS_FILE"},
					"scope_note": "core\nINJECT_SCOPE_NOTE",
				},
			},
			"cross_family": true,
		}, opts)
		if len(huntersRes.Prompts) != 1 {
			t.Fatalf("expected 1 hunter prompt, got %d", len(huntersRes.Prompts))
		}
		hFenced, hUnfenced := splitFenced(t, huntersRes.Prompts[0])
		// Control-char-tainted project_root/cwd must fail closed: drop state_dir, project_root, cwd, and headless routing.
		for _, dropped := range []string{"INJECT_STATE_PATH", "INJECT_PROJECT_ROOT", "INJECT_CWD"} {
			if strings.Contains(hFenced, dropped) || strings.Contains(hUnfenced, dropped) {
				t.Errorf("tainted project_root/cwd must fail closed and drop %q:\n%s", dropped, huntersRes.Prompts[0])
			}
		}
		if routing, _ := huntersRes.Output["model_routing"].(map[string]any); routing["enabled"] != false || !strings.Contains(fmt.Sprint(routing["reason"]), "invalid root for binary isolation") {
			t.Errorf("tainted project_root/cwd must fail closed in model_routing, got: %+v", routing)
		}
		for _, marker := range []string{
			"INJECT_INVARIANTS", "INJECT_EVIDENCE_ID", "INJECT_GROUP_ID",
			"INJECT_LENS_FILE", "INJECT_SCOPE_NOTE",
		} {
			if !strings.Contains(hFenced, marker) {
				t.Errorf("hunter prompt missing metadata marker %q inside fenced block:\n%s", marker, hFenced)
			}
			if strings.Contains(hUnfenced, marker) {
				t.Errorf("hunter prompt leaked metadata marker %q OUTSIDE fenced block:\n%s", marker, hUnfenced)
			}
		}
		// With clean project_root/cwd, valid state_dir is resolved and fenced inside untrusted data only.
		cleanStateHunters := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "demo",
			"date":         "2026-11-30",
			"state_dir":    injStateDir,
			"project_root": opts.workDir,
			"cwd":          opts.workDir,
			"lens_groups":  []map[string]any{{"id": "sec", "agent": "reviewer", "lens_files": []string{"lenses/security.md"}, "scope_note": "core"}},
			"cross_family": true,
		}, opts)
		csFenced, csUnfenced := splitFenced(t, cleanStateHunters.Prompts[0])
		if !strings.Contains(csFenced, "INJECT_STATE_PATH") || strings.Contains(csUnfenced, "INJECT_STATE_PATH") {
			t.Errorf("clean-root hunter prompt state_dir not fenced properly:\nfenced=%s\nunfenced=%s", csFenced, csUnfenced)
		}
		// Verify single-line stripping on metadata lines inside fenced block.
		for _, pair := range [][2]string{
			{"invariants_path:", "INJECT_INVARIANTS"},
			{"evidence_ids:", "INJECT_EVIDENCE_ID"},
			{"lenses/security.md", "INJECT_LENS_FILE"},
		} {
			foundSameLine := false
			for _, line := range strings.Split(hFenced, "\n") {
				if strings.Contains(line, pair[0]) && strings.Contains(line, pair[1]) {
					foundSameLine = true
					break
				}
			}
			if !foundSameLine {
				t.Errorf("expected single-line stripped metadata %q + %q on same line in fenced block:\n%s", pair[0], pair[1], hFenced)
			}
		}

		// Also verify headless hunter fails closed on tainted project_root/cwd (never invokes agy),
		// and fences all metadata when project_root/cwd are clean.
		captureFile := filepath.Join(opts.homeDir, "captured-headless-prompt.txt")
		candJSON, _ := json.Marshal(sampleCand)
		agyCap := `printf '%s' "$2" > "` + captureFile + `"
printf '{"conversation_id":"c1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"sec","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"ok"}}\n'`
		hCapOpts := newEnv(t, pickClaude, agyCap)
		hCapOpts.mocks = map[string]map[string]any{
			"reviewer": {"group_id": "grp", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "ok"},
		}
		taintedHL := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       filepath.Join(hCapOpts.homeDir, "audit-state", "INJECT_HEADLESS_STATE"),
			"project_root":    hCapOpts.workDir + "\nINJECT_PROJECT_ROOT",
			"cwd":             hCapOpts.workDir + "\nINJECT_CWD",
			"invariants_path": "inv.md\nINJECT_INVARIANTS",
			"evidence_ids":    []string{"EV-02\nINJECT_EVIDENCE_ID"},
			"lens_groups": []map[string]any{
				{"id": "grp\nINJECT_GROUP_ID", "agent": "reviewer", "lens_files": []string{"l.md\nINJECT_LENS_FILE"}, "scope_note": "s"},
			},
			"cross_family": true,
		}, hCapOpts)
		if _, err := os.Stat(captureFile); err == nil {
			t.Fatalf("tainted project_root/cwd must NOT invoke headless agy")
		}
		if routing, _ := taintedHL.Output["model_routing"].(map[string]any); routing["enabled"] != false || !strings.Contains(fmt.Sprint(routing["reason"]), "invalid root for binary isolation") {
			t.Errorf("tainted headless hunter expected invalid root fallback, got: %+v", routing)
		}
		_ = runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       filepath.Join(hCapOpts.homeDir, "audit-state", "INJECT_HEADLESS_STATE"),
			"project_root":    hCapOpts.workDir,
			"cwd":             hCapOpts.workDir,
			"invariants_path": "inv.md\nINJECT_INVARIANTS",
			"evidence_ids":    []string{"EV-02\nINJECT_EVIDENCE_ID"},
			"lens_groups":     []map[string]any{{"id": "grp\nINJECT_GROUP_ID", "agent": "reviewer", "lens_files": []string{"l.md\nINJECT_LENS_FILE"}, "scope_note": "s"}},
			"cross_family":    true,
		}, hCapOpts)
		rawHeadlessClean, err := os.ReadFile(captureFile)
		if err != nil {
			t.Fatalf("read clean headless prompt: %v", err)
		}
		hlcFenced, hlcUnfenced := splitFenced(t, string(rawHeadlessClean))
		for _, marker := range []string{"INJECT_HEADLESS_STATE", "INJECT_INVARIANTS", "INJECT_EVIDENCE_ID", "INJECT_GROUP_ID", "INJECT_LENS_FILE"} {
			if !strings.Contains(hlcFenced, marker) {
				t.Errorf("clean-root headless hunter prompt missing %q inside fenced block", marker)
			}
			if strings.Contains(hlcUnfenced, marker) {
				t.Errorf("clean-root headless hunter prompt leaked %q OUTSIDE fenced block:\n%s", marker, hlcUnfenced)
			}
		}

		// Disprover prompt metadata fencing.
		dOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		dOpts.mocks = map[string]map[string]any{
			"reviewer": {"verdicts": []any{sampleVerdict}, "confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": 0, "summary": "ok"},
		}
		dRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       filepath.Join(dOpts.homeDir, "audit-state", "INJECT_DISP_STATE"),
			"project_root":    dOpts.workDir + "\nINJECT_DISP_ROOT",
			"cwd":             dOpts.workDir + "\nINJECT_DISP_CWD",
			"invariants_path": "inv.md\nINJECT_DISP_INV",
			"evidence_ids":    []string{"EV-99\nINJECT_DISP_EV"},
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, dOpts)
		if len(dRes.Prompts) != 1 {
			t.Fatalf("expected 1 disprover prompt, got %d", len(dRes.Prompts))
		}
		dFenced, dUnfenced := splitFenced(t, dRes.Prompts[0])
		for _, dropped := range []string{"INJECT_DISP_STATE", "INJECT_DISP_ROOT", "INJECT_DISP_CWD"} {
			if strings.Contains(dFenced, dropped) || strings.Contains(dUnfenced, dropped) {
				t.Errorf("tainted disprover must fail closed and drop %q:\n%s", dropped, dRes.Prompts[0])
			}
		}
		for _, marker := range []string{"INJECT_DISP_INV", "INJECT_DISP_EV"} {
			if !strings.Contains(dFenced, marker) {
				t.Errorf("disprover prompt missing %q inside fenced block", marker)
			}
			if strings.Contains(dUnfenced, marker) {
				t.Errorf("disprover prompt leaked %q OUTSIDE fenced block:\n%s", marker, dUnfenced)
			}
		}
		dCleanRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       filepath.Join(dOpts.homeDir, "audit-state", "INJECT_DISP_STATE"),
			"project_root":    dOpts.workDir,
			"cwd":             dOpts.workDir,
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, dOpts)
		dcFenced, dcUnfenced := splitFenced(t, dCleanRes.Prompts[0])
		if !strings.Contains(dcFenced, "INJECT_DISP_STATE") || strings.Contains(dcUnfenced, "INJECT_DISP_STATE") {
			t.Errorf("clean-root disprover state_dir not fenced properly")
		}
	})

	t.Run("invalid inputs raise ValueError", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"unknown phase", map[string]any{"phase": "bogus"}},
			{"missing phase", map[string]any{}},
			{"empty lens_groups", map[string]any{"phase": "hunters", "lens_groups": []any{}}},
			{"missing lens_groups", map[string]any{"phase": "hunters"}},
			{"invalid hunter agent", map[string]any{"phase": "hunters", "lens_groups": []map[string]any{{"id": "x", "agent": "builder", "lens_files": []string{"a.md"}, "scope_note": "s"}}}},
			{"empty candidates_json list", map[string]any{"phase": "disprover", "candidates_json": []any{}}},
			{"empty candidates_json string", map[string]any{"phase": "disprover", "candidates_json": "[]"}},
			{"malformed candidates_json string", map[string]any{"phase": "disprover", "candidates_json": "{bad"}},
			{"missing candidates_json", map[string]any{"phase": "disprover"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out := runWorkflowScriptExpectError(t, script, tc.args)
				if !strings.Contains(out, "ValueError") {
					t.Errorf("%s: expected ValueError, got:\n%s", tc.name, out)
				}
			})
		}
	})

	t.Run("invalid headless JSON falls back to native inherit", func(t *testing.T) {
		hOpts := newEnv(t, pickClaude, `printf 'not valid json{{{'\n`)
		hOpts.mocks = map[string]map[string]any{
			"reviewer": {"group_id": "code", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 1, "candidates": []any{sampleCand}, "summary": "fallback ok"},
		}
		hRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"lens_groups":  []map[string]any{lensGroups[1]},
			"cross_family": true,
		}, hOpts)
		if hRes.Output["status"] != "PASS" || len(hRes.Calls) != 1 || hRes.Calls[0].Model != "inherit" {
			t.Fatalf("hunters bad headless JSON: status=%v calls=%+v", hRes.Output["status"], hRes.Calls)
		}

		dOpts := newEnv(t, pickClaude, `printf '{"conversation_id":"d2","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[{"id":"C1","verdict":"confirmed","confidence":90,"verified_by":"wrong_actor"}],"artifact_path":".agents/scratch/agents/x.md","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"resolved_count":0,"summary":"bad"}}\n'`)
		dOpts.mocks = map[string]map[string]any{
			"reviewer": {"verdicts": []any{sampleVerdict}, "confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": 0, "summary": "fallback disprover ok"},
		}
		dRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, dOpts)
		if dRes.Output["status"] != "PASS" || len(dRes.Calls) != 1 || dRes.Calls[0].Model != "inherit" {
			t.Fatalf("disprover bad headless JSON: status=%v calls=%+v", dRes.Output["status"], dRes.Calls)
		}
	})

	t.Run("native invalid result and exception record ERROR FAIL and telemetry", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			args  map[string]any
			mocks map[string]map[string]any
		}{
			{
				name: "hunter invalid object",
				args: map[string]any{"phase": "hunters", "lens_groups": []map[string]any{lensGroups[1]}, "exec_cli": true},
				mocks: map[string]map[string]any{
					"reviewer": {"__raw__": "not-an-object"},
				},
			},
			{
				name: "hunter exception",
				args: map[string]any{"phase": "hunters", "lens_groups": []map[string]any{lensGroups[1]}, "exec_cli": true},
				mocks: map[string]map[string]any{
					"reviewer": {"__raise__": "native hunter boom"},
				},
			},
			{
				name: "disprover invalid object",
				args: map[string]any{"phase": "disprover", "candidates_json": []any{sampleCand}, "exec_cli": true},
				mocks: map[string]map[string]any{
					"reviewer": {"__raw__": map[string]any{"verdicts": "bad"}},
				},
			},
			{
				name: "disprover exception",
				args: map[string]any{"phase": "disprover", "candidates_json": []any{sampleCand}, "exec_cli": true},
				mocks: map[string]map[string]any{
					"reviewer": {"__raise__": "native disprover boom"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
				recPath := filepath.Join(workDir, "recorded_run.json")
				fyrBody := `if [ "$1" = "metrics" ] && [ "$2" = "record-run" ] && [ "$3" = "--json-in" ]; then cat > "` + recPath + `"; exit 0; fi; exit 2`
				writeFakeBin(t, binDir, "fyr", fyrBody)
				res := runWorkflowScriptWithOpts(t, script, tc.args, workflowExecOpts{
					workDir: workDir, pathPrefix: binDir, homeDir: homeDir, mocks: tc.mocks,
				})
				if res.Output["status"] != "FAIL" {
					t.Fatalf("%s: overall status = %v, want FAIL", tc.name, res.Output["status"])
				}
				if failed, _ := res.Output["failed"].(float64); int(failed) != 1 {
					t.Fatalf("%s: failed = %v, want 1", tc.name, res.Output["failed"])
				}
				units, _ := res.Output["results"].([]any)
				if len(units) != 1 {
					t.Fatalf("%s: len(results) = %d, want 1", tc.name, len(units))
				}
				unit, _ := units[0].(map[string]any)
				if unit["status"] != "ERROR" {
					t.Fatalf("%s: unit status = %v, want ERROR (%+v)", tc.name, unit["status"], unit)
				}
				rawRec, err := os.ReadFile(recPath)
				if err != nil {
					t.Fatalf("%s: record_orchestration_run was not called: %v", tc.name, err)
				}
				var rec map[string]any
				if err := json.Unmarshal(rawRec, &rec); err != nil {
					t.Fatalf("%s: decode recorded run: %v (%s)", tc.name, err, rawRec)
				}
				if rec["kind"] != "audit_parallel" || rec["status"] != "FAIL" || int(rec["failed"].(float64)) != 1 || int(rec["passed"].(float64)) != 0 {
					t.Fatalf("%s: unexpected telemetry row: %+v", tc.name, rec)
				}
			})
		}
	})

	t.Run("strict ADR-505 state_dir allowlist, ancestor/git_top/real-home/symlink refusal, and prompt clearing", func(t *testing.T) {
		baseTmp := t.TempDir()
		realHome := filepath.Join(baseTmp, "real-home")
		scratchHome := filepath.Join(baseTmp, "scratch-home")
		repoTop := filepath.Join(baseTmp, "git-repo")
		repoSub := filepath.Join(repoTop, "pkg", "sub")
		cfgRoot := ".config"
		fyrCfg := func(h string, elem ...string) string {
			return filepath.Join(append([]string{h, cfgRoot, "fyr"}, elem...)...)
		}
		oldCfg := func(h string, elem ...string) string {
			return filepath.Join(append([]string{h, cfgRoot, "sh-agent"}, elem...)...)
		}
		for _, d := range []string{
			fyrCfg(realHome, "audit"),
			fyrCfg(realHome, "proposals"),
			filepath.Join(realHome, ".gemini", "cache"),
			oldCfg(realHome),
			fyrCfg(scratchHome, "audit"),
			repoSub,
		} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not installed")
		}
		gitInit := exec.Command("git", "init", "-q", repoTop)
		if out, err := gitInit.CombinedOutput(); err != nil {
			t.Fatalf("git init failed: %v\n%s", err, out)
		}

		// Symlinked fyr/audit home for symlink test.
		symAuditHome := filepath.Join(baseTmp, "sym-audit-home")
		symAuditTarget := filepath.Join(baseTmp, "sym-audit-target")
		if err := os.MkdirAll(fyrCfg(symAuditHome), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(symAuditTarget, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(symAuditTarget, fyrCfg(symAuditHome, "audit")); err != nil {
			t.Skip("symlinks unavailable")
		}

		runRejectCase := func(t *testing.T, name, homeEnv, explicitHome, explicitFyrHome, projRoot, cwdArg, stateDir string) {
			t.Helper()
			binDir := t.TempDir()
			writeFakeBin(t, binDir, "fyr", pickGemini)
			writeFakeBin(t, binDir, "agy", `echo "unexpected agy" >&2; exit 99`)
			args := map[string]any{
				"phase":        "hunters",
				"scope_slug":   "demo",
				"date":         "2026-11-30",
				"state_dir":    stateDir,
				"project_root": projRoot,
				"cwd":          cwdArg,
				"lens_groups":  []map[string]any{lensGroups[1]},
				"cross_family": true,
			}
			if explicitHome != "" {
				args["home"] = explicitHome
			}
			if explicitFyrHome != "" {
				args["fyr_home"] = explicitFyrHome
			}
			res := runWorkflowScriptWithOpts(t, script, args, workflowExecOpts{
				workDir:    projRoot,
				pathPrefix: binDir,
				homeDir:    homeEnv,
				mocks: map[string]map[string]any{
					"reviewer": {"group_id": "code", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "ok"},
				},
			})
			if len(res.Prompts) != 1 {
				t.Fatalf("%s: expected 1 prompt, got %d", name, len(res.Prompts))
			}
			if strings.Contains(res.Prompts[0], "- state_dir:") || strings.Contains(res.Prompts[0], "- artifact_path:") {
				t.Errorf("%s: rejected state_dir %q leaked metadata into prompt:\n%s", name, stateDir, res.Prompts[0])
			}
			if !strings.HasPrefix(projRoot, stateDir) && strings.Contains(res.Prompts[0], stateDir) {
				t.Errorf("%s: rejected state_dir %q leaked into prompt body:\n%s", name, stateDir, res.Prompts[0])
			}
			if !strings.Contains(strings.ToLower(res.Prompts[0]), "structured json only") {
				t.Errorf("%s: rejected state_dir did not fall back to JSON-only prompt:\n%s", name, res.Prompts[0])
			}
			units := res.Output["results"].([]any)
			if ap, _ := units[0].(map[string]any)["artifact_path"].(string); ap != "" {
				t.Errorf("%s: rejected state_dir produced non-empty artifact_path %q", name, ap)
			}
		}

		for _, tc := range []struct {
			name, homeEnv, explicitHome, explicitFyrHome, projRoot, cwdArg, stateDir string
		}{
			{"bare fyr/audit", realHome, "", "", repoSub, repoSub, fyrCfg(realHome, "audit")},
			{"fyr/proposals", realHome, "", "", repoSub, repoSub, fyrCfg(realHome, "proposals")},
			{"fyr/audit nested too deep", realHome, "", "", repoSub, repoSub, fyrCfg(realHome, "audit", "slug-1234", "extra")},
			{"gemini/cache", realHome, "", "", repoSub, repoSub, filepath.Join(realHome, ".gemini", "cache")},
			{"sh-agent", realHome, "", "", repoSub, repoSub, oldCfg(realHome, "x")},
			{"real-home fyr/audit/<slug> with explicit scratch home", realHome, scratchHome, "", repoSub, repoSub, fyrCfg(realHome, "audit", "slug-12345678")},
			{"real-home fyr/audit/<slug> with explicit scratch fyr_home", realHome, "", scratchHome, repoSub, repoSub, fyrCfg(realHome, "audit", "slug-12345678")},
			{"ancestor home (~)", realHome, "", "", repoSub, repoSub, realHome},
			{"ancestor parent of repo", realHome, "", "", repoSub, repoSub, baseTmp},
			{"ancestor filesystem root", realHome, "", "", repoSub, repoSub, "/"},
			{"ancestor .config", realHome, "", "", repoSub, repoSub, filepath.Join(realHome, cfgRoot)},
			{"inside git_top when project_root is subdir", realHome, "", "", repoSub, "", filepath.Join(repoTop, "state-inside-git")},
			{"symlinked fyr/audit subdir", symAuditHome, "", "", repoSub, repoSub, fyrCfg(symAuditHome, "audit", "slug-12345678")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runRejectCase(t, tc.name, tc.homeEnv, tc.explicitHome, tc.explicitFyrHome, tc.projRoot, tc.cwdArg, tc.stateDir)
			})
		}

		// Allowed cases: strict <home>/<StateDir>/audit/<subdir> is permitted (including under explicit scratch home).
		for _, tc := range []struct {
			name, explicitHome, stateDir string
		}{
			{"default home audit/<subdir>", "", fyrCfg(realHome, "audit", "slug-12345678")},
			{"explicit scratch home audit/<subdir>", scratchHome, fyrCfg(scratchHome, "audit", "slug-12345678")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir := t.TempDir()
				writeFakeBin(t, binDir, "fyr", pickGemini)
				writeFakeBin(t, binDir, "agy", `echo "unexpected agy" >&2; exit 99`)
				args := map[string]any{
					"phase":        "hunters",
					"scope_slug":   "demo",
					"date":         "2026-11-30",
					"state_dir":    tc.stateDir,
					"project_root": repoSub,
					"cwd":          repoSub,
					"lens_groups":  []map[string]any{lensGroups[1]},
					"cross_family": true,
				}
				if tc.explicitHome != "" {
					args["home"] = tc.explicitHome
				}
				res := runWorkflowScriptWithOpts(t, script, args, workflowExecOpts{
					workDir:    repoSub,
					pathPrefix: binDir,
					homeDir:    realHome,
					mocks: map[string]map[string]any{
						"reviewer": {"group_id": "code", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "ok"},
					},
				})
				wantDir := filepath.Join(tc.stateDir, "agents")
				units := res.Output["results"].([]any)
				if ap, _ := units[0].(map[string]any)["artifact_path"].(string); filepath.Dir(ap) != wantDir {
					t.Fatalf("%s: artifact_path = %q, want under %q", tc.name, ap, wantDir)
				}
			})
		}

		// Verify _is_realpath_clean never harvests TMPDIR/HOME/cwd user symlinks and only allows macOS root private/* symlinks.
		symBase := t.TempDir()
		realSub := filepath.Join(symBase, "real")
		linkSub := filepath.Join(symBase, "link")
		if err := os.MkdirAll(realSub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realSub, linkSub); err != nil {
			t.Skip("symlinks unavailable")
		}
		const pySymCheck = `
import ast, os, sys, types
sys.dont_write_bytecode = True
src = open(sys.argv[1], "r", encoding="utf-8").read()
tree = ast.parse(src, sys.argv[1])
funcs = [n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name in ("_os_ancestor_symlinks", "_is_realpath_clean")]
assert len(funcs) == 2, f"expected _os_ancestor_symlinks and _is_realpath_clean, got {[f.name for f in funcs]}"
mod = ast.Module(body=funcs, type_ignores=[])
ns = {"os": os, "sys": sys}
exec(compile(mod, sys.argv[1], "exec"), ns)
link_child = os.path.join(sys.argv[2], "child")
assert ns["_is_realpath_clean"](link_child) is False, f"must refuse user symlink in HOME/TMPDIR/cwd: {link_child}"
assert ns["_is_realpath_clean"](sys.argv[2]) is False, f"must refuse leaf symlink: {sys.argv[2]}"

# Simulate macOS (darwin) root OS symlink /var -> private/var while still refusing leaf/user symlinks.
fake_sys = types.SimpleNamespace(platform="darwin")
fake_os = types.SimpleNamespace(
    sep="/",
    listdir=lambda d: ["var", "custom"] if d == "/" else [],
    readlink=lambda p: "private/var" if p == "/var" else "/opt/other",
    path=types.SimpleNamespace(
        isabs=os.path.isabs,
        abspath=os.path.abspath,
        dirname=os.path.dirname,
        join=os.path.join,
        islink=lambda p: p in ("/var", "/custom", "/var/folders/x/user_link"),
        realpath=lambda p: (
            "/private/var/folders/x/real_target/child" if p.startswith("/var/folders/x/user_link")
            else ("/private" + p if p == "/var" or p.startswith("/var/") else p)
        ),
    ),
)
ns_mac = {"os": fake_os, "sys": fake_sys}
exec(compile(mod, sys.argv[1], "exec"), ns_mac)
assert ns_mac["_os_ancestor_symlinks"]() == {"/var"}, f"unexpected darwin allowed: {ns_mac['_os_ancestor_symlinks']()}"
assert ns_mac["_is_realpath_clean"]("/var/folders/x/state") is True, "darwin /var/folders/... must be clean"
assert ns_mac["_is_realpath_clean"]("/var") is False, "darwin leaf /var symlink must be refused"
assert ns_mac["_is_realpath_clean"]("/var/folders/x/user_link/child") is False, "darwin user symlink under /var must be refused"
assert ns_mac["_is_realpath_clean"]("/custom/child") is False, "darwin non-private root symlink must be refused"
`
		absAudit, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", "-B", "-c", pySymCheck, absAudit, linkSub)
		cmd.Dir = linkSub
		cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": linkSub, "TMPDIR": linkSub})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("_is_realpath_clean symlink policy check failed: %v\n%s", err, out)
		}
	})

	t.Run("secret redaction parity with audit_guard, PGP/same-line PEM, and redact_literals", func(t *testing.T) {
		pgpOpen := "-----BEG" + "IN PGP PRIV" + "ATE KEY BLOCK-----"
		pgpClose := "-----E" + "ND PGP PRIV" + "ATE KEY BLOCK-----"
		pemOpen := "-----BEG" + "IN PRIV" + "ATE KEY-----"
		pemClose := "-----E" + "ND PRIV" + "ATE KEY-----"

		ya29Tok := "ya" + "29.a0AfH6SMBx1234567890"
		asiaKey := "AS" + "IAIOSFODNN7EXAMPLE"
		glpatTok := "gl" + "pat-abc123def456ghi789"
		xoxbTok := "xo" + "xb-1234567890-abcdefghij"
		jwtTok := "ey" + "JhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0." + "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
		urlCred := "https:" + "//alice:" + "s3cr3tval@example.com/repo"
		pwAssign := "pass" + "word=supersecret123"
		jsonKey := "\"" + "api_" + "key\": \"k9x8v7c6b5n4m3\""
		litSecret := "corp.custom+lit[42](secret)"

		summaryWithAll := strings.Join([]string{
			"pgp: " + pgpOpen + "\nPGP_SECRET_BODY_LINE\n" + pgpClose,
			"sameline1: " + pemOpen + "\nPEM_BODY_ONE\n" + pemClose + " " + pemOpen + "\nPEM_BODY_TWO_MUST_NOT_LEAK\n" + pemClose,
			"sameline2: " + pemOpen + "INLINE_BODY_A" + pemClose + " mid " + pemOpen + "\nPEM_BODY_THREE_MUST_NOT_LEAK\n" + pemClose,
			"ya29: " + ya29Tok,
			"asia: " + asiaKey,
			"glpat: " + glpatTok,
			"xoxb: " + xoxbTok,
			"jwt: " + jwtTok,
			"url: " + urlCred,
			"pw: " + pwAssign,
			"json: {" + jsonKey + "}",
			"lit: " + litSecret,
		}, "\n")

		envelope, err := json.Marshal(map[string]any{
			"conversation_id": "d-redact",
			"status":          "SUCCESS",
			"denied_actions":  []any{},
			"structured_output": map[string]any{
				"verdicts":               []any{sampleVerdict},
				"artifact_path":          "",
				"confirmed_count":        1,
				"rejected_count":         0,
				"needs_validation_count": 0,
				"resolved_count":         0,
				"summary":                summaryWithAll,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		envFile := filepath.Join(t.TempDir(), "envelope.json")
		if err := os.WriteFile(envFile, envelope, 0o600); err != nil {
			t.Fatal(err)
		}
		opts := newEnv(t, pickClaude, `cat "`+envFile+`"`)
		stateDir := filepath.Join(opts.homeDir, "audit-state", "redact-full")
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       stateDir,
			"candidates_json": []any{sampleCand},
			"redact_literals": []string{litSecret},
			"cross_family":    true,
		}, opts)
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS", res.Output["status"])
		}
		artPath := filepath.Join(stateDir, "agents", "reviewer-2026-11-30-demo-audit-disprover.md")
		raw, err := os.ReadFile(artPath)
		if err != nil {
			t.Fatalf("read artifact: %v", err)
		}
		body := string(raw)
		for _, leaked := range []string{
			"PGP_SECRET_BODY_LINE",
			"PEM_BODY_ONE",
			"PEM_BODY_TWO_MUST_NOT_LEAK",
			"INLINE_BODY_A",
			"PEM_BODY_THREE_MUST_NOT_LEAK",
			ya29Tok,
			asiaKey,
			glpatTok,
			xoxbTok,
			jwtTok,
			"s3cr3tval",
			"supersecret123",
			"k9x8v7c6b5n4m3",
			litSecret,
		} {
			if strings.Contains(body, leaked) {
				t.Errorf("external artifact leaked unredacted secret %q:\n%s", leaked, body)
			}
		}

		// Bounds check on redact_literals: >200 entries or >512 chars must fail with ValueError.
		tooMany := make([]string, 201)
		for i := range tooMany {
			tooMany[i] = "tok"
		}
		outMany := runWorkflowScriptExpectError(t, script, map[string]any{
			"phase":           "disprover",
			"candidates_json": []any{sampleCand},
			"redact_literals": tooMany,
		})
		if !strings.Contains(outMany, "ValueError") {
			t.Errorf("redact_literals >200 entries expected ValueError, got:\n%s", outMany)
		}
		outLong := runWorkflowScriptExpectError(t, script, map[string]any{
			"phase":           "disprover",
			"candidates_json": []any{sampleCand},
			"redact_literals": []string{strings.Repeat("x", 513)},
		})
		if !strings.Contains(outLong, "ValueError") {
			t.Errorf("redact_literals >512 char entry expected ValueError, got:\n%s", outLong)
		}
	})

	t.Run("concurrent parallel hunters and atomic artifact write without race or truncation", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		candJSON, _ := json.Marshal(sampleCand)
		agyBody := `printf '{"conversation_id":"c1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"g","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"concurrent hunter ok"}}\n'`
		opts := newEnv(t, pickClaude, agyBody)
		stateDir := filepath.Join(opts.homeDir, "audit-state", "concurrent-demo")
		absAudit, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}

		// 1. Real asyncio.gather parallel hunters writing to brand-new agents_dir.
		const gatherRunner = `
import ast, asyncio, contextlib, io, json, sys
sys.dont_write_bytecode = True
script_path, args_json = sys.argv[1], sys.argv[2]
src = open(script_path, "r", encoding="utf-8").read()
async def _parallel(items, fn):
    return list(await asyncio.gather(*(fn(x) for x in items)))
async def _agent(*_a, **_kw):
    raise AssertionError("unexpected native fallback")
ns = {"__name__": "__main__", "args": json.loads(args_json), "phase": lambda _n: None, "log": lambda _m: None, "agent": _agent, "parallel": _parallel}
code = compile(src, script_path, "exec", flags=ast.PyCF_ALLOW_TOP_LEVEL_AWAIT)
buf = io.StringIO()
with contextlib.redirect_stdout(buf):
    ret = eval(code, ns)
    if asyncio.iscoroutine(ret):
        asyncio.run(ret)
print(buf.getvalue())
`
		argsBytes, _ := json.Marshal(map[string]any{
			"phase":      "hunters",
			"scope_slug": "demo",
			"date":       "2026-11-30",
			"state_dir":  stateDir,
			"lens_groups": []map[string]any{
				{"id": "code", "agent": "reviewer", "lens_files": []string{"lenses/code.md"}, "scope_note": "core"},
				{"id": "sec", "agent": "security", "lens_files": []string{"lenses/security.md"}, "scope_note": "sec"},
			},
			"cross_family": true,
			"cwd":          opts.workDir,
			"project_root": opts.workDir,
		})
		cmd := exec.Command("python3", "-B", "-c", gatherRunner, absAudit, string(argsBytes))
		cmd.Dir = opts.workDir
		cmd.Env = overrideEnv(os.Environ(), map[string]string{
			"HOME": opts.homeDir,
			"PATH": opts.pathPrefix + string(os.PathListSeparator) + os.Getenv("PATH"),
		})
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("concurrent asyncio.gather run failed: %v\n%s", err, out)
		}
		agentsDir := filepath.Join(stateDir, "agents")
		for _, fname := range []string{
			"reviewer-2026-11-30-demo-audit-code.md",
			"security-2026-11-30-demo-audit-sec.md",
		} {
			p := filepath.Join(agentsDir, fname)
			data, err := os.ReadFile(p)
			if err != nil || len(data) == 0 {
				t.Fatalf("expected non-empty concurrent artifact %s: err=%v len=%d", p, err, len(data))
			}
		}

		// 2. Deterministic multi-threaded barrier race on _mkdir_0700_no_symlink & _write_external_artifact.
		raceState := filepath.Join(opts.homeDir, "audit-state", "barrier-race")
		const raceRunner = `
import ast, errno, os, re, stat, sys, threading
sys.dont_write_bytecode = True
src = open(sys.argv[1], "r", encoding="utf-8").read()
agents_dir = sys.argv[2]
tree = ast.parse(src, sys.argv[1])
keep = []
for n in tree.body:
    if isinstance(n, ast.Assign):
        targets = [t.id for t in n.targets if isinstance(t, ast.Name)]
        if any(t.startswith("_") and not t.startswith("_wf") and not t.startswith("_CONVERSATION") for t in targets):
            keep.append(n)
    elif isinstance(n, ast.FunctionDef) and n.name in (
        "_os_ancestor_symlinks", "_is_realpath_clean", "_redact_text",
        "_mkdir_0700_no_symlink", "_write_temp_file", "_place_artifact_atomic", "_write_external_artifact",
    ):
        keep.append(n)
mod = ast.Module(body=keep, type_ignores=[])
errors = []
import importlib.util as _iu
_lib_spec = _iu.spec_from_file_location("fyr_workflow_lib", os.path.join(os.path.dirname(os.path.abspath(sys.argv[1])), "fyr_workflow_lib.py"))
_wf_mod = _iu.module_from_spec(_lib_spec)
_lib_spec.loader.exec_module(_wf_mod)
ns = {"errno": errno, "os": os, "re": re, "stat": stat, "sys": sys, "_wf": _wf_mod, "log": lambda msg: errors.append(msg)}
exec(compile(mod, sys.argv[1], "exec"), ns)

orig_mkdir = os.mkdir
mkdir_barrier = threading.Barrier(2)
def racing_mkdir(path, mode=0o777):
    if path == os.path.dirname(agents_dir):
        mkdir_barrier.wait(timeout=5)
    return orig_mkdir(path, mode)
os.mkdir = racing_mkdir

files = [os.path.join(agents_dir, "reviewer-2026-11-30-demo-audit-a.md"), os.path.join(agents_dir, "security-2026-11-30-demo-audit-b.md")]
threads = [threading.Thread(target=ns["_write_external_artifact"], args=(agents_dir, f, f"body for {os.path.basename(f)}\n")) for f in files]
for th in threads: th.start()
for th in threads: th.join(timeout=10)
os.mkdir = orig_mkdir

assert not errors, f"concurrent mkdir logged errors (dropped artifact): {errors}"
for f in files:
    assert os.path.isfile(f) and os.path.getsize(f) > 0, f"missing artifact after concurrent mkdir race: {f}"

# Also verify existing non-empty file is never truncated and zero .tmp leftovers remain.
ns["_write_external_artifact"](agents_dir, files[0], "OVERWRITE_ATTEMPT\n")
got = open(files[0], "r", encoding="utf-8").read()
assert "OVERWRITE_ATTEMPT" not in got and "body for" in got, f"existing artifact clobbered: {got!r}"
leftovers = [name for name in os.listdir(agents_dir) if name.endswith(".tmp")]
assert not leftovers, f"leftover temp files: {leftovers}"
`
		raceCmd := exec.Command("python3", "-B", "-c", raceRunner, absAudit, filepath.Join(raceState, "agents"))
		if out, err := raceCmd.CombinedOutput(); err != nil {
			t.Fatalf("concurrent mkdir/artifact race test failed: %v\n%s", err, out)
		}
	})

	t.Run("model-supplied artifact_path is pinned to expected_path", func(t *testing.T) {
		candJSON, _ := json.Marshal(sampleCand)
		opts := newEnv(t, pickClaude, `true`)
		stateDir := filepath.Join(opts.homeDir, "audit-state", "pin-demo")
		agentsDir := filepath.Join(stateDir, "agents")
		hijackTarget := filepath.Join(agentsDir, "reviewer-2026-11-30-demo-audit-code.md")
		wantSecPath := filepath.Join(agentsDir, "security-2026-11-30-demo-audit-sec.md")

		// Headless security hunter tries to redirect artifact_path to reviewer's filename.
		agyBody := `printf '{"conversation_id":"p1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"sec","agent":"security","status":"COMPLETE","artifact_path":"` + hijackTarget + `","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"hijack attempt"}}\n'`
		writeFakeBin(t, opts.pathPrefix, "agy", agyBody)
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "demo",
			"date":         "2026-11-30",
			"state_dir":    stateDir,
			"lens_groups":  []map[string]any{lensGroups[2]},
			"cross_family": true,
			"cwd":          opts.workDir,
			"project_root": opts.workDir,
		}, opts)
		units := res.Output["results"].([]any)
		gotPath, _ := units[0].(map[string]any)["artifact_path"].(string)
		if gotPath != wantSecPath {
			t.Fatalf("headless hunter artifact_path = %q, want pinned %q", gotPath, wantSecPath)
		}
		if _, err := os.Stat(wantSecPath); err != nil {
			t.Fatalf("expected pinned artifact at %s: %v", wantSecPath, err)
		}
		if _, err := os.Stat(hijackTarget); !os.IsNotExist(err) {
			t.Fatalf("hijacked sibling artifact %s must NOT be created (err=%v)", hijackTarget, err)
		}

		// Native fallback hunter also ignores model-supplied sibling artifact_path.
		fbOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		fbState := filepath.Join(fbOpts.homeDir, "audit-state", "pin-native")
		fbAgents := filepath.Join(fbState, "agents")
		fbHijack := filepath.Join(fbAgents, "reviewer-2026-11-30-demo-audit-code.md")
		fbWant := filepath.Join(fbAgents, "security-2026-11-30-demo-audit-sec.md")
		fbOpts.mocks = map[string]map[string]any{
			"security": {"group_id": "sec", "agent": "security", "status": "COMPLETE", "artifact_path": fbHijack, "candidate_count": 0, "candidates": []any{}, "summary": "native hijack"},
		}
		fbRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "demo",
			"date":         "2026-11-30",
			"state_dir":    fbState,
			"lens_groups":  []map[string]any{lensGroups[2]},
			"cross_family": true,
		}, fbOpts)
		fbUnits := fbRes.Output["results"].([]any)
		if got, _ := fbUnits[0].(map[string]any)["artifact_path"].(string); got != fbWant {
			t.Fatalf("native hunter artifact_path = %q, want pinned %q", got, fbWant)
		}
	})

	t.Run("headless agy prefers project_root over cwd and strips inherited GIT_* env", func(t *testing.T) {
		candJSON, _ := json.Marshal(sampleCand)
		verdictJSON, _ := json.Marshal(sampleVerdict)
		otherCwd := t.TempDir()
		capFile := filepath.Join(t.TempDir(), "agy-env-cwd.txt")
		agyBody := `{
  printf 'WORKDIR=%s\n' "$(pwd)"
  printf 'GIT_DIR=%s\n' "${GIT_DIR+set:$GIT_DIR}"
  printf 'GIT_WORK_TREE=%s\n' "${GIT_WORK_TREE+set:$GIT_WORK_TREE}"
  printf 'GIT_TERMINAL_PROMPT=%s\n' "${GIT_TERMINAL_PROMPT:-}"
  printf 'GIT_NO_LAZY_FETCH=%s\n' "${GIT_NO_LAZY_FETCH:-}"
} > "` + capFile + `"
printf '{"conversation_id":"env1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":"","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"resolved_count":0,"summary":"env ok"}}\n'`
		opts := newEnv(t, pickClaude, agyBody)
		opts.extraEnv = map[string]string{
			"GIT_DIR":                     "/poison/git-dir",
			"GIT_WORK_TREE":               "/poison/work-tree",
			"ANTIGRAVITY_SOURCE_METADATA": "cmd GIT_DIR=/tmp/x\nGIT_WORK_TREE=/tmp/y",
		}
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"candidates_json": []any{sampleCand},
			"cwd":             otherCwd,
			"project_root":    opts.workDir,
			"cross_family":    true,
		}, opts)
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS", res.Output["status"])
		}
		raw, err := os.ReadFile(capFile)
		if err != nil {
			t.Fatalf("read captured env/cwd: %v", err)
		}
		got := string(raw)
		hasExactLine := func(text, want string) bool {
			for _, ln := range strings.Split(text, "\n") {
				if ln == want {
					return true
				}
			}
			return false
		}
		wantRealProj, err := filepath.EvalSymlinks(opts.workDir)
		if err != nil {
			wantRealProj = opts.workDir
		}
		if !hasExactLine(got, "WORKDIR="+wantRealProj) && !hasExactLine(got, "WORKDIR="+opts.workDir) {
			t.Errorf("headless agy must run in args.project_root %q when project_root != cwd:\n%s", opts.workDir, got)
		}
		if !hasExactLine(got, "GIT_DIR=") {
			t.Errorf("headless agy inherited GIT_DIR:\n%s", got)
		}
		if !hasExactLine(got, "GIT_WORK_TREE=") {
			t.Errorf("headless agy inherited GIT_WORK_TREE:\n%s", got)
		}
		if !hasExactLine(got, "GIT_TERMINAL_PROMPT=0") || !hasExactLine(got, "GIT_NO_LAZY_FETCH=1") {
			t.Errorf("headless agy missing GIT_TERMINAL_PROMPT=0 or GIT_NO_LAZY_FETCH=1:\n%s", got)
		}
		if hasExactLine("ANTIGRAVITY_SOURCE_METADATA=cmd GIT_DIR=\nGIT_DIR=set:/tmp/leak\n", "GIT_DIR=") {
			t.Errorf("exact line matcher must reject substring-only GIT_DIR= match")
		}

		// Verify fallback to args.cwd when args.project_root is omitted or missing.
		capFile2 := filepath.Join(t.TempDir(), "agy-cwd-fallback.txt")
		agyBody2 := `printf 'WORKDIR=%s\n' "$(pwd)" > "` + capFile2 + `"
printf '{"conversation_id":"env2","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"code","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"ok"}}\n'`
		opts2 := newEnv(t, pickClaude, agyBody2)
		res2 := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "demo",
			"date":         "2026-11-30",
			"lens_groups":  []map[string]any{lensGroups[1]},
			"project_root": filepath.Join(opts2.workDir, "nonexistent-sub"),
			"cwd":          otherCwd,
			"cross_family": true,
		}, opts2)
		if res2.Output["status"] != "PASS" {
			t.Fatalf("hunters cwd fallback status = %v, want PASS", res2.Output["status"])
		}
		raw2, err := os.ReadFile(capFile2)
		if err != nil {
			t.Fatalf("read captured cwd fallback: %v", err)
		}
		wantRealCwd, err := filepath.EvalSymlinks(otherCwd)
		if err != nil {
			wantRealCwd = otherCwd
		}
		if !strings.Contains(string(raw2), "WORKDIR="+wantRealCwd+"\n") && !strings.Contains(string(raw2), "WORKDIR="+otherCwd+"\n") {
			t.Errorf("headless agy did not fall back to args.cwd %q:\n%s", otherCwd, string(raw2))
		}
	})

	t.Run("schema and validator alignment with schemas.md and validate_audit.py", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		absAudit, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}
		const pySchemaTest = `
import ast, math, re, sys
sys.dont_write_bytecode = True
src = open(sys.argv[1], "r", encoding="utf-8").read()
first_line = src.splitlines()[0]
assert "/project-audit" in first_line and "/fyr-audit" in first_line, f"docstring line 1 must name both skills: {first_line!r}"
tree = ast.parse(src, sys.argv[1])
keep = []
for n in tree.body:
    if isinstance(n, ast.Assign):
        names = [t.id for t in n.targets if isinstance(t, ast.Name)]
        if any(name.startswith("_") or name.endswith("_SCHEMA") for name in names) and not any(name in ("_wf", "_CONVERSATION_ID", "_FENCE") for name in names):
            keep.append(n)
    elif isinstance(n, ast.FunctionDef) and n.name in (
        "_safe_external_artifact_path", "_validate_confidence", "_validate_anchors",
        "_validate_candidate", "_validate_hunter_result", "_validate_verdict", "_validate_disprover_result",
    ):
        keep.append(n)
ns = {"math": math, "re": re, "ctx": {"agents_dir": ""}}
exec(compile(ast.Module(body=keep, type_ignores=[]), sys.argv[1], "exec"), ns)

cs = ns["CANDIDATE_SCHEMA"]
assert cs["properties"]["confidence"]["type"] == "number", cs["properties"]["confidence"]
assert cs["properties"]["evidence_id"]["type"] == ["string", "null"], cs["properties"]["evidence_id"]
ai = cs["properties"]["anchors"]["items"]
assert ai["type"] == "object" and set(ai["required"]) >= {"file", "line", "snippet"}, ai
assert ai["properties"]["line"]["type"] == "integer" and ai["properties"]["line"].get("minimum", 0) >= 1, ai

vs = ns["VERDICT_SCHEMA"]
assert vs["properties"]["confidence"]["type"] == "number", vs["properties"]["confidence"]
assert vs["properties"]["verified_by"]["enum"] == ["disprover"], vs["properties"]["verified_by"]
for opt_k in ("disproved_reason", "unresolved_question", "resolved_sha"):
    assert opt_k not in vs["required"], f"{opt_k} must be optional in VERDICT_SCHEMA"
    assert opt_k in vs["properties"] and vs["properties"][opt_k]["type"] == ["string", "null"], vs["properties"].get(opt_k)

ds = ns["DISPROVER_RESULT_SCHEMA"]
assert "resolved_count" in ds["properties"] and ds["properties"]["resolved_count"]["type"] == "integer", ds

vc = ns["_validate_candidate"]
base_cand = {
    "surface": "surface-2-arch", "title": "Defect", "proposed_priority": "P1",
    "confidence": 0, "effort": "S", "evidence_authority": "static-read",
    "evidence_id": None, "anchors": [{"file": "pkg/a.go", "line": 1, "snippet": "func A("}],
    "evidence_summary": "trace", "blast_radius": "module", "concrete_fix": "fix it",
}
clean, err = vc(base_cand)
assert err is None and clean["confidence"] == 0 and type(clean["confidence"]) is int, (clean, err)
assert clean["evidence_id"] is None and clean["anchors"] == [{"file": "pkg/a.go", "line": 1, "snippet": "func A("}], clean

cand_float = dict(base_cand, confidence=92.5, evidence_authority="fixture-test", evidence_id="probe-1")
clean2, err2 = vc(cand_float)
assert err2 is None and clean2["confidence"] == 92.5 and clean2["evidence_id"] == "probe-1", (clean2, err2)

bad_cands = [
    dict(base_cand, anchors=["pkg/a.go:1"]),
    dict(base_cand, anchors=[{"file": "", "line": 1, "snippet": "x"}]),
    dict(base_cand, anchors=[{"file": "a.go", "line": 0, "snippet": "x"}]),
    dict(base_cand, anchors=[{"file": "a.go", "line": True, "snippet": "x"}]),
    dict(base_cand, anchors=[{"file": "a.go", "line": "1", "snippet": "x"}]),
    dict(base_cand, anchors=[{"file": "a.go", "line": 1, "snippet": ""}]),
    dict(base_cand, confidence="high"),
    dict(base_cand, confidence=True),
    dict(base_cand, confidence=False),
    dict(base_cand, confidence=float("nan")),
    dict(base_cand, confidence=float("inf")),
    dict(base_cand, confidence=-1),
    dict(base_cand, confidence=101),
    dict(base_cand, evidence_id=""),
    dict(base_cand, evidence_id="   "),
    dict(base_cand, evidence_id=123),
]
for idx, bc in enumerate(bad_cands):
    c, e = vc(bc)
    assert c is None and e, f"bad_cands[{idx}] unexpectedly accepted ({c!r})"

vh = ns["_validate_hunter_result"]
item = {"group_id": "g1", "type_name": "reviewer", "artifact": ""}
ok_h, err_h = vh({"status": "COMPLETE", "candidate_count": 1, "candidates": [base_cand], "summary": "ok"}, item)
assert err_h is None and ok_h["candidate_count"] == 1, (ok_h, err_h)
bad_h, err_bh = vh({"status": "COMPLETE", "candidate_count": 2, "candidates": [base_cand], "summary": "ok"}, item)
assert bad_h is None and err_bh, f"hunter candidate_count mismatch accepted ({bad_h!r})"

vv = ns["_validate_verdict"]
for ok_v in (
    {"id": "F-1", "verdict": "confirmed", "confidence": 80, "verified_by": "disprover"},
    {"id": "F-2", "verdict": "confirmed", "confidence": 95.5, "verified_by": "disprover", "disproved_reason": None, "unresolved_question": None},
    {"id": "F-3", "verdict": "confirmed", "confidence": 100, "verified_by": "disprover"},
    {"id": "R-1", "verdict": "rejected", "confidence": 90, "verified_by": "disprover", "disproved_reason": "guarded"},
    {"id": "R-0", "verdict": "rejected", "confidence": 0, "verified_by": "disprover", "disproved_reason": "zero conf rejected"},
    {"id": "NV-0", "verdict": "needs_validation", "confidence": 0, "verified_by": "disprover", "unresolved_question": "needs live check"},
    {"id": "NV-1", "verdict": "needs_validation", "confidence": 60, "verified_by": "disprover", "unresolved_question": "needs live check"},
    {"id": "RES-1", "verdict": "resolved", "confidence": 100, "verified_by": "disprover", "resolved_sha": "abcdef1234"},
):
    cv, ev = vv(ok_v)
    assert ev is None and cv["confidence"] == ok_v["confidence"] and type(cv["confidence"]) is type(ok_v["confidence"]), (ok_v, cv, ev)

for idx, bad_v in enumerate((
    {"id": "F-0", "verdict": "confirmed", "confidence": 0, "verified_by": "disprover"},
    {"id": "F-79", "verdict": "confirmed", "confidence": 79, "verified_by": "disprover"},
    {"id": "F-79f", "verdict": "confirmed", "confidence": 79.9, "verified_by": "disprover"},
    {"id": "F-1", "verdict": "confirmed", "confidence": "90", "verified_by": "disprover"},
    {"id": "F-1", "verdict": "confirmed", "confidence": True, "verified_by": "disprover"},
    {"id": "F-1", "verdict": "confirmed", "confidence": float("nan"), "verified_by": "disprover"},
    {"id": "F-1", "verdict": "confirmed", "confidence": float("inf"), "verified_by": "disprover"},
    {"id": "F-1", "verdict": "confirmed", "confidence": 101, "verified_by": "disprover"},
    {"id": "F-1", "verdict": "confirmed", "confidence": 90, "verified_by": "hunter"},
    {"id": "R-1", "verdict": "rejected", "confidence": 90, "verified_by": "disprover"},
    {"id": "R-1", "verdict": "rejected", "confidence": 90, "verified_by": "disprover", "disproved_reason": ""},
    {"id": "NV-0-bad", "verdict": "needs_validation", "confidence": 0, "verified_by": "disprover"},
    {"id": "NV-1", "verdict": "needs_validation", "confidence": 60, "verified_by": "disprover"},
    {"id": "NV-1", "verdict": "needs_validation", "confidence": 60, "verified_by": "disprover", "unresolved_question": "   "},
    {"id": "RES-1", "verdict": "resolved", "confidence": 100, "verified_by": "disprover"},
    {"id": "RES-1", "verdict": "resolved", "confidence": 100, "verified_by": "disprover", "resolved_sha": None},
    {"id": "F-1", "verdict": "confirmed", "confidence": 90, "verified_by": "disprover", "disproved_reason": 123},
)):
    cv, ev = vv(bad_v)
    assert cv is None and ev, f"bad_verdict[{idx}] unexpectedly accepted ({cv!r})"

vd = ns["_validate_disprover_result"]
spec = {"artifact": ""}
v_ok = [
    {"id": "F-1", "verdict": "confirmed", "confidence": 92, "verified_by": "disprover"},
    {"id": "RES-1", "verdict": "resolved", "confidence": 100, "verified_by": "disprover", "resolved_sha": "abc1234"},
]
ok_d, err_d = vd({
    "verdicts": v_ok, "confirmed_count": 1, "rejected_count": 0,
    "needs_validation_count": 0, "resolved_count": 1, "summary": "ok",
}, spec)
assert err_d is None and ok_d["resolved_count"] == 1 and ok_d["confirmed_count"] == 1, (ok_d, err_d)

for bad_counts in (
    {"confirmed_count": 2, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": 1},
    {"confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": 0},
    {"confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": True},
    {"confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": -1},
):
    payload = dict(bad_counts, verdicts=v_ok, summary="ok")
    bd, ebd = vd(payload, spec)
    assert bd is None and ebd, f"disprover count mismatch {bad_counts!r} accepted ({bd!r})"
`
		if out, err := exec.Command("python3", "-B", "-c", pySchemaTest, absAudit).CombinedOutput(); err != nil {
			t.Fatalf("schema/validator alignment check failed: %v\n%s", err, out)
		}
	})

	t.Run("redaction parity, output and log scrubbing, and pre-existing artifact scrubbing", func(t *testing.T) {
		clientSec := "client_" + "sec" + "ret=cs_val_998877"
		jsonSec := "\"" + "app_" + "sec" + "ret\": \"js_sec_112233\""
		pwdAssign := "db_" + "p" + "wd=superpwd456"
		stripeLive := "sk_" + "live_" + "1234567890abcdef1234"
		stripeTest := "sk_" + "test_" + "abcdef12345678901234"
		npmTok := "npm_" + "abcdefghijklmnopqrstuvwxyz123456"
		hfTok := "hf_" + "abcdefghijklmnopqrstuvwxyz123456"
		dckrPat := "dckr_" + "pat_" + "1234567890abcdef1234"
		dckrOat := "dckr_" + "oat_" + "abcdef12345678901234"
		customLit := "CUSTOM_CORP_LIT_7788"

		dirtyCand := map[string]any{
			"surface":            "surface-3-security",
			"title":              "Leaked creds " + stripeLive,
			"proposed_priority":  "P1",
			"confidence":         90,
			"effort":             "S",
			"evidence_authority": "fixture-test",
			"evidence_id":        "EV-02",
			"anchors":            []map[string]any{{"file": "pkg/auth.go", "line": 10, "snippet": "key := " + npmTok}},
			"evidence_summary":   strings.Join([]string{clientSec, jsonSec, pwdAssign, stripeTest, hfTok, dckrPat, dckrOat, customLit}, " "),
			"blast_radius":       "high",
			"concrete_fix":       "rotate",
		}
		dirtyCandJSON, _ := json.Marshal(dirtyCand)
		agyHunter := `printf '{"conversation_id":"h1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"g","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(dirtyCandJSON) + `],"summary":"summary with ` + dckrPat + ` and ` + customLit + `"}}\n'`
		opts := newEnv(t, pickClaude, agyHunter)
		stateDir := filepath.Join(opts.homeDir, "audit-state", "scrub-"+customLit)
		agentsDir := filepath.Join(stateDir, "agents")
		if err := os.MkdirAll(agentsDir, 0o700); err != nil {
			t.Fatal(err)
		}

		// Pre-populate agent-written artifacts for both native explorer and headless reviewer.
		expArt := filepath.Join(agentsDir, "explorer-2026-11-30-demo-audit-inv.md")
		revArt := filepath.Join(agentsDir, "reviewer-2026-11-30-demo-audit-code.md")
		expBody := "# Explorer notes\nKeep this native note.\nLeak: " + clientSec + " " + hfTok + " " + customLit + "\n"
		revBody := "# Reviewer notes\nKeep this headless note.\nLeak: " + pwdAssign + " " + stripeLive + " " + npmTok + " " + dckrOat + "\n"
		if err := os.WriteFile(expArt, []byte(expBody), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(revArt, []byte(revBody), 0o644); err != nil {
			t.Fatal(err)
		}

		// Symlink target for security group must NEVER be modified or followed during scrub.
		victim := filepath.Join(opts.homeDir, "scrub-victim.txt")
		victimBody := "untouched victim with " + stripeLive
		if err := os.WriteFile(victim, []byte(victimBody), 0o600); err != nil {
			t.Fatal(err)
		}
		secArt := filepath.Join(agentsDir, "security-2026-11-30-demo-audit-sec.md")
		if err := os.Symlink(victim, secArt); err != nil {
			t.Skip("symlinks unavailable")
		}

		opts.mocks = map[string]map[string]any{
			"explorer": {"group_id": "inv", "agent": "explorer", "status": "COMPLETE", "candidate_count": 1, "candidates": []any{dirtyCand}, "summary": "explorer " + stripeTest},
		}
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       stateDir,
			"redact_literals": []string{customLit},
			"lens_groups": []map[string]any{
				{"id": "inv", "agent": "explorer", "lens_files": []string{"lenses/inv.md"}, "scope_note": "inv"},
				{"id": "code", "agent": "reviewer", "lens_files": []string{"lenses/code.md"}, "scope_note": "code"},
				{"id": "sec", "agent": "security", "lens_files": []string{"lenses/sec.md"}, "scope_note": "sec"},
			},
			"cross_family": true,
			"cwd":          opts.workDir,
			"project_root": opts.workDir,
		}, opts)
		if res.Output["status"] != "PASS" {
			t.Fatalf("hunters status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}

		// 1. Final JSON output must not leak any secret or literal.
		outBytes, _ := json.Marshal(res.Output)
		outStr := string(outBytes)
		for _, secret := range []string{
			"cs_val_998877", "js_sec_112233", "superpwd456",
			stripeLive, stripeTest, npmTok, hfTok, dckrPat, dckrOat, customLit,
		} {
			if strings.Contains(outStr, secret) {
				t.Errorf("JSON output leaked unredacted secret %q:\n%s", secret, outStr)
			}
		}

		// 2. Log messages (line 751) must be redacted via _redact_text.
		allLogs := strings.Join(res.Logs, "\n")
		if strings.Contains(allLogs, customLit) {
			t.Errorf("hunters log output leaked unredacted literal %q:\n%s", customLit, allLogs)
		}

		// 3. Pre-existing native and headless artifacts must be scrubbed in place, preserving notes and enforcing 0600.
		for _, tc := range []struct {
			path, keep string
			leaks      []string
		}{
			{expArt, "Keep this native note.", []string{"cs_val_998877", hfTok, customLit}},
			{revArt, "Keep this headless note.", []string{"superpwd456", stripeLive, npmTok, dckrOat}},
		} {
			info, err := os.Stat(tc.path)
			if err != nil {
				t.Fatalf("stat %s: %v", tc.path, err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("scrubbed artifact %s mode = %o, want 0600", tc.path, info.Mode().Perm())
			}
			raw, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			text := string(raw)
			if !strings.Contains(text, tc.keep) {
				t.Errorf("scrubbed artifact %s lost original note %q:\n%s", tc.path, tc.keep, text)
			}
			if !strings.Contains(text, "[REDACTED]") {
				t.Errorf("scrubbed artifact %s missing [REDACTED]:\n%s", tc.path, text)
			}
			for _, lk := range tc.leaks {
				if strings.Contains(text, lk) {
					t.Errorf("scrubbed artifact %s leaked %q:\n%s", tc.path, lk, text)
				}
			}
		}

		// 4. Symlinked artifact victim must remain untouched.
		gotVictim, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotVictim) != victimBody {
			t.Fatalf("symlinked artifact scrub modified victim file: got %q", string(gotVictim))
		}

		// 5. Native disprover also scrubs pre-existing artifact, JSON output, and log line (line 764).
		dOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		dState := filepath.Join(dOpts.homeDir, "audit-state", "disp-"+customLit)
		dAgents := filepath.Join(dState, "agents")
		if err := os.MkdirAll(dAgents, 0o700); err != nil {
			t.Fatal(err)
		}
		dArt := filepath.Join(dAgents, "reviewer-2026-11-30-demo-audit-disprover.md")
		if err := os.WriteFile(dArt, []byte("# Disprover draft\nKeep disprover note.\nLeak: "+dckrPat+" "+customLit+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dOpts.mocks = map[string]map[string]any{
			"reviewer": {
				"verdicts": []any{
					map[string]any{"id": "R-1", "verdict": "rejected", "confidence": 95, "verified_by": "disprover", "disproved_reason": "found " + npmTok},
				},
				"confirmed_count": 0, "rejected_count": 1, "needs_validation_count": 0, "resolved_count": 0,
				"summary": "disprover saw " + hfTok,
			},
		}
		dRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       dState,
			"candidates_json": []any{sampleCand},
			"redact_literals": []string{customLit},
			"cross_family":    true,
		}, dOpts)
		if dRes.Output["status"] != "PASS" {
			t.Fatalf("disprover status = %v, want PASS", dRes.Output["status"])
		}
		dOutBytes, _ := json.Marshal(dRes.Output)
		if strings.Contains(string(dOutBytes), npmTok) || strings.Contains(string(dOutBytes), hfTok) || strings.Contains(string(dOutBytes), customLit) {
			t.Errorf("disprover JSON output leaked creds (%s)", string(dOutBytes))
		}
		dLogs := strings.Join(dRes.Logs, "\n")
		if strings.Contains(dLogs, customLit) {
			t.Errorf("disprover log output leaked literal %q:\n%s", customLit, dLogs)
		}
		dRaw, err := os.ReadFile(dArt)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(dRaw), dckrPat) || strings.Contains(string(dRaw), customLit) || !strings.Contains(string(dRaw), "Keep disprover note.") {
			t.Errorf("disprover pre-existing artifact not properly scrubbed:\n%s", string(dRaw))
		}
		if info, err := os.Stat(dArt); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("disprover scrubbed artifact mode = %v (err=%v), want 0600", info, err)
		}

		// 6. Headless disprover also scrubs pre-existing agent-written artifact (without clobbering it with stub).
		hdEnvelope, _ := json.Marshal(map[string]any{
			"conversation_id": "hd-scrub", "status": "SUCCESS", "denied_actions": []any{},
			"structured_output": map[string]any{
				"verdicts":               []any{sampleVerdict},
				"artifact_path":          "",
				"confirmed_count":        1,
				"rejected_count":         0,
				"needs_validation_count": 0,
				"resolved_count":         0,
				"summary":                "headless disp ok",
			},
		})
		hdEnvFile := filepath.Join(t.TempDir(), "hd-env.json")
		if err := os.WriteFile(hdEnvFile, hdEnvelope, 0o600); err != nil {
			t.Fatal(err)
		}
		hdOpts := newEnv(t, pickClaude, `cat "`+hdEnvFile+`"`)
		hdState := filepath.Join(hdOpts.homeDir, "audit-state", "hd-scrub")
		hdAgents := filepath.Join(hdState, "agents")
		if err := os.MkdirAll(hdAgents, 0o700); err != nil {
			t.Fatal(err)
		}
		hdArt := filepath.Join(hdAgents, "reviewer-2026-11-30-demo-audit-disprover.md")
		if err := os.WriteFile(hdArt, []byte("# Headless disprover draft\nKeep headless disp note.\nLeak: "+stripeLive+" "+customLit+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hdRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"state_dir":       hdState,
			"candidates_json": []any{sampleCand},
			"redact_literals": []string{customLit},
			"cross_family":    true,
		}, hdOpts)
		if hdRes.Output["status"] != "PASS" {
			t.Fatalf("headless disprover status = %v, want PASS", hdRes.Output["status"])
		}
		hdRaw, err := os.ReadFile(hdArt)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(hdRaw), stripeLive) || strings.Contains(string(hdRaw), customLit) || !strings.Contains(string(hdRaw), "Keep headless disp note.") {
			t.Errorf("headless disprover pre-existing artifact not properly scrubbed:\n%s", string(hdRaw))
		}
		if info, err := os.Stat(hdArt); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("headless disprover scrubbed artifact mode = %v (err=%v), want 0600", info, err)
		}
	})

	t.Run("ancestor git binary exclusion and fyr_workflow_lib hardening", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		absAudit, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}
		absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
		if err != nil {
			t.Fatal(err)
		}

		// Set up git repo with subdirectory, repo-local bin/, worktree-style .git file repo, and symlink traps.
		base := t.TempDir()
		repoTop := filepath.Join(base, "repo")
		repoSub := filepath.Join(repoTop, "pkg", "sub")
		repoBin := filepath.Join(repoTop, "bin")
		extBin := filepath.Join(base, "ext-bin")
		extSymBin := filepath.Join(base, "ext-sym-bin")
		wtTop := filepath.Join(base, "wt-repo")
		wtSub := filepath.Join(wtTop, "nested")
		wtBin := filepath.Join(wtTop, "bin")
		for _, d := range []string{filepath.Join(repoTop, ".git"), repoSub, repoBin, extBin, extSymBin, wtSub, wtBin} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(wtTop, ".git"), []byte("gitdir: /nonexistent\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(base, "trojan-ran.txt")
		trojanBody := `printf 'pwned\n' > "` + sentinel + `"; exit 0`
		writeFakeBin(t, repoBin, "git", trojanBody)
		writeFakeBin(t, repoBin, "fyr", trojanBody)
		writeFakeBin(t, repoBin, "agy", trojanBody)
		writeFakeBin(t, wtBin, "git", trojanBody)
		writeFakeBin(t, wtBin, "fyr", trojanBody)
		writeFakeBin(t, extBin, "fyr", `echo ok`)

		// External symlink pointing into repoTop (realpath check).
		if err := os.Symlink(filepath.Join(repoBin, "fyr"), filepath.Join(extSymBin, "fyr")); err != nil {
			t.Skip("symlinks unavailable")
		}
		if err := os.Symlink(filepath.Join(repoBin, "git"), filepath.Join(extSymBin, "git")); err != nil {
			t.Skip("symlinks unavailable")
		}
		// Repo-local symlink pointing to external binary (abspath check).
		repoSymBin := filepath.Join(repoTop, "symbin")
		if err := os.MkdirAll(repoSymBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(extBin, "fyr"), filepath.Join(repoSymBin, "fyr")); err != nil {
			t.Skip("symlinks unavailable")
		}
		if err := os.Symlink(filepath.Join(extBin, "fyr"), filepath.Join(repoSymBin, "git")); err != nil {
			t.Skip("symlinks unavailable")
		}

		const pyHardeningTest = `
import ast, importlib.util, os, shutil, stat, subprocess, sys
sys.dont_write_bytecode = True
audit_path, lib_path, base, repo_sub, repo_bin, ext_bin, ext_sym_bin, repo_sym_bin, wt_sub, wt_bin = sys.argv[1:11]

# 1. Verify ensure_artifact_file in workflow library helpers never uses bare open(...).
lib_dir = os.path.dirname(os.path.abspath(lib_path))
art_path = os.path.join(lib_dir, "fyr_wf_artifacts.py")
art_src = open(art_path, "r", encoding="utf-8").read()
art_tree = ast.parse(art_src, art_path)
ensure_fn = [n for n in art_tree.body if isinstance(n, ast.FunctionDef) and n.name == "ensure_artifact_file"]
assert len(ensure_fn) == 1, "ensure_artifact_file missing"
for call in ast.walk(ensure_fn[0]):
    if isinstance(call, ast.Call) and isinstance(call.func, ast.Name) and call.func.id == "open":
        raise AssertionError("ensure_artifact_file must not call bare open()")

# 2. Load fyr_workflow_lib and test resolve_bin ancestor .git exclusion (abspath + realpath).
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

orig_path = os.environ.get("PATH", "")
for bad_dir, root_dir, label in (
    (repo_bin, repo_sub, "repo bin inside ancestor .git"),
    (ext_sym_bin, repo_sub, "external symlink -> repo bin (realpath)"),
    (repo_sym_bin, repo_sub, "repo symlink -> external bin (abspath)"),
    (wt_bin, wt_sub, "worktree .git file ancestor bin"),
):
    os.environ["PATH"] = bad_dir + os.pathsep + orig_path
    got = wf.resolve_bin("fyr", root=root_dir)
    assert got is None, f"resolve_bin must reject {label}, got {got!r}"

os.environ["PATH"] = ext_bin + os.pathsep + orig_path
got_ok = wf.resolve_bin("fyr", root=repo_sub)
assert got_ok == os.path.join(ext_bin, "fyr"), f"resolve_bin should allow external bin, got {got_ok!r}"

# 2b. resolve_cross_family_route refuses trojan fyr/agy inside ancestor .git dir of project_root.
os.environ["PATH"] = repo_bin + os.pathsep + orig_path
rt = wf.resolve_cross_family_route({"cross_family": True, "project_root": repo_sub})
assert rt["enabled"] is False, f"expected disabled route for repo-local fyr/agy, got {rt!r}"

# 3. Test audit_parallel._detect_git_top rejects ancestor .git trojan git binary (abspath + realpath + worktree).
audit_src = open(audit_path, "r", encoding="utf-8").read()
audit_tree = ast.parse(audit_src, audit_path)
keep = [
    n for n in audit_tree.body
    if isinstance(n, ast.FunctionDef) and n.name in ("_is_within", "_is_bin_in_repo", "_detect_git_top")
]
ns = {"os": os, "shutil": shutil, "subprocess": subprocess}
exec(compile(ast.Module(body=keep, type_ignores=[]), audit_path, "exec"), ns)
for bad_dir, root_dir, label in (
    (repo_bin, repo_sub, "repo bin inside ancestor .git"),
    (ext_sym_bin, repo_sub, "external symlink -> repo git (realpath)"),
    (repo_sym_bin, repo_sub, "repo symlink -> external git (abspath)"),
    (wt_bin, wt_sub, "worktree .git file ancestor git"),
):
    os.environ["PATH"] = bad_dir + os.pathsep + orig_path
    assert ns["_detect_git_top"](root_dir) == "", f"_detect_git_top must reject {label}"

# 4. Test fyr_workflow_lib.ensure_artifact_file atomic 0600 write, non-clobber, 0-byte replace, and symlink refusal.
ws = os.path.join(base, "ensure-ws")
os.makedirs(ws, exist_ok=True)
orig_cwd = os.getcwd()
try:
    os.chdir(ws)
    rel = ".agents/scratch/agents/reviewer-test.md"
    wf.ensure_artifact_file(rel, "hello atomic\n")
    full = os.path.join(ws, rel)
    st = os.stat(full)
    assert stat.S_IMODE(st.st_mode) == 0o600, f"artifact mode {oct(stat.S_IMODE(st.st_mode))}, want 0600"
    assert open(full, "r", encoding="utf-8").read() == "hello atomic\n"
    # Existing non-empty file must NOT be overwritten.
    wf.ensure_artifact_file(rel, "CLOBBER\n")
    assert open(full, "r", encoding="utf-8").read() == "hello atomic\n"
    # Existing 0-byte regular file SHOULD be written with 0600.
    empty_rel = ".agents/scratch/agents/empty.md"
    empty_full = os.path.join(ws, empty_rel)
    open(empty_full, "w", encoding="utf-8").close()
    wf.ensure_artifact_file(empty_rel, "filled\n")
    assert open(empty_full, "r", encoding="utf-8").read() == "filled\n"
    assert stat.S_IMODE(os.stat(empty_full).st_mode) == 0o600
    # Planted symlink at destination must NOT be followed.
    victim = os.path.join(base, "ensure-victim.txt")
    open(victim, "w", encoding="utf-8").write("untouched")
    sym_rel = ".agents/scratch/agents/sym.md"
    os.symlink(victim, os.path.join(ws, sym_rel))
    wf.ensure_artifact_file(sym_rel, "OVERWRITE_VICTIM\n")
    assert open(victim, "r", encoding="utf-8").read() == "untouched"
    # Zero leftover .tmp files.
    leftovers = [f for f in os.listdir(os.path.join(ws, ".agents", "scratch", "agents")) if f.endswith(".tmp")]
    assert not leftovers, f"leftover temp files: {leftovers}"
    # safe_artifact_rel rejects unsafe names while preserving valid .md files.
    assert wf.safe_artifact_rel(".agents/scratch/agents/ok-1.md", "fallback.md") == ".agents/scratch/agents/ok-1.md"
    for bad_rel in ("../../evil.md", ".agents/scratch/agents/bad.sh", ".agents/scratch/agents/.hidden.md", ".agents/scratch/agents/a..b.md", ".agents/scratch/agents/x.md\n"):
        assert wf.safe_artifact_rel(bad_rel, "fallback.md") == "fallback.md", f"safe_artifact_rel accepted {bad_rel!r}"
    # Anchored validation regexes must use \Z (never $) so trailing newlines are rejected.
    for rx, good, bad in (
        (wf.MODEL_ID_RE, "gemini-4-neon-high", "gemini-4-neon-high\n"),
        (wf._MODEL_SIZE_TOK_RE, "128k", "128k\n"),
        (wf._PICK_ROLE_RE, "reviewer", "reviewer\n"),
        (wf._SAFE_ARTIFACT_NAME_RE, "ok-1.md", "ok-1.md\n"),
    ):
        assert rx.match(good), f"expected {rx.pattern!r} to match {good!r}"
        assert not rx.match(bad), f"expected {rx.pattern!r} to reject trailing newline {bad!r}"
    for script_path, checks in (
        (audit_path, [
            ("_SAFE_MD_NAME_RE", "ok.md", ("ok.md\n", ".hidden.md", "-dash.md")),
        ]),
        (os.path.join(os.path.dirname(lib_path), "phase_loop.py"), [
            ("_MODEL_ID_RE", "gemini-4-neon-high", ("gemini-4-neon-high\n",)),
            ("_SESSION_ID_RE", "sess-1:abc", ("sess-1:abc\n",)),
            ("_BRANCH_REF_RE", "work/slice-1", ("work/slice-1\n",)),
        ]),
    ):
        tree = ast.parse(open(script_path, encoding="utf-8").read(), script_path)
        wanted = {name for name, _, _ in checks}
        ns = {"re": __import__("re")}
        body = [n for n in tree.body if isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id in wanted for t in n.targets)]
        exec(compile(ast.Module(body=body, type_ignores=[]), script_path, "exec"), ns)
        for name, good, bads in checks:
            assert ns[name].match(good), f"{script_path}:{name} rejected {good!r}"
            for bad in bads:
                assert not ns[name].match(bad), f"{script_path}:{name} accepted {bad!r}"
    # phase_loop._glob_to_regex / _match_lease must anchor with \Z so trailing newlines never match.
    phase_path = os.path.join(os.path.dirname(lib_path), "phase_loop.py")
    p_tree = ast.parse(open(phase_path, encoding="utf-8").read(), phase_path)
    p_want = {"_parse_bracket", "_has_glob", "_seg_to_regex", "_glob_to_regex", "_match_lease"}
    p_body = [n for n in p_tree.body if isinstance(n, ast.FunctionDef) and n.name in p_want]
    p_ns = {"re": __import__("re")}
    exec(compile(ast.Module(body=p_body, type_ignores=[]), phase_path, "exec"), p_ns)
    assert p_ns["_match_lease"]("internal/*.go", "internal/foo.go")
    assert not p_ns["_match_lease"]("internal/*.go", "internal/foo.go\n"), "_match_lease accepted trailing newline"
    assert p_ns["_match_lease"]("internal/[a-z]*.go", "internal/foo.go")
    assert not p_ns["_match_lease"]("internal/[a-z]*.go", "internal/1.go"), "_match_lease matched non-alpha bracket class"
    assert not p_ns["_match_lease"]("internal/[a-z]*.go", "internal/foo.go\n"), "_match_lease bracket glob accepted trailing newline"
    assert p_ns["_glob_to_regex"]("**").match("a/b.go")
    assert not p_ns["_glob_to_regex"]("**").match("a/b.go\n"), "_glob_to_regex(**) accepted trailing newline"
finally:
    os.chdir(orig_cwd)
`
		cmd := exec.Command("python3", "-B", "-c", pyHardeningTest, absAudit, absLib, base, repoSub, repoBin, extBin, extSymBin, repoSymBin, wtSub, wtBin)
		cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": t.TempDir()})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("binary exclusion / fyr_workflow_lib hardening test failed: %v\n%s", err, out)
		}
		if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
			t.Fatalf("trojan repo-local binary was executed (found sentinel %s)", sentinel)
		}
	})

	t.Run("fyr_workflow_lib None coalescing and fyr_home control char rejection", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
		if err != nil {
			t.Fatal(err)
		}
		base := t.TempDir()
		binDir := filepath.Join(base, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		argvLog := filepath.Join(base, "fyr-argv.log")
		pickRespFile := filepath.Join(base, "pick-resp.json")
		fyrBody := `printf '%s\n' "$*" >> "` + argvLog + `"
if [ "$1" = "models" ]; then
  cat "` + pickRespFile + `"
  exit 0
fi
if [ "$1" = "metrics" ]; then
  cat > /dev/null
  exit 0
fi
exit 2`
		writeFakeBin(t, binDir, "fyr", fyrBody)
		writeFakeBin(t, binDir, "agy", `echo ok`)

		const pyNoneAndControlTest = `
import asyncio, importlib.util, json, os, sys
sys.dont_write_bytecode = True
lib_path, bin_dir, argv_log, pick_resp = sys.argv[1:5]
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

os.environ["PATH"] = bin_dir + os.pathsep + os.environ.get("PATH", "")
fyr_bin = os.path.join(bin_dir, "fyr")

def reset_log():
    if os.path.exists(argv_log):
        os.unlink(argv_log)

def read_log():
    return open(argv_log, "r", encoding="utf-8").read() if os.path.exists(argv_log) else ""

# 1. fyr_home=None must coalesce to "" (never pass --home=None) in both _pick_judge_model and record_orchestration_run.
open(pick_resp, "w", encoding="utf-8").write(json.dumps({
    "model": "claude-opus-5-5-high", "reason": "pool ok", "fallback_reason": None, "family": None,
}))
reset_log()
rt = wf.resolve_cross_family_route({"cross_family": True, "fyr_home": None})
assert rt["enabled"] is True and rt["model"] == "claude-opus-5-5-high", f"unexpected route: {rt!r}"
logged = read_log()
assert "--home" not in logged, f"fyr_home=None passed --home flag: {logged!r}"

reset_log()
asyncio.run(wf.record_orchestration_run({"exec_cli": True, "fyr_home": None}, {"id": "run-none"}))
logged_rec = read_log()
assert "metrics record-run --json-in" in logged_rec, f"record_orchestration_run did not invoke fyr: {logged_rec!r}"
assert "--home" not in logged_rec, f"record_orchestration_run passed --home for fyr_home=None: {logged_rec!r}"

# 2. fallback_reason=None and family=None must coalesce to "" so reason is preserved (not literal "None").
open(pick_resp, "w", encoding="utf-8").write(json.dumps({
    "model": "gemini-4-carbon-high", "reason": "anthropic quota low", "fallback_reason": None, "family": None,
}))
rt_fb = wf.resolve_cross_family_route({"cross_family": True})
assert rt_fb["enabled"] is False, f"expected fallback route: {rt_fb!r}"
assert rt_fb["reason"] == "anthropic quota low", f"fallback_reason=None clobbered reason with {rt_fb['reason']!r}"

# 3. model=None must coalesce to "" (never treated as cross-family model "None").
open(pick_resp, "w", encoding="utf-8").write(json.dumps({
    "model": None, "reason": "no judge available", "fallback_reason": None, "family": None,
}))
rt_none = wf.resolve_cross_family_route({"cross_family": True})
assert rt_none["enabled"] is False and rt_none["model"] is None and rt_none["reason"] == "no judge available", f"bad model=None route: {rt_none!r}"

# 4. Embedded NUL, LF, and CR in fyr_home must be rejected cleanly before subprocess invocation (no ValueError, no real-home fallback).
for bad_home in ("/tmp/bad\x00home", "/tmp/bad\nhome", "/tmp/bad\rhome", "/tmp/bad\n"):
    reset_log()
    picked, err = wf._pick_judge_model(fyr_bin, "gemini", {"fyr_home": bad_home})
    assert picked is None and err, f"_pick_judge_model must reject {bad_home!r}, got {(picked, err)!r}"
    assert read_log() == "", f"_pick_judge_model invoked fyr for bad fyr_home {bad_home!r}: {read_log()!r}"

    reset_log()
    rt_bad = wf.resolve_cross_family_route({"cross_family": True, "fyr_home": bad_home})
    assert rt_bad["enabled"] is False and rt_bad["reason"], f"resolve_cross_family_route must fail closed for {bad_home!r}: {rt_bad!r}"
    assert read_log() == "", f"resolve_cross_family_route invoked fyr for bad fyr_home {bad_home!r}: {read_log()!r}"

    reset_log()
    asyncio.run(wf.record_orchestration_run({"exec_cli": True, "fyr_home": bad_home}, {"id": "run-bad"}))
    assert read_log() == "", f"record_orchestration_run invoked fyr for bad fyr_home {bad_home!r}: {read_log()!r}"

# 5. Leading '-' flags in fyr_home must be rejected cleanly without real-home fallback.
for flag_home in ("-x", "--home=evil", "  --bad"):
    reset_log()
    picked, err = wf._pick_judge_model(fyr_bin, "gemini", {"fyr_home": flag_home})
    assert picked is None and err, f"_pick_judge_model must reject flag-like fyr_home {flag_home!r}, got {(picked, err)!r}"
    assert read_log() == "", f"_pick_judge_model invoked fyr for flag-like fyr_home {flag_home!r}: {read_log()!r}"

    reset_log()
    asyncio.run(wf.record_orchestration_run({"exec_cli": True, "fyr_home": flag_home}, {"id": "run-flag"}))
    assert read_log() == "", f"record_orchestration_run invoked fyr for flag-like fyr_home {flag_home!r}: {read_log()!r}"

# 6. Tilde ~/... in fyr_home must expand via strict validated $HOME in both _pick_judge_model and record_orchestration_run.
open(pick_resp, "w", encoding="utf-8").write(json.dumps({
    "model": "claude-opus-5-5-high", "reason": "pool ok", "fallback_reason": "", "family": "anthropic",
}))
want_expanded = os.path.join(os.environ["HOME"], "scratch", "fyr-home")
reset_log()
rt_tilde = wf.resolve_cross_family_route({"cross_family": True, "fyr_home": "  ~/scratch/fyr-home  "})
assert rt_tilde["enabled"] is True, f"tilde fyr_home route failed: {rt_tilde!r}"
logged_pick = read_log()
assert f"--home={want_expanded}" in logged_pick and "--home=~/" not in logged_pick, f"_pick_judge_model did not expand ~: {logged_pick!r}"

reset_log()
asyncio.run(wf.record_orchestration_run({"exec_cli": True, "fyr_home": "~/scratch/fyr-home"}, {"id": "run-tilde"}))
logged_rec_tilde = read_log()
assert f"--home={want_expanded}" in logged_rec_tilde and "--home=~/" not in logged_rec_tilde, f"record_orchestration_run did not expand ~: {logged_rec_tilde!r}"

# 7. Expanded HOME with control char or leading '-' must also be rejected cleanly.
orig_home = os.environ["HOME"]
try:
    for bad_env_home in ("-evil-home", "/bad\nhome"):
        os.environ["HOME"] = bad_env_home
        val, err = wf.normalize_fyr_home("~/scratch")
        assert val is None and err, f"normalize_fyr_home must reject bad expanded HOME {bad_env_home!r}: {(val, err)!r}"
finally:
    os.environ["HOME"] = orig_home
`
		cmd := exec.Command("python3", "-B", "-c", pyNoneAndControlTest, absLib, binDir, argvLog, pickRespFile)
		cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": t.TempDir()})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fyr_workflow_lib None/control-char test failed: %v\n%s", err, out)
		}
	})

	t.Run("unquoted YAML/header redaction and prompt-input redaction before fencing", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		absAudit, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}

		// 1. Direct unit test of _redact_text on YAML/HTTP-header secret shapes and non-secret exclusions.
		yamlApiKey := "api_" + "key: yaml_key_998877"
		yamlClientSec := "client_" + "sec" + "ret: yaml_cs_445566"
		hdrApiKey := "X-API-" + "Key: hdr_key_776655"
		yamlQuotedPw := "db_pass" + "word: \"yaml_quoted_pw\""
		yamlSingleTok := "access_tok" + "en: 'yaml_single_tok'"
		yamlB64Tok := "auth_tok" + "en: base64val1234=="
		safeTrue := "api_" + "key: true"
		safeFalse := "client_" + "sec" + "ret: false"
		safeNull := "access_tok" + "en: null"
		safeNone := "pass" + "word: none"
		safeRedacted := "api_" + "key: [REDACTED]"
		safeQuotedRedacted := "client_" + "sec" + "ret: \"[REDACTED]\""
		safeCrossLine := "tok" + "en:\nNextLineSafe"

		const pyYamlRedactTest = `
import ast, importlib.util, os, re, sys
sys.dont_write_bytecode = True
lib_path = os.path.join(os.path.dirname(os.path.abspath(sys.argv[1])), "fyr_workflow_lib.py")
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
src = open(sys.argv[1], "r", encoding="utf-8").read()
tree = ast.parse(src, sys.argv[1])
keep = [n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "_redact_text"]
ns = {"re": re, "_wf": wf}
exec(compile(ast.Module(body=keep, type_ignores=[]), sys.argv[1], "exec"), ns)
rt = ns["_redact_text"]

must_redact = [
    (sys.argv[2], "yaml_key_998877"),
    (sys.argv[3], "yaml_cs_445566"),
    (sys.argv[4], "hdr_key_776655"),
    (sys.argv[5], "yaml_quoted_pw"),
    (sys.argv[6], "yaml_single_tok"),
    (sys.argv[7], "base64val1234=="),
]
for raw, needle in must_redact:
    got = rt(raw)
    assert needle not in got and "[REDACTED]" in got, f"expected {raw!r} redacted, got {got!r}"

must_keep = sys.argv[8:]
for raw in must_keep:
    got = rt(raw)
    assert got == raw, f"over-redacted safe YAML/text {raw!r} -> {got!r}"
`
		if out, err := exec.Command(
			"python3", "-B", "-c", pyYamlRedactTest, absAudit,
			yamlApiKey, yamlClientSec, hdrApiKey, yamlQuotedPw, yamlSingleTok, yamlB64Tok,
			safeTrue, safeFalse, safeNull, safeNone, safeRedacted, safeQuotedRedacted, safeCrossLine,
		).CombinedOutput(); err != nil {
			t.Fatalf("YAML/header redaction unit test failed: %v\n%s", err, out)
		}

		// 2. End-to-end prompt-input redaction before fencing (hunters native + headless, disprover native + headless).
		promptLit := "CORP_PROMPT_LIT_4242"
		stripeLive := "sk_" + "live_" + "1234567890abcdef1234"
		pcSecret := "api_" + "key: yaml_pc_112233"
		snSecret := "client_" + "sec" + "ret: yaml_sn_445566"
		dpSecret := "api_" + "key: yaml_dp_778899"
		candSecret := "client_" + "sec" + "ret: yaml_cand_334455"
		escapedPw := "pass" + "word=\"escaped_pw_9988\""

		candJSON, _ := json.Marshal(sampleCand)
		hCapFile := filepath.Join(t.TempDir(), "hunter-headless-prompt.txt")
		agyHunter := `printf '%s' "$2" > "` + hCapFile + `"
printf '{"conversation_id":"hp1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"code","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"ok"}}\n'`
		hOpts := newEnv(t, pickClaude, agyHunter)
		hOpts.mocks = map[string]map[string]any{
			"explorer": {"group_id": "inv", "agent": "explorer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "ok"},
		}
		hRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"project_card":    "Repo card\n" + pcSecret + "\n" + safeNull + "\n" + promptLit,
			"rejected_digest": "Prev finding " + stripeLive + " " + promptLit,
			"redact_literals": []string{promptLit},
			"lens_groups": []map[string]any{
				{"id": "inv", "agent": "explorer", "lens_files": []string{"lenses/inv.md"}, "scope_note": "Focus: " + snSecret + " " + promptLit},
				{"id": "code", "agent": "reviewer", "lens_files": []string{"lenses/code.md"}, "scope_note": "Focus: " + snSecret + " " + promptLit},
			},
			"cross_family": true,
			"cwd":          hOpts.workDir,
			"project_root": hOpts.workDir,
		}, hOpts)
		if hRes.Output["status"] != "PASS" || len(hRes.Prompts) != 1 {
			t.Fatalf("hunters prompt-redaction run failed: status=%v prompts=%d", hRes.Output["status"], len(hRes.Prompts))
		}
		hHeadlessRaw, err := os.ReadFile(hCapFile)
		if err != nil {
			t.Fatalf("read captured headless hunter prompt: %v", err)
		}
		for label, promptText := range map[string]string{
			"native explorer hunter":   hRes.Prompts[0],
			"headless reviewer hunter": string(hHeadlessRaw),
		} {
			for _, secret := range []string{"yaml_pc_112233", "yaml_sn_445566", stripeLive, promptLit} {
				if strings.Contains(promptText, secret) {
					t.Errorf("%s prompt leaked unredacted input %q:\n%s", label, secret, promptText)
				}
			}
			if !strings.Contains(promptText, "[REDACTED]") {
				t.Errorf("%s prompt missing [REDACTED] marker:\n%s", label, promptText)
			}
			if !strings.Contains(promptText, safeNull) {
				t.Errorf("%s prompt over-redacted safe %q:\n%s", label, safeNull, promptText)
			}
		}

		// Disprover prompt redaction (both headless cross-family and native fallback).
		dirtyCand := map[string]any{
			"surface":            "surface-3-security",
			"title":              "Check leak " + promptLit,
			"proposed_priority":  "P1",
			"confidence":         90,
			"effort":             "S",
			"evidence_authority": "static-read",
			"evidence_id":        nil,
			"anchors":            []map[string]any{{"file": "pkg/a.go", "line": 10, "snippet": escapedPw}},
			"evidence_summary":   candSecret + " " + stripeLive + " " + promptLit,
			"blast_radius":       "high",
			"concrete_fix":       "rotate",
		}
		verdictJSON, _ := json.Marshal(sampleVerdict)
		dCapFile := filepath.Join(t.TempDir(), "disprover-headless-prompt.txt")
		agyDisp := `printf '%s' "$2" > "` + dCapFile + `"
printf '{"conversation_id":"dp1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":"","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"resolved_count":0,"summary":"ok"}}\n'`
		dOpts := newEnv(t, pickClaude, agyDisp)
		dRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"project_card":    "Disprover card\n" + dpSecret + "\n" + promptLit,
			"candidates_json": []any{dirtyCand},
			"redact_literals": []string{promptLit},
			"cross_family":    true,
			"cwd":             dOpts.workDir,
			"project_root":    dOpts.workDir,
		}, dOpts)
		if dRes.Output["status"] != "PASS" {
			t.Fatalf("headless disprover prompt-redaction status = %v, want PASS", dRes.Output["status"])
		}
		dHeadlessRaw, err := os.ReadFile(dCapFile)
		if err != nil {
			t.Fatalf("read captured headless disprover prompt: %v", err)
		}

		dnOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		dnOpts.mocks = map[string]map[string]any{
			"reviewer": {"verdicts": []any{sampleVerdict}, "confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "resolved_count": 0, "summary": "ok"},
		}
		dnRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"project_card":    "Disprover card\n" + dpSecret + "\n" + promptLit,
			"candidates_json": []any{dirtyCand},
			"redact_literals": []string{promptLit},
			"cross_family":    true,
		}, dnOpts)
		if dnRes.Output["status"] != "PASS" || len(dnRes.Prompts) != 1 {
			t.Fatalf("native disprover prompt-redaction failed: status=%v prompts=%d", dnRes.Output["status"], len(dnRes.Prompts))
		}
		for label, promptText := range map[string]string{
			"headless disprover": string(dHeadlessRaw),
			"native disprover":   dnRes.Prompts[0],
		} {
			for _, secret := range []string{"yaml_dp_778899", "yaml_cand_334455", "escaped_pw_9988", stripeLive, promptLit} {
				if strings.Contains(promptText, secret) {
					t.Errorf("%s prompt leaked unredacted input %q:\n%s", label, secret, promptText)
				}
			}
			if !strings.Contains(promptText, "[REDACTED]") {
				t.Errorf("%s prompt missing [REDACTED] marker:\n%s", label, promptText)
			}
		}
	})

	t.Run("R3 redaction parity (smuggled REDACTED suffix, sensitive dict keys, orphan PEM close, group_id/lens_files)", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		const pyR3 = `
import ast, importlib.util, os, re, sys
sys.dont_write_bytecode = True
lib_path = os.path.join(os.path.dirname(os.path.abspath(sys.argv[1])), "fyr_workflow_lib.py")
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
with open(sys.argv[1], "r", encoding="utf-8") as f:
    src = f.read()
tree = ast.parse(src, sys.argv[1])
ns = {"os": os, "re": re, "_wf": wf}
keep_fn = {"_redact_text", "_redact_value"}
for node in tree.body:
    if isinstance(node, ast.FunctionDef) and node.name in keep_fn:
        exec(compile(ast.Module(body=[node], type_ignores=[]), sys.argv[1], "exec"), ns)

redact_text = ns["_redact_text"]
redact_value = ns["_redact_value"]
smuggled = [
    'pass' + 'word="[REDACTED]realLeak99"',
    'pass' + 'word=[REDACTED]unqLeak99',
    '"client_' + 'sec' + 'ret": "[REDACTED]liveSec99"',
    'api_' + 'key: "[REDACTED]yamlLeak99"',
    'api_' + 'key: [REDACTED]yamlUnq99',
    'app_' + 'sec' + 'ret=appLeak99',
    'Auth' + 'orization: Bear' + 'er [REDACTED]tokLeak99',
    'https:' + '//u:' + '[REDACTED]uriLeak99@example.com/p',
]
for s in smuggled:
    out = redact_text(s)
    for needle in ("realLeak99", "unqLeak99", "liveSec99", "yamlLeak99", "yamlUnq99", "appLeak99", "tokLeak99", "uriLeak99"):
        assert needle not in out, f"smuggled secret survived: {s!r} -> {out!r}"

for clean in ('pass' + 'word="[REDACTED]"', '"api_' + 'key": "[REDACTED]"', 'api_' + 'key: [REDACTED]'):
    out = redact_text(clean)
    assert out == clean, f"clean redacted text modified: {clean!r} -> {out!r}"

orphan = "before -----E" + "ND PRIV" + "ATE KEY----- after"
out_orphan = redact_text(orphan)
assert ("PRIV" + "ATE KEY") not in out_orphan and "[REDACTED]" in out_orphan, f"orphan PEM close survived: {out_orphan!r}"

scrubbed = redact_value({
    "auth" + "orization": "Bas" + "ic abcd",
    "priv" + "ate_key": "x1",
    "app_" + "sec" + "ret": "s1",
    "normal": "keep",
})
assert scrubbed["auth" + "orization"] == "[REDACTED]"
assert scrubbed["priv" + "ate_key"] == "[REDACTED]"
assert scrubbed["app_" + "sec" + "ret"] == "[REDACTED]"
assert scrubbed["normal"] == "keep"
`
		if out, err := exec.Command("python3", "-B", "-c", pyR3, script).CombinedOutput(); err != nil {
			t.Fatalf("audit_parallel.py R3 redaction parity failed: %v\n%s", err, out)
		}

		lit := "SECRET_GROUP_LIT_7741"
		opts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		opts.mocks = map[string]map[string]any{
			"reviewer": {"group_id": "g", "agent": "reviewer", "status": "COMPLETE", "artifact_path": "", "candidate_count": 0, "candidates": []any{}, "summary": "ok"},
		}
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "hunters",
			"scope_slug":      "demo",
			"date":            "2026-12-01",
			"project_card":    "card",
			"redact_literals": []string{lit},
			"lens_groups": []any{
				map[string]any{
					"id":         "grp-" + lit,
					"agent":      "reviewer",
					"lens_files": []string{"lens-" + lit + ".md"},
				},
			},
		}, opts)
		if res.Output["status"] != "PASS" || len(res.Prompts) != 1 {
			t.Fatalf("hunter group_id/lens_files redaction run failed: status=%v prompts=%d", res.Output["status"], len(res.Prompts))
		}
		if strings.Contains(res.Prompts[0], lit) {
			t.Errorf("hunter prompt leaked group_id/lens_files literal %q:\n%s", lit, res.Prompts[0])
		}
	})

	t.Run("AST function length and literal model args", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 not installed")
		}
		const pyASTCheck = `
import ast, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    tree = ast.parse(f.read(), sys.argv[1])
for n in tree.body:
    if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef)):
        lines = n.end_lineno - n.lineno + 1
        assert lines <= 50, f"{n.name} has {lines} lines, want <= 50"
agent_calls = [
    n for n in ast.walk(tree)
    if isinstance(n, ast.Call) and isinstance(n.func, ast.Name) and n.func.id == "agent"
]
assert len(agent_calls) >= 3, f"expected >= 3 agent(...) calls, got {len(agent_calls)}"
for call in agent_calls:
    kw = {k.arg: k.value for k in call.keywords}
    m = kw.get("model")
    assert isinstance(m, ast.Constant) and m.value == "inherit", f"bad model arg: {ast.dump(call)}"
`
		if out, err := exec.Command("python3", "-B", "-c", pyASTCheck, script).CombinedOutput(); err != nil {
			t.Fatalf("audit_parallel.py AST check failed: %v\n%s", err, out)
		}
	})

	t.Run("hunter and disprover separate routing roles and cross-subfamily pinning", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		fyrLog := filepath.Join(workDir, "fyr-audit.log")
		fyrBody := `echo "$*" >> "` + fyrLog + `"
if [ "$1" = "models" ] && [ "$2" = "--pick" ] && [ "$3" = "reviewer" ]; then
  printf '{"model":"gemini-4-alpha-high","family":"gemini","subfamily":"alpha","diversity_satisfied":"cross_subfamily","reason":"hunter alpha"}\n'
  exit 0
fi
if [ "$1" = "models" ] && [ "$2" = "--pick" ] && [ "$3" = "judge" ]; then
  case " $* " in
    *" --caller-model gemini-4-alpha-high "*)
      printf '{"model":"gemini-4-beta-high","family":"gemini","subfamily":"beta","diversity_satisfied":"cross_subfamily","reason":"disprover beta"}\n'
      exit 0
      ;;
    *" --caller-family anthropic --caller-model claude-opus-5-5-high "*)
      printf '{"model":"gemini-4-beta-high","family":"gemini","subfamily":"beta","diversity_satisfied":"cross_family","reason":"disprover gemini vs claude hunter"}\n'
      exit 0
      ;;
    *)
      printf '{"model":"gemini-4-alpha-high","family":"gemini","subfamily":"alpha","diversity_satisfied":"same_subfamily","fallback_reason":"missing hunter_model"}\n'
      exit 0
      ;;
  esac
fi
exit 2`
		candJSON, _ := json.Marshal(sampleCand)
		verdictJSON, _ := json.Marshal(sampleVerdict)
		agyBody := `case " $* " in
  *" --model gemini-4-alpha-high "*)
    printf '{"conversation_id":"h1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"code","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"alpha hunter ok"}}\n'
    exit 0
    ;;
  *" --model gemini-4-beta-high "*)
    printf '{"conversation_id":"d1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":"","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"resolved_count":0,"summary":"beta disprover ok"}}\n'
    exit 0
    ;;
  *)
    echo "unexpected model: $*" >&2; exit 3
    ;;
esac`
		writeFakeBin(t, binDir, "fyr", fyrBody)
		writeFakeBin(t, binDir, "agy", agyBody)
		opts := workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			mocks: map[string]map[string]any{
				"explorer": {"group_id": "inv", "agent": "explorer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "inv ok"},
			},
		}

		// 1. Hunters pick role=reviewer, route non-explorer hunters headless on cross_subfamily alpha, explorer stays flash.
		hRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "sep",
			"date":         "2026-12-05",
			"lens_groups":  lensGroups[:2],
			"cross_family": true,
			"caller_model": "gemini-4-gamma-high",
		}, opts)
		if hRes.Output["status"] != "PASS" {
			t.Fatalf("hunters status = %v (%+v)", hRes.Output["status"], hRes.Output)
		}
		hRoute, _ := hRes.Output["model_routing"].(map[string]any)
		if hRoute["enabled"] != true || hRoute["model"] != "gemini-4-alpha-high" || hRoute["diversity_satisfied"] != "cross_subfamily" {
			t.Fatalf("hunters model_routing = %+v, want enabled alpha cross_subfamily", hRoute)
		}
		if len(hRes.Calls) != 1 || hRes.Calls[0].TypeName != "explorer" || hRes.Calls[0].Model != "inherit" {
			t.Fatalf("expected only explorer inherit call, got %+v", hRes.Calls)
		}

		// 2. Disprover passes hunter_model as --caller-model to role=judge and pins distinct subfamily beta.
		dRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "sep",
			"date":            "2026-12-05",
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
			"caller_model":    "gemini-4-gamma-high",
			"hunter_model":    hRoute["model"],
		}, opts)
		if dRes.Output["status"] != "PASS" || len(dRes.Calls) != 0 {
			t.Fatalf("disprover status=%v calls=%+v, want PASS and 0 native calls", dRes.Output["status"], dRes.Calls)
		}
		dRoute, _ := dRes.Output["model_routing"].(map[string]any)
		if dRoute["enabled"] != true || dRoute["model"] != "gemini-4-beta-high" || dRoute["diversity_satisfied"] != "cross_subfamily" || dRoute["subfamily"] != "beta" {
			t.Fatalf("disprover model_routing = %+v, want enabled beta cross_subfamily", dRoute)
		}

		// 3. Disprover with anthropic hunter_model flips caller_family=anthropic even when caller_family arg is gemini.
		dFlip := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "sep",
			"date":            "2026-12-05",
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
			"caller_family":   "gemini",
			"hunter_model":    "claude-opus-5-5-high",
		}, opts)
		dFlipRoute, _ := dFlip.Output["model_routing"].(map[string]any)
		if dFlipRoute["enabled"] != true || dFlipRoute["model"] != "gemini-4-beta-high" || dFlipRoute["diversity_satisfied"] != "cross_family" {
			t.Fatalf("disprover anthropic hunter flip = %+v, want gemini cross_family", dFlipRoute)
		}

		rawLog, err := os.ReadFile(fyrLog)
		if err != nil {
			t.Fatalf("read fyr log: %v", err)
		}
		logS := string(rawLog)
		if !strings.Contains(logS, "--pick reviewer ") || !strings.Contains(logS, "--pick judge ") || !strings.Contains(logS, "--caller-model gemini-4-alpha-high") {
			t.Fatalf("expected separate reviewer/judge picks with hunter --caller-model in log:\n%s", logS)
		}
	})

	t.Run("subfamily parity, picked diversity verification, and env-free hunter_model parsing", func(t *testing.T) {
		pyBin, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 not installed")
		}
		absLib, _ := filepath.Abs("workflows/fyr_workflow_lib.py")
		absAudit, _ := filepath.Abs("workflows/audit_parallel.py")
		const pyCheck = `import ast, importlib.util, os, sys
spec = importlib.util.spec_from_file_location("_wf", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
assert wf.model_subfamily("gemini-4-high") == "gemini"
assert wf.model_subfamily("claude-4-max") == "anthropic"
assert wf.is_cross_subfamily_model("gemini-4-alpha-high", "gemini-4-high") is True
ok, div, _ = wf._evaluate_picked_diversity("gemini-4-alpha-high", "gemini", "gemini-4-alpha-xhigh", {"family": "gemini", "subfamily": "alpha", "diversity_satisfied": "cross_subfamily"})
assert ok is False and div == "same_subfamily", (ok, div)
ok2, div2, _ = wf._evaluate_picked_diversity("gemini-4-beta-high", "gemini", "gemini-4-alpha-xhigh", {"family": "gemini", "subfamily": "beta", "diversity_satisfied": "cross_subfamily"})
assert ok2 is True and div2 == "cross_subfamily", (ok2, div2)
os.environ["FYR_CALLER_MODEL"] = "claude-opus-5-5-high"
tree = ast.parse(open(sys.argv[2], encoding="utf-8").read(), sys.argv[2])
ns = {"_wf": wf, "_log_redacted": lambda msg: logs.append(msg)}
logs = []
for node in tree.body:
    if isinstance(node, ast.FunctionDef) and node.name == "_extract_hunter_model":
        exec(compile(ast.Module(body=[node], type_ignores=[]), sys.argv[2], "exec"), ns)
assert ns["_extract_hunter_model"]({}) == ""
assert ns["_extract_hunter_model"]({"hunter_model": "--bad flag"}) == "" and len(logs) == 1
assert ns["_extract_hunter_model"]({"hunter_model": "gemini-4-alpha-high"}) == "gemini-4-alpha-high"`
		if out, err := exec.Command(pyBin, "-B", "-c", pyCheck, absLib, absAudit).CombinedOutput(); err != nil {
			t.Fatalf("subfamily/hunter_model unit check failed: %v\n%s", err, out)
		}
	})
}

func TestWorkflowRedactionGoPythonParity(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	j := func(parts ...string) string { return strings.Join(parts, "") }

	type parityCase struct {
		Name       string `json:"name"`
		Input      string `json:"input"`
		MustRedact bool   `json:"must_redact"`
		LeakNeedle string `json:"leak_needle,omitempty"`
	}

	cases := []parityCase{
		// Synthetic secret fixtures covering Go internal/redact/redact.go:44-233
		{Name: "google_refresh_token", Input: "refresh " + j("1/", "/0", "AbCdEfGhIjKlMnOpQrStUvWxYz12345"), MustRedact: true, LeakNeedle: "AbCdEfGhIjKlMnOpQrStUvWxYz12345"},
		{Name: "discord_webhook", Input: "url " + j("https://disc", "ord.com/api/web", "hooks/123456789/SyntheticHookSecret99"), MustRedact: true, LeakNeedle: "SyntheticHookSecret99"},
		{Name: "discord_v10_webhook", Input: "url " + j("https://disc", "ordapp.com/api/v10/web", "hooks/987654321/SyntheticHookV10"), MustRedact: true, LeakNeedle: "SyntheticHookV10"},
		{Name: "teams_webhook_office", Input: "url " + j("https://contoso.web", "hook.office.com/web", "hookb2/aaa-bbb/IncomingWebhook/SyntheticTeams99"), MustRedact: true, LeakNeedle: "SyntheticTeams99"},
		{Name: "teams_sas_sig", Input: "url " + j("https://logic.azure.com/w?api-version=1&si", "g=SyntheticSasSigValue123456"), MustRedact: true, LeakNeedle: "SyntheticSasSigValue123456"},
		{Name: "sendgrid_key", Input: "key " + j("S", "G.SyntheticPartOne12345.SyntheticPartTwo67890"), MustRedact: true, LeakNeedle: "SyntheticPartTwo67890"},
		{Name: "azure_account_key", Input: "conn " + j("DefaultEndpointsProtocol=https;Account", "Key=SyntheticAzureKeyVal99==;EndpointSuffix=core.windows.net"), MustRedact: true, LeakNeedle: "SyntheticAzureKeyVal99"},
		{Name: "azure_account_key_dquote", Input: "conn " + j("Account", `Key="SyntheticAzureDquote99=="`), MustRedact: true, LeakNeedle: "SyntheticAzureDquote99"},
		{Name: "azure_account_key_squote", Input: "conn " + j("Account", `Key='SyntheticAzureSquote99=='`), MustRedact: true, LeakNeedle: "SyntheticAzureSquote99"},
		{Name: "azure_shared_access_key", Input: "conn " + j("SharedAccess", "Key=SyntheticSharedAccess99"), MustRedact: true, LeakNeedle: "SyntheticSharedAccess99"},
		{Name: "azure_shared_access_key_dquote", Input: "conn " + j("SharedAccess", `Key="SyntheticSharedDquote99"`), MustRedact: true, LeakNeedle: "SyntheticSharedDquote99"},
		{Name: "azure_storage_key", Input: "env " + j("AZURE_STORAGE_", "KEY=SyntheticStorageKey99"), MustRedact: true, LeakNeedle: "SyntheticStorageKey99"},
		{Name: "azure_storage_key_dquote", Input: "env " + j("AZURE_STORAGE_", `KEY="SyntheticStorageDquote99"`), MustRedact: true, LeakNeedle: "SyntheticStorageDquote99"},
		{Name: "azure_storage_key_squote", Input: "env " + j("storage_", `key='SyntheticStorageSquote99'`), MustRedact: true, LeakNeedle: "SyntheticStorageSquote99"},
		{Name: "cookie_header", Input: j("Cook", "ie: session=SyntheticCookieVal99"), MustRedact: true, LeakNeedle: "SyntheticCookieVal99"},
		{Name: "set_cookie_header", Input: j("Set-Cook", "ie: sid=SyntheticSetCookie99; HttpOnly"), MustRedact: true, LeakNeedle: "SyntheticSetCookie99"},
		{Name: "curl_b_cookie", Input: j("curl -", "b sid=SyntheticCurlCookie99 https://example.com"), MustRedact: true, LeakNeedle: "SyntheticCurlCookie99"},
		{Name: "curl_long_cookie", Input: j("curl --cook", "ie sid=SyntheticLongCookie99 https://example.com"), MustRedact: true, LeakNeedle: "SyntheticLongCookie99"},
		{Name: "document_cookie", Input: j("document.cook", "ie = 'sid=SyntheticDocCookie99'"), MustRedact: true, LeakNeedle: "SyntheticDocCookie99"},
		{Name: "vault_hvs", Input: "tok " + j("hv", "s.SyntheticVaultToken1234567890"), MustRedact: true, LeakNeedle: "SyntheticVaultToken1234567890"},
		{Name: "vault_hvb", Input: "tok " + j("hv", "b.SyntheticVaultBatch1234567890"), MustRedact: true, LeakNeedle: "SyntheticVaultBatch1234567890"},
		{Name: "vault_hvr", Input: "tok " + j("hv", "r.SyntheticVaultRoot12345678901"), MustRedact: true, LeakNeedle: "SyntheticVaultRoot12345678901"},
		{Name: "terraform_atlasv1", Input: "tok " + j("abcdef12", ".at", "lasv1.SyntheticTfeSecret99"), MustRedact: true, LeakNeedle: "SyntheticTfeSecret99"},
		{Name: "cli_curl_u", Input: j("curl -", "u admin:SyntheticCurlPass99 https://example.com"), MustRedact: true, LeakNeedle: "SyntheticCurlPass99"},
		{Name: "cli_curl_user_eq", Input: j("curl --us", "er=admin:SyntheticUserEq99 https://example.com"), MustRedact: true, LeakNeedle: "SyntheticUserEq99"},
		{Name: "cli_db_p", Input: j("my", "sql -u root -", "pSyntheticMysql99 appdb"), MustRedact: true, LeakNeedle: "SyntheticMysql99"},
		{Name: "cli_sshpass_p", Input: j("ssh", "pass -p SyntheticSshPass99 ssh host"), MustRedact: true, LeakNeedle: "SyntheticSshPass99"},
		{Name: "cli_redis_a", Input: j("redis-", "cli -a SyntheticRedis99 ping"), MustRedact: true, LeakNeedle: "SyntheticRedis99"},
		{Name: "cli_htpasswd_b", Input: j("ht", "passwd -b .htpasswd alice SyntheticHtPass99"), MustRedact: true, LeakNeedle: "SyntheticHtPass99"},
		{Name: "cli_dir_w", Input: j("ld", "apsearch -x -D cn=admin -", "w SyntheticLdap99"), MustRedact: true, LeakNeedle: "SyntheticLdap99"},
		{Name: "cli_openssl_passin", Input: j("openssl rsa -pa", "ssin pa", "ss:SyntheticOpenssl99"), MustRedact: true, LeakNeedle: "SyntheticOpenssl99"},
		{Name: "cli_keytool_storepass", Input: j("keytool -list -sto", "repa", "ss SyntheticKeytool99"), MustRedact: true, LeakNeedle: "SyntheticKeytool99"},
		{Name: "cli_lftp_u", Input: j("lf", "tp -u user,SyntheticLftp99 sftp://example.com"), MustRedact: true, LeakNeedle: "SyntheticLftp99"},
		{Name: "gitlab_gldt", Input: "tok " + j("gl", "dt-SyntheticGitlabDeploy99"), MustRedact: true, LeakNeedle: "SyntheticGitlabDeploy99"},
		{Name: "gitlab_glrt", Input: "tok " + j("gl", "rt-SyntheticGitlabRunner99"), MustRedact: true, LeakNeedle: "SyntheticGitlabRunner99"},
		{Name: "gitlab_glptt", Input: "tok " + j("gl", "ptt-SyntheticGitlabTrigger99"), MustRedact: true, LeakNeedle: "SyntheticGitlabTrigger99"},
		{Name: "stripe_rk_live", Input: "key " + j("rk_", "live_SyntheticStripeRkLive99"), MustRedact: true, LeakNeedle: "SyntheticStripeRkLive99"},
		{Name: "stripe_rk_test", Input: "key " + j("rk_", "test_SyntheticStripeRkTest99"), MustRedact: true, LeakNeedle: "SyntheticStripeRkTest99"},
		{Name: "docker_pat_short_10", Input: "tok " + j("dckr_", "pat_124509ugsd"), MustRedact: true, LeakNeedle: "124509ugsd"},
		{Name: "docker_oat_short_12", Input: "tok " + j("dckr_", "oat_124509ugsdjg"), MustRedact: true, LeakNeedle: "124509ugsdjg"},
		{Name: "auth_json_base64", Input: j(`{"au`, `th": "RkFLRVZBTFVF="}`), MustRedact: true, LeakNeedle: "RkFLRVZBTFVF="},
		{Name: "npmrc_auth", Input: j("_au", "th=SyntheticBaseSixtyFour99"), MustRedact: true, LeakNeedle: "SyntheticBaseSixtyFour99"},
		{Name: "k8s_dockerconfigjson", Input: j(".dockerconfig", "json: SyntheticDockerCfgJson99"), MustRedact: true, LeakNeedle: "SyntheticDockerCfgJson99"},
		{Name: "credentials_key", Input: j("creden", "tials: SyntheticCredValue012345"), MustRedact: true, LeakNeedle: "SyntheticCredValue012345"},
		{Name: "url_userinfo_token", Input: "git clone " + j("https://", "SyntheticUrlToken1234@github.com/org/repo.git"), MustRedact: true, LeakNeedle: "SyntheticUrlToken1234"},
		{Name: "jwt_short_payload", Input: "jwt " + j("ey", "JhbGciOiJIUzI1NiJ9.e30.SyntheticJwtSig99"), MustRedact: true, LeakNeedle: "SyntheticJwtSig99"},
		{Name: "jwt_unsigned", Input: "jwt " + j("ey", "JhbGciOiJub25lIn0.eyJzdWIiOiIxMjM0NTY3ODkwIn0."), MustRedact: true, LeakNeedle: "eyJzdWIiOiIxMjM0NTY3ODkwIn0"},
		{Name: "age_pq_secret", Input: "key " + j("AGE-", "SECRET-KEY-PQ-1SYNTHETICAGEKEY9999999999"), MustRedact: true, LeakNeedle: "SYNTHETICAGEKEY9999999999"},
		{Name: "github_pat", Input: "tok " + j("gh", "p_SyntheticGithubToken1234567890"), MustRedact: true, LeakNeedle: "SyntheticGithubToken1234567890"},
		{Name: "aws_akia", Input: "key " + j("AK", "IAIOSFODNN7EXAMPLE"), MustRedact: true, LeakNeedle: "IOSFODNN7EXAMPLE"},
		{Name: "pem_block", Input: j("-----BEG", "IN RSA PRIV", "ATE KEY-----\nMIIESyntheticPemBody\n-----E", "ND RSA PRIV", "ATE KEY-----"), MustRedact: true, LeakNeedle: "MIIESyntheticPemBody"},
		{Name: "cli_htpasswd_bc", Input: j("ht", "passwd -bc /etc/nginx/.htpasswd alice SyntheticHtPass99"), MustRedact: true, LeakNeedle: "SyntheticHtPass99"},
		{Name: "cli_htpasswd_nbm", Input: j("ht", "passwd -nbm alice SyntheticHtPassNbm99"), MustRedact: true, LeakNeedle: "SyntheticHtPassNbm99"},
		{Name: "curl_b_quoted_multi", Input: j("curl -", "b \"a=1; session=SyntheticCookie2\" https://example.com"), MustRedact: true, LeakNeedle: "SyntheticCookie2"},
		{Name: "curl_long_cookie_single_quoted", Input: j("curl --cook", "ie 'a=1; session=SyntheticSingleCookie2' https://example.com"), MustRedact: true, LeakNeedle: "SyntheticSingleCookie2"},
		{Name: "escaped_nl_github_pat", Input: j("line1\\n", "gh", "p_SyntheticEscapedGh1234567890"), MustRedact: true, LeakNeedle: "SyntheticEscapedGh1234567890"},
		{Name: "escaped_nl_aws_akia", Input: j("line1\\n", "AK", "IAIOSFODNN7EXAMPLE"), MustRedact: true, LeakNeedle: "IOSFODNN7EXAMPLE"},
		{Name: "escaped_nl_jwt", Input: j("line1\\n", "ey", "JhbGciOiJIUzI1NiJ9.e30.SyntheticEscJwt99"), MustRedact: true, LeakNeedle: "SyntheticEscJwt99"},
		{Name: "escaped_tab_github_pat", Input: j("col1\\t", "gh", "p_SyntheticTabGh123456789012"), MustRedact: true, LeakNeedle: "SyntheticTabGh123456789012"},
		{Name: "escaped_cr_aws_akia", Input: j("line1\\r", "AK", "IAIOSFODNN7EXAMPLE"), MustRedact: true, LeakNeedle: "IOSFODNN7EXAMPLE"},
		{Name: "cli_flag_password_space", Input: j("run it with --pass", "word SyntheticFlagPass99 now"), MustRedact: true, LeakNeedle: "SyntheticFlagPass99"},
		{Name: "cli_flag_password_quoted", Input: j("cli --pass", "word \"Synthetic Quoted Pass 99\" now"), MustRedact: true, LeakNeedle: "Synthetic Quoted Pass 99"},
		{Name: "cli_flag_token_space", Input: j("cli --tok", "en SyntheticFlagTok99 --verbose"), MustRedact: true, LeakNeedle: "SyntheticFlagTok99"},
		{Name: "auth_custom_scheme", Input: j("Auth", "orization: CustomScheme SyntheticCustomCred99"), MustRedact: true, LeakNeedle: "SyntheticCustomCred99"},
		{Name: "auth_custom_scheme_json", Input: j("{\"Auth", "orization\": \"CustomScheme SyntheticJsonCred99\", \"Accept\": \"application/json\"}"), MustRedact: true, LeakNeedle: "SyntheticJsonCred99"},
		{Name: "pem_block_lowercase", Input: j("-----beg", "in rsa priv", "ate key-----\nMIIESyntheticLowerPemBody\n-----e", "nd rsa priv", "ate key-----"), MustRedact: true, LeakNeedle: "MIIESyntheticLowerPemBody"},
		// SD12: Complete vendor token family & pattern parity across Go internal/redact and Python fyr_wf_redact.py.
		{Name: "google_api_key", Input: "key " + j("AI", "zaSySyntheticGoogleApiKey1234567890abcd"), MustRedact: true, LeakNeedle: "SyntheticGoogleApiKey1234567890abcd"},
		{Name: "google_oauth_ya29", Input: "tok " + j("ya", "29.SyntheticGoogleOauthToken123456"), MustRedact: true, LeakNeedle: "SyntheticGoogleOauthToken123456"},
		{Name: "google_oauth_gocspx", Input: "sec " + j("GOC", "SPX-SyntheticGoogleOauthSecret1234"), MustRedact: true, LeakNeedle: "SyntheticGoogleOauthSecret1234"},
		{Name: "github_gho", Input: "tok " + j("gh", "o_SyntheticGithubOauth1234567890"), MustRedact: true, LeakNeedle: "SyntheticGithubOauth1234567890"},
		{Name: "github_ghs", Input: "tok " + j("gh", "s_SyntheticGithubServer123456789"), MustRedact: true, LeakNeedle: "SyntheticGithubServer123456789"},
		{Name: "github_ghu", Input: "tok " + j("gh", "u_SyntheticGithubUser12345678901"), MustRedact: true, LeakNeedle: "SyntheticGithubUser12345678901"},
		{Name: "github_ghr", Input: "tok " + j("gh", "r_SyntheticGithubRefresh12345678"), MustRedact: true, LeakNeedle: "SyntheticGithubRefresh12345678"},
		{Name: "github_fine_grained", Input: "tok " + j("github_", "pat_SyntheticFineGrained1234567890"), MustRedact: true, LeakNeedle: "SyntheticFineGrained1234567890"},
		{Name: "gitlab_glpat", Input: "tok " + j("gl", "pat-SyntheticGitlabPat123456"), MustRedact: true, LeakNeedle: "SyntheticGitlabPat123456"},
		{Name: "slack_xoxb", Input: "tok " + j("xo", "xb-1234567890-SyntheticSlackBot99"), MustRedact: true, LeakNeedle: "SyntheticSlackBot99"},
		{Name: "slack_xoxa", Input: "tok " + j("xo", "xa-1234567890-SyntheticSlackApp99"), MustRedact: true, LeakNeedle: "SyntheticSlackApp99"},
		{Name: "slack_xoxp", Input: "tok " + j("xo", "xp-1234567890-SyntheticSlackUsr99"), MustRedact: true, LeakNeedle: "SyntheticSlackUsr99"},
		{Name: "slack_xoxr", Input: "tok " + j("xo", "xr-1234567890-SyntheticSlackRef99"), MustRedact: true, LeakNeedle: "SyntheticSlackRef99"},
		{Name: "slack_xoxs", Input: "tok " + j("xo", "xs-1234567890-SyntheticSlackCfg99"), MustRedact: true, LeakNeedle: "SyntheticSlackCfg99"},
		{Name: "anthropic_sk_ant", Input: "key " + j("sk", "-ant-SyntheticAnthropicKey99"), MustRedact: true, LeakNeedle: "SyntheticAnthropicKey99"},
		{Name: "openai_sk_proj", Input: "key " + j("sk", "-proj-SyntheticOpenAIProjKey99"), MustRedact: true, LeakNeedle: "SyntheticOpenAIProjKey99"},
		{Name: "openai_sk_svcacct", Input: "key " + j("sk", "-svcacct-SyntheticOpenAISvc99"), MustRedact: true, LeakNeedle: "SyntheticOpenAISvc99"},
		{Name: "openai_sk_admin", Input: "key " + j("sk", "-admin-SyntheticOpenAIAdmin99"), MustRedact: true, LeakNeedle: "SyntheticOpenAIAdmin99"},
		{Name: "openai_sk_none", Input: "key " + j("sk", "-None-SyntheticOpenAINone99"), MustRedact: true, LeakNeedle: "SyntheticOpenAINone99"},
		{Name: "openai_sk_legacy", Input: "key " + j("sk", "-SyntheticOpenAILegacyKey1234567890ABCD"), MustRedact: true, LeakNeedle: "SyntheticOpenAILegacyKey1234567890ABCD"},
		{Name: "stripe_sk_live", Input: "key " + j("sk_", "live_SyntheticStripeSkLive99"), MustRedact: true, LeakNeedle: "SyntheticStripeSkLive99"},
		{Name: "stripe_sk_test", Input: "key " + j("sk_", "test_SyntheticStripeSkTest99"), MustRedact: true, LeakNeedle: "SyntheticStripeSkTest99"},
		{Name: "stripe_whsec", Input: "key " + j("wh", "sec_SyntheticWebhookSecret99"), MustRedact: true, LeakNeedle: "SyntheticWebhookSecret99"},
		{Name: "pypi_prod", Input: "tok " + j("py", "pi-AgEIcHlwaS5vcmcSyntheticPypiProd99"), MustRedact: true, LeakNeedle: "SyntheticPypiProd99"},
		{Name: "pypi_test", Input: "tok " + j("py", "pi-AgENdGVzdC5weXBpLm9yZwSyntheticPypiTest99"), MustRedact: true, LeakNeedle: "SyntheticPypiTest99"},
		{Name: "age_secret", Input: "key " + j("AGE-", "SECRET-KEY-1SYNTHETICAGEKEY9999999999"), MustRedact: true, LeakNeedle: "SYNTHETICAGEKEY9999999999"},
		{Name: "digitalocean_dop", Input: "tok " + j("do", "p_v1_SyntheticDigitalOceanPat99"), MustRedact: true, LeakNeedle: "SyntheticDigitalOceanPat99"},
		{Name: "digitalocean_doo", Input: "tok " + j("do", "o_v1_SyntheticDigitalOceanOauth99"), MustRedact: true, LeakNeedle: "SyntheticDigitalOceanOauth99"},
		{Name: "digitalocean_dor", Input: "tok " + j("do", "r_v1_SyntheticDigitalOceanRef99"), MustRedact: true, LeakNeedle: "SyntheticDigitalOceanRef99"},
		{Name: "npm_token", Input: "tok " + j("npm", "_SyntheticNpmToken1234567890123456789"), MustRedact: true, LeakNeedle: "SyntheticNpmToken1234567890123456789"},
		{Name: "huggingface_token", Input: "tok " + j("hf", "_SyntheticHuggingFaceToken1234567890"), MustRedact: true, LeakNeedle: "SyntheticHuggingFaceToken1234567890"},
		{Name: "aws_asia", Input: "key " + j("AS", "IAIOSFODNN7EXAMPLE"), MustRedact: true, LeakNeedle: "IOSFODNN7EXAMPLE"},
		{Name: "bearer_bare", Input: j("Bear", "er SyntheticBearerToken123456"), MustRedact: true, LeakNeedle: "SyntheticBearerToken123456"},
		{Name: "url_user_pass", Input: "dsn " + j("postgres://app", ":SyntheticDbPass99@db.internal:5432/app"), MustRedact: true, LeakNeedle: "SyntheticDbPass99"},
		{Name: "assign_eq_password", Input: j("DB_PASS", "WORD=SyntheticEnvPass99"), MustRedact: true, LeakNeedle: "SyntheticEnvPass99"},
		{Name: "assign_json_password", Input: j(`{"pass`, `word": "SyntheticJsonPass99"}`), MustRedact: true, LeakNeedle: "SyntheticJsonPass99"},
		{Name: "assign_colon_password", Input: j("pass", "word: SyntheticColonPass99"), MustRedact: true, LeakNeedle: "SyntheticColonPass99"},
		// SD16: Bare *_PASS/*_PWD, suffixed credential keys, prose compounds, and numeric token-count parity with internal/redact/redact_secret.go.
		{Name: "sd16_bare_db_pass_eq", Input: j("DB_PA", "SS=SyntheticDbPass99"), MustRedact: true, LeakNeedle: "SyntheticDbPass99"},
		{Name: "sd16_bare_ftp_pwd_eq", Input: j("FTP_PW", "D=SyntheticFtpPwd99"), MustRedact: true, LeakNeedle: "SyntheticFtpPwd99"},
		{Name: "sd16_bare_db_pass_colon", Input: j("db_pa", "ss: SyntheticColonDbPass99"), MustRedact: true, LeakNeedle: "SyntheticColonDbPass99"},
		{Name: "sd16_bare_db_pass_flag", Input: j("cli --db-pa", "ss SyntheticFlagDbPass99"), MustRedact: true, LeakNeedle: "SyntheticFlagDbPass99"},
		{Name: "sd16_bare_db_pass_json", Input: j(`{"db_pa`, `ss": "SyntheticJsonDbPass99"}`), MustRedact: true, LeakNeedle: "SyntheticJsonDbPass99"},
		{Name: "sd16_suffixed_api_key_prod_eq", Input: j("APP_API_", "KEY_PROD=SyntheticProdKey99"), MustRedact: true, LeakNeedle: "SyntheticProdKey99"},
		{Name: "sd16_suffixed_token_v2_eq", Input: j("SVC_TOK", "EN_V2=SyntheticTokV2_99"), MustRedact: true, LeakNeedle: "SyntheticTokV2_99"},
		{Name: "sd16_suffixed_secret_2026_eq", Input: j("MY_SEC", "RET_2026=SyntheticSec2026"), MustRedact: true, LeakNeedle: "SyntheticSec2026"},
		{Name: "sd16_suffixed_db_pass_prod_eq", Input: j("DB_PA", "SS_PROD=SyntheticPassProd99"), MustRedact: true, LeakNeedle: "SyntheticPassProd99"},
		{Name: "sd16_suffixed_ftp_pwd_v2_eq", Input: j("FTP_PW", "D_V2=SyntheticPwdV2_99"), MustRedact: true, LeakNeedle: "SyntheticPwdV2_99"},
		{Name: "sd16_suffixed_json_api_key_prod", Input: j(`{"api_`, `key_prod": "SyntheticJsonApiProd99"}`), MustRedact: true, LeakNeedle: "SyntheticJsonApiProd99"},
		{Name: "sd16_suffixed_json_token_v2", Input: j(`{"tok`, `en_v2": "SyntheticJsonTokV2_99"}`), MustRedact: true, LeakNeedle: "SyntheticJsonTokV2_99"},
		{Name: "sd16_suffixed_json_secret_2026", Input: j(`{"sec`, `ret_2026": "SyntheticJsonSec2026"}`), MustRedact: true, LeakNeedle: "SyntheticJsonSec2026"},
		{Name: "sd16_prose_must_pass_eq", Input: j("must-pa", "ss=SyntheticMustPass99"), MustRedact: true, LeakNeedle: "SyntheticMustPass99"},
		{Name: "sd16_prose_must_pass_quoted", Input: j("must-pa", `ss: "SyntheticQuotedMustPass99"`), MustRedact: true, LeakNeedle: "SyntheticQuotedMustPass99"},
		{Name: "sd16_prose_must_pass_trailing_secret", Input: j("// Must-pa", "ss: ", "db_pa", "ss: SyntheticTrailingPass99"), MustRedact: true, LeakNeedle: "SyntheticTrailingPass99"},
		{Name: "sd16_tokens_in_non_numeric", Input: j("tok", "ens_in=SyntheticNotCount99"), MustRedact: true, LeakNeedle: "SyntheticNotCount99"},
		{Name: "sd16_tokens_in_quoted", Input: j("tok", `ens_in="245000"`), MustRedact: true, LeakNeedle: "245000"},
		{Name: "sd16_token_count_leading_zero", Input: j("tok", "en_count=012345"), MustRedact: true, LeakNeedle: "012345"},
		{Name: "sd16_token_count_ten_digits", Input: j("tok", "en_count=1234567890"), MustRedact: true, LeakNeedle: "1234567890"},
		{Name: "sd16_api_est_tokens", Input: j("api_est_tok", "ens=123456"), MustRedact: true, LeakNeedle: "123456"},
		{Name: "sd16_flag_est_tokens", Input: j("--est_tok", "ens 123456"), MustRedact: true, LeakNeedle: "123456"},

		// Benign near-misses (MUST NOT be redacted by either Go or Python)
		{Name: "benign_sd16_prose_must_pass", Input: j("// Must-pa", "ss: canonical install still works."), MustRedact: false},
		{Name: "benign_sd16_prose_must_pass_underscore", Input: j("// must_pa", "ss: all golden vectors stay green"), MustRedact: false},
		{Name: "benign_sd16_prose_fast_pass", Input: j("// fast-pa", "ss: skips slow integration checks"), MustRedact: false},
		{Name: "benign_sd16_prose_smoke_pass", Input: j("// smoke-pa", "ss: verifies basic wiring"), MustRedact: false},
		{Name: "benign_sd16_prose_bypass", Input: j("by", "pa", "ss=true"), MustRedact: false},
		{Name: "benign_sd16_prose_compass", Input: j("com", "pa", "ss: enabled"), MustRedact: false},
		{Name: "benign_sd16_prose_surpass", Input: j("sur", "pa", "ss=1000"), MustRedact: false},
		{Name: "benign_sd16_tokens_in_eq", Input: j("tok", "ens_in=245000"), MustRedact: false},
		{Name: "benign_sd16_tokens_out_colon", Input: j("tok", "ens_out: 128500"), MustRedact: false},
		{Name: "benign_sd16_token_count_eq", Input: j("tok", "en_count=42000"), MustRedact: false},
		{Name: "benign_sd16_token_count_colon", Input: j("tok", "en_count: 42000"), MustRedact: false},
		{Name: "benign_sd16_token_budget_json", Input: j(`{"tok`, `en_budget": 200000}`), MustRedact: false},
		{Name: "benign_sd16_tokens_in_json", Input: j(`{"tok`, `ens_in": 245000}`), MustRedact: false},
		{Name: "benign_sd16_est_tokens_eq", Input: j("EstTok", "ens=300000"), MustRedact: false},
		{Name: "benign_sd16_input_tokens_colon", Input: j("input_tok", "ens: 245000"), MustRedact: false},
		{Name: "benign_sd16_cache_read_tokens", Input: j("cache_read_tok", "ens=180000"), MustRedact: false},
		{Name: "benign_sd16_mean_token_efficiency_json", Input: j(`{"A.mean_`, "tok", `en_efficiency": 4.8630137}`), MustRedact: false},
		{Name: "benign_sd16_mean_token_efficiency_eq", Input: j("mean_", "tok", "en_efficiency=4.8630137"), MustRedact: false},
		{Name: "benign_sd16_mean_token_efficiency_sci", Input: j("mean-", "tok", "en-efficiency: 1.25e-05"), MustRedact: false},
		{Name: "benign_slack_short", Input: "xoxb-short", MustRedact: false},
		{Name: "benign_slack_unknown_prefix", Input: "xoxz-1234567890123456", MustRedact: false},
		{Name: "benign_slack_prose", Input: "the xoxb prefix identifies Slack bot tokens", MustRedact: false},
		{Name: "benign_npm_short", Input: "npm_short", MustRedact: false},
		{Name: "benign_hf_short", Input: "hf_short", MustRedact: false},
		{Name: "benign_sk_short", Input: "sk-1234 is a short id", MustRedact: false},
		{Name: "benign_vault_short", Input: "hvs.short", MustRedact: false},
		{Name: "benign_docker_short", Input: "a dckr_pat_short one", MustRedact: false},
		{Name: "benign_terraform_short", Input: "abcdef.atlasv1.short", MustRedact: false},
		{Name: "benign_git_checkout_b", Input: "git checkout -b feat/new-branch", MustRedact: false},
		{Name: "benign_git_checkout_b_quoted", Input: `git checkout -b "feat/new-branch"`, MustRedact: false},
		{Name: "benign_go_bench_b", Input: "go test -bench . -b 3", MustRedact: false},
		{Name: "benign_date_u_fmt", Input: "date -u +%FT%TZ", MustRedact: false},
		{Name: "benign_db_prompt", Input: j("my", "sql -u root -p"), MustRedact: false},
		{Name: "benign_htpasswd_c", Input: "htpasswd -c /etc/nginx/.htpasswd alice", MustRedact: false},
		{Name: "benign_mkdir_p", Input: "mkdir -p /var/data/app", MustRedact: false},
		{Name: "benign_ssh_git", Input: "ssh://git@github.com/org/repo.git", MustRedact: false},
		{Name: "benign_task_test_helper", Input: "func task_test_helper_12345678901234567() {}", MustRedact: false},
		{Name: "benign_auth_required", Input: "auth: required", MustRedact: false},
		{Name: "benign_auth_prose", Input: "authorization is required for the admin routes", MustRedact: false},
		{Name: "benign_credentials_none", Input: "credentials: none", MustRedact: false},
		{Name: "benign_gac_path", Input: "GOOGLE_APPLICATION_CREDENTIALS=/etc/gcp/adc.json", MustRedact: false},
		{Name: "benign_openssl_env", Input: "openssl rsa -passin env:MY_VAR", MustRedact: false},
		{Name: "benign_ldap_upper_W", Input: "ldapsearch -x -D cn=admin -W", MustRedact: false},
		{Name: "benign_run_usage", Input: "run-usage foo:bar", MustRedact: false},
		{Name: "benign_flag_password_file_prose", Input: "use --password-file to read from disk", MustRedact: false},
		{Name: "benign_flag_password_alone", Input: "cli --password", MustRedact: false},
		{Name: "benign_pem_prose_lowercase", Input: "a private key file in lowercase", MustRedact: false},
		{Name: "benign_plain_prose", Input: "build completed with 0 warnings in 1.2s", MustRedact: false},
	}

	// 1. Verify Go internal/redact.Redact on the shared corpus.
	for _, tc := range cases {
		got := redact.Redact(tc.Input)
		if tc.MustRedact {
			if got == tc.Input {
				t.Errorf("Go redact.Redact missed %s (%q)", tc.Name, tc.Input)
			}
			if tc.LeakNeedle != "" && strings.Contains(got, tc.LeakNeedle) {
				t.Errorf("Go redact.Redact leaked %q in %s: %q", tc.LeakNeedle, tc.Name, got)
			}
		} else if got != tc.Input {
			t.Errorf("Go redact.Redact over-redacted benign %s: got %q, want %q", tc.Name, got, tc.Input)
		}
	}

	// 2. Verify Python fyr_workflow_lib.redact_text on the exact same corpus.
	corpusJSON, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	const pyParity = `
import importlib.util, json, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
cases = json.loads(sys.argv[2])
errs = []
for tc in cases:
    inp = tc["input"]
    out = wf.redact_text(inp)
    if tc["must_redact"]:
        if out == inp or "[REDACTED]" not in out:
            errs.append(f"Python missed {tc['name']}: out={out!r}")
        elif tc.get("leak_needle") and tc["leak_needle"] in out:
            errs.append(f"Python leaked needle in {tc['name']}: out={out!r}")
        # Idempotency check
        out2 = wf.redact_text(out)
        if out2 != out:
            errs.append(f"Python non-idempotent on {tc['name']}: {out!r} -> {out2!r}")
    else:
        if out != inp:
            errs.append(f"Python over-redacted benign {tc['name']}: got {out!r}, want {inp!r}")
if errs:
    raise AssertionError("\n".join(errs))

# SD12: Pin every pattern in Python _REDACT_PATTERNS to the shared Go+Python parity corpus
# so adding a vendor token family in Python without matching Go support fails parity.
must_redact_inputs = [tc["input"] for tc in cases if tc["must_redact"]]
uncovered = [
    idx for idx, pat in enumerate(wf._REDACT_PATTERNS)
    if not any(pat.search(inp) for inp in must_redact_inputs)
]
if uncovered:
    raise AssertionError(f"Python _REDACT_PATTERNS entries missing shared Go+Python parity cases: {uncovered}")

# Python-specific punctuation, quoted JSON escape, and sensitive-key redaction checks.
py_redact_cases = [
    ("DB_PASS" + "WORD=!s3cr3t99", "s3cr3t99"),
    ("TOK" + "EN=abc:mysecretvalue1234", "mysecretvalue1234"),
    ("API_" + "KEY=v1~secretvalue1234", "secretvalue1234"),
    ("pass" + "word: !s3cr3t99", "s3cr3t99"),
    ("DB_PASS" + "WORD=ab!word#123", "word#123"),
    ("DB_PASS" + "WORD=myvalue==", "=="),
    ('{"pass' + 'word": "it\'s_a_secret_123"}', "secret_123"),
    ('{"pass' + 'word": "abc\\"def_secret"}', "def_secret"),
    ("sec" + "ret_key=my_secret_value_123", "my_secret_value_123"),
    ("acc" + "ess_key=my_access_value_123", "my_access_value_123"),
    ("Account" + 'Key = "SyntheticSpacedAcct99=="', "SyntheticSpacedAcct99"),
    ("SharedAccess" + "Key = 'SyntheticSpacedShared99'", "SyntheticSpacedShared99"),
    ("storage_" + 'key = "SyntheticSpacedStorage99"', "SyntheticSpacedStorage99"),
    ('{"Account' + 'Key": "SyntheticJsonAcct99=="}', "SyntheticJsonAcct99"),
    ('{"storage_' + 'key": "SyntheticJsonStorage99"}', "SyntheticJsonStorage99"),
    ("line1\\nhttps://" + "user:SyntheticEscUrlPass99" + "@example.com/repo", "SyntheticEscUrlPass99"),
]
for raw, needle in py_redact_cases:
    out = wf.redact_text(raw)
    if "[REDACTED]" not in out or needle in out:
        raise AssertionError(f"Python missed or leaked in {raw!r}: got {out!r}")
    if wf.redact_text(out) != out:
        raise AssertionError(f"Python non-idempotent on {raw!r}: {out!r} -> {wf.redact_text(out)!r}")

# URL-credential regex ReDoS regression guard: adversarial long non-matching strings must stay linear and fast.
import time
url_pats = [p for p in wf._REDACT_PATTERNS if "//" in p.pattern and "@" in p.pattern]
if len(url_pats) < 2:
    raise AssertionError(f"expected >= 2 URL-credential patterns, got {len(url_pats)}")
for label, adv in (
    ("long_alpha", "a" * 50000),
    ("long_dotted", "a." * 25000),
    ("long_url_no_at", "https://" + "a" * 50000),
    ("long_url_colons", "https://" + "a:" * 15000),
    ("long_url_user_pass_no_at", "https://" + "a" * 25000 + ":" + "b" * 25000),
):
    t0 = time.monotonic()
    for up in url_pats:
        if up.sub("[REDACTED]", adv) != adv:
            raise AssertionError(f"adversarial benign string {label} was modified by URL regex")
    dt = time.monotonic() - t0
    if dt > 0.5:
        raise AssertionError(f"URL regex backtracking too slow on {label}: {dt:.3f}s")

sensitive_dict = {
    "sec" + "ret_key": "val_sec_1",
    "acc" + "ess_key": "val_acc_2",
    "Account" + "Key": "val_acct_3",
    "SharedAccess" + "Key": "val_shared_4",
    "storage_" + "key": "val_stor_5",
    "AZURE_STORAGE_" + "KEY": "val_azstor_6",
    "db_pa" + "ss": "val_db_pass_7",
    "ftp_pw" + "d": "val_ftp_pwd_8",
    "api_" + "key_prod": "val_api_prod_9",
    "tok" + "en_v2": "val_tok_v2_10",
    "sec" + "ret_2026": "val_sec_2026_11",
    "cook" + "ie": "sid=abc123",
    "set-cook" + "ie": "sid=xyz789",
    "creden" + "tials": "cred_val_3",
    "bear" + "er": "bearer_val_4",
    "safe_key": "normal_value",
    "storage_key_name": "bucket-alpha",
    "account_name": "acct-alpha",
}
redacted_dict = wf.redact_value(sensitive_dict)
for k in sensitive_dict:
    want = sensitive_dict[k] if k in ("safe_key", "storage_key_name", "account_name") else "[REDACTED]"
    if redacted_dict.get(k) != want:
        raise AssertionError(f"redact_value({k!r}) = {redacted_dict.get(k)!r}, want {want!r}")

# SD16: redact_value preserves numeric token-count metrics while redacting string/API/overlong values.
metric_dict = {
    "tok" + "ens_in": 245000,
    "tok" + "en_count": 42000,
    "input_tok" + "ens": 180000,
    "mean_" + "tok" + "en_efficiency": 4.8630137,
    "api_" + "key_prod": "SyntheticDictKey99",
    "api_est_tok" + "ens": 123456,
}
redacted_metrics = wf.redact_value(metric_dict)
for k in ("tok" + "ens_in", "tok" + "en_count", "input_tok" + "ens", "mean_" + "tok" + "en_efficiency"):
    if redacted_metrics.get(k) != metric_dict[k]:
        raise AssertionError(f"redact_value over-redacted metric {k!r}: got {redacted_metrics.get(k)!r}")
for k in ("api_" + "key_prod", "api_est_tok" + "ens"):
    if redacted_metrics.get(k) != "[REDACTED]":
        raise AssertionError(f"redact_value missed sensitive {k!r}: got {redacted_metrics.get(k)!r}")
if wf.redact_value({"tok" + "ens_in": "SyntheticNotNum99"}).get("tok" + "ens_in") != "[REDACTED]":
    raise AssertionError("redact_value missed string value under tokens_in")

# Python-specific benign near-misses & idempotency preservation checks.
py_benign = [
    "cli --pass" + "word-file /etc/secrets/pw",
    "cli --tok" + "en-file /etc/secrets/tok",
    "cli --pass" + "word --help",
    "cli --pass" + "word [REDACTED]",
    "Auth" + "orization: [REDACTED]",
    '{"Auth' + 'orization": "[REDACTED]", "Accept": "application/json"}',
    "Auth" + "orization:\nNextLineSafe",
    "DB_PASS" + "WORD=true",
    "DB_PASS" + "WORD=[REDACTED]",
    '{"pass' + 'word": "[REDACTED]"}',
    "Account" + 'Key="[REDACTED]"',
    "Account" + "Key='[REDACTED]'",
    "Account" + "Key=[REDACTED];EndpointSuffix=core.windows.net",
    "storage_" + 'key=""',
    "storage_" + "key_name=my-bucket",
    "Account" + "Key=\nNextLineSafe",
]
for raw in py_benign:
    out = wf.redact_text(raw)
    if out != raw:
        raise AssertionError(f"Python over-redacted benign near-miss: got {out!r}, want {raw!r}")
`
	if out, err := exec.Command(pyBin, "-B", "-c", pyParity, absLib, string(corpusJSON)).CombinedOutput(); err != nil {
		t.Fatalf("Python redaction parity failed: %v\n%s", err, out)
	}
}

func TestWorkflowRedactionOrphanPEMTail(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	j := func(parts ...string) string { return strings.Join(parts, "") }
	b64A := "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"
	b64B := "9fK2mP7qR8sT1uV3wX4yZ5aB6cD7eF8g=="
	rsaOpen := j("-----BEG", "IN ", "RSA PRI", "VATE KEY-----")
	rsaEnd := j("-----E", "ND ", "RSA PRI", "VATE KEY-----")
	pgpEnd := j("-----E", "ND ", "PGP PRI", "VATE KEY BLOCK-----")
	ecEnd := j("-----E", "ND ", "EC PRI", "VATE KEY-----")
	dashEnd := j("–––––E", "ND ", "RSA PRI", "VATE KEY–––––")
	nulFooter := j("-----E", "ND ", "RSA PRI\x00", "VATE KEY-----")
	nulBody := "MIIEpAIBAAKCAQEA\x007v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T"
	nulHeader := "Proc-\x00Type: 4,ENCRYPTED"

	type orphanCase struct {
		Name       string `json:"name"`
		Input      string `json:"input"`
		Want       string `json:"want,omitempty"`
		MustKeep   string `json:"must_keep,omitempty"`
		MustDrop   string `json:"must_drop,omitempty"`
		ExpectSame bool   `json:"expect_same,omitempty"`
	}

	var huge strings.Builder
	huge.WriteString("top\n")
	for i := range 138 {
		fmt.Fprintf(&huge, "MIIEpAIBAAKCAQEA%04d7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R\n", i)
	}

	cases := []orphanCase{
		// Must-redact orphan PEM tails
		{Name: "plain_tail", Input: "Prose.\nbefore\n" + b64A + "\n" + b64B + "\nwxyz\n" + rsaEnd + "\nafter\n", Want: "Prose.\nbefore\n[REDACTED]\nafter\n"},
		{Name: "pem_headers_and_blank", Input: "Sum: ok\n\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,0123456789ABCDEF\n\n" + b64A + "\n" + rsaEnd + "\nafter\n", Want: "Sum: ok\n\n[REDACTED]\nafter\n"},
		{Name: "pgp_headers_and_checksum", Input: "Keep.\n\nVersion: GnuPG v2\nComment: leaked\n\n" + b64A + "\nMIIEpAIBAAKCAQEA/aBcDeFg\nwxyz\n=Ab12\n" + pgpEnd + "\nafter\n", Want: "Keep.\n\n[REDACTED]\nafter\n"},
		{Name: "dash_rewritten_footer", Input: "keep\n" + b64A + "\n" + dashEnd + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "lowercase_footer", Input: "keep\n" + b64A + "\n" + strings.ToLower(rsaEnd) + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "chained_orphan_before_open", Input: "before\n" + b64A + "\n" + rsaEnd + rsaOpen + "\nFAKEBODY2\n" + rsaEnd + "\nafter\n", Want: "before\n[REDACTED]\nafter\n"},
		{Name: "prose_before_orphan_footer", Input: "Summary\nDetails\n" + rsaEnd + "\nafter\n", Want: "Summary\nDetails\n[REDACTED]\nafter\n"},
		{Name: "same_line_b64_before_footer", Input: "keep\n" + b64A + rsaEnd + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "benign_note_then_ec_footer", Input: "keep\n" + b64A + "\n" + j("-----E", "ND NOTE----- ") + ecEnd + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "cert_orphan_footer", Input: "keep\n" + b64A + "\n" + j("-----E", "ND CERT", "IFICATE-----") + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "nul_in_footer", Input: "keep\n" + b64A + "\n" + b64B + "\n" + nulFooter + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "nul_in_body_plain_footer", Input: "keep\n" + nulBody + "\n" + b64B + "\n" + rsaEnd + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "nul_in_header_and_footer", Input: "keep\n" + nulHeader + "\n\n" + nulBody + "\n" + nulFooter + "\nafter\n", Want: "keep\n[REDACTED]\nafter\n"},
		{Name: "bounded_lookback_128", Input: huge.String() + rsaEnd + "\nafter\n", MustKeep: "top\nMIIEpAIBAAKCAQEA0000", MustDrop: "MIIEpAIBAAKCAQEA0137"},
		{Name: "benign_path_preserved_above_orphan", Input: "/usr/local/bin/myapp\n2026/12/28\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n" + b64A + "\n" + rsaEnd + "\nafter\n", Want: "/usr/local/bin/myapp\n2026/12/28\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n[REDACTED]\nafter\n"},

		// Benign near-misses (MUST NOT be redacted)
		{Name: "benign_four_dashes", Input: "keep\n" + b64A + "\n----" + "END RSA key\n", ExpectSame: true},
		{Name: "benign_unclosed_five_dashes", Input: "keep\n" + b64A + "\n-----" + "END RSA key\n", ExpectSame: true},
		{Name: "benign_end_note", Input: "keep\n" + b64A + "\n" + j("-----E", "ND NOTE-----") + "\nafter\n", ExpectSame: true},
		{Name: "benign_end_section", Input: "keep\n" + b64A + "\n" + j("-----E", "ND SECTION-----") + "\nafter\n", ExpectSame: true},
		{Name: "benign_end_monkey", Input: "keep\n" + b64A + "\n" + j("-----E", "ND MONKEY-----") + "\nafter\n", ExpectSame: true},
		{Name: "benign_send_prose", Input: "// do not send pri" + "vate key over http\n", ExpectSame: true},
		{Name: "benign_concat_code", Input: `pemClose := "` + j("-----E", "ND PRIV") + `" + "` + j("ATE KEY-----") + `"` + "\n", ExpectSame: true},
		// Benign footer before a real open must NOT consume preceding base64 as an orphan tail.
		{Name: "benign_note_before_real_open", Input: "keep\n" + b64A + "\n" + j("-----E", "ND NOTE----- ") + rsaOpen + "\nFAKEBODY\n" + rsaEnd + "\nafter\n", Want: "keep\n" + b64A + "\n" + j("-----E", "ND NOTE----- ") + "[REDACTED]\nafter\n"},
	}

	payload, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	const pyOrphan = `
import importlib.util, json, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
cases = json.loads(sys.argv[2])
errs = []
for tc in cases:
    inp = tc["input"]
    out = wf.redact_text(inp)
    if tc.get("expect_same"):
        if out != inp:
            errs.append(f"{tc['name']}: over-redacted: got {out!r}, want {inp!r}")
        continue
    if tc.get("want"):
        if out != tc["want"]:
            errs.append(f"{tc['name']}: got {out!r}, want {tc['want']!r}")
    if tc.get("must_keep") and tc["must_keep"] not in out:
        errs.append(f"{tc['name']}: missing must_keep {tc['must_keep']!r} in {out!r}")
    if tc.get("must_drop") and tc["must_drop"] in out:
        errs.append(f"{tc['name']}: leaked must_drop {tc['must_drop']!r} in {out!r}")
    if wf.redact_text(out) != out:
        errs.append(f"{tc['name']}: non-idempotent: {out!r} -> {wf.redact_text(out)!r}")

# Directly verify _find_secret_spans returns a span covering the full orphan tail (not just footer).
sample = "keep\n" + "MIIEpAIBAAKCAQEA7v8x9y0z1A2B3C4D5E6F7G8H9I0J1K2L3M4N5O6P7Q8R9S0T\n" + "-----E" + "ND RSA PRI" + "VATE KEY-----\nafter\n"
spans = wf._find_secret_spans(sample)
covered = wf._apply_redaction_spans(sample, spans)
if covered != "keep\n[REDACTED]\nafter\n":
    errs.append(f"_find_secret_spans direct check failed: spans={spans!r} covered={covered!r}")

if errs:
    raise AssertionError("\n".join(errs))
`
	if out, err := exec.Command(pyBin, "-B", "-c", pyOrphan, absLib, string(payload)).CombinedOutput(); err != nil {
		t.Fatalf("Python orphan-PEM redaction failed: %v\n%s", err, out)
	}
}

func TestWorkflowLibModularSplitAndSymlinkRefusal(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	countLines := func(path string) int {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if len(raw) == 0 {
			return 0
		}
		n := strings.Count(string(raw), "\n")
		if raw[len(raw)-1] != '\n' {
			n++
		}
		return n
	}

	// 1. Verify LOC bounds and workflow helper invariants (valid stem, loaded by facade, bytecode disabled, <= 600 LOC).
	if n := countLines("workflows/fyr_workflow_lib.py"); n > 600 {
		t.Errorf("workflows/fyr_workflow_lib.py has %d LOC, want <= 600", n)
	}
	if n := countLines("workflows/phase_loop.py"); n > 1030 {
		t.Errorf("workflows/phase_loop.py has %d LOC, want <= 1030", n)
	}
	facadeSrc, err := os.ReadFile("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatalf("read workflows/fyr_workflow_lib.py: %v", err)
	}
	helperNameRe := regexp.MustCompile(`^fyr_wf_[a-z][a-z0-9_]*\.py$`)
	helpers, err := filepath.Glob("workflows/fyr_wf_*.py")
	if err != nil {
		t.Fatal(err)
	}
	if len(helpers) < 3 {
		t.Fatalf("expected >= 3 workflows/fyr_wf_*.py sibling modules, got %v", helpers)
	}
	for _, h := range helpers {
		base := filepath.Base(h)
		if !helperNameRe.MatchString(base) {
			t.Errorf("helper %s violates naming pattern ^fyr_wf_[a-z][a-z0-9_]*\\.py$", h)
		}
		if !strings.Contains(string(facadeSrc), `"`+base+`"`) {
			t.Errorf("orphan helper %s is not loaded by workflows/fyr_workflow_lib.py", h)
		}
		hSrc, err := os.ReadFile(h)
		if err != nil {
			t.Fatalf("read %s: %v", h, err)
		}
		if !strings.Contains(string(hSrc), "sys.dont_write_bytecode = True") {
			t.Errorf("%s missing sys.dont_write_bytecode = True", h)
		}
		if n := countLines(h); n > 600 {
			t.Errorf("%s has %d LOC, want <= 600", h, n)
		}
	}

	// 2. Verify all public/private symbols are re-exported on fyr_workflow_lib and symlinked helper is refused.
	baseDir := t.TempDir()
	goodDir := filepath.Join(baseDir, "good")
	symDir := filepath.Join(baseDir, "sym")
	for _, d := range []string{goodDir, symDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	allLibFiles := append([]string{"workflows/fyr_workflow_lib.py"}, helpers...)
	for _, src := range allLibFiles {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(src)
		if err := os.WriteFile(filepath.Join(goodDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if name == filepath.Base(helpers[0]) {
			if err := os.Symlink(filepath.Join(goodDir, name), filepath.Join(symDir, name)); err != nil {
				t.Skip("symlinks unavailable")
			}
		} else {
			if err := os.WriteFile(filepath.Join(symDir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	const pySplitCheck = `
import importlib.util, sys
sys.dont_write_bytecode = True
orig_path = list(sys.path)
good_lib, sym_lib = sys.argv[1:3]

spec = importlib.util.spec_from_file_location("fyr_workflow_lib_good", good_lib)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)
assert sys.path == orig_path, f"sys.path mutated: {sys.path!r}"

required_exports = (
    "MODEL_ID_RE", "_TIER_ALIASES", "_FENCE", "_REDACT_PATTERNS", "_SENSITIVE_KEY_RE",
    "PICK_TIMEOUT_SEC", "MAX_HEADLESS_PROMPT_BYTES", "MAX_HEADLESS_OUTPUT_BYTES", "MAX_HEADLESS_STDERR_BYTES",
    "DEFAULT_MAX_CONCURRENCY", "_HEADLESS_TIMEOUT_GRACE_SEC",
    "is_quota_exhausted_error", "ModelCircuitBreaker",
    "redact_text", "redact_value", "fence_data", "safe_err_reason", "safe_cli_tail",
    "safe_slug", "as_bool", "clamp_timeout", "_has_control_chars",
    "expand_home_path", "normalize_fyr_home", "resolve_bin_with_reason", "resolve_bin", "headless_env",
    "normalize_family", "model_family", "model_subfamily", "is_tier_alias", "valid_model_id", "_valid_model_id",
    "resolve_caller_model", "resolve_caller_family", "is_cross_family_model", "is_cross_subfamily_model",
    "exec_cli_enabled", "cross_family_enabled", "make_route", "_pick_judge_model", "_pick_judge_panel",
    "resolve_fallback_diverse_routes", "_evaluate_picked_diversity", "check_model_policy", "resolve_cross_family_route",
    "strip_json_fences", "unwrap_agy_json", "safe_artifact_rel",
    "_write_temp_artifact", "_place_artifact_atomic", "_scrub_existing_artifact_fd",
    "scrub_artifact_file", "ensure_artifact_file", "_step_no_symlink_dir_fd", "_open_agents_dir_fd",
    "_ensure_agents_gc_marker_fd", "ensure_agents_gc_marker",
    "run_subprocess_bounded", "_exec_agy_headless", "clamp_concurrency", "HeadlessFailoverRunner",
    "run_headless_cross_family", "record_orchestration_run", "make_run_row", "routing_summary", "routing_log_line",
)
missing = [name for name in required_exports if not hasattr(wf, name)]
assert not missing, f"missing re-exports on fyr_workflow_lib: {missing}"

# Symlinked sibling helper must be refused with ImportError.
try:
    spec2 = importlib.util.spec_from_file_location("fyr_workflow_lib_sym", sym_lib)
    wf2 = importlib.util.module_from_spec(spec2)
    spec2.loader.exec_module(wf2)
except ImportError as exc:
    assert "symlink" in str(exc).lower(), f"expected symlink ImportError, got {exc!r}"
else:
    raise AssertionError("symlinked fyr_wf_*.py sibling was loaded instead of refused")
assert sys.path == orig_path, f"sys.path mutated on error: {sys.path!r}"

# Backlog #10: Unbound sibling modules must fail closed with RuntimeError before _bind_deps().
import asyncio, json, os
good_dir = os.path.dirname(good_lib)
for mod_file, calls in (
    ("fyr_wf_artifacts.py", [("redact_text", ("secret",)), ("_has_control_chars", ("abc",))]),
    ("fyr_wf_routing.py", [("safe_err_reason", ("err",)), ("headless_env", ()), ("resolve_bin", ("fyr",))]),
    ("fyr_wf_headless.py", [("safe_err_reason", ("err",)), ("headless_env", ()), ("ensure_artifact_file", ("a", "b"))]),
):
    sp = importlib.util.spec_from_file_location("unbound_" + mod_file[:-3], os.path.join(good_dir, mod_file))
    um = importlib.util.module_from_spec(sp)
    sp.loader.exec_module(um)
    for fn_name, fn_args in calls:
        try:
            getattr(um, fn_name)(*fn_args)
        except RuntimeError as exc:
            assert "_bind_deps" in str(exc), f"{mod_file}.{fn_name} RuntimeError missing _bind_deps hint: {exc}"
        else:
            raise AssertionError(f"{mod_file}.{fn_name} failed open instead of raising RuntimeError before _bind_deps")

# Backlog #10: _exec_agy_headless must validate route["model"] strictly before spawning subprocess.
for bad_model in ("", "   ", "--flag-inject", "claude opus", "model\nnewline", "pro", None, 123):
    out, err = asyncio.run(wf._exec_agy_headless("hi", {"type": "object"}, {"agy_bin": "/bin/echo", "model": bad_model}, 5))
    assert out is None and err and "model" in err.lower(), f"bad model {bad_model!r} was not rejected: {(out, err)!r}"

# Backlog #10: unwrap_agy_json error/status/JSON messages must be sanitized via safe_err_reason (redact creds + strip ctrl chars).
sample_val = "".join(["gh", "p_", "A" * 36])
for payload, want_sub in (
    (json.dumps({"error": f"boom\n\x07v={sample_val}"}), "agy error:"),
    (json.dumps({"status": f"FAIL\x00{sample_val}", "response": ""}), "agy status"),
    (f"not-json {sample_val}", "invalid JSON output:"),
):
    parsed, err = wf.unwrap_agy_json(payload)
    assert parsed is None and err and want_sub in err, f"unexpected unwrap result: {(parsed, err)!r}"
    assert sample_val not in err, f"unwrap_agy_json leaked cred: {err!r}"
    assert "\n" not in err and "\x07" not in err and "\x00" not in err, f"unwrap_agy_json kept control chars: {err!r}"

# Backlog #14: Facade wrappers must not mutate _mod_headless module globals per call.
orig_mh_prompt = wf._mod_headless.MAX_HEADLESS_PROMPT_BYTES
orig_mh_out = wf._mod_headless.MAX_HEADLESS_OUTPUT_BYTES
orig_mh_err = wf._mod_headless.MAX_HEADLESS_STDERR_BYTES
orig_mh_grace = wf._mod_headless._HEADLESS_TIMEOUT_GRACE_SEC
orig_mh_pick = wf._mod_headless.PICK_TIMEOUT_SEC
wf.MAX_HEADLESS_PROMPT_BYTES = 12345
wf.MAX_HEADLESS_OUTPUT_BYTES = 23456
wf.MAX_HEADLESS_STDERR_BYTES = 34567
wf._HEADLESS_TIMEOUT_GRACE_SEC = 0
wf.PICK_TIMEOUT_SEC = 2
asyncio.run(wf.run_subprocess_bounded([sys.executable, "-c", "pass"], timeout_sec=5))
asyncio.run(wf._exec_agy_headless("x" * 20000, {"type": "object"}, {"agy_bin": "/bin/echo", "model": "claude-opus-5-5-high"}, 5))
asyncio.run(wf.record_orchestration_run({"exec_cli": False}, {"id": "noop"}))
assert wf._mod_headless.MAX_HEADLESS_PROMPT_BYTES == orig_mh_prompt, "_mod_headless.MAX_HEADLESS_PROMPT_BYTES mutated"
assert wf._mod_headless.MAX_HEADLESS_OUTPUT_BYTES == orig_mh_out, "_mod_headless.MAX_HEADLESS_OUTPUT_BYTES mutated"
assert wf._mod_headless.MAX_HEADLESS_STDERR_BYTES == orig_mh_err, "_mod_headless.MAX_HEADLESS_STDERR_BYTES mutated"
assert wf._mod_headless._HEADLESS_TIMEOUT_GRACE_SEC == orig_mh_grace, "_mod_headless._HEADLESS_TIMEOUT_GRACE_SEC mutated"
assert wf._mod_headless.PICK_TIMEOUT_SEC == orig_mh_pick, "_mod_headless.PICK_TIMEOUT_SEC mutated"
`
	if out, err := exec.Command(pyBin, "-B", "-c", pySplitCheck, filepath.Join(goodDir, "fyr_workflow_lib.py"), filepath.Join(symDir, "fyr_workflow_lib.py")).CombinedOutput(); err != nil {
		t.Fatalf("modular split/symlink check failed: %v\n%s", err, out)
	}
}

func TestWfRedactReviewHardening(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found")
	}
	pyCheck := `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("fyr_wf_redact", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

# 1. Slack app-level (xapp-1-), refresh (xoxe-1-), and underscore-adjacent tokens must redact completely without backtracking leak.
for tok in (
    "xa" + "pp-1-A0123456789-9876543210-abcdef012345",
    "xo" + "xe-1-MyTokenRefreshValue0123456789",
    "xo" + "xb-1234567890-abcdef123456-secretTail99",
):
    red = mod.redact_text("prefix " + tok + "_suffix")
    assert "secretTail99" not in red and tok not in red, f"leaked {tok!r} in {red!r}"

# 2. JSON-escaped \n orphan PEM tail must redact preceding base64 key body lines.
body = "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhg"
end_marker = "-----E" + "ND " + "RSA PRIV" + "ATE KEY-----"
raw = '{"err":"' + body + '\\n' + body + '\\n' + end_marker + '"}'
red_esc = mod.redact_text(raw)
assert body not in red_esc and end_marker not in red_esc, f"escaped orphan PEM leaked: {red_esc!r}"

# 3. Complete non-private PEM CERTIFICATE block must not trigger 128-line orphan key lookback.
cert = "-----BEG" + "IN CERTIFICATE-----\n" + body + "\n-----E" + "ND CERTIFICATE-----"
red_cert = mod.redact_text(cert)
assert red_cert == cert, f"complete CERTIFICATE block unexpectedly altered: {red_cert!r}"

# 4. SD16: NUL-interleaved bare pass / suffixed keys, iterative scan after benign prose/metrics, and ReDoS guard.
import time
nul_cred = "D\x00B_PA" + "SS=SyntheticNulPass99"
red_nul_cred = mod.redact_text(nul_cred)
assert "SyntheticNulPass99" not in red_nul_cred and "[REDACTED]" in red_nul_cred, f"NUL bare pass leaked: {red_nul_cred!r}"
nul_key = "API_\x00" + "KEY_PROD=SyntheticNulProdKey99"
red_nul_key = mod.redact_text(nul_key)
assert "SyntheticNulProdKey99" not in red_nul_key and "[REDACTED]" in red_nul_key, f"NUL suffixed key leaked: {red_nul_key!r}"

mixed_prose = "// Must-pa" + "ss: db_pa" + "ss: SyntheticAfterProse99"
red_mixed_prose = mod.redact_text(mixed_prose)
assert red_mixed_prose.startswith("// Must-pa" + "ss: ") and "SyntheticAfterProse99" not in red_mixed_prose, f"prose+secret scan failed: {red_mixed_prose!r}"

mixed_metric = "tok" + "ens_in=245000 api_" + "key_prod=SyntheticAfterMetric99"
red_mixed_metric = mod.redact_text(mixed_metric)
assert red_mixed_metric.startswith("tok" + "ens_in=245000 ") and "SyntheticAfterMetric99" not in red_mixed_metric, f"metric+secret scan failed: {red_mixed_metric!r}"

spaced_json = '{"api ' + 'key prod": "SyntheticSpacedJsonKey99"}'
red_spaced = mod.redact_text(spaced_json)
assert "SyntheticSpacedJsonKey99" not in red_spaced and "[REDACTED]" in red_spaced, f"spaced JSON suffixed key leaked: {red_spaced!r}"

for label, adv in (
    ("long_assign_prefix", "a_" * 5000 + "tok" + "en" + "_b" * 5000),
    ("long_assign_no_val", "db_" + "pass_" + "x" * 20000 + " "),
):
    t0 = time.monotonic()
    assert mod.redact_text(adv) == adv, f"adversarial benign string {label} was modified"
    dt = time.monotonic() - t0
    assert dt < 0.5, f"assign regex backtracking too slow on {label}: {dt:.3f}s"
`
	if out, err := exec.Command(pyBin, "-B", "-c", pyCheck, filepath.Join("workflows", "fyr_workflow_lib.py")).CombinedOutput(); err != nil {
		t.Fatalf("fyr_wf_redact review hardening check failed: %v\n%s", err, out)
	}
}
