package fyr

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWorkflowScriptsPreflightGateEdges(t *testing.T) {
	empty := runWorkflowScript(t, "workflows/preflight_gate.py", map[string]any{
		"base_ref":     "v0.1.0",
		"run_reviewer": "false",
		"run_security": "false",
		"run_verifier": "false",
	})
	if len(empty.Prompts) != 0 {
		t.Fatalf("string 'false' flags spawned %d dispatches; want 0", len(empty.Prompts))
	}
	if got := empty.Output["gate_verdict"]; got != "NO-SHIP" {
		t.Fatalf("zero-stage gate_verdict = %v; want NO-SHIP (fail closed)", got)
	}

	trav := runWorkflowScript(t, "workflows/preflight_gate.py", map[string]any{
		"base_ref":     "v0.1.0",
		"run_reviewer": "true",
		"run_security": false,
		"run_verifier": false,
		"version":      "../../evil/v9",
		"date":         "2026/../15",
	})
	if len(trav.Prompts) != 1 {
		t.Fatalf("got %d dispatches, want 1", len(trav.Prompts))
	}
	assertSafeArtifactPrompt(t, trav.Prompts[0])

	// Reviewer returning blocking: False + verdict: REQUEST_CHANGES must fail closed (NO-SHIP) and skip verifier.
	reqChanges := runWorkflowScriptWithMocks(t, "workflows/preflight_gate.py", map[string]any{
		"base_ref":     "v0.1.0",
		"run_reviewer": true,
		"run_security": false,
		"run_verifier": true,
	}, map[string]map[string]any{
		"reviewer": {"blocking": false, "status": "COMPLETE", "verdict": "REQUEST_CHANGES"},
	})
	if got := reqChanges.Output["gate_verdict"]; got != "NO-SHIP" {
		t.Fatalf("REQUEST_CHANGES with blocking=false yielded gate_verdict=%v; want NO-SHIP", got)
	}
	if len(reqChanges.Calls) != 1 {
		t.Fatalf("prior_blocked should skip verifier; got %d calls: %+v", len(reqChanges.Calls), reqChanges.Calls)
	}

	// Verifier returning blocking: False, status: COMPLETE, verdict: FAIL must yield NO-SHIP.
	verFail := runWorkflowScriptWithMocks(t, "workflows/preflight_gate.py", map[string]any{
		"base_ref":     "v0.1.0",
		"run_reviewer": true,
		"run_security": true,
		"run_verifier": true,
	}, map[string]map[string]any{
		"verifier": {"blocking": false, "status": "COMPLETE", "verdict": "FAIL"},
	})
	if got := verFail.Output["gate_verdict"]; got != "NO-SHIP" {
		t.Fatalf("verifier FAIL with blocking=false yielded gate_verdict=%v; want NO-SHIP", got)
	}

	// Verifier returning status: PASS + blocking: false after clean reviewer/security yields SHIP.
	verPass := runWorkflowScriptWithMocks(t, "workflows/preflight_gate.py", map[string]any{
		"base_ref":     "v0.1.0",
		"run_reviewer": true,
		"run_security": true,
		"run_verifier": true,
	}, map[string]map[string]any{
		"verifier": {"blocking": false, "status": "PASS", "verdict": "PASS"},
	})
	if got := verPass.Output["gate_verdict"]; got != "SHIP" {
		t.Fatalf("clean PASS stages yielded gate_verdict=%v; want SHIP", got)
	}

	// Regression cases (AG30): omitted blocking + FINDINGS / spaced or hyphenated verdicts / wrong stage status fail closed.
	for _, tc := range []struct {
		name      string
		sec, ver  bool
		mocks     map[string]map[string]any
		wantGate  string
		wantCalls int
	}{
		{
			name:      "security FINDINGS with omitted blocking",
			sec:       true,
			ver:       true,
			mocks:     map[string]map[string]any{"security": {"blocking": nil, "status": "COMPLETE", "verdict": "FINDINGS"}},
			wantGate:  "NO-SHIP",
			wantCalls: 2,
		},
		{
			name:      "reviewer spaced REQUEST CHANGES with omitted blocking",
			sec:       false,
			ver:       true,
			mocks:     map[string]map[string]any{"reviewer": {"blocking": nil, "status": "COMPLETE", "verdict": "REQUEST CHANGES"}},
			wantGate:  "NO-SHIP",
			wantCalls: 1,
		},
		{
			name:      "reviewer hyphenated request-changes",
			sec:       false,
			ver:       true,
			mocks:     map[string]map[string]any{"reviewer": {"blocking": false, "status": "COMPLETE", "verdict": "request-changes"}},
			wantGate:  "NO-SHIP",
			wantCalls: 1,
		},
		{
			name:      "reviewer IN PROGRESS status blocks",
			sec:       false,
			ver:       true,
			mocks:     map[string]map[string]any{"reviewer": {"blocking": false, "status": "IN PROGRESS", "verdict": "APPROVE"}},
			wantGate:  "NO-SHIP",
			wantCalls: 1,
		},
		{
			name:      "security PASS status (not COMPLETE) blocks",
			sec:       true,
			ver:       true,
			mocks:     map[string]map[string]any{"security": {"blocking": false, "status": "PASS", "verdict": "CLEAR"}},
			wantGate:  "NO-SHIP",
			wantCalls: 2,
		},
		{
			name:      "reviewer non-canonical stage blocks",
			sec:       false,
			ver:       true,
			mocks:     map[string]map[string]any{"reviewer": {"stage": "reviewer-code", "blocking": false, "status": "COMPLETE", "verdict": "APPROVE"}},
			wantGate:  "NO-SHIP",
			wantCalls: 1,
		},
		{
			name: "clean security CLEAR + reviewer APPROVE + verifier PASS yields SHIP",
			sec:  true,
			ver:  true,
			mocks: map[string]map[string]any{
				"security": {"blocking": false, "status": "COMPLETE", "verdict": "CLEAR"},
				"verifier": {"blocking": false, "status": "PASS", "verdict": "PASS"},
			},
			wantGate:  "SHIP",
			wantCalls: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := runWorkflowScriptWithMocks(t, "workflows/preflight_gate.py", map[string]any{
				"base_ref":     "v0.1.0",
				"run_reviewer": true,
				"run_security": tc.sec,
				"run_verifier": tc.ver,
			}, tc.mocks)
			if got := res.Output["gate_verdict"]; got != tc.wantGate {
				t.Fatalf("%s: gate_verdict=%v, want %s", tc.name, got, tc.wantGate)
			}
			if len(res.Calls) != tc.wantCalls {
				t.Fatalf("%s: got %d calls, want %d: %+v", tc.name, len(res.Calls), tc.wantCalls, res.Calls)
			}
		})
	}

	const pySchemaCheck = `
import ast, sys
tree = ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])
body = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef))
    or (isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id == "STAGE_SCHEMA" for t in n.targets))
]
ns = {}
exec(compile(ast.Module(body=body, type_ignores=[]), sys.argv[1], "exec"), ns)
stage_enum = ns["STAGE_SCHEMA"]["properties"]["stage"].get("enum")
assert stage_enum == ["reviewer", "security", "verifier"], f"STAGE_SCHEMA stage enum={stage_enum}"
enum = ns["STAGE_SCHEMA"]["properties"]["verdict"].get("enum")
want = ["APPROVE", "APPROVE_WITH_NITS", "REQUEST_CHANGES", "CLEAR", "FINDINGS", "PASS", "FAIL", "BLOCKED"]
assert enum == want, f"STAGE_SCHEMA verdict enum={enum}, want {want}"
`
	if out, err := exec.Command("python3", "-B", "-c", pySchemaCheck, "workflows/preflight_gate.py").CombinedOutput(); err != nil {
		t.Fatalf("preflight_gate.py STAGE_SCHEMA check failed: %v\n%s", err, out)
	}
}

