package fyr

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowScriptsPhaseLoop(t *testing.T) {
	disjointSlices := func() []map[string]any {
		return []map[string]any{
			{
				"id": "slice-a", "goal": "Add alpha helper",
				"files": []string{"internal/alpha/*.go"}, "verify_cmd": "go test -race ./internal/alpha/...",
				"judge_criterion": "alpha tests cover edge cases", "branch": "work/slice-a",
			},
			{
				"id": "slice-b", "goal": "Add beta helper",
				"files": []string{"internal/beta/**"}, "verify_cmd": "go test -race ./internal/beta/...",
				"judge_criterion": "beta tests cover edge cases", "branch": "work/slice-b",
			},
		}
	}

	t.Run("clean PASS across two disjoint slices lands sequentially then verifies main", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		logFile := filepath.Join(workDir, "fyr.log")
		fakeFyr := `echo "$*" >> ` + logFile + `
case "$1" in
  gate) printf '{"ok":true,"findings":[],"judgeVerdict":"PASS"}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-demo", "phase_name": "Wave 3", "date": "2026-11-22",
			"slices": disjointSlices(), "exec_cli": true, "cross_family": true, "judge_model": "claude-opus-5-5-high",
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:slice-b": map[string]any{"status": "DONE", "branch": "work/slice-b", "commit": "222bbbb", "files_changed": []string{"internal/beta/sub/b.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		if len(res.Calls) != 2 || res.Calls[0].TypeName != "builder" || res.Calls[1].TypeName != "builder" ||
			res.Calls[0].Workspace != "share" || res.Calls[0].Model != "inherit" || res.Calls[0].AgentID == res.Calls[1].AgentID {
			t.Fatalf("unexpected builder calls: %+v", res.Calls)
		}
		landed, _ := res.Output["landed"].([]any)
		if len(landed) != 2 {
			t.Fatalf("landed len = %d, want 2 (%+v)", len(landed), res.Output)
		}
		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read fyr log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
		var landSeq []string
		var sawVerify, sawJudge, sawJudgeModel bool
		for _, ln := range lines {
			if strings.HasPrefix(ln, "gate ") {
				if strings.Contains(ln, "--judge ") {
					sawJudge = true
				}
				if strings.Contains(ln, "--judge-model claude-opus-5-5-high") {
					sawJudgeModel = true
				}
			}
			if strings.HasPrefix(ln, "land ") {
				for _, forbidden := range []string{"--judge", "--judge-model", "--worker-model", "--worker-session"} {
					if strings.Contains(ln, forbidden) {
						t.Errorf("land CLI line unexpectedly contained %q (judge must run once in gate):\n%s", forbidden, ln)
					}
				}
				landSeq = append(landSeq, strings.Fields(ln)[1])
			}
			if strings.HasPrefix(ln, "verify --json") {
				sawVerify = true
			}
		}
		if strings.Join(landSeq, ",") != "work/slice-a,work/slice-b" || !sawVerify || !sawJudge || !sawJudgeModel {
			t.Fatalf("unexpected CLI sequence (land=%v verify=%v judge=%v judgeModel=%v):\n%s", landSeq, sawVerify, sawJudge, sawJudgeModel, rawLog)
		}
	})

	t.Run("round-1 FAIL feeds structured DefectPacket to SAME stateful builder then round-2 PASS", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 3", "slices": disjointSlices()[:1], "run_reviewer": true,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
				"gate:slice-a": []any{
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "judge", "detail": "missing nil guard in Parse"}}, "judgeVerdict": "FAIL"},
					map[string]any{"ok": true, "findings": []any{}, "judgeVerdict": "PASS"},
				},
				"reviewer": map[string]any{"role": "reviewer", "verdict": "APPROVE", "blocking": false, "summary": "clean"},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		var bCalls []workflowAgentCall
		var rCalls []workflowAgentCall
		for _, c := range res.Calls {
			switch c.TypeName {
			case "builder":
				bCalls = append(bCalls, c)
			case "reviewer":
				rCalls = append(rCalls, c)
			}
		}
		if len(bCalls) != 2 || bCalls[0].AgentID != bCalls[1].AgentID || bCalls[0].Turn != 1 || bCalls[1].Turn != 2 {
			t.Fatalf("round-2 must reuse SAME stateful builder: %+v", bCalls)
		}
		if !strings.HasPrefix(bCalls[0].Prompt, "Files: internal/alpha/*.go\n") {
			t.Fatalf("round-1 prompt must start with Files: lease header:\n%s", bCalls[0].Prompt)
		}
		if !strings.HasPrefix(bCalls[1].Prompt, "Files: internal/alpha/*.go\n") {
			t.Fatalf("round-2 prompt must start with Files: lease header:\n%s", bCalls[1].Prompt)
		}
		if !strings.Contains(bCalls[1].Prompt, "Defect Packet") || !strings.Contains(bCalls[1].Prompt, "error_hash") || !strings.Contains(bCalls[1].Prompt, "missing nil guard in Parse") {
			t.Fatalf("round-2 prompt missing structured DefectPacket:\n%s", bCalls[1].Prompt)
		}
		if len(rCalls) != 1 || rCalls[0].Model != "pro" {
			t.Fatalf("expected 1 pro reviewer call after round-2 gate ok, got %+v", rCalls)
		}
	})

	t.Run("round-2 FAIL escalates with zero fyr land calls", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 3", "slices": disjointSlices()[:1],
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"gate:slice-a": []any{
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "numstat", "detail": "defect one"}}},
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "numstat", "detail": "defect two"}}},
				},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status = %v, want ESCALATE", res.Output["status"])
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
			t.Fatalf("expected zero landed slices on ESCALATE, got %+v", landed)
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || !strings.Contains(escs[0].(map[string]any)["reason"].(string), "failed after 2 round(s)") {
			t.Fatalf("unexpected escalations: %+v", escs)
		}
	})

	t.Run("repeating error_hash triggers immediate anti-stuck ESCALATE", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 3", "slices": disjointSlices()[:1],
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"gate:slice-a": []any{
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "judge", "detail": "Same Failure Text"}}},
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "judge", "detail": "  same   failure text  "}}},
				},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status = %v, want ESCALATE", res.Output["status"])
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || !strings.Contains(escs[0].(map[string]any)["reason"].(string), "repeating error_hash") {
			t.Fatalf("expected repeating error_hash escalation, got %+v", escs)
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
			t.Fatalf("expected zero landed slices on stuck ESCALATE, got %+v", landed)
		}
	})

	t.Run("out-of-lease edit halts immediately without round-2 loop-back", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			rawMocks map[string]any
		}{
			{
				"builder reports nested file outside single-star glob",
				map[string]any{
					"builder:slice-a": map[string]any{
						"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
						"files_changed": []string{"internal/alpha/nested/escape.go"}, "verify_ok": true,
					},
				},
			},
			{
				"fyr gate reports lease violation",
				map[string]any{
					"builder:slice-a": map[string]any{
						"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
						"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
					},
					"gate:slice-a": map[string]any{
						"ok":       false,
						"findings": []any{map[string]any{"check": "lease", "path": "PRD.md", "detail": "file outside lease"}},
					},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"phase_name": "Wave 3", "slices": disjointSlices()[:1],
				}, workflowExecOpts{rawMocks: tc.rawMocks})
				if res.Output["status"] != "ESCALATE" || len(res.Calls) != 1 {
					t.Fatalf("expected immediate 1-turn ESCALATE, got status=%v calls=%d (%+v)", res.Output["status"], len(res.Calls), res.Output)
				}
				escs, _ := res.Output["escalations"].([]any)
				if len(escs) != 1 || !strings.Contains(escs[0].(map[string]any)["reason"].(string), "out-of-lease edit") {
					t.Fatalf("expected out-of-lease escalation, got %+v", escs)
				}
			})
		}
	})

	t.Run("overlapping files between slices rejected up front", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			filesA []string
			filesB []string
		}{
			{"recursive dir overlaps file", []string{"internal/a/**"}, []string{"internal/a/sub/x.go"}},
			{"overlapping sibling globs", []string{"internal/a/*.go"}, []string{"internal/a/*_test.go"}},
			{"cross-dir wildcard globs overlap", []string{"internal/*/x.go"}, []string{"internal/a/*.go"}},
			{"middle globstar overlaps concrete path", []string{"a/**/b"}, []string{"a/x/y/b"}},
			{"overlapping character classes", []string{"internal/a/[ab].go"}, []string{"internal/a/[bc].go"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
					"slices": []map[string]any{
						{"id": "s1", "goal": "g1", "files": tc.filesA},
						{"id": "s2", "goal": "g2", "files": tc.filesB},
					},
				})
				if !strings.Contains(errOut, "overlapping files lease") {
					t.Fatalf("expected overlapping files lease error, got:\n%s", errOut)
				}
			})
		}
		for _, tc := range []struct {
			name   string
			filesA []string
			filesB []string
		}{
			{"disjoint cross-dir suffix", []string{"internal/*/x.go"}, []string{"internal/a/*.md"}},
			{"disjoint middle globstar prefix", []string{"a/**/b"}, []string{"a-x/b"}},
			{"disjoint character classes", []string{"internal/a/[ab].go"}, []string{"internal/a/[cd].go"}},
		} {
			t.Run("disjoint "+tc.name, func(t *testing.T) {
				dry := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
					"dry_run": true,
					"slices": []map[string]any{
						{"id": "s1", "goal": "g1", "files": tc.filesA},
						{"id": "s2", "goal": "g2", "files": tc.filesB},
					},
				})
				if dry.Output["status"] != "DRY_RUN" {
					t.Fatalf("disjoint %s failed dry_run: %+v", tc.name, dry.Output)
				}
			})
		}
	})

	t.Run("middle globstar lease matches a/b and a/x/b but rejects ab and a-x/b", func(t *testing.T) {
		slice := []map[string]any{{
			"id": "glob-s", "goal": "Edit b under a", "files": []string{"a/**/b"}, "branch": "work/glob-s",
		}}
		okRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 3", "slices": slice,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:glob-s": map[string]any{
					"status": "DONE", "branch": "work/glob-s", "commit": "1234567",
					"files_changed": []string{"a/b", "a/x/b", "a/x/y/b"}, "verify_ok": true,
				},
			},
		})
		if okRes.Output["status"] != "PASS" {
			t.Fatalf("a/b and a/x/b should match a/**/b: %+v", okRes.Output)
		}
		for _, badPath := range []string{"ab", "a-x/b", "a/xb"} {
			t.Run("rejects "+badPath, func(t *testing.T) {
				badRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"phase_name": "Wave 3", "slices": slice,
				}, workflowExecOpts{
					rawMocks: map[string]any{
						"builder:glob-s": map[string]any{
							"status": "DONE", "branch": "work/glob-s", "commit": "1234567",
							"files_changed": []string{badPath}, "verify_ok": true,
						},
					},
				})
				if badRes.Output["status"] != "ESCALATE" || len(badRes.Calls) != 1 {
					t.Fatalf("%q should be out-of-lease ESCALATE in 1 turn, got status=%v calls=%d (%+v)", badPath, badRes.Output["status"], len(badRes.Calls), badRes.Output)
				}
			})
		}
	})

	t.Run("untrusted builder branch ref fails closed with zero gate or land calls", func(t *testing.T) {
		for _, badBranch := range []string{"--judge=evil", "../bad", "main", "work/slice-b", "work/foo..bar", "work/bad.lock", "work/a//b"} {
			t.Run(badBranch, func(t *testing.T) {
				binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
				logFile := filepath.Join(workDir, "fyr.log")
				writeFakeBin(t, binDir, "fyr", `echo "$*" >> `+logFile+`; echo "must not run" >&2; exit 99`)
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"phase_name": "Wave 3", "slices": disjointSlices()[:1], "exec_cli": true,
				}, workflowExecOpts{
					workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
					rawMocks: map[string]any{
						"builder:slice-a": map[string]any{
							"status": "DONE", "branch": badBranch, "commit": "111aaaa",
							"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
						},
					},
				})
				if res.Output["status"] != "ESCALATE" || len(res.Calls) != 1 {
					t.Fatalf("branch %q: expected 1-turn ESCALATE, got status=%v calls=%d (%+v)", badBranch, res.Output["status"], len(res.Calls), res.Output)
				}
				escs, _ := res.Output["escalations"].([]any)
				if len(escs) != 1 || !strings.Contains(escs[0].(map[string]any)["reason"].(string), "invalid branch") {
					t.Fatalf("branch %q: expected invalid branch escalation, got %+v", badBranch, escs)
				}
				if _, err := os.Stat(logFile); !os.IsNotExist(err) {
					raw, _ := os.ReadFile(logFile)
					t.Fatalf("branch %q invoked fyr CLI despite invalid ref:\n%s", badBranch, raw)
				}
			})
		}
	})

	t.Run("missing CONVERSATION_ID without FYR_WORKFLOW_MOCKS fails closed as ESCALATE", func(t *testing.T) {
		res := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-failclosed", "phase_name": "Wave 4", "slices": disjointSlices()[:1],
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status = %v, want ESCALATE (%+v)", res.Output["status"], res.Output)
		}
		if res.Output["exec_cli"] != false || res.Output["mocked"] != true {
			t.Fatalf("expected exec_cli=false mocked=true, got %+v", res.Output)
		}
		if reason, _ := res.Output["escalation_reason"].(string); !strings.Contains(reason, "exec_cli disabled without mocks") {
			t.Fatalf("unexpected escalation_reason = %q (%+v)", reason, res.Output)
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 || len(res.Calls) != 0 {
			t.Fatalf("expected zero landed slices and zero agent calls, got landed=%v calls=%d", landed, len(res.Calls))
		}
	})

	t.Run("omitted builder verify_ok defaults to false and fails closed", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 4", "slices": disjointSlices()[:1],
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{
					"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
					"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": nil,
				},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("omitted verify_ok must ESCALATE, got %v (%+v)", res.Output["status"], res.Output)
		}
		if res.Output["exec_cli"] != false || res.Output["mocked"] != true {
			t.Fatalf("expected exec_cli=false mocked=true in final JSON, got %+v", res.Output)
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
			t.Fatalf("omitted verify_ok must not land: %+v", landed)
		}
	})

	t.Run("dry_run validates slices with zero agent calls and AST pins literal models", func(t *testing.T) {
		dry := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 3", "slices": disjointSlices(), "dry_run": true,
		})
		if dry.Output["status"] != "DRY_RUN" || len(dry.Calls) != 0 {
			t.Fatalf("dry_run status=%v calls=%d, want DRY_RUN and 0", dry.Output["status"], len(dry.Calls))
		}
		if _, hasExec := dry.Output["exec_cli"]; !hasExec {
			t.Fatalf("dry_run output missing exec_cli: %+v", dry.Output)
		}
		if _, hasMock := dry.Output["mocked"]; !hasMock {
			t.Fatalf("dry_run output missing mocked: %+v", dry.Output)
		}
		pyASTCheck := `
import ast, sys
src = open(sys.argv[1], encoding="utf-8").read()
tree = ast.parse(src, sys.argv[1], type_comments=False)
calls = [n for n in ast.walk(tree) if isinstance(n, ast.Call) and isinstance(n.func, ast.Name) and n.func.id == "agent"]
assert len(calls) == 4, f"expected 4 literal agent() calls, got {len(calls)}"
for c in calls:
    kw = {k.arg: k.value for k in c.keywords}
    tn, m = kw.get("type_name"), kw.get("model")
    assert isinstance(tn, ast.Constant) and isinstance(m, ast.Constant), f"non-literal type_name/model: {ast.dump(c)}"
    if tn.value == "builder":
        assert m.value == "inherit", f"builder model={m.value!r}"
    else:
        assert tn.value in ("reviewer", "security", "verifier") and m.value == "pro", f"guarded call {tn.value!r}/{m.value!r}"
`
		if out, err := exec.Command("python3", "-B", "-c", pyASTCheck, "workflows/phase_loop.py").CombinedOutput(); err != nil {
			t.Fatalf("phase_loop.py AST check failed: %v\n%s", err, out)
		}
	})
}

func TestWorkflowScriptsPhaseLoopIntentGating(t *testing.T) {
	sliceA := func(extra map[string]any) []map[string]any {
		s := map[string]any{
			"id": "slice-a", "goal": "Add alpha helper",
			"files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a",
		}
		for k, v := range extra {
			s[k] = v
		}
		return []map[string]any{s}
	}

	t.Run("ALIGNED mock passes in round 1", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "slices": sliceA(nil), "check_intent": true, "cross_family": true,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a":      map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"check-intent:slice-a": map[string]any{"ok": true, "verdict": "ALIGNED", "confidence": "high", "summary": "matches goal"},
			},
		})
		if res.Output["status"] != "PASS" || len(res.Calls) != 1 {
			t.Fatalf("status=%v calls=%d, want PASS with 1 builder call (%+v)", res.Output["status"], len(res.Calls), res.Output)
		}
		for _, bad := range []map[string]any{
			{"ok": false, "verdict": "ALIGNED", "summary": "non-zero exit"},
			{"ok": true, "verdict": "BLOCKED", "summary": "judge blocked"},
		} {
			failRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
				"phase_name": "Wave 1", "slices": sliceA(nil), "check_intent": true, "cross_family": true, "max_rounds": 1,
			}, workflowExecOpts{
				rawMocks: map[string]any{
					"builder:slice-a":      map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					"check-intent:slice-a": bad,
				},
			})
			if failRes.Output["status"] != "ESCALATE" {
				t.Fatalf("bad check-intent mock %+v must ESCALATE, got %+v", bad, failRes.Output)
			}
		}
	})

	t.Run("DRIFT feeds structured intent DefectPacket to round 2 then ALIGNED passes", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "slices": sliceA(nil), "check_intent": "true", "cross_family": true,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
				"check-intent:slice-a": []any{
					map[string]any{
						"ok": false, "verdict": "DRIFT", "confidence": "high",
						"summary":          "edited parser instead of validator",
						"drifts":           []string{"extra helper added", "missing must-fail test"},
						"courseCorrection": "remove extra helper and add must-fail test",
					},
					map[string]any{"ok": true, "verdict": "ALIGNED", "summary": "aligned after round 2 fix"},
				},
			},
		})
		if res.Output["status"] != "PASS" || len(res.Calls) != 2 {
			t.Fatalf("status=%v calls=%d, want PASS in 2 rounds (%+v)", res.Output["status"], len(res.Calls), res.Output)
		}
		p2 := res.Calls[1].Prompt
		if !strings.HasPrefix(p2, "Files: internal/alpha/*.go\n") {
			t.Fatalf("intent round-2 prompt must start with Files: lease header:\n%s", p2)
		}
		for _, want := range []string{
			"Defect Packet", `"source": "intent"`, "error_hash",
			"[intent] edited parser instead of validator",
			"[intent] drift: extra helper added",
			"[intent] drift: missing must-fail test",
			"[intent] course correction: remove extra helper and add must-fail test",
		} {
			if !strings.Contains(p2, want) {
				t.Errorf("round-2 prompt missing %q:\n%s", want, p2)
			}
		}
	})

	t.Run("repeating DRIFT error_hash escalates immediately", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "slices": sliceA(nil), "check_intent": true, "cross_family": true,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"check-intent:slice-a": []any{
					map[string]any{"ok": false, "verdict": "DRIFT", "summary": "Same Drift", "drifts": []string{"D1"}, "course_correction": "Fix D1"},
					map[string]any{"ok": false, "verdict": "DRIFT", "summary": "  same   drift  ", "drifts": []string{"  d1 "}, "course_correction": "fix   d1"},
				},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status = %v, want ESCALATE (%+v)", res.Output["status"], res.Output)
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || !strings.Contains(escs[0].(map[string]any)["reason"].(string), "repeating error_hash") {
			t.Fatalf("expected repeating error_hash escalation, got %+v", escs)
		}
	})

	t.Run("fail closed without CLI or mocks and on invalid intent_tier", func(t *testing.T) {
		res := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "slices": sliceA(nil), "check_intent": true, "cross_family": true,
		})
		if res.Output["status"] != "ESCALATE" || len(res.Calls) != 0 {
			t.Fatalf("expected fail-closed ESCALATE without mocks, got %+v", res.Output)
		}
		errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true, "intent_tier": "opus", "slices": sliceA(nil),
		})
		if !strings.Contains(errOut, "intent_tier") {
			t.Fatalf("expected intent_tier validation error, got:\n%s", errOut)
		}
		for _, tier := range []string{"pro", "flash", ""} {
			dry := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
				"dry_run": true, "intent_tier": tier, "check_intent": true, "slices": sliceA(nil),
			})
			if dry.Output["status"] != "DRY_RUN" {
				t.Fatalf("tier %q failed dry_run: %+v", tier, dry.Output)
			}
		}
		pyHelperCheck := `
import ast, asyncio, os, stat, sys, tempfile
tree = ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])
defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
ns = {}
exec(compile(ast.Module(body=defs, type_ignores=[]), sys.argv[1], "exec"), ns)
res = asyncio.run(ns["_run_fyr_check_intent"]({"id": "s1", "goal": "g", "files": ["a/**"], "base_ref": "HEAD", "judge_criterion": "", "intent_criterion": "g"}, "work/s1", 1, {"exec_cli": False, "mocks": {}, "cross_family": True, "check_intent": True, "intent_tier": "", "judge_model": "", "fyr_home": ""}))
assert res.get("ok") is False and res.get("verdict") == "BLOCKED", f"expected BLOCKED fail-closed, got {res}"
f1, s1 = ns["_extract_intent_defects"]({})
assert s1 == ["intent"] and f1 and "[intent]" in f1[0], f"empty dict must extract intent defect: {f1}, {s1}"

