package fyr

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

type workflowAgentCall struct {
	AgentID        int    `json:"agent_id"`
	Turn           int    `json:"turn"`
	TypeName       string `json:"type_name"`
	Role           string `json:"role"`
	Model          string `json:"model"`
	Workspace      string `json:"workspace"`
	Prompt         string `json:"prompt"`
	StandingPrompt string `json:"standing_prompt,omitempty"`
}

type workflowRunResult struct {
	Prompts []string            `json:"prompts"`
	Calls   []workflowAgentCall `json:"calls"`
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
next_aid = [0]

def phase(_name): pass
def log(_msg): pass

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
        })
        slice_id = self.role.split(":", 1)[1].strip().split(" ", 1)[0] if ":" in self.role else "s1"
        res = {
            "stage": self.type_name,
            "lens": "code-docs",
            "agent": self.type_name,
            "role": self.type_name,
            "slice_id": slice_id,
            "status": "DONE" if self.type_name == "builder" else "COMPLETE",
            "verdict": "APPROVE",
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

print(json.dumps({"prompts": prompts, "calls": calls, "output": json.loads(buf.getvalue())}))
`

type workflowExecOpts struct {
	mocks          map[string]map[string]any
	rawMocks       map[string]any
	workDir        string
	pathPrefix     string
	homeDir        string
	conversationID string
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
	cmd.Env = overrideEnv(os.Environ(), map[string]string{"FYR_WORKFLOW_MOCKS": "", "FYR_TEST_CONVERSATION_ID": ""})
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

func TestWorkflowScriptsSharedLibAndSyntax(t *testing.T) {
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

	// Verify preflight_gate.py, review_parallel.py, and audit_parallel.py delegate shared helpers to fyr_workflow_lib.
	for _, script := range []string{"workflows/preflight_gate.py", "workflows/review_parallel.py", "workflows/audit_parallel.py"} {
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
	for _, name := range []string{"fyr_workflow_lib.py", "preflight_gate.py", "review_parallel.py", "audit_parallel.py"} {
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
		res := runWorkflowScriptWithOpts(t, filepath.Join(instDir, "preflight_gate.py"), map[string]any{
			"base_ref": "v0.1.0", "run_reviewer": true, "run_security": false, "run_verifier": false,
		}, workflowExecOpts{workDir: poisonWork, homeDir: homeDir})
		if res.Output["gate_verdict"] != "SHIP" {
			t.Fatalf("installed preflight_gate gate_verdict = %v, want SHIP", res.Output["gate_verdict"])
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
			{filepath.Join(instDir, "preflight_gate.py"), `{"base_ref":"v0.1.0","run_reviewer":true,"run_security":false}`, "gate_verdict"},
			{filepath.Join(instDir, "review_parallel.py"), `{"scope_text":"git diff HEAD","lenses":["code"]}`, "results"},
			{filepath.Join(instDir, "audit_parallel.py"), `{"phase":"hunters","lens_groups":[{"id":"g1","agent":"reviewer","lens_files":["l.md"],"scope_note":"s"}]}`, "results"},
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
			{filepath.Join(instDir, "preflight_gate.py"), `{"base_ref":"v0.1.0","run_reviewer":true,"run_security":false}`},
			{filepath.Join(instDir, "audit_parallel.py"), `{"phase":"hunters","lens_groups":[{"id":"g1","agent":"reviewer","lens_files":["l.md"],"scope_note":"s"}]}`},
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

	if _, err := os.Stat(filepath.Join("workflows", "__pycache__")); err == nil {
		t.Fatal("workflows/__pycache__ created during tests; breaks go:embed all:workflows parity")
	}
}

func TestWorkflowScriptsNoSecretPatterns(t *testing.T) {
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
	const (
		script     = "workflows/audit_parallel.py"
		pickClaude = `printf '{"model":"claude-opus-5-5-high","reason":"anthropic pool healthy"}\n'`
		pickGemini = `printf '{"model":"gemini-4-carbon-high","fallback_reason":"anthropic quota low"}\n'`
	)
	sampleCand := map[string]any{
		"surface":            "security",
		"title":              "Unvalidated path join",
		"proposed_priority":  "P1",
		"confidence":         "high",
		"effort":             "S",
		"evidence_authority": "direct_code",
		"evidence_id":        "EV-01",
		"anchors":            []string{"internal/foo/bar.go:12-20"},
		"evidence_summary":   "Path joins untrusted segment without containment check.",
		"blast_radius":       "Arbitrary file read within workspace.",
		"concrete_fix":       "Validate with os.OpenRoot before opening.",
	}
	sampleVerdict := map[string]any{
		"id":                  "C-01",
		"verdict":             "confirmed",
		"confidence":          "high",
		"verified_by":         "disprover",
		"disproved_reason":    "",
		"unresolved_question": "",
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
		if len(res.Calls) != 1 || res.Calls[0].TypeName != "explorer" || res.Calls[0].Model != "flash" || res.Calls[0].Workspace != "inherit" {
			t.Fatalf("expected only explorer native flash call, got %+v", res.Calls)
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
	})

	t.Run("hunters native pro fallback and safe artifact path", func(t *testing.T) {
		opts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		opts.mocks = map[string]map[string]any{
			"explorer": {"group_id": "inv", "agent": "explorer", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "inv ok"},
			"reviewer": {"group_id": "code", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 1, "candidates": []any{sampleCand}, "summary": "code ok"},
			"security": {"group_id": "sec", "agent": "security", "status": "COMPLETE", "candidate_count": 0, "candidates": []any{}, "summary": "sec ok"},
		}
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "../../escape/repo",
			"date":         "2026/../30",
			"lens_groups":  lensGroups,
			"cross_family": true,
		}, opts)
		if len(res.Calls) != 3 || res.Calls[0].Model != "flash" || res.Calls[1].Model != "pro" || res.Calls[2].Model != "pro" {
			t.Fatalf("unexpected fallback calls: %+v", res.Calls)
		}
		for _, p := range res.Prompts {
			assertSafeArtifactPrompt(t, p)
			if !strings.Contains(strings.ToLower(p), "untrusted data") {
				t.Errorf("hunter prompt missing untrusted-data framing:\n%s", p)
			}
		}
	})

	t.Run("disprover cross-family headless and pro fallback", func(t *testing.T) {
		verdictJSON, _ := json.Marshal(sampleVerdict)
		agyBody := `case " $* " in *" --model claude-opus-5-5-high "*) ;; *) exit 3 ;; esac