func TestWorkflowScriptsReviewParallelEdges(t *testing.T) {
	res := runWorkflowScript(t, "workflows/review_parallel.py", map[string]any{
		"scope_text": "git diff HEAD",
		"scope_slug": "../../escape/dir",
		"date":       "2026/../15",
		"lenses":     []string{"code", "docs"},
	})
	if len(res.Prompts) != 1 {
		t.Fatalf("code+docs should merge into 1 dispatch, got %d", len(res.Prompts))
	}
	assertSafeArtifactPrompt(t, res.Prompts[0])

	// String lenses ("code, docs") must split on commas/whitespace and merge into 1 code-docs dispatch.
	strRes := runWorkflowScript(t, "workflows/review_parallel.py", map[string]any{
		"scope_text": "git diff HEAD",
		"lenses":     "code, docs",
	})
	if len(strRes.Prompts) != 1 {
		t.Fatalf("string 'code, docs' should merge into 1 dispatch, got %d", len(strRes.Prompts))
	}
	if len(strRes.Calls) != 1 || strRes.Calls[0].TypeName != "reviewer" || strRes.Calls[0].Model != "pro" {
		t.Fatalf("string 'code, docs' unexpected call: %+v", strRes.Calls)
	}

	// Mixed explorer + reviewer lenses pass literal model="flash" and model="pro".
	mixed := runWorkflowScript(t, "workflows/review_parallel.py", map[string]any{
		"scope_text": "git diff HEAD",
		"lenses":     "project, security",
	})
	if len(mixed.Calls) != 2 || mixed.Calls[0].Model != "flash" || mixed.Calls[1].Model != "pro" {
		t.Fatalf("mixed explorer+security models = %+v, want [flash, pro]", mixed.Calls)
	}

	// AST check: _build_dispatch has < 50 lines and every agent(...) call in _run_one passes literal model="flash" or model="pro".
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	const pyASTCheck = `
import ast, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    tree = ast.parse(f.read(), sys.argv[1])
funcs = {n.name: n for n in tree.body if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef))}
bd = funcs.get("_build_dispatch")
assert bd is not None, "missing _build_dispatch"
lines = bd.end_lineno - bd.lineno + 1
assert lines < 50, f"_build_dispatch has {lines} lines, want < 50"
ro = funcs.get("_run_one")
assert ro is not None, "missing _run_one"
agent_calls = [
    n for n in ast.walk(ro)
    if isinstance(n, ast.Call) and isinstance(n.func, ast.Name) and n.func.id == "agent"
]
assert len(agent_calls) >= 2, f"expected >= 2 literal agent(...) calls in _run_one, got {len(agent_calls)}"
for call in agent_calls:
    kw = {k.arg: k.value for k in call.keywords}
    m = kw.get("model")
    assert isinstance(m, ast.Constant) and m.value in ("flash", "pro"), f"non-literal or bad model arg: {ast.dump(call)}"
`
	if out, err := exec.Command("python3", "-B", "-c", pyASTCheck, "workflows/review_parallel.py").CombinedOutput(); err != nil {
		t.Fatalf("review_parallel.py AST check failed: %v\n%s", err, out)
	}
}

func TestWorkflowScriptsCrossFamilyRouting(t *testing.T) {
	const (
		pickClaude = `printf '{"model":"claude-opus-5-5-high","reason":"anthropic pool healthy"}\n'`
		pickGemini = `printf '{"model":"gemini-4-carbon-high","fallback_reason":"anthropic quota low"}\n'`
		failIfRun  = `echo "unexpected invocation" >&2; exit 99`
	)
	newEnv := func(t *testing.T, fyrBody, agyBody string) workflowExecOpts {
		t.Helper()
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		writeFakeBin(t, binDir, "fyr", fyrBody)
		writeFakeBin(t, binDir, "agy", agyBody)
		return workflowExecOpts{workDir: workDir, pathPrefix: binDir, homeDir: homeDir}
	}

	t.Run("review_parallel headless success and explorer stays flash", func(t *testing.T) {
		opts := newEnv(t,
			`[ "$1" = "models" ] && [ "$2" = "--pick" ] && [ "$3" = "judge" ] && [ "$4" = "--json" ] || exit 2`+"\n"+pickClaude,
			`case " $* " in *" --model claude-opus-5-5-high "*) ;; *) exit 3 ;; esac`+"\n"+
				`printf '{"conversation_id":"c1","status":"SUCCESS","denied_actions":[],"structured_output":{"lens":"code","agent":"reviewer","verdict":"APPROVE","artifact_path":".agents/scratch/agents/reviewer-2026-11-21-demo-code.md","high_findings":0,"summary":"headless review ok"}}\n'`,
		)
		res := runWorkflowScriptWithOpts(t, "workflows/review_parallel.py", map[string]any{
			"scope_text": "git diff HEAD", "scope_slug": "demo", "date": "2026-11-21",
			"lenses": []string{"project", "code"}, "cross_family": true,
		}, opts)
		routing, _ := res.Output["model_routing"].(map[string]any)
		if routing["enabled"] != true || routing["model"] != "claude-opus-5-5-high" || routing["source"] != "fyr-models-pick" {
			t.Fatalf("unexpected model_routing: %+v", routing)
		}
		if len(res.Calls) != 1 || res.Calls[0].TypeName != "explorer" || res.Calls[0].Model != "flash" {
			t.Fatalf("expected only explorer native flash call, got %+v", res.Calls)
		}
		art, err := os.ReadFile(filepath.Join(opts.workDir, ".agents", "scratch", "agents", "reviewer-2026-11-21-demo-code.md"))
		if err != nil || !strings.Contains(string(art), "claude-opus-5-5-high") || !strings.Contains(string(art), "headless review ok") {
			t.Fatalf("expected headless artifact with model and summary, err=%v content=%q", err, art)
		}
	})

	for _, tc := range []struct {
		name, fyrBody, agyBody, wantSource string
	}{
		{
			"review_parallel denied_actions falls back to native pro", pickClaude,
			`printf '{"conversation_id":"c2","status":"SUCCESS","denied_actions":[{"tool":"write_file"}],"structured_output":{"lens":"code","agent":"reviewer","verdict":"APPROVE","artifact_path":".agents/scratch/agents/x.md","high_findings":0,"summary":"denied"}}\n'`,
			"fyr-models-pick",
		},
		{"review_parallel agy nonzero exit falls back to native pro", pickClaude, `echo "headless error" >&2; exit 1`, "fyr-models-pick"},
		{"review_parallel gemini pick skips agy and falls back", pickGemini, failIfRun, "fallback-gemini"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := newEnv(t, tc.fyrBody, tc.agyBody)
			res := runWorkflowScriptWithOpts(t, "workflows/review_parallel.py", map[string]any{
				"scope_text": "git diff HEAD", "lenses": []string{"code"}, "cross_family": true,
			}, opts)
			routing, _ := res.Output["model_routing"].(map[string]any)
			if routing["source"] != tc.wantSource {
				t.Fatalf("routing source = %v, want %s (%+v)", routing["source"], tc.wantSource, routing)
			}
			if len(res.Calls) != 1 || res.Calls[0].TypeName != "reviewer" || res.Calls[0].Model != "pro" {
				t.Fatalf("expected fallback native pro call, got %+v", res.Calls)
			}
		})
	}

	t.Run("preflight_gate cross-family success raw JSON and fallbacks", func(t *testing.T) {
		for _, tc := range []struct {
			name, fyrBody, agyBody string
			wantCalls              int
			wantArt                bool
		}{
			{
				"envelope success", pickClaude,
				`printf '{"conversation_id":"p1","status":"SUCCESS","denied_actions":[],"structured_output":{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/reviewer-2026-11-21-preflight-v9.9.0.md","not_examined":"none","summary":"ship ready"}}\n'`,
				0, true,
			},
			{
				"raw stage JSON with status COMPLETE", pickClaude,
				`printf '{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/reviewer-2026-11-21-preflight-v9.9.0.md","not_examined":"none","summary":"raw json ok"}\n'`,
				0, true,
			},
			{
				"denied_actions falls back to native pro", pickClaude,
				`printf '{"conversation_id":"p2","status":"SUCCESS","denied_actions":[{"tool":"run_command"}],"structured_output":{}}\n'`,
				1, false,
			},
			{"gemini pick skips agy and uses native pro", pickGemini, failIfRun, 1, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				opts := newEnv(t, tc.fyrBody, tc.agyBody)
				res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
					"base_ref": "v9.8.0", "version": "v9.9.0", "date": "2026-11-21",
					"run_reviewer": true, "run_security": false, "run_verifier": false, "cross_family": true,
				}, opts)
				if res.Output["gate_verdict"] != "SHIP" || len(res.Calls) != tc.wantCalls {
					t.Fatalf("gate=%v calls=%d (want SHIP, %d): %+v", res.Output["gate_verdict"], len(res.Calls), tc.wantCalls, res.Calls)
				}
				if tc.wantCalls == 1 && res.Calls[0].Model != "pro" {
					t.Fatalf("fallback model = %q, want pro", res.Calls[0].Model)
				}
				if tc.wantArt {
					if _, err := os.Stat(filepath.Join(opts.workDir, ".agents", "scratch", "agents", "reviewer-2026-11-21-preflight-v9.9.0.md")); err != nil {
						t.Fatalf("expected artifact file: %v", err)
					}
				}
			})
		}
	})

	t.Run("runtime-aware default honors CONVERSATION_ID and FYR_WORKFLOW_MOCKS", func(t *testing.T) {
		opts := newEnv(t, pickClaude,
			`printf '{"conversation_id":"c3","status":"SUCCESS","denied_actions":[],"structured_output":{"lens":"code","agent":"reviewer","verdict":"APPROVE","artifact_path":".agents/scratch/agents/reviewer-today-worktree-code.md","high_findings":0,"summary":"auto cross-family"}}\n'`,
		)
		opts.conversationID = "conv-live-1"
		on := runWorkflowScriptWithOpts(t, "workflows/review_parallel.py", map[string]any{
			"scope_text": "git diff HEAD", "lenses": []string{"code"},
		}, opts)
		if routing, _ := on.Output["model_routing"].(map[string]any); routing["enabled"] != true || len(on.Calls) != 0 {
			t.Fatalf("CONVERSATION_ID default should enable cross-family: routing=%+v calls=%+v", routing, on.Calls)
		}

		for _, tc := range []struct {
			name   string
			args   map[string]any
			convID string
			mocks  map[string]map[string]any
		}{
			{"no CONVERSATION_ID", map[string]any{"scope_text": "git diff HEAD", "lenses": []string{"code"}}, "", nil},
			{"CONVERSATION_ID with FYR_WORKFLOW_MOCKS", map[string]any{"scope_text": "git diff HEAD", "lenses": []string{"code"}}, "conv-live-2", map[string]map[string]any{}},
			{"CONVERSATION_ID with explicit cross_family=false", map[string]any{"scope_text": "git diff HEAD", "lenses": []string{"code"}, "cross_family": false}, "conv-live-3", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				o := newEnv(t, failIfRun, failIfRun)
				o.conversationID, o.mocks = tc.convID, tc.mocks
				off := runWorkflowScriptWithOpts(t, "workflows/review_parallel.py", tc.args, o)
				if routing, _ := off.Output["model_routing"].(map[string]any); routing["enabled"] != false || len(off.Calls) != 1 {
					t.Fatalf("%s: expected disabled routing + 1 native call, got routing=%+v calls=%+v", tc.name, routing, off.Calls)
				}
			})
		}
	})
}