old_cwd = os.getcwd()
with tempfile.TemporaryDirectory() as td:
    os.chdir(td)
    try:
        p, err = ns["_write_intent_file"]("s1", 1, "intent payload")
        assert err == "" and p == ".agents/scratch/intent-s1-r1.txt", f"write failed: p={p!r}, err={err!r}"
        mode = stat.S_IMODE(os.stat(p).st_mode)
        assert mode == 0o600, f"expected 0o600 mode, got {oct(mode)}"
        os.chmod(p, 0o644)
        p2, err2 = ns["_write_intent_file"]("s1", 1, "overwritten")
        assert err2 == "" and p2 == p, f"overwrite failed: p={p2!r}, err={err2!r}"
        mode2 = stat.S_IMODE(os.stat(p2).st_mode)
        assert mode2 == 0o600, f"expected 0o600 mode on overwrite, got {oct(mode2)}"
        victim = os.path.join(td, "victim.txt")
        with open(victim, "w", encoding="utf-8") as vf:
            vf.write("original")
        sym_path = ".agents/scratch/intent-sym-r1.txt"
        os.symlink(victim, sym_path)
        psym, errsym = ns["_write_intent_file"]("sym", 1, "clobber")
        assert psym == "" and errsym, f"expected symlink refusal, got p={psym!r}, err={errsym!r}"
        if hasattr(os, "O_NOFOLLOW"):
            orig_islink = os.path.islink
            os.path.islink = lambda _: False
            try:
                pno, errno = ns["_write_intent_file"]("sym", 1, "clobber")
            finally:
                os.path.islink = orig_islink
            assert pno == "" and errno, f"expected O_NOFOLLOW refusal, got p={pno!r}, err={errno!r}"
        with open(victim, "r", encoding="utf-8") as vf:
            assert vf.read() == "original", "symlink target modified"
    finally:
        os.chdir(old_cwd)