printf '{"conversation_id":"d1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":".agents/scratch/agents/reviewer-2026-11-30-demo-audit-disprover.md","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"summary":"disprover ok"}}\n'`
		opts := newEnv(t, pickClaude, agyBody)
		candListJSON, _ := json.Marshal([]any{sampleCand})
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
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
		if _, err := os.Stat(filepath.Join(opts.workDir, ".agents", "scratch", "agents", "reviewer-2026-11-30-demo-audit-disprover.md")); err != nil {
			t.Fatalf("expected headless disprover artifact: %v", err)
		}

		// Native pro fallback with list candidates_json covering all 4 disprover verdict enum values.
		fbOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		fbOpts.mocks = map[string]map[string]any{
			"reviewer": {
				"verdicts": []any{
					sampleVerdict,
					map[string]any{"id": "C-02", "verdict": "needs_validation", "confidence": "medium", "verified_by": "disprover", "disproved_reason": "", "unresolved_question": "check staging"},
					map[string]any{"id": "C-03", "verdict": "rejected", "confidence": "high", "verified_by": "disprover", "disproved_reason": "guarded at caller", "unresolved_question": ""},
					map[string]any{"id": "C-04", "verdict": "resolved", "confidence": "high", "verified_by": "disprover", "disproved_reason": "fixed in HEAD", "unresolved_question": ""},
				},
				"confirmed_count":        1,
				"rejected_count":         1,
				"needs_validation_count": 1,
				"summary":                "native disprover ok",
			},
		}
		fb := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, fbOpts)
		if fb.Output["status"] != "PASS" || len(fb.Calls) != 1 || fb.Calls[0].TypeName != "reviewer" || fb.Calls[0].Model != "pro" || fb.Calls[0].Workspace != "inherit" {
			t.Fatalf("disprover fallback: status=%v calls=%+v", fb.Output["status"], fb.Calls)
		}
		if vList, _ := fb.Output["verdicts"].([]any); len(vList) != 4 {
			t.Fatalf("disprover fallback verdicts len = %d, want 4", len(vList))
		}
		assertSafeArtifactPrompt(t, fb.Calls[0].Prompt)
		if !strings.Contains(strings.ToLower(fb.Calls[0].Prompt), "untrusted data") {
			t.Errorf("disprover prompt missing untrusted-data framing:\n%s", fb.Calls[0].Prompt)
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

	t.Run("invalid headless JSON falls back to native pro", func(t *testing.T) {
		hOpts := newEnv(t, pickClaude, `printf 'not valid json{{{'\n`)
		hOpts.mocks = map[string]map[string]any{
			"reviewer": {"group_id": "code", "agent": "reviewer", "status": "COMPLETE", "candidate_count": 1, "candidates": []any{sampleCand}, "summary": "fallback ok"},
		}
		hRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"lens_groups":  []map[string]any{lensGroups[1]},
			"cross_family": true,
		}, hOpts)
		if hRes.Output["status"] != "PASS" || len(hRes.Calls) != 1 || hRes.Calls[0].Model != "pro" {
			t.Fatalf("hunters bad headless JSON: status=%v calls=%+v", hRes.Output["status"], hRes.Calls)
		}

		dOpts := newEnv(t, pickClaude, `printf '{"conversation_id":"d2","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[{"id":"C1","verdict":"confirmed","confidence":"high","verified_by":"wrong_actor","disproved_reason":"","unresolved_question":""}],"artifact_path":".agents/scratch/agents/x.md","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"summary":"bad"}}\n'`)
		dOpts.mocks = map[string]map[string]any{
			"reviewer": {"verdicts": []any{sampleVerdict}, "confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "summary": "fallback disprover ok"},
		}
		dRes := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"candidates_json": []any{sampleCand},
			"cross_family":    true,
		}, dOpts)
		if dRes.Output["status"] != "PASS" || len(dRes.Calls) != 1 || dRes.Calls[0].Model != "pro" {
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
    assert isinstance(m, ast.Constant) and m.value in ("flash", "pro"), f"bad model arg: {ast.dump(call)}"
`
		if out, err := exec.Command("python3", "-B", "-c", pyASTCheck, script).CombinedOutput(); err != nil {
			t.Fatalf("audit_parallel.py AST check failed: %v\n%s", err, out)
		}
	})
}