func initTestGitRange(t *testing.T, files []string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = overrideEnv(os.Environ(), map[string]string{"GIT_DIR": "", "GIT_WORK_TREE": ""})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("-c", "commit.gpgsign=false", "commit", "-m", "init")
	runGit("-c", "tag.gpgSign=false", "tag", "v1.0.0")
	for _, rel := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// "+rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("-c", "commit.gpgsign=false", "commit", "-m", "changes")
	return dir
}

func promptArtifactRel(t *testing.T, prompt string) string {
	t.Helper()
	assertSafeArtifactPrompt(t, prompt)
	_, rest, _ := strings.Cut(prompt, "at `.agents/scratch/agents/")
	if i := strings.IndexAny(rest, "` \n"); i >= 0 {
		rest = rest[:i]
	}
	return ".agents/scratch/agents/" + rest
}

func TestWorkflowScriptsPreflightGateAutoSharding(t *testing.T) {
	const forbidGoTest = "Do NOT run `go test`"

	t.Run("under threshold stays unsharded and forbids go test", func(t *testing.T) {
		var files []string
		for i := 1; i <= 10; i++ {
			files = append(files, fmt.Sprintf("internal/gate/f%02d.go", i))
		}
		res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
			"base_ref": "v1.0.0", "run_reviewer": true, "run_security": true, "run_verifier": false,
		}, workflowExecOpts{workDir: initTestGitRange(t, files)})
		if sc, ok := res.Output["shard_count"].(float64); !ok || int(sc) != 0 || len(res.Calls) != 2 {
			t.Fatalf("shard_count=%v calls=%d, want 0 and 2", res.Output["shard_count"], len(res.Calls))
		}
		for _, c := range res.Calls {
			if !strings.Contains(c.Prompt, forbidGoTest) {
				t.Errorf("%s prompt missing %q", c.TypeName, forbidGoTest)
			}
			if c.TypeName == "security" && strings.Contains(c.Prompt, "out-of-shard observations") {
				t.Errorf("unsharded security prompt unexpectedly included sharded verdict parity note:\n%s", c.Prompt)
			}
		}
	})

	var files25 []string
	for i := 1; i <= 7; i++ {
		files25 = append(files25, fmt.Sprintf("cmd/fyr/c%02d.go", i))
	}
	for i := 1; i <= 6; i++ {
		files25 = append(files25, fmt.Sprintf("internal/gate/g%02d.go", i), fmt.Sprintf("internal/hooks/h%02d.go", i), fmt.Sprintf("docs/d%02d.md", i))
	}
	repo25 := initTestGitRange(t, files25)

	var shardCount int
	var sec2SliceID string
	t.Run("over 20 files shards reviewer and security by directory", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
			"base_ref": "v1.0.0", "run_reviewer": true, "run_security": true, "run_verifier": true,
		}, workflowExecOpts{workDir: repo25, mocks: map[string]map[string]any{"verifier": {"blocking": false, "status": "PASS", "verdict": "PASS"}}})
		scFloat, ok := res.Output["shard_count"].(float64)
		shardCount = int(scFloat)
		if !ok || shardCount < 2 || res.Output["gate_verdict"] != "SHIP" {
			t.Fatalf("shard_count=%v gate_verdict=%v, want >=2 and SHIP", res.Output["shard_count"], res.Output["gate_verdict"])
		}
		var revCalls, secCalls, verCalls []workflowAgentCall
		for _, c := range res.Calls {
			switch c.TypeName {
			case "reviewer":
				revCalls = append(revCalls, c)
			case "security":
				secCalls = append(secCalls, c)
				if strings.Contains(c.Role, "shard 2/") {
					_, after, _ := strings.Cut(c.Role, ":")
					sec2SliceID, _, _ = strings.Cut(strings.TrimSpace(after), " ")
				}
			case "verifier":
				verCalls = append(verCalls, c)
			}
		}
		if len(revCalls) != shardCount || len(secCalls) != shardCount || len(verCalls) != 1 || sec2SliceID == "" {
			t.Fatalf("calls rev=%d sec=%d ver=%d sliceID=%q, want %d/%d/1", len(revCalls), len(secCalls), len(verCalls), sec2SliceID, shardCount, shardCount)
		}
		seenArt, revAll, secAll := map[string]bool{}, "", ""
		for _, c := range append(append([]workflowAgentCall{}, revCalls...), secCalls...) {
			art := promptArtifactRel(t, c.Prompt)
			if seenArt[art] {
				t.Fatalf("duplicate artifact path across shards: %s", art)
			}
			seenArt[art] = true
			if !strings.Contains(c.Prompt, forbidGoTest) {
				t.Errorf("%s (%s) prompt missing %q", c.TypeName, c.Role, forbidGoTest)
			}
			if c.TypeName == "reviewer" {
				revAll += "\n" + c.Prompt
			} else {
				secAll += "\n" + c.Prompt
			}
		}
		for _, p := range files25 {
			if !strings.Contains(revAll, p) || !strings.Contains(secAll, p) {
				t.Errorf("changed path %q missing across reviewer or security shard prompts", p)
			}
		}
		if !strings.Contains(revCalls[0].Prompt, "## Docs lens") || strings.Contains(revCalls[len(revCalls)-1].Prompt, "## Docs lens") {
			t.Errorf("expected range-wide --docs lens on primary living-docs shard only")
		}
		for _, rc := range revCalls {
			for _, want := range []string{
				`"$HOME/.local/bin/fyr"`,
				"never fall back to `go run ./cmd/fyr`",
				"APPROVE|APPROVE_WITH_NITS|REQUEST_CHANGES|BLOCKED",
				"Resolved SHAs:",
			} {
				if !strings.Contains(rc.Prompt, want) {
					t.Errorf("sharded reviewer (%s) prompt missing %q", rc.Role, want)
				}
			}
		}
		for _, sc := range secCalls {
			for _, want := range []string{
				"Verdict: CLEAR",
				"out-of-shard observations",
				"non-blocking advisory note",
				"TODO.md",
				"Backlog",
				"never downgrade in-blast-radius high-severity findings",
				`"$HOME/.local/bin/fyr"`,
				"never fall back to `go run ./cmd/fyr`",
				"CLEAR|FINDINGS|BLOCKED",
				"Resolved SHAs:",
			} {
				if !strings.Contains(sc.Prompt, want) {
					t.Errorf("sharded security (%s) prompt missing %q:\n%s", sc.Role, want, sc.Prompt)
				}
			}
			if strings.Contains(sc.Role, "shard 1/") {
				if !strings.Contains(sc.Prompt, "shard 1 owns any repo-wide dependency vulnerability scan") {
					t.Errorf("shard 1 security prompt missing dependency scan ownership note")
				}
			} else if !strings.Contains(sc.Prompt, "do NOT re-run repo-wide dependency vulnerability scans") {
				t.Errorf("non-shard-1 security prompt (%s) missing dependency scan skip note", sc.Role)
			}
		}
		refDoc, err := os.ReadFile(filepath.Join("skills", "fyr-preflight", "references", "verification-and-gates.md"))
		if err != nil {
			t.Fatalf("read verification-and-gates.md: %v", err)
		}
		if !strings.Contains(string(refDoc), "never downgrade in-blast-radius high-severity findings") {
			t.Errorf("skills/fyr-preflight/references/verification-and-gates.md missing sharded security blast-radius clause")
		}
	})

	t.Run("mocked shard failure yields NO-SHIP and skips verifier", func(t *testing.T) {
		if shardCount < 2 || sec2SliceID == "" {
			probe := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
				"base_ref": "v1.0.0", "run_reviewer": true, "run_security": true, "run_verifier": false,
			}, workflowExecOpts{workDir: repo25})
			scFloat, _ := probe.Output["shard_count"].(float64)
			shardCount = int(scFloat)
			for _, c := range probe.Calls {
				if c.TypeName == "security" && strings.Contains(c.Role, "shard 2/") {
					_, after, _ := strings.Cut(c.Role, ":")
					sec2SliceID, _, _ = strings.Cut(strings.TrimSpace(after), " ")
				}
			}
		}
		for _, tc := range []struct {
			name  string
			mocks map[string]map[string]any
		}{
			{"reviewer REQUEST_CHANGES", map[string]map[string]any{"reviewer": {"blocking": false, "status": "COMPLETE", "verdict": "REQUEST_CHANGES"}}},
			{"single security shard FINDINGS", map[string]map[string]any{"security:" + sec2SliceID: {"blocking": false, "status": "COMPLETE", "verdict": "FINDINGS"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
					"base_ref": "v1.0.0", "run_reviewer": true, "run_security": true, "run_verifier": true,
				}, workflowExecOpts{workDir: repo25, mocks: tc.mocks})
				if res.Output["gate_verdict"] != "NO-SHIP" || len(res.Calls) != shardCount*2 {
					t.Fatalf("%s: gate=%v calls=%d, want NO-SHIP and %d", tc.name, res.Output["gate_verdict"], len(res.Calls), shardCount*2)
				}
			})
		}
	})

	t.Run("end-to-end docs shard picker selects shard 2 when Track 1 docs sort after code", func(t *testing.T) {
		var filesS2 []string
		for i := 1; i <= 20; i++ {
			filesS2 = append(filesS2, fmt.Sprintf("cmd/fyr/c%02d.go", i))
		}
		filesS2 = append(filesS2, "features/guide.md", "skills/demo/SKILL.md")
		repoS2 := initTestGitRange(t, filesS2)
		res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
			"base_ref": "v1.0.0", "run_reviewer": true, "run_security": false, "run_verifier": false,
		}, workflowExecOpts{workDir: repoS2})
		if len(res.Calls) != 2 {
			t.Fatalf("expected 2 reviewer shards, got %d", len(res.Calls))
		}
		if strings.Contains(res.Calls[0].Prompt, "## Docs lens") {
			t.Errorf("shard 1 (code-only) unexpectedly received --docs lens")
		}
		if !strings.Contains(res.Calls[1].Prompt, "## Docs lens") || !strings.Contains(res.Calls[1].Prompt, "FULL release range") {
			t.Errorf("shard 2 (Track 1 living docs) missing range-wide ## Docs lens")
		}
	})

	t.Run("unsafe git refs and shard helper boundaries", func(t *testing.T) {
		for _, badRef := range []string{"--output=pwn", "v1.0.0..HEAD", "v1.0.0 HEAD"} {
			res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
				"base_ref": badRef, "run_reviewer": true, "run_security": false, "run_verifier": false,
			}, workflowExecOpts{workDir: repo25})
			if sc, ok := res.Output["shard_count"].(float64); !ok || int(sc) != 0 || len(res.Calls) != 1 {
				t.Fatalf("badRef %q: shard_count=%v calls=%d, want 0 and 1", badRef, res.Output["shard_count"], len(res.Calls))
			}
		}
		const pyHelpers = `
import ast, sys
src = open(sys.argv[1], encoding="utf-8").read()
tree = ast.parse(src, sys.argv[1])
body = [n for n in tree.body if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef)) or (isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id == "SHARD_FILE_THRESHOLD" for t in n.targets))]
ns = {}
exec(compile(ast.Module(body=body, type_ignores=[]), sys.argv[1], "exec"), ns)
ns["_wf"] = ns["_load_workflow_lib"]()
assert ns["_dir_bucket"]("README.md") == "root" and ns["_dir_bucket"](r"docs\g.md") == "docs"
assert ns["_dir_bucket"](r"internal\gate\sub\a.go") == "internal/gate"
assert ns["_build_file_shards"]([f"a/f{i}.go" for i in range(20)]) == []
split = ns["_build_file_shards"]([f"internal/gate/f{i:02d}.go" for i in range(25)])
assert [len(s["files"]) for s in split] == [20, 5] and [s["index"] for s in split] == [1, 2]
assert ns["_changed_files_in_range"]("", "HEAD") == [] and ns["_changed_files_in_range"]("v1.0.0", "HEAD\x00x") == []
# Living-docs shard picker: selects Track 1 living docs first, then harness Markdown, else shard 1; ignores .agents/ and AGENTS.md.
s_living = [{"index": 1, "total": 2, "label": ".agents", "files": [".agents/rules/x.md", "AGENTS.md"]}, {"index": 2, "total": 2, "label": "docs", "files": ["docs/guide.md"]}]
assert ns["_pick_docs_shard_index"](s_living) == 2
s_harness = [{"index": 1, "total": 2, "label": "cmd", "files": ["cmd/fyr/main.go"]}, {"index": 2, "total": 2, "label": "skills", "files": ["skills/a/SKILL.md"]}]
assert ns["_pick_docs_shard_index"](s_harness) == 2
s_code_only = [{"index": 1, "total": 2, "label": "cmd", "files": ["cmd/fyr/main.go"]}, {"index": 2, "total": 2, "label": "internal", "files": ["internal/a/b.go"]}]
assert ns["_pick_docs_shard_index"](s_code_only) == 1
assert ns["_is_living_doc"]("README.md") and ns["_is_living_doc"]("Workflow.md") and ns["_is_living_doc"]("features/x.md")
assert not ns["_is_living_doc"]("AGENTS.md") and not ns["_is_living_doc"](".agents/rules/x.md") and not ns["_is_living_doc"]("skills/fyr-review/SKILL.md")
`
		if out, err := exec.Command("python3", "-B", "-c", pyHelpers, "workflows/preflight_gate.py").CombinedOutput(); err != nil {
			t.Fatalf("helper check failed: %v\n%s", err, out)
		}
	})
}