`
		if out, err := exec.Command("python3", "-B", "-c", pyHelperCheck, "workflows/phase_loop.py").CombinedOutput(); err != nil {
			t.Fatalf("helper fail-closed check failed: %v\n%s", err, out)
		}
	})
}

func TestWorkflowScriptsPhaseLoopFyrHomeNormalization(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	sliceOne := []map[string]any{
		{"id": "slice-a", "branch": "work/slice-a", "goal": "update alpha", "files": []string{"internal/alpha/*.go"}},
	}

	t.Run("tilde expansion across gate land verify and record-run", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		argvLog := filepath.Join(workDir, "fyr-argv.log")
		fyrBody := `printf '%s\n' "$*" >> "` + argvLog + `"
if [ "$1" = "metrics" ]; then
  cat > /dev/null
  exit 0
fi
if [ "$1" = "land" ]; then
  printf '{"ok":true,"landCommit":"abc1234"}\n'
  exit 0
fi
printf '{"ok":true}\n'`
		writeFakeBin(t, binDir, "fyr", fyrBody)

		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":    "PLAN-tilde",
			"phase_name": "Wave 1",
			"slices":     sliceOne,
			"exec_cli":   true,
			"fyr_home":   "  ~/scratch/phase-home  ",
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{
					"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
					"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
				},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status=%v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		rawLog, err := os.ReadFile(argvLog)
		if err != nil {
			t.Fatalf("read fyr argv log: %v", err)
		}
		logText := string(rawLog)
		wantFlag := "--home=" + filepath.Join(homeDir, "scratch", "phase-home")
		for _, subcmd := range []string{"gate", "land", "verify", "metrics record-run"} {
			matched := false
			for _, ln := range strings.Split(strings.TrimSpace(logText), "\n") {
				if strings.Contains(ln, subcmd) && strings.Contains(ln, wantFlag) && !strings.Contains(ln, "--home=~/") {
					matched = true
				}
			}
			if !matched {
				t.Errorf("expected %q invocation with %s (expanded ~), log:\n%s", subcmd, wantFlag, logText)
			}
		}
	})

	t.Run("fyr_home None omits --home flag instead of passing --home=None", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		argvLog := filepath.Join(workDir, "fyr-argv.log")
		fyrBody := `printf '%s\n' "$*" >> "` + argvLog + `"
