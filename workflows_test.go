package fyr

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	paths = append(paths, "workflows_test.go")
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

	t.Run("hunters native pro fallback and safe external artifact path", func(t *testing.T) {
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
		if len(res.Calls) != 3 || res.Calls[0].Model != "flash" || res.Calls[1].Model != "pro" || res.Calls[2].Model != "pro" {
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
printf '{"conversation_id":"d1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":".agents/scratch/agents/reviewer-2026-11-30-demo-audit-disprover.md","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"summary":"disprover ok"}}\n'`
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
		for _, name := range []string{"fyr_workflow_lib.py", "audit_parallel.py"} {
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
		for _, marker := range []string{
			"INJECT_STATE_PATH", "INJECT_PROJECT_ROOT", "INJECT_CWD",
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
		// Verify single-line stripping on metadata lines inside fenced block.
		for _, pair := range [][2]string{
			{"project_root:", "INJECT_PROJECT_ROOT"},
			{"cwd:", "INJECT_CWD"},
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

		// Also verify headless hunter prompt and disprover prompt fence all metadata.
		captureFile := filepath.Join(opts.homeDir, "captured-headless-prompt.txt")
		candJSON, _ := json.Marshal(sampleCand)
		agyCap := `printf '%s' "$2" > "` + captureFile + `"
printf '{"conversation_id":"c1","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"sec","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"ok"}}\n'`
		hCapOpts := newEnv(t, pickClaude, agyCap)
		_ = runWorkflowScriptWithOpts(t, script, map[string]any{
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
		rawHeadless, err := os.ReadFile(captureFile)
		if err != nil {
			t.Fatalf("read captured headless prompt: %v", err)
		}
		hlFenced, hlUnfenced := splitFenced(t, string(rawHeadless))
		for _, marker := range []string{"INJECT_HEADLESS_STATE", "INJECT_PROJECT_ROOT", "INJECT_CWD", "INJECT_INVARIANTS", "INJECT_EVIDENCE_ID", "INJECT_GROUP_ID", "INJECT_LENS_FILE"} {
			if !strings.Contains(hlFenced, marker) {
				t.Errorf("headless hunter prompt missing %q inside fenced block", marker)
			}
			if strings.Contains(hlUnfenced, marker) {
				t.Errorf("headless hunter prompt leaked %q OUTSIDE fenced block:\n%s", marker, hlUnfenced)
			}
		}

		// Disprover prompt metadata fencing.
		dOpts := newEnv(t, pickGemini, `echo "unexpected agy" >&2; exit 99`)
		dOpts.mocks = map[string]map[string]any{
			"reviewer": {"verdicts": []any{sampleVerdict}, "confirmed_count": 1, "rejected_count": 0, "needs_validation_count": 0, "summary": "ok"},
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
		for _, marker := range []string{"INJECT_DISP_STATE", "INJECT_DISP_ROOT", "INJECT_DISP_CWD", "INJECT_DISP_INV", "INJECT_DISP_EV"} {
			if !strings.Contains(dFenced, marker) {
				t.Errorf("disprover prompt missing %q inside fenced block", marker)
			}
			if strings.Contains(dUnfenced, marker) {
				t.Errorf("disprover prompt leaked %q OUTSIDE fenced block:\n%s", marker, dUnfenced)
			}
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
        "_os_ancestor_symlinks", "_is_realpath_clean", "_redact_key_blocks", "_redact_text",
        "_mkdir_0700_no_symlink", "_write_temp_file", "_place_artifact_atomic", "_open_artifact_fd", "_write_external_artifact",
    ):
        keep.append(n)
mod = ast.Module(body=keep, type_ignores=[])
errors = []
ns = {"errno": errno, "os": os, "re": re, "stat": stat, "sys": sys, "log": lambda msg: errors.append(msg)}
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

	t.Run("headless agy propagates cwd and strips inherited GIT_* env", func(t *testing.T) {
		candJSON, _ := json.Marshal(sampleCand)
		verdictJSON, _ := json.Marshal(sampleVerdict)
		targetCwd := t.TempDir()
		capFile := filepath.Join(t.TempDir(), "agy-env-cwd.txt")
		agyBody := `{
  printf 'WORKDIR=%s\n' "$(pwd)"
  printf 'GIT_DIR=%s\n' "${GIT_DIR:-}"
  printf 'GIT_WORK_TREE=%s\n' "${GIT_WORK_TREE:-}"
  printf 'GIT_TERMINAL_PROMPT=%s\n' "${GIT_TERMINAL_PROMPT:-}"
  printf 'GIT_NO_LAZY_FETCH=%s\n' "${GIT_NO_LAZY_FETCH:-}"
} > "` + capFile + `"
printf '{"conversation_id":"env1","status":"SUCCESS","denied_actions":[],"structured_output":{"verdicts":[` + string(verdictJSON) + `],"artifact_path":"","confirmed_count":1,"rejected_count":0,"needs_validation_count":0,"summary":"env ok"}}\n'`
		opts := newEnv(t, pickClaude, agyBody)
		opts.extraEnv = map[string]string{
			"GIT_DIR":       "/poison/git-dir",
			"GIT_WORK_TREE": "/poison/work-tree",
		}
		res := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":           "disprover",
			"scope_slug":      "demo",
			"date":            "2026-11-30",
			"candidates_json": []any{sampleCand},
			"cwd":             targetCwd,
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
		wantRealCwd, err := filepath.EvalSymlinks(targetCwd)
		if err != nil {
			wantRealCwd = targetCwd
		}
		if !strings.Contains(got, "WORKDIR="+wantRealCwd+"\n") && !strings.Contains(got, "WORKDIR="+targetCwd+"\n") {
			t.Errorf("headless agy did not run in args.cwd %q:\n%s", targetCwd, got)
		}
		if !strings.Contains(got, "GIT_DIR=\n") {
			t.Errorf("headless agy inherited GIT_DIR:\n%s", got)
		}
		if !strings.Contains(got, "GIT_WORK_TREE=\n") {
			t.Errorf("headless agy inherited GIT_WORK_TREE:\n%s", got)
		}
		if !strings.Contains(got, "GIT_TERMINAL_PROMPT=0\n") || !strings.Contains(got, "GIT_NO_LAZY_FETCH=1\n") {
			t.Errorf("headless agy missing GIT_TERMINAL_PROMPT=0 or GIT_NO_LAZY_FETCH=1:\n%s", got)
		}

		// Also verify fallback to args.project_root when args.cwd is omitted (hunters phase).
		projTarget := t.TempDir()
		capFile2 := filepath.Join(t.TempDir(), "agy-proj-cwd.txt")
		agyBody2 := `printf 'WORKDIR=%s\n' "$(pwd)" > "` + capFile2 + `"
printf '{"conversation_id":"env2","status":"SUCCESS","denied_actions":[],"structured_output":{"group_id":"code","agent":"reviewer","status":"COMPLETE","artifact_path":"","candidate_count":1,"candidates":[` + string(candJSON) + `],"summary":"ok"}}\n'`
		opts2 := newEnv(t, pickClaude, agyBody2)
		res2 := runWorkflowScriptWithOpts(t, script, map[string]any{
			"phase":        "hunters",
			"scope_slug":   "demo",
			"date":         "2026-11-30",
			"lens_groups":  []map[string]any{lensGroups[1]},
			"project_root": projTarget,
			"cross_family": true,
		}, opts2)
		if res2.Output["status"] != "PASS" {
			t.Fatalf("hunters project_root cwd status = %v, want PASS", res2.Output["status"])
		}
		raw2, err := os.ReadFile(capFile2)
		if err != nil {
			t.Fatalf("read captured project_root cwd: %v", err)
		}
		wantProjReal, err := filepath.EvalSymlinks(projTarget)
		if err != nil {
			wantProjReal = projTarget
		}
		if !strings.Contains(string(raw2), "WORKDIR="+wantProjReal+"\n") && !strings.Contains(string(raw2), "WORKDIR="+projTarget+"\n") {
			t.Errorf("headless agy did not fall back to args.project_root %q:\n%s", projTarget, string(raw2))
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