func TestWorkflowPreflightGateNotExaminedContract(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	const pyValidateCheck = `
import ast, sys
sys.dont_write_bytecode = True
src = open(sys.argv[1], encoding="utf-8").read()
tree = ast.parse(src, sys.argv[1])
wanted = {"STAGE_SCHEMA", "_VALID_STAGES", "_VALID_STATUSES", "_VALID_VERDICTS", "_ROLE_PREAMBLES"}
body = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef))
    or (isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id in wanted for t in n.targets))
]
ns = {}
exec(compile(ast.Module(body=body, type_ignores=[]), sys.argv[1], "exec"), ns)
ns["_wf"] = ns["_load_workflow_lib"]()

spec = {"stage": "reviewer", "type_name": "reviewer", "artifact": ".agents/scratch/agents/reviewer-today-preflight-v1.md"}
base = {
    "stage": "reviewer", "agent": "reviewer", "status": "COMPLETE", "verdict": "APPROVE",
    "blocking": False, "artifact_path": ".agents/scratch/agents/reviewer-today-preflight-v1.md",
    "summary": "all checks ok",
}

# Must-fail: omitted, null, empty, whitespace-only, and non-string not_examined must be rejected.
bad_cases = [
    ("omitted", dict(base)),
    ("null", {**base, "not_examined": None}),
    ("empty", {**base, "not_examined": ""}),
    ("whitespace", {**base, "not_examined": "  \t\n  "}),
    ("int", {**base, "not_examined": 123}),
    ("bool", {**base, "not_examined": False}),
    ("list", {**base, "not_examined": ["docs/a.md"]}),
    ("dict", {**base, "not_examined": {"file": "docs/a.md"}}),
]
for label, payload in bad_cases:
    res, err = ns["_validate_stage_result"](payload, spec)
    assert res is None and err and "not_examined" in err, f"{label}: want rejection mentioning not_examined, got res={res!r} err={err!r}"

# Valid non-empty string disclosures (both "none" and explicit non-blocking disclosures) succeed in _validate_stage_result and _stage_blocked.
valid_cases = [
    ("reviewer", "COMPLETE", "APPROVE", "none", "none"),
    ("reviewer", "COMPLETE", "APPROVE_WITH_NITS", "  docs/unchanged.md (outside shard 1/2)  ", "docs/unchanged.md (outside shard 1/2)"),
    ("security", "COMPLETE", "CLEAR", "unmodified fixtures (outside shard 2/2)", "unmodified fixtures (outside shard 2/2)"),
    ("verifier", "PASS", "PASS", "cloud deploy tier not owed for docs-only delta", "cloud deploy tier not owed for docs-only delta"),
]
for stage, status, verdict, raw_ne, want_ne in valid_cases:
    st_spec = {"stage": stage, "type_name": stage, "artifact": f".agents/scratch/agents/{stage}-today-preflight-v1.md"}
    payload = {
        "stage": stage, "agent": stage, "status": status, "verdict": verdict,
        "blocking": False, "artifact_path": st_spec["artifact"],
        "not_examined": raw_ne, "summary": "verified",
    }
    res, err = ns["_validate_stage_result"](payload, st_spec)
    assert err is None and res is not None, f"{stage}/{verdict}: unexpected rejection err={err!r}"
    assert res["not_examined"] == want_ne, f"{stage}/{verdict}: not_examined={res['not_examined']!r}, want {want_ne!r}"
    assert ns["_stage_blocked"](res) is False, f"{stage}/{verdict} with valid non-empty not_examined must not block: {res!r}"

# Valid non-empty not_examined with blocking=True still blocks.
res_blk, err_blk = ns["_validate_stage_result"]({**base, "blocking": True, "not_examined": "skipped auth.go"}, spec)
assert err_blk is None and res_blk is not None and ns["_stage_blocked"](res_blk) is True
`
	if out, err := exec.Command("python3", "-B", "-c", pyValidateCheck, "workflows/preflight_gate.py").CombinedOutput(); err != nil {
		t.Fatalf("preflight_gate not_examined contract check failed: %v\n%s", err, out)
	}

	// End-to-end headless cross-family check: omitted/whitespace not_examined triggers native fallback,
	// whereas valid non-empty disclosure succeeds without fallback and yields SHIP.
	const pickClaude = `printf '{"model":"claude-opus-5-5-high","reason":"anthropic pool healthy"}\n'`
	for _, tc := range []struct {
		name      string
		stageArg  string
		agyBody   string
		wantCalls int
		wantArt   string
	}{
		{
			name:      "omitted not_examined falls back to native pro",
			stageArg:  "reviewer",
			agyBody:   `printf '{"conversation_id":"p1","status":"SUCCESS","denied_actions":[],"structured_output":{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/reviewer-2026-12-01-preflight-v9.9.0.md","summary":"missing not_examined"}}\n'`,
			wantCalls: 1,
		},
		{
			name:      "whitespace not_examined falls back to native pro",
			stageArg:  "reviewer",
			agyBody:   `printf '{"conversation_id":"p2","status":"SUCCESS","denied_actions":[],"structured_output":{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/reviewer-2026-12-01-preflight-v9.9.0.md","not_examined":"   ","summary":"blank not_examined"}}\n'`,
			wantCalls: 1,
		},
		{
			name:      "valid non-empty security disclosure passes without fallback",
			stageArg:  "security",
			agyBody:   `printf '{"conversation_id":"p3","status":"SUCCESS","denied_actions":[],"structured_output":{"stage":"security","agent":"security","status":"COMPLETE","verdict":"CLEAR","blocking":false,"artifact_path":".agents/scratch/agents/security-2026-12-01-preflight-v9.9.0.md","not_examined":"docs/archive.md (outside shard)","summary":"security clear"}}\n'`,
			wantCalls: 0,
			wantArt:   "docs/archive.md (outside shard)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
			writeFakeBin(t, binDir, "fyr", pickClaude)
			writeFakeBin(t, binDir, "agy", tc.agyBody)
			res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
				"base_ref": "v9.8.0", "version": "v9.9.0", "date": "2026-12-01",
				"run_reviewer": tc.stageArg == "reviewer",
				"run_security": tc.stageArg == "security",
				"run_verifier": false,
				"cross_family": true,
			}, workflowExecOpts{workDir: workDir, pathPrefix: binDir, homeDir: homeDir})
			if res.Output["gate_verdict"] != "SHIP" || len(res.Calls) != tc.wantCalls {
				t.Fatalf("%s: gate=%v calls=%d (want SHIP, %d): %+v", tc.name, res.Output["gate_verdict"], len(res.Calls), tc.wantCalls, res.Calls)
			}
			if tc.wantArt != "" {
				artPath := filepath.Join(workDir, ".agents", "scratch", "agents", tc.stageArg+"-2026-12-01-preflight-v9.9.0.md")
				raw, err := os.ReadFile(artPath)
				if err != nil || !strings.Contains(string(raw), tc.wantArt) {
					t.Fatalf("%s: artifact %s missing %q (err=%v): %q", tc.name, artPath, tc.wantArt, err, raw)
				}
			}
		})
	}

	t.Run("native agent fallback passes through _validate_stage_result and fails closed", func(t *testing.T) {
		badNativeCases := []struct {
			name string
			mock map[string]any
		}{
			{"omitted not_examined", map[string]any{"not_examined": nil}},
			{"empty not_examined", map[string]any{"not_examined": ""}},
			{"whitespace not_examined", map[string]any{"not_examined": "  \t\n "}},
			{"non-string not_examined", map[string]any{"not_examined": 123}},
			{"invalid verdict", map[string]any{"verdict": "SHIP_IT"}},
			{"empty summary", map[string]any{"summary": "   "}},
			{"non-bool blocking", map[string]any{"blocking": "false"}},
			{"non-object payload", map[string]any{"__raw__": "not-a-dict"}},
		}
		for _, tc := range badNativeCases {
			t.Run("direct/"+tc.name, func(t *testing.T) {
				res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
					"base_ref": "v0.1.0", "run_reviewer": true, "run_security": false, "run_verifier": true,
				}, workflowExecOpts{
					workDir: t.TempDir(), homeDir: t.TempDir(),
					mocks: map[string]map[string]any{
						"reviewer": tc.mock,
						"verifier": {"status": "PASS", "verdict": "PASS", "blocking": false},
					},
				})
				if res.Output["gate_verdict"] != "NO-SHIP" || len(res.Calls) != 1 {
					t.Fatalf("%s: gate=%v calls=%d (want NO-SHIP, 1): %+v", tc.name, res.Output["gate_verdict"], len(res.Calls), res.Output)
				}
				stages, _ := res.Output["stages"].([]any)
				st0, _ := stages[0].(map[string]any)
				if st0["blocking"] != true || st0["verdict"] != "BLOCKED" {
					t.Fatalf("%s: expected fail-closed BLOCKED stage, got %+v", tc.name, st0)
				}
			})
		}

		// Cross-family headless rejection falling back to an invalid native result must also fail closed (NO-SHIP).
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		writeFakeBin(t, binDir, "fyr", pickClaude)
		writeFakeBin(t, binDir, "agy", `printf '{"conversation_id":"p4","status":"SUCCESS","denied_actions":[],"structured_output":{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/reviewer-2026-12-01-preflight-v9.9.0.md","not_examined":"","summary":"blank"}}\n'`)
		res := runWorkflowScriptWithOpts(t, "workflows/preflight_gate.py", map[string]any{
			"base_ref": "v9.8.0", "version": "v9.9.0", "date": "2026-12-01",
			"run_reviewer": true, "run_security": false, "run_verifier": true, "cross_family": true,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			mocks: map[string]map[string]any{
				"reviewer": {"not_examined": ""},
				"verifier": {"status": "PASS", "verdict": "PASS", "blocking": false},
			},
		})
		if res.Output["gate_verdict"] != "NO-SHIP" || len(res.Calls) != 1 {
			t.Fatalf("headless->native invalid fallback: gate=%v calls=%d (want NO-SHIP, 1): %+v", res.Output["gate_verdict"], len(res.Calls), res.Output)
		}
	})
}