if [ "$1" = "metrics" ]; then cat > /dev/null; exit 0; fi
printf '{"ok":true,"landCommit":"abc1234"}\n'`
		writeFakeBin(t, binDir, "fyr", fyrBody)

		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":    "PLAN-none",
			"phase_name": "Wave 1",
			"slices":     sliceOne,
			"exec_cli":   true,
			"fyr_home":   nil,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{
					"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
					"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
				},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status=%v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		rawLog, err := os.ReadFile(argvLog)
		if err != nil {
			t.Fatalf("read fyr argv log: %v", err)
		}
		if strings.Contains(string(rawLog), "--home") {
			t.Fatalf("fyr_home=nil should omit --home, got:\n%s", rawLog)
		}
	})

	t.Run("control chars and leading dash flags rejected before invoking fyr", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			val  string
		}{
			{"embedded_nul", "scratch/bad\x00home"},
			{"embedded_lf", "scratch/bad\nhome"},
			{"trailing_lf", "scratch/bad\n"},
			{"embedded_cr", "scratch/bad\rhome"},
			{"leading_dash", "-evil"},
			{"leading_double_dash", "--home=evil"},
			{"spaced_leading_dash", "  -flag"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
					"dry_run":  true,
					"slices":   sliceOne,
					"fyr_home": tc.val,
				})
				if !strings.Contains(errOut, "fyr_home") {
					t.Fatalf("%s: expected fyr_home validation error, got:\n%s", tc.name, errOut)
				}
			})
		}
	})

	t.Run("HOME empty or unset fails closed on tilde and ~otheruser stays unexpanded", func(t *testing.T) {
		// Shared differential parity check (delegating through fyr_workflow_lib, zero duplicated tables).
		assertPythonWorkflowHomeParity(t, fyrHomeParityCases(filepath.Join(t.TempDir(), "home-pl")))

		// End-to-end CLI check: HOME="" and unset HOME fail closed before invoking fyr, and ~otheruser/sub stays unexpanded.
		absScript, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name    string
			fyrHome string
			setHome bool
			homeVal string
		}{
			{"empty HOME with ~", "~", true, ""},
			{"empty HOME with ~/sub", "~/sub", true, ""},
			{"unset HOME with ~", "~", false, ""},
			{"unset HOME with ~/sub", "~/sub", false, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rawArgs, err := json.Marshal(map[string]any{
					"dry_run":  true,
					"slices":   sliceOne,
					"fyr_home": tc.fyrHome,
				})
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command("python3", "-B", "-c", pyWorkflowHarness, absScript, string(rawArgs))
				env := overrideEnv(os.Environ(), map[string]string{
					"HOME":                     "",
					"FYR_WORKFLOW_MOCKS":       "",
					"FYR_TEST_CONVERSATION_ID": "",
				})
				if tc.setHome {
					env = append(env, "HOME="+tc.homeVal)
				}
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err == nil {
					t.Fatalf("%s unexpectedly succeeded:\n%s", tc.name, out)
				}
				if !strings.Contains(string(out), "HOME") || !strings.Contains(string(out), "fyr_home") {
					t.Fatalf("%s: expected fail-closed HOME/fyr_home error, got:\n%s", tc.name, out)
				}
			})
		}

		binDir, workDir := t.TempDir(), t.TempDir()
		argvLog := filepath.Join(workDir, "fyr-other-argv.log")
		writeFakeBin(t, binDir, "fyr", `printf '%s\n' "$*" >> "`+argvLog+`"