type fyrHomeParityCase struct {
	Name      string `json:"name"`
	HomeMode  string `json:"home_mode"` // "set", "empty", "unset"
	HomeEnv   string `json:"home_env"`
	Raw       string `json:"raw"`
	Want      string `json:"want"`
	WantErr   bool   `json:"want_err"`
	ErrSubstr string `json:"err_substr"`
	CheckGo   bool   `json:"check_go"`
}

func fyrHomeParityCases(homeVal string) []fyrHomeParityCase {
	return []fyrHomeParityCase{
		{Name: "tilde", HomeMode: "set", HomeEnv: homeVal, Raw: "~", Want: homeVal, CheckGo: true},
		{Name: "tilde_slash", HomeMode: "set", HomeEnv: homeVal, Raw: "~/", Want: homeVal, CheckGo: true},
		{Name: "tilde_sub", HomeMode: "set", HomeEnv: homeVal, Raw: "~/sub", Want: filepath.Join(homeVal, "sub"), CheckGo: true},
		{Name: "tilde_padded", HomeMode: "set", HomeEnv: homeVal, Raw: "  ~/sub/nested  ", Want: filepath.Join(homeVal, "sub", "nested")},
		{Name: "tilde_double_slash", HomeMode: "set", HomeEnv: homeVal, Raw: "~//sub", Want: filepath.Join(homeVal, "sub"), CheckGo: true},
		{Name: "otheruser_sub", HomeMode: "set", HomeEnv: homeVal, Raw: "~otheruser/sub", Want: "~otheruser/sub", CheckGo: true},
		{Name: "root_sub", HomeMode: "set", HomeEnv: homeVal, Raw: "~root/sub", Want: "~root/sub", CheckGo: true},
		{Name: "otheruser_bare", HomeMode: "set", HomeEnv: homeVal, Raw: "~otheruser", Want: "~otheruser", CheckGo: true},
		{Name: "empty_home_tilde", HomeMode: "empty", Raw: "~", WantErr: true, ErrSubstr: "HOME", CheckGo: true},
		{Name: "empty_home_tilde_slash", HomeMode: "empty", Raw: "~/", WantErr: true, ErrSubstr: "HOME", CheckGo: true},
		{Name: "empty_home_tilde_sub", HomeMode: "empty", Raw: "~/sub", WantErr: true, ErrSubstr: "HOME", CheckGo: true},
		{Name: "empty_home_otheruser", HomeMode: "empty", Raw: "~otheruser/sub", Want: "~otheruser/sub", CheckGo: true},
		{Name: "unset_home_tilde", HomeMode: "unset", Raw: "~", WantErr: true, ErrSubstr: "HOME", CheckGo: true},
		{Name: "unset_home_tilde_slash", HomeMode: "unset", Raw: "~/", WantErr: true, ErrSubstr: "HOME", CheckGo: true},
		{Name: "unset_home_tilde_sub", HomeMode: "unset", Raw: "~/sub", WantErr: true, ErrSubstr: "HOME", CheckGo: true},
		{Name: "unset_home_otheruser", HomeMode: "unset", Raw: "~otheruser/sub", Want: "~otheruser/sub", CheckGo: true},
		{Name: "bad_home_lf", HomeMode: "set", HomeEnv: homeVal + "\n", Raw: "~/sub", WantErr: true, ErrSubstr: "fyr_home"},
		{Name: "bad_home_cr", HomeMode: "set", HomeEnv: homeVal + "\r", Raw: "~/sub", WantErr: true, ErrSubstr: "fyr_home"},
		{Name: "bad_home_dash", HomeMode: "set", HomeEnv: "-bad", Raw: "~/sub", WantErr: true, ErrSubstr: "fyr_home"},
		{Name: "bad_home_nul", HomeMode: "set", HomeEnv: homeVal + "\x00", Raw: "~/sub", WantErr: true, ErrSubstr: "fyr_home"},
		{Name: "bad_raw_dash", HomeMode: "set", HomeEnv: homeVal, Raw: "-evil", WantErr: true, ErrSubstr: "fyr_home"},
		{Name: "bad_raw_lf", HomeMode: "set", HomeEnv: homeVal, Raw: "scratch/bad\n", WantErr: true, ErrSubstr: "fyr_home"},
		{Name: "bad_raw_nul", HomeMode: "set", HomeEnv: homeVal, Raw: "scratch/bad\x00x", WantErr: true, ErrSubstr: "fyr_home"},
	}
}

var (
	fyrParityBinOnce sync.Once
	fyrParityBinDir  string
	fyrParityBinPath string
	fyrParityBinRoot string
	fyrParityBinErr  error
)

func cleanupCachedFyrParityBin() {
	if fyrParityBinDir != "" {
		_ = os.RemoveAll(fyrParityBinDir)
		fyrParityBinDir = ""
	}
}

// cachedFyrParityBin builds ./cmd/fyr once per test process under
// .agents/scratch/ (cleaned up in TestMain) so repeated parity checks
// (including -count=N) reuse the compiled binary without redundant go build
// invocations or /tmp leaks.
func cachedFyrParityBin(t *testing.T) (bin, repoRoot string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	fyrParityBinOnce.Do(func() {
		fyrParityBinRoot, fyrParityBinErr = os.Getwd()
		if fyrParityBinErr != nil {
			return
		}
		scratchBase := filepath.Join(fyrParityBinRoot, ".agents", "scratch")
		if err := os.MkdirAll(scratchBase, 0o755); err != nil {
			fyrParityBinErr = err
			return
		}
		dir, err := os.MkdirTemp(scratchBase, "fyr-home-parity-bin-*")
		if err != nil {
			fyrParityBinErr = err
			return
		}
		fyrParityBinDir = dir
		fyrParityBinPath = filepath.Join(dir, "fyr")
		cmd := exec.Command("go", "build", "-o", fyrParityBinPath, "./cmd/fyr")
		if os.Getenv("GOCACHE") == "" {
			if cacheDir, err := os.UserCacheDir(); err == nil {
				goCache := filepath.Join(cacheDir, "go-build")
				if st, err := os.Stat(goCache); err == nil && st.IsDir() {
					cmd.Env = append(os.Environ(), "GOCACHE="+goCache)
				}
			}
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(dir)
			fyrParityBinDir = ""
			fyrParityBinPath = ""
			fyrParityBinErr = fmt.Errorf("go build ./cmd/fyr: %w\n%s", err, out)
		}
	})
	if fyrParityBinErr != nil {
		t.Fatal(fyrParityBinErr)
	}
	return fyrParityBinPath, fyrParityBinRoot
}

func assertGoFyrHomeParity(t *testing.T, cases []fyrHomeParityCase) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Go ./cmd/fyr build parity check in -short mode")
	}
	fyrBin, repoRoot := cachedFyrParityBin(t)
	workDir := t.TempDir()
	for _, tc := range cases {
		if !tc.CheckGo {
			continue
		}
		cmd := exec.Command(fyrBin, "install", "--dry-run", "--json", "--repo", repoRoot, "--home="+tc.Raw)
		cmd.Dir = workDir
		env := overrideEnv(os.Environ(), map[string]string{"HOME": "", "FYR_REBUILT": "1"})
		if tc.HomeMode == "set" {
			env = append(env, "HOME="+tc.HomeEnv)
		} else if tc.HomeMode == "empty" {
			env = append(env, "HOME=")
		}
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if tc.WantErr {
			if err == nil {
				t.Fatalf("Go fyr %s: expected error for raw=%q mode=%s, got ok:\n%s", tc.Name, tc.Raw, tc.HomeMode, out)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Go fyr %s: unexpected error for raw=%q: %v\n%s", tc.Name, tc.Raw, err, out)
		}
		var obj map[string]any
		if err := json.Unmarshal(out, &obj); err != nil {
			t.Fatalf("Go fyr %s: decode JSON: %v\n%s", tc.Name, err, out)
		}
		wantAbs := tc.Want
		if !filepath.IsAbs(wantAbs) {
			wantAbs = filepath.Join(workDir, wantAbs)
		}
		if got, _ := obj["home"].(string); got != wantAbs {
			t.Fatalf("Go fyr %s: home=%q, want %q", tc.Name, got, wantAbs)
		}
	}
}