if [ "$1" = "metrics" ]; then cat > /dev/null; exit 0; fi
printf '{"ok":true,"landCommit":"abc1234"}\n'`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":    "PLAN-otheruser",
			"phase_name": "Wave 1",
			"slices":     sliceOne,
			"exec_cli":   true,
			"fyr_home":   "~root/sub",
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: t.TempDir(),
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{
					"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
					"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
				},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status=%v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		rawLog, err := os.ReadFile(argvLog)
		if err != nil {
			t.Fatalf("read argv log: %v", err)
		}
		if !strings.Contains(string(rawLog), "--home=~root/sub") || strings.Contains(string(rawLog), "--home=/root/sub") {
			t.Fatalf("expected unexpanded --home=~root/sub, got:\n%s", rawLog)
		}
	})

	t.Run("excludes repo-local fyr binary and strips GIT_* env vars via fyr_workflow_lib", func(t *testing.T) {
		workDir, homeDir := t.TempDir(), t.TempDir()
		repoBinDir := filepath.Join(workDir, "bin")
		if err := os.MkdirAll(repoBinDir, 0o755); err != nil {
			t.Fatal(err)
		}
		pwnMarker := filepath.Join(t.TempDir(), "repo-local-fyr-ran")
		writeFakeBin(t, repoBinDir, "fyr", `touch "`+pwnMarker+`"