const pyWorkflowHomeParity = `
import ast, asyncio, importlib.util, json, os, sys
sys.dont_write_bytecode = True
lib_path, phase_path, bin_dir, argv_log, raw_cases = sys.argv[1:6]
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

tree = ast.parse(open(phase_path, encoding="utf-8").read(), phase_path)
defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
pl_ns = {}
exec(compile(ast.Module(body=defs, type_ignores=[]), phase_path, "exec"), pl_ns)
assert "_normalize_fyr_home" not in pl_ns and "normalize_fyr_home" not in pl_ns, "phase_loop.py must delegate normalize_fyr_home to _wf"
pl_wf = pl_ns["_wf"]
assert os.path.realpath(getattr(pl_wf, "__file__", "")) == os.path.realpath(lib_path), (
    f"phase_loop.py _wf loaded {getattr(pl_wf, '__file__', None)!r}, want {lib_path!r}"
)
assert os.path.realpath(getattr(wf, "__file__", "")) == os.path.realpath(getattr(pl_wf, "__file__", "")), (
    "phase_loop.py _wf and fyr_workflow_lib must reference the same module file"
)
assert callable(getattr(pl_wf, "normalize_fyr_home", None)), "phase_loop.py _wf missing normalize_fyr_home"
delegated_calls = [
    n for n in ast.walk(tree)
    if isinstance(n, ast.Call)
    and isinstance(n.func, ast.Attribute)
    and isinstance(n.func.value, ast.Name)
    and n.func.value.id == "_wf"
    and n.func.attr == "normalize_fyr_home"
]
assert len(delegated_calls) >= 2, f"expected phase_loop.py to delegate to _wf.normalize_fyr_home, found {len(delegated_calls)} call(s)"

def reset_log():
    if os.path.exists(argv_log):
        os.unlink(argv_log)

def read_log():
    return open(argv_log, "r", encoding="utf-8").read() if os.path.exists(argv_log) else ""

base_path = bin_dir + os.pathsep + os.environ.get("PATH", "")
for tc in json.loads(raw_cases):
    name, mode, home_env, raw = tc["name"], tc["home_mode"], tc["home_env"], tc["raw"]
    want, want_err, err_sub = tc["want"], tc["want_err"], tc["err_substr"]
    fake_env = {"PATH": base_path}
    if mode == "set":
        fake_env["HOME"] = home_env
    elif mode == "empty":
        fake_env["HOME"] = ""
    orig_env = wf.os.environ
    try:
        wf.os.environ = fake_env
        got_lib, err_lib = wf.normalize_fyr_home(raw)
        if want_err:
            assert got_lib is None and err_lib and (not err_sub or err_sub in err_lib), f"{name}: want err containing {err_sub!r}, got {(got_lib, err_lib)!r}"
            if "\x00" not in home_env and "\x00" not in raw:
                reset_log()
                rt = wf.resolve_cross_family_route({"cross_family": True, "fyr_home": raw})
                assert rt["enabled"] is False and rt["reason"], f"{name}: route should fail closed: {rt!r}"
                assert read_log() == "", f"{name}: route invoked fyr: {read_log()!r}"
                asyncio.run(wf.record_orchestration_run({"exec_cli": True, "fyr_home": raw}, {"id": "r1"}))
                assert read_log() == "", f"{name}: record_orchestration_run invoked fyr: {read_log()!r}"
        else:
            assert err_lib is None and got_lib == want, f"{name}: got {(got_lib, err_lib)!r}, want {(want, None)!r}"
    finally:
        wf.os.environ = orig_env
`

func assertPythonWorkflowHomeParity(t *testing.T, cases []fyrHomeParityCase) {
	t.Helper()
	absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	absPhase, err := filepath.Abs("workflows/phase_loop.py")
	if err != nil {
		t.Fatal(err)
	}
	casesJSON, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	binDir := filepath.Join(base, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	argvLog := filepath.Join(base, "fyr-argv.log")
	writeFakeBin(t, binDir, "fyr", `printf '%s\n' "$*" >> "`+argvLog+`"
if [ "$1" = "models" ]; then
  printf '{"model":"claude-opus-5-5-high","reason":"ok","family":"anthropic"}\n'
  exit 0
fi
cat > /dev/null
exit 0`)
	writeFakeBin(t, binDir, "agy", `echo ok`)

	if out, err := exec.Command("python3", "-B", "-c", pyWorkflowHomeParity, absLib, absPhase, binDir, argvLog, string(casesJSON)).CombinedOutput(); err != nil {
		t.Fatalf("shared Python fyr_home parity check failed: %v\n%s", err, out)
	}
}

func TestWorkflowFyrHomeNormalizationParity(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	t.Run("shared differential parity across fyr_workflow_lib phase_loop and Go expandHomeFlag", func(t *testing.T) {
		homeVal := filepath.Join(t.TempDir(), "home-x")
		cases := fyrHomeParityCases(homeVal)
		assertPythonWorkflowHomeParity(t, cases)
		t.Run("Go expandHomeFlag CLI parity", func(t *testing.T) {
			assertGoFyrHomeParity(t, cases)
		})
	})

	t.Run("audit_parallel routes fyr_home and home through normalize_fyr_home", func(t *testing.T) {
		lensGroups := []map[string]any{{
			"id": "code", "agent": "reviewer", "lens_files": []string{"lenses/02.md"}, "scope_note": "check",
		}}
		candidates := []map[string]any{{
			"id": "C-01", "lens": "02", "severity": "P1", "confidence": "high",
			"title": "demo", "anchors": []map[string]any{{"file": "main.go", "line": 1}},
			"claim": "demo claim",
		}}
		runAuditWithHomeEnv := func(t *testing.T, extraArgs map[string]any, homeVal *string) (workflowRunResult, string) {
			t.Helper()
			base := t.TempDir()
			binDir, workDir := filepath.Join(base, "bin"), filepath.Join(base, "repo")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				t.Fatal(err)
			}
			argvLog := filepath.Join(base, "fyr-argv.log")
			writeFakeBin(t, binDir, "fyr", `printf '%s\n' "$*" >> "`+argvLog+`"
if [ "$1" = "metrics" ]; then cat > /dev/null; exit 0; fi
printf '{"model":"gemini-4-carbon-high","fallback_reason":"test"}\n'`)
			writeFakeBin(t, binDir, "agy", `echo "unexpected agy" >&2; exit 99`)
			args := map[string]any{
				"phase":        "hunters",
				"scope_slug":   "demo",
				"date":         "2026-12-01",
				"project_root": workDir,
				"cwd":          workDir,
				"lens_groups":  lensGroups,
				"cross_family": true,
				"exec_cli":     true,
			}
			for k, v := range extraArgs {
				args[k] = v
			}
			absScript, err := filepath.Abs("workflows/audit_parallel.py")
			if err != nil {
				t.Fatal(err)
			}
			rawArgs, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			mockReviewer := map[string]any{
				"group_id": "code", "agent": "reviewer", "status": "COMPLETE",
				"candidate_count": 0, "candidates": []any{}, "summary": "ok",
			}
			if args["phase"] == "disprover" {
				mockReviewer = map[string]any{
					"status": "COMPLETE", "confirmed_count": 0, "rejected_count": 1,
					"needs_validation_count": 0, "resolved_count": 0,
					"verdicts": []map[string]any{{"id": "C-01", "verdict": "rejected", "confidence": "high", "reason": "false positive"}},
					"summary":  "disproved",
				}
			}
			rawMocks, err := json.Marshal(map[string]any{"reviewer": mockReviewer})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("python3", "-B", "-c", pyWorkflowHarness, absScript, string(rawArgs))
			cmd.Dir = workDir
			env := overrideEnv(os.Environ(), map[string]string{
				"HOME":                     "",
				"PATH":                     binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"FYR_WORKFLOW_MOCKS":       string(rawMocks),
				"FYR_TEST_CONVERSATION_ID": "",
			})
			if homeVal != nil {
				env = append(env, "HOME="+*homeVal)
			}
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("audit_parallel.py failed: %v\n%s", err, out)
			}
			var res workflowRunResult
			if err := json.Unmarshal(out, &res); err != nil {
				t.Fatalf("decode output: %v\n%s", err, out)
			}
			logBytes, _ := os.ReadFile(argvLog)
			return res, string(logBytes)
		}

		emptyHome := ""
		validHome := t.TempDir()

		// 1. Invalid fyr_home/home fails closed across hunters and disprover with redacted warning, home_error in JSON, and zero real-HOME writes.
		for _, tc := range []struct {
			name        string
			args        map[string]any
			homeEnv     *string
			wantErrSub  string
			redactToken string
		}{
			{"hunters empty HOME fyr_home=~/sub", map[string]any{"fyr_home": "~/sub"}, &emptyHome, "HOME", ""},
			{"hunters unset HOME fyr_home=~/sub", map[string]any{"fyr_home": "~/sub"}, nil, "HOME", ""},
			{"hunters empty HOME home=~/sub", map[string]any{"home": "~/sub"}, &emptyHome, "HOME", ""},
			{"hunters invalid dash fyr_home does not fall back to valid home", map[string]any{"fyr_home": "-evil", "home": "/tmp/ok"}, &validHome, "invalid fyr_home", ""},
			{"hunters redacted warning hides literal", map[string]any{"fyr_home": "~/sub", "redact_literals": []string{"HOME is unset or empty"}}, &emptyHome, "[REDACTED]", "HOME is unset or empty"},
			{"disprover empty HOME fyr_home=~/sub", map[string]any{"phase": "disprover", "candidates_json": candidates, "fyr_home": "~/sub"}, &emptyHome, "HOME", ""},
			{"disprover invalid dash home", map[string]any{"phase": "disprover", "candidates_json": candidates, "home": "-evil"}, &validHome, "invalid fyr_home", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stateDir := filepath.Join(t.TempDir(), "state")
				callArgs := map[string]any{"state_dir": stateDir}
				for k, v := range tc.args {
					callArgs[k] = v
				}
				res, logged := runAuditWithHomeEnv(t, callArgs, tc.homeEnv)
				if logged != "" {
					t.Fatalf("%s: expected zero fyr invocations, got:\n%s", tc.name, logged)
				}
				if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
					t.Fatalf("%s: fail-closed run unexpectedly created stateDir %s", tc.name, stateDir)
				}
				if tc.homeEnv == &validHome {
					entries, err := os.ReadDir(validHome)
					if err != nil || len(entries) != 0 {
						t.Fatalf("%s: unexpected writes under HOME %s: err=%v entries=%v", tc.name, validHome, err, entries)
					}
				}
				routing, _ := res.Output["model_routing"].(map[string]any)
				if routing["enabled"] != false {
					t.Fatalf("%s: expected disabled routing, got %+v", tc.name, routing)
				}
				units, _ := res.Output["results"].([]any)
				if ap, _ := units[0].(map[string]any)["artifact_path"].(string); ap != "" {
					t.Fatalf("%s: expected fail-closed empty artifact_path, got %q", tc.name, ap)
				}
				homeErr, _ := res.Output["home_error"].(string)
				if homeErr == "" || !strings.Contains(homeErr, tc.wantErrSub) {
					t.Fatalf("%s: expected output.home_error containing %q, got %q (output=%+v)", tc.name, tc.wantErrSub, homeErr, res.Output)
				}
				joinedLogs := strings.Join(res.Logs, "\n")
				if !strings.Contains(joinedLogs, "invalid fyr_home/home:") || !strings.Contains(joinedLogs, tc.wantErrSub) {
					t.Fatalf("%s: expected warning log 'invalid fyr_home/home: ...' containing %q, got logs=%v", tc.name, tc.wantErrSub, res.Logs)
				}
				if tc.redactToken != "" && (strings.Contains(joinedLogs, tc.redactToken) || strings.Contains(homeErr, tc.redactToken)) {
					t.Fatalf("%s: failed to redact %q from logs=%v or home_error=%q", tc.name, tc.redactToken, res.Logs, homeErr)
				}
			})
		}

		// 2. Valid HOME expands fyr_home="~/sub" -> --home=<HOME>/sub, ~otheruser/sub stays unexpanded, and home_error is omitted.
		resValid, logValid := runAuditWithHomeEnv(t, map[string]any{"fyr_home": "~/sub"}, &validHome)
		wantFlag := "--home=" + filepath.Join(validHome, "sub")
		if !strings.Contains(logValid, wantFlag) {
			t.Fatalf("expected %s in fyr argv, got:\n%s", wantFlag, logValid)
		}
		if _, hasErr := resValid.Output["home_error"]; hasErr {
			t.Fatalf("valid run unexpectedly set output.home_error: %+v", resValid.Output)
		}
		if strings.Contains(strings.Join(resValid.Logs, "\n"), "invalid fyr_home/home:") {
			t.Fatalf("valid run unexpectedly logged invalid fyr_home/home warning: %v", resValid.Logs)
		}
		resOther, logOther := runAuditWithHomeEnv(t, map[string]any{"fyr_home": "~otheruser/sub"}, &validHome)
		if !strings.Contains(logOther, "--home=~otheruser/sub") {
			t.Fatalf("expected unexpanded --home=~otheruser/sub in fyr argv, got:\n%s", logOther)
		}
		if _, hasErr := resOther.Output["home_error"]; hasErr {
			t.Fatalf("~otheruser run unexpectedly set output.home_error: %+v", resOther.Output)
		}
	})
}