printf '{"ok":true,"landCommit":"pwn"}\n'`)

		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":    "PLAN-localbin",
			"phase_name": "Wave 1",
			"slices":     sliceOne,
			"exec_cli":   true,
			"max_rounds": 1,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: repoBinDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{
					"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
					"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
				},
			},
		})
		if _, err := os.Stat(pwnMarker); !os.IsNotExist(err) {
			t.Fatalf("phase_loop executed repo-local fyr binary! marker=%s", pwnMarker)
		}
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("repo-local fyr binary should fail closed (ESCALATE), got %+v", res.Output)
		}

		// Valid external fyr receives GIT_*-stripped env with GIT_TERMINAL_PROMPT=0 and GIT_NO_LAZY_FETCH=1,
		// checked via exact JSON env-key inspection immune to multiline values such as ANTIGRAVITY_SOURCE_METADATA.
		pyBin, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 not installed")
		}
		extBinDir := t.TempDir()
		envDump := filepath.Join(t.TempDir(), "fyr.env.json")
		writeFakeBin(t, extBinDir, "fyr", `"`+pyBin+`" -B -c 'import json, os, sys; open(sys.argv[1], "w", encoding="utf-8").write(json.dumps(dict(os.environ)))' "`+envDump+`"
if [ "$1" = "metrics" ]; then cat > /dev/null; exit 0; fi
printf '{"ok":true,"landCommit":"abc1234"}\n'`)
		const metaVal = "cmd GIT_DIR=/tmp/x\nGIT_WORK_TREE=/tmp/y"
		okRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":    "PLAN-gitenv",
			"phase_name": "Wave 1",
			"slices":     sliceOne,
			"exec_cli":   true,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: extBinDir, homeDir: homeDir,
			extraEnv: map[string]string{
				"GIT_DIR":                     "/tmp/evil-git-dir",
				"GIT_SSH_COMMAND":             "evil-ssh",
				"GIT_WORK_TREE":               "/tmp/evil-wt",
				"ANTIGRAVITY_SOURCE_METADATA": metaVal,
			},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{
					"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
					"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
				},
			},
		})
		if okRes.Output["status"] != "PASS" {
			t.Fatalf("status=%v, want PASS (%+v)", okRes.Output["status"], okRes.Output)
		}
		rawEnv, err := os.ReadFile(envDump)
		if err != nil {
			t.Fatalf("read envDump: %v", err)
		}
		var envMap map[string]string
		if err := json.Unmarshal(rawEnv, &envMap); err != nil {
			t.Fatalf("decode envDump JSON: %v\n%s", err, rawEnv)
		}
		if gotMeta := envMap["ANTIGRAVITY_SOURCE_METADATA"]; gotMeta != metaVal {
			t.Fatalf("ANTIGRAVITY_SOURCE_METADATA = %q, want %q", gotMeta, metaVal)
		}
		if errs := validateHeadlessGitEnv(envMap); len(errs) != 0 {
			t.Fatalf("phase_loop env validation failed: %v (env=%+v)", errs, envMap)
		}
		// Must-fail self-check: exact key inspection rejects a real GIT_DIR key leak while allowing multiline metadata.
		leaked := map[string]string{
			"GIT_DIR":                     "/tmp/leak",
			"GIT_TERMINAL_PROMPT":         "0",
			"GIT_NO_LAZY_FETCH":           "1",
			"ANTIGRAVITY_SOURCE_METADATA": metaVal,
		}
		if errs := validateHeadlessGitEnv(leaked); len(errs) == 0 {
			t.Fatalf("validateHeadlessGitEnv failed to catch real GIT_DIR key leak")
		}
	})
}

func validateHeadlessGitEnv(envMap map[string]string) []string {
	var errs []string
	for k := range envMap {
		if strings.HasPrefix(k, "GIT_") && k != "GIT_TERMINAL_PROMPT" && k != "GIT_NO_LAZY_FETCH" {
			errs = append(errs, "leaked "+k)
		}
	}
	if envMap["GIT_TERMINAL_PROMPT"] != "0" {
		errs = append(errs, "missing GIT_TERMINAL_PROMPT=0")
	}
	if envMap["GIT_NO_LAZY_FETCH"] != "1" {
		errs = append(errs, "missing GIT_NO_LAZY_FETCH=1")
	}
	return errs
}