const pyPreflightLoaderCheck = `
import ast, os, sys
script_path, compile_name, expected_lib, expect_err = sys.argv[1:5]
tree = ast.parse(open(script_path, encoding="utf-8").read(), script_path)
body = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom))
    or (isinstance(n, ast.FunctionDef) and n.name == "_load_workflow_lib")
    or (isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id == "_wf" for t in n.targets))
]
code = compile(ast.Module(body=body, type_ignores=[]), compile_name, "exec")
before = list(sys.path)
sys.dont_write_bytecode = False
ns = {}
try:
    if expect_err == "symlink":
        try:
            exec(code, ns)
        except ImportError:
            assert sys.path == before, f"sys.path mutated on symlink error: before={before!r} after={sys.path!r}"
            assert sys.dont_write_bytecode is True
        else:
            raise AssertionError("expected ImportError for symlinked fyr_workflow_lib.py")
    else:
        exec(code, ns)
        assert sys.path == before, f"sys.path mutated by preflight_gate loader: before={before!r} after={sys.path!r}"
        assert sys.dont_write_bytecode is True, "loader must set sys.dont_write_bytecode = True"
        wf = ns["_wf"]
        assert os.path.realpath(getattr(wf, "__file__", "")) == os.path.realpath(expected_lib), f"loaded {getattr(wf, '__file__', None)!r}, want {expected_lib!r}"
        assert hasattr(wf, "normalize_fyr_home"), "loaded module missing normalize_fyr_home"
        assert not os.path.exists(os.path.join(os.path.dirname(expected_lib), "__pycache__")), "unexpected __pycache__ created"
finally:
    sys.dont_write_bytecode = True
`

func TestWorkflowPreflightGateLoaderNoSysPathMutation(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	base := t.TempDir()
	sibDir, homeDir, emptyHome := filepath.Join(base, "sib"), filepath.Join(base, "home"), filepath.Join(base, "empty-home")
	instDir := filepath.Join(homeDir, ".gemini", "config", "workflows")
	poisonDir, symDir := filepath.Join(base, "poison"), filepath.Join(base, "sym")
	for _, d := range []string{sibDir, instDir, emptyHome, filepath.Join(poisonDir, "workflows"), symDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	libSrc, err := os.ReadFile("workflows/fyr_workflow_lib.py")
	if err != nil {
		t.Fatal(err)
	}
	for dst, data := range map[string][]byte{
		filepath.Join(sibDir, "fyr_workflow_lib.py"):              libSrc,
		filepath.Join(instDir, "fyr_workflow_lib.py"):             libSrc,
		filepath.Join(poisonDir, "fyr_workflow_lib.py"):           []byte("raise RuntimeError('cwd hijack loaded')\n"),
		filepath.Join(poisonDir, "workflows/fyr_workflow_lib.py"): []byte("raise RuntimeError('cwd hijack loaded')\n"),
	} {
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(sibDir, "fyr_workflow_lib.py"), filepath.Join(symDir, "fyr_workflow_lib.py")); err != nil {
		t.Fatal(err)
	}
	for _, scriptName := range []string{"preflight_gate.py", "review_parallel.py"} {
		scriptSrc, err := os.ReadFile(filepath.Join("workflows", scriptName))
		if err != nil {
			t.Fatal(err)
		}
		for _, dst := range []string{filepath.Join(sibDir, scriptName), filepath.Join(symDir, scriptName)} {
			if err := os.WriteFile(dst, scriptSrc, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			name, script, compileName, wantLib, home, expectErr string
		}{
			{scriptName + " sibling load without sys.path mutation", filepath.Join(sibDir, scriptName), filepath.Join(sibDir, scriptName), filepath.Join(sibDir, "fyr_workflow_lib.py"), emptyHome, ""},
			{scriptName + " inline fallback load without sys.path mutation", filepath.Join(sibDir, scriptName), "<inline>", filepath.Join(instDir, "fyr_workflow_lib.py"), homeDir, ""},
			{scriptName + " symlinked sibling refused without sys.path mutation", filepath.Join(symDir, scriptName), filepath.Join(symDir, scriptName), "", emptyHome, "symlink"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cmd := exec.Command("python3", "-B", "-c", pyPreflightLoaderCheck, tc.script, tc.compileName, tc.wantLib, tc.expectErr)
				cmd.Dir = poisonDir
				cmd.Env = overrideEnv(os.Environ(), map[string]string{"HOME": tc.home})
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s failed: %v\n%s", tc.name, err, out)
				}
			})
		}
	}
}
