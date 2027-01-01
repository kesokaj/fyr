package fyr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/redact"
)

func TestWorkflowScriptsPhaseLoop(t *testing.T) {
	t.Parallel()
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
  models) printf '{"allowed":true,"model":"%s"}\n' "$4" ;;
  gate) printf '{"ok":true,"findings":[],"judgeVerdict":"PASS"}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-demo", "phase_name": "Wave 3", "date": "2026-11-22",
			"slices": disjointSlices(), "exec_cli": true, "cross_family": true, "judge_model": "claude-opus-5-5-high",
			"wave_land": false,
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
		if len(rCalls) != 1 || rCalls[0].Model != "inherit" {
			t.Fatalf("expected 1 inherit reviewer call after round-2 gate ok, got %+v", rCalls)
		}
	})

	t.Run("round-2 FAIL escalates with zero fyr land calls", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 3", "slices": disjointSlices()[:1],
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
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
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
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
types = set()
for c in calls:
    kw = {k.arg: k.value for k in c.keywords}
    tn, m = kw.get("type_name"), kw.get("model")
    assert isinstance(tn, ast.Constant) and isinstance(m, ast.Constant), f"non-literal type_name/model: {ast.dump(c)}"
    assert m.value == "inherit", f"expected model='inherit', got {tn.value!r}/{m.value!r}"
    types.add(tn.value)
assert types == {"builder", "reviewer", "security", "verifier"}, f"unexpected agent types: {types!r}"
`
		if out, err := exec.Command("python3", "-B", "-c", pyASTCheck, "workflows/phase_loop.py").CombinedOutput(); err != nil {
			t.Fatalf("phase_loop.py AST check failed: %v\n%s", err, out)
		}
	})
}

func TestWorkflowScriptsPhaseLoopIntentGating(t *testing.T) {
	t.Parallel()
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
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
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
		for _, badTier := range []string{"opus", "pro", "flash", "flash_lite"} {
			errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
				"dry_run": true, "intent_tier": badTier, "slices": sliceA(nil),
			})
			if !strings.Contains(errOut, "intent_tier") {
				t.Fatalf("intent_tier %q: expected intent_tier validation error, got:\n%s", badTier, errOut)
			}
		}
		dry := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true, "intent_tier": "", "check_intent": true, "slices": sliceA(nil),
		})
		if dry.Output["status"] != "DRY_RUN" {
			t.Fatalf("empty intent_tier failed dry_run: %+v", dry.Output)
		}
		pyHelperCheck := `
import ast, asyncio, os, re, stat, sys, tempfile
tree = ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])
defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
ns = {}
exec(compile(ast.Module(body=defs, type_ignores=[]), sys.argv[1], "exec"), ns)
assert "_write_intent_file" not in ns, "test-only _write_intent_file wrapper must be removed"
res = asyncio.run(ns["_run_fyr_check_intent"]({"id": "s1", "goal": "g", "files": ["a/**"], "base_ref": "HEAD", "judge_criterion": "", "intent_criterion": "g"}, "work/s1", 1, {"exec_cli": False, "mocks": {}, "cross_family": True, "check_intent": True, "intent_tier": "", "judge_model": "", "fyr_home": ""}))
assert res.get("ok") is False and res.get("verdict") == "BLOCKED", f"expected BLOCKED fail-closed, got {res}"
f1, s1 = ns["_extract_intent_defects"]({})
assert s1 == ["intent"] and f1 and "[intent]" in f1[0], f"empty dict must extract intent defect: {f1}, {s1}"

# Backlog #11: base_ref must reject '..' segments (both slice-level and default_base) while accepting valid refs.
for bad_base in ("main..HEAD", "foo/../bar", "..", "a..b"):
    for slice_base, def_base in ((bad_base, "HEAD"), ("", bad_base)):
        try:
            ns["_validate_slices"]([{"id": "s1", "goal": "g", "files": ["a.go"], "base_ref": slice_base}], "p", def_base, 1000)
        except ValueError:
            pass
        else:
            raise AssertionError(f"bad base_ref ({slice_base!r}, {def_base!r}) was accepted")
for ok_base in ("HEAD", "main", "origin/main", "v1.2.3"):
    vs = ns["_validate_slices"]([{"id": "s1", "goal": "g", "files": ["a.go"], "base_ref": ok_base}], "p", "HEAD", 1000)
    assert vs[0]["base_ref"] == ok_base

intent_pat = re.compile(rf"^\.agents/scratch/intent-s1-r1-{os.getpid()}-[0-9a-f]{{8}}\.txt\Z")
old_cwd = os.getcwd()
with tempfile.TemporaryDirectory() as td:
    os.chdir(td)
    try:
        sfd, fname, p, dev_ino, err = ns["_write_intent_file_fd"]("s1", 1, "intent payload")
        assert err == "" and sfd is not None and dev_ino is not None and intent_pat.match(p), f"write failed: fname={fname!r} p={p!r}, err={err!r}"
        ns["_close_fd_quiet"](sfd)
        mode = stat.S_IMODE(os.stat(p).st_mode)
        assert mode == 0o600, f"expected 0o600 mode, got {oct(mode)}"
        sfd2, fname2, p2, dev_ino2, err2 = ns["_write_intent_file_fd"]("s1", 1, "second payload")
        assert err2 == "" and sfd2 is not None and p2 != p and intent_pat.match(p2), f"second write should use fresh random suffix: p={p!r} p2={p2!r} err2={err2!r}"
        ns["_close_fd_quiet"](sfd2)
        mode2 = stat.S_IMODE(os.stat(p2).st_mode)
        assert mode2 == 0o600, f"expected 0o600 mode on second write, got {oct(mode2)}"
        victim = os.path.join(td, "victim.txt")
        with open(victim, "w", encoding="utf-8") as vf:
            vf.write("original")
        hex_attr = "token_" + "hex"
        orig_hex = getattr(ns["secrets"], hex_attr)
        setattr(ns["secrets"], hex_attr, lambda n=4: "deadbeef")
        try:
            sym_path = f".agents/scratch/intent-sym-r1-{os.getpid()}-deadbeef.txt"
            os.symlink(victim, sym_path)
            sfd_s, _, psym, _, errsym = ns["_write_intent_file_fd"]("sym", 1, "clobber")
            assert sfd_s is None and psym == "" and errsym, f"expected symlink refusal, got p={psym!r}, err={errsym!r}"
            if hasattr(os, "O_NOFOLLOW"):
                orig_islink = os.path.islink
                os.path.islink = lambda _: False
                try:
                    sfd_n, _, pno, _, errno_s = ns["_write_intent_file_fd"]("sym", 1, "clobber")
                finally:
                    os.path.islink = orig_islink
                assert sfd_n is None and pno == "" and errno_s, f"expected O_NOFOLLOW refusal, got p={pno!r}, err={errno_s!r}"
        finally:
            setattr(ns["secrets"], hex_attr, orig_hex)
        with open(victim, "r", encoding="utf-8") as vf:
            assert vf.read() == "original", "symlink target modified"
    finally:
        os.chdir(old_cwd)
`
		absPhase, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("python3", "-B", "-c", pyHelperCheck, absPhase).CombinedOutput(); err != nil {
			t.Fatalf("helper fail-closed check failed: %v\n%s", err, out)
		}
	})
}

func TestWorkflowScriptsPhaseLoopFyrHomeNormalization(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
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

	t.Run("HOME empty or unset fails closed on tilde and ~otheruser is rejected", func(t *testing.T) {
		// Shared differential parity check (delegating through fyr_workflow_lib, zero duplicated tables).
		assertPythonWorkflowHomeParity(t, fyrHomeParityCases(filepath.Join(t.TempDir(), "home-pl")))

		// End-to-end CLI check: HOME=""/unset HOME on tilde and ~otheruser fail closed before invoking fyr.
		absScript, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name    string
			fyrHome string
			setHome bool
			homeVal string
			wantSub string
		}{
			{"empty HOME with ~", "~", true, "", "HOME"},
			{"empty HOME with ~/sub", "~/sub", true, "", "HOME"},
			{"unset HOME with ~", "~", false, "", "HOME"},
			{"unset HOME with ~/sub", "~/sub", false, "", "HOME"},
			{"~root/sub rejected", "~root/sub", true, t.TempDir(), "invalid fyr_home"},
			{"~otheruser rejected", "~otheruser", true, t.TempDir(), "invalid fyr_home"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir := t.TempDir()
				workDir := t.TempDir()
				argvLog := filepath.Join(t.TempDir(), "fyr-argv.log")
				writeFakeBin(t, binDir, "fyr", `printf '%s\n' "$*" >> "`+argvLog+`"`)
				rawArgs, err := json.Marshal(map[string]any{
					"dry_run":  true,
					"slices":   sliceOne,
					"fyr_home": tc.fyrHome,
				})
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, pyBin, "-B", "-s", "-u", "-c", pyWorkflowHarness, absScript, string(rawArgs))
				cmd.Dir = workDir
				env := overrideEnv(os.Environ(), map[string]string{
					"HOME":                     "",
					"PATH":                     binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
					"FYR_WORKFLOW_MOCKS":       "",
					"FYR_TEST_CONVERSATION_ID": "",
					"FYR_EVAL_MODEL":           "",
					"PYTHONDONTWRITEBYTECODE":  "1",
					"PYTHONUNBUFFERED":         "1",
				})
				if tc.setHome {
					env = append(env, "HOME="+tc.homeVal)
				}
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err == nil {
					t.Fatalf("%s unexpectedly succeeded:\n%s", tc.name, out)
				}
				if !strings.Contains(string(out), tc.wantSub) || !strings.Contains(string(out), "fyr_home") {
					t.Fatalf("%s: expected fail-closed %q/fyr_home error (err=%v), got:\n%s", tc.name, tc.wantSub, err, out)
				}
				if logged, err := os.ReadFile(argvLog); err == nil {
					t.Fatalf("%s: unexpectedly invoked fyr:\n%s", tc.name, logged)
				} else if !os.IsNotExist(err) {
					t.Fatalf("%s: read argvLog: %v", tc.name, err)
				}
			})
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
		extBinDir := t.TempDir()
		envDump := filepath.Join(t.TempDir(), "fyr.env.jsonl")
		writeFakeBin(t, extBinDir, "fyr", `"`+pyBin+`" -B -c 'import json, os, sys
with open(sys.argv[1], "a", encoding="utf-8") as fh:
    fh.write(json.dumps({"argv": sys.argv[2:], "env": dict(os.environ)}) + "\n")' "`+envDump+`" "$@"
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
		type fyrEnvRecord struct {
			Argv []string          `json:"argv"`
			Env  map[string]string `json:"env"`
		}
		seenSubcmds := make(map[string]int)
		for i, ln := range strings.Split(strings.TrimSpace(string(rawEnv)), "\n") {
			var rec fyrEnvRecord
			if err := json.Unmarshal([]byte(ln), &rec); err != nil {
				t.Fatalf("decode envDump line %d JSON: %v\n%s", i+1, err, ln)
			}
			if len(rec.Argv) == 0 {
				t.Fatalf("envDump line %d missing argv: %s", i+1, ln)
			}
			subcmd := rec.Argv[0]
			seenSubcmds[subcmd]++
			if gotMeta := rec.Env["ANTIGRAVITY_SOURCE_METADATA"]; gotMeta != metaVal {
				t.Fatalf("%s invocation: ANTIGRAVITY_SOURCE_METADATA = %q, want %q", subcmd, gotMeta, metaVal)
			}
			expectIsolated := subcmd != "land"
			if errs := validateHeadlessGitEnv(rec.Env, expectIsolated); len(errs) != 0 {
				t.Fatalf("%s invocation: phase_loop env validation failed: %v (env=%+v)", subcmd, errs, rec.Env)
			}
		}
		for _, wantSubcmd := range []string{"gate", "land", "verify", "metrics"} {
			if seenSubcmds[wantSubcmd] == 0 {
				t.Fatalf("expected %q invocation in envDump, saw %+v", wantSubcmd, seenSubcmds)
			}
		}
		// Must-fail self-check: exact key inspection rejects a real GIT_DIR key leak while allowing multiline metadata.
		leaked := map[string]string{
			"GIT_DIR":                     "/tmp/leak",
			"GIT_CONFIG_GLOBAL":           os.DevNull,
			"GIT_CONFIG_NOSYSTEM":         "1",
			"GIT_TERMINAL_PROMPT":         "0",
			"GIT_NO_LAZY_FETCH":           "1",
			"ANTIGRAVITY_SOURCE_METADATA": metaVal,
		}
		if errs := validateHeadlessGitEnv(leaked, true); len(errs) == 0 {
			t.Fatalf("validateHeadlessGitEnv failed to catch real GIT_DIR key leak")
		}
		if errs := validateHeadlessGitEnv(map[string]string{
			"GIT_CONFIG_GLOBAL":   os.DevNull,
			"GIT_TERMINAL_PROMPT": "0",
			"GIT_NO_LAZY_FETCH":   "1",
		}, false); len(errs) == 0 {
			t.Fatalf("validateHeadlessGitEnv(isolate=false) failed to catch unexpected GIT_CONFIG_GLOBAL")
		}
	})
}

func validateHeadlessGitEnv(envMap map[string]string, expectIsolated bool) []string {
	var errs []string
	allowedGit := map[string]bool{
		"GIT_TERMINAL_PROMPT": true,
		"GIT_NO_LAZY_FETCH":   true,
	}
	if expectIsolated {
		allowedGit["GIT_CONFIG_GLOBAL"] = true
		allowedGit["GIT_CONFIG_NOSYSTEM"] = true
	}
	for k := range envMap {
		if strings.HasPrefix(k, "GIT_") && !allowedGit[k] {
			errs = append(errs, "leaked "+k)
		}
	}
	if expectIsolated {
		if envMap["GIT_CONFIG_GLOBAL"] != os.DevNull {
			errs = append(errs, "missing GIT_CONFIG_GLOBAL="+os.DevNull)
		}
		if envMap["GIT_CONFIG_NOSYSTEM"] != "1" {
			errs = append(errs, "missing GIT_CONFIG_NOSYSTEM=1")
		}
	} else {
		if v, ok := envMap["GIT_CONFIG_GLOBAL"]; ok {
			errs = append(errs, "unexpected GIT_CONFIG_GLOBAL="+v)
		}
		if v, ok := envMap["GIT_CONFIG_NOSYSTEM"]; ok {
			errs = append(errs, "unexpected GIT_CONFIG_NOSYSTEM="+v)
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

func TestWorkflowScriptsPhaseLoopAuditAndWorkerFailClosed(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	twoSlices := func() []map[string]any {
		return []map[string]any{
			{"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a"},
			{"id": "slice-b", "goal": "Add beta", "files": []string{"internal/beta/*.go"}, "branch": "work/slice-b"},
		}
	}

	t.Run("_run_audit exception fails closed, preserves sibling audits, and records telemetry", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "audit-exc-rec.json")
		writeFakeBin(t, binDir, "fyr", `if [ "$1" = "metrics" ] && [ "$2" = "record-run" ]; then cat > "`+recPath+`"; exit 0; fi
if [ "$1" = "gate" ]; then printf '{"ok":true,"findings":[]}\n'; exit 0; fi
echo "unexpected fyr $*" >&2; exit 99`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-audit-exc", "phase_name": "Wave 1", "slices": twoSlices()[:1],
			"exec_cli": true, "max_rounds": 1, "run_reviewer": true, "run_security": true,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"reviewer":        map[string]any{"__raise__": "reviewer crashed\nwith newline\x00tail"},
				"security":        map[string]any{"role": "security", "verdict": "CLEAR", "blocking": false, "summary": "clean"},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status=%v, want ESCALATE (%+v)", res.Output["status"], res.Output)
		}
		var sawRev, sawSec bool
		for _, c := range res.Calls {
			if c.TypeName == "reviewer" {
				sawRev = true
			}
			if c.TypeName == "security" {
				sawSec = true
			}
		}
		if !sawRev || !sawSec {
			t.Fatalf("expected both reviewer and sibling security audit calls, got %+v", res.Calls)
		}
		slicesOut, _ := res.Output["slices"].([]any)
		if len(slicesOut) != 1 {
			t.Fatalf("expected 1 slice result, got %+v", slicesOut)
		}
		s0, _ := slicesOut[0].(map[string]any)
		pkts, _ := s0["defect_packets"].([]any)
		if len(pkts) != 1 {
			t.Fatalf("expected 1 defect packet from audit exception, got %+v", s0)
		}
		pkt0, _ := pkts[0].(map[string]any)
		finds, _ := pkt0["findings"].([]any)
		if len(finds) == 0 {
			t.Fatalf("expected non-empty defect findings, got %+v", pkt0)
		}
		f0, _ := finds[0].(string)
		if !strings.Contains(f0, "[reviewer]") || !strings.Contains(f0, "reviewer crashed with newline tail") || strings.ContainsAny(f0, "\n\r\x00") {
			t.Fatalf("expected single-line sanitized reviewer exception finding, got %q", f0)
		}
		rawRec, err := os.ReadFile(recPath)
		if err != nil {
			t.Fatalf("expected metrics record-run on audit exception: %v", err)
		}
		var rec map[string]any
		if err := json.Unmarshal(rawRec, &rec); err != nil || rec["status"] != "ESCALATE" {
			t.Fatalf("unexpected telemetry record: err=%v rec=%+v", err, rec)
		}
	})

	t.Run("_run_slice worker exception preserves sibling slice outcome and records telemetry", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "worker-exc-rec.json")
		writeFakeBin(t, binDir, "fyr", `if [ "$1" = "metrics" ] && [ "$2" = "record-run" ]; then cat > "`+recPath+`"; exit 0; fi
if [ "$1" = "gate" ]; then printf '{"ok":true,"findings":[]}\n'; exit 0; fi
echo "unexpected fyr $*" >&2; exit 99`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-worker-exc", "phase_name": "Wave 1", "slices": twoSlices(),
			"exec_cli": true, "max_rounds": 2,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"__raise__": "builder crashed\r\nsecond line"},
				"builder:slice-b": map[string]any{"status": "DONE", "branch": "work/slice-b", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status=%v, want ESCALATE (%+v)", res.Output["status"], res.Output)
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
			t.Fatalf("expected zero landed slices when land_partial=false, got %+v", landed)
		}
		slicesOut, _ := res.Output["slices"].([]any)
		if len(slicesOut) != 2 {
			t.Fatalf("expected 2 slice results, got %+v", slicesOut)
		}
		sA, _ := slicesOut[0].(map[string]any)
		sB, _ := slicesOut[1].(map[string]any)
		reasonA, _ := sA["escalation_reason"].(string)
		if sA["status"] != "ESCALATE" || !strings.Contains(reasonA, "builder crashed second line") || strings.ContainsAny(reasonA, "\n\r\x00") {
			t.Fatalf("unexpected failed slice-a result: %+v", sA)
		}
		if sB["status"] != "PASS" || sB["commit"] != "222bbbb" {
			t.Fatalf("sibling slice-b should complete with PASS, got %+v", sB)
		}
		rawRec, err := os.ReadFile(recPath)
		if err != nil {
			t.Fatalf("expected metrics record-run on worker exception: %v", err)
		}
		var rec map[string]any
		if err := json.Unmarshal(rawRec, &rec); err != nil || rec["status"] != "ESCALATE" || int(rec["units"].(float64)) != 2 {
			t.Fatalf("unexpected telemetry record: err=%v rec=%+v", err, rec)
		}
	})

	t.Run("_extract_audit_defects and _run_audit allowlist and non-dict unit + end-to-end checks", func(t *testing.T) {
		absPhase, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		const pyAuditUnit = `
import ast, asyncio, sys
tree = ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])
defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
ns = {}
exec(compile(ast.Module(body=defs, type_ignores=[]), sys.argv[1], "exec"), ns)
extract = ns["_extract_audit_defects"]

# Allowlisted per-role verdicts with blocking=False must pass.
ok_cases = [
    {"role": "reviewer", "verdict": "APPROVE", "blocking": False},
    {"role": "reviewer", "verdict": "APPROVE_WITH_NITS", "blocking": False},
    {"role": "reviewer", "verdict": "approve-with-nits", "blocking": False},
    {"role": "reviewer", "verdict": " approve with nits ", "blocking": False},
    {"role": "security", "verdict": "CLEAR", "blocking": False},
    {"role": "security", "verdict": " clear ", "blocking": False},
    {"role": "verifier", "verdict": "PASS", "blocking": False},
    {"role": "verifier", "verdict": "pass", "blocking": False},
]
f_all, s_all = extract(ok_cases)
assert f_all == [] and s_all == [], f"valid passing cases must not block: f={f_all!r} s={s_all!r}"

# Must-fail: non-dict entries, empty/unknown verdicts, cross-role verdicts, unknown roles, blocking=True, malformed findings.
bad_cases = [
    ("none", None),
    ("str", "APPROVE"),
    ("int", 42),
    ("list", ["APPROVE"]),
    ("empty_verdict", {"role": "reviewer", "verdict": "", "blocking": False}),
    ("missing_verdict", {"role": "security", "blocking": False}),
    ("unknown_verdict", {"role": "reviewer", "verdict": "LGTM", "blocking": False}),
    ("sec_approve", {"role": "security", "verdict": "APPROVE", "blocking": False}),
    ("sec_nits", {"role": "security", "verdict": "APPROVE_WITH_NITS", "blocking": False}),
    ("sec_pass", {"role": "security", "verdict": "PASS", "blocking": False}),
    ("rev_clear", {"role": "reviewer", "verdict": "CLEAR", "blocking": False}),
    ("rev_pass", {"role": "reviewer", "verdict": "PASS", "blocking": False}),
    ("ver_approve", {"role": "verifier", "verdict": "APPROVE", "blocking": False}),
    ("ver_clear", {"role": "verifier", "verdict": "CLEAR", "blocking": False}),
    ("empty_role", {"role": "", "verdict": "APPROVE", "blocking": False}),
    ("unknown_role", {"role": "explorer", "verdict": "PASS", "blocking": False}),
    ("blocking_true_with_approve", {"role": "reviewer", "verdict": "APPROVE", "blocking": True, "summary": "forced block"}),
    ("blocking_request_changes", {"role": "reviewer", "verdict": "REQUEST_CHANGES", "blocking": False, "findings": ["fix x"]}),
    ("non_list_findings", {"role": "reviewer", "verdict": "BLOCKED", "blocking": True, "findings": 123, "summary": "bad findings field"}),
]
for label, entry in bad_cases:
    f, s = extract([entry])
    assert f and s, f"{label}: must fail closed as blocking defect, got f={f!r} s={s!r}"

# Direct _run_audit exception returns fail-closed blocking dict with single-line safety.
async def boom_agent(*_a, **_kw):
    raise RuntimeError("boom\r\nline2\x00tail")
ns["agent"] = boom_agent
for rk in ("reviewer", "security", "verifier"):
    res = asyncio.run(ns["_run_audit"]({"role_kind": rk, "role": rk.title(), "prompt": "p"}))
    assert isinstance(res, dict) and res["role"] == rk and res["verdict"] == "BLOCKED" and res["blocking"] is True, res
    assert res["artifact_path"] == "" and res["findings"] and "boom line2 tail" in res["summary"], res
    assert not any(ch in res["summary"] for ch in ("\n", "\r", "\x00")), res
`
		if out, err := exec.Command("python3", "-B", "-c", pyAuditUnit, absPhase).CombinedOutput(); err != nil {
			t.Fatalf("phase_loop audit allowlist/_run_audit unit check failed: %v\n%s", err, out)
		}

		// End-to-end: cross-role verdict and non-dict audit return ESCALATE; valid per-role verdicts PASS.
		for _, tc := range []struct {
			name     string
			secMock  map[string]any
			verMock  map[string]any
			wantStat string
		}{
			{"cross-role security APPROVE escalates", map[string]any{"role": "security", "verdict": "APPROVE", "blocking": false, "summary": "wrong enum"}, map[string]any{"role": "verifier", "verdict": "PASS", "blocking": false}, "ESCALATE"},
			{"spoofed role mismatch security claiming reviewer APPROVE escalates", map[string]any{"role": "reviewer", "verdict": "APPROVE", "blocking": false, "summary": "spoofed role"}, map[string]any{"role": "verifier", "verdict": "PASS", "blocking": false}, "ESCALATE"},
			{"non-dict security result escalates", map[string]any{"__raw__": "not-an-object"}, map[string]any{"role": "verifier", "verdict": "PASS", "blocking": false}, "ESCALATE"},
			{"valid security CLEAR and verifier PASS succeeds", map[string]any{"role": "security", "verdict": "CLEAR", "blocking": false, "summary": "ok"}, map[string]any{"role": "verifier", "verdict": "PASS", "blocking": false, "summary": "ok"}, "PASS"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"phase_name": "Wave 1", "slices": twoSlices()[:1],
					"max_rounds": 1, "run_security": true, "run_verifier": true,
				}, workflowExecOpts{
					rawMocks: map[string]any{
						"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
						"security":        tc.secMock,
						"verifier":        tc.verMock,
					},
				})
				if res.Output["status"] != tc.wantStat {
					t.Fatalf("%s: status=%v, want %s (%+v)", tc.name, res.Output["status"], tc.wantStat, res.Output)
				}
			})
		}
	})
}

func TestWorkflowRound4PhaseLoopLeaseAndErrorRedaction(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	absPhase, err := filepath.Abs("workflows/phase_loop.py")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("lease canonicalization, overlap, and out_of_lease_paths parity", func(t *testing.T) {
		const pyLeaseChecks = `
import ast, sys
tree = ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])
defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
ns = {"__file__": sys.argv[1]}
exec(compile(ast.Module(body=defs, type_ignores=[]), sys.argv[1], "exec"), ns)

norm = ns["_norm_lease_path"]
overlap = ns["_patterns_overlap"]
out_of_lease = ns["_out_of_lease_paths"]

# Must-allow canonicalizations preserving dir slash and valid globs.
assert norm("internal/a/./foo.go") == "internal/a/foo.go"
assert norm("internal/a//foo.go") == "internal/a/foo.go"
assert norm("./internal/a/./foo.go") == "internal/a/foo.go"
assert norm("dir/") == "dir/"
assert norm("dir/./") == "dir/"
assert norm("dir//") == "dir/"
assert norm("dir/**") == "dir/**"
assert norm("dir/./**") == "dir/**"
assert norm("dir//**") == "dir/**"

# Must-reject trail.jsonl variants (interior ./, //, glob, case-insensitive) and invalid/control segments.
for bad_trail in (
    ".agents/./trail.jsonl",
    ".agents//trail.jsonl",
    ".agents/./**",
    ".AGENTS/trail.jsonl",
    ".AGENTS/./trail.jsonl",
    ".agents/TRAIL.JSONL",
    ".AGENTS",
    ".AGENTS/",
    ".AGENTS/**",
):
    try:
        got = norm(bad_trail)
        raise AssertionError(f"expected trail refusal for {bad_trail!r}, got {got!r}")
    except ValueError as exc:
        assert "trail.jsonl" in str(exc), (bad_trail, str(exc))

for bad_path in (
    "",
    "   ",
    ".",
    "./",
    "./.",
    "..",
    "../a.go",
    "internal/../a.go",
    "internal/a/..",
    "/abs/a.go",
    "//abs/a.go",
    "internal/a.go\n",
    "internal/\x00a.go",
    "internal/\x7fa.go",
    "internal/\x1ba.go",
):
    try:
        got = norm(bad_path)
        raise AssertionError(f"expected invalid lease rejection for {bad_path!r}, got {got!r}")
    except ValueError:
        pass

# Overlap detection normalizes interior ./ and //.
assert overlap("internal/a/foo.go", "internal/a/./foo.go") is True
assert overlap("internal/a/foo.go", "internal/a//foo.go") is True
assert overlap("internal/a/./foo.go", "internal/a//foo.go") is True
assert overlap("internal/a/./", "internal/a/foo.go") is True
assert overlap("internal/a/./foo.go", "internal/a/./bar.go") is False
assert overlap("internal/a//foo.go", "internal/b//foo.go") is False

# _out_of_lease_paths normalizes changed_files identically and rejects bad/trail paths.
assert out_of_lease(["internal/a/./foo.go", "internal/a//foo.go", ".agents/scratch/agents/./s1.md"], ["internal/a/foo.go"]) == []
assert out_of_lease(["internal/a/./foo.go"], ["internal/a//foo.go"]) == []
for bad_changed in (
    ".agents/./trail.jsonl",
    ".agents//trail.jsonl",
    ".AGENTS/trail.jsonl",
    ".",
    "./",
    "internal/a/../secret.go",
    "/abs/secret.go",
    "internal/a/foo.go\n",
    "internal/a/\x00foo.go",
    "internal/a/\x7ffoo.go",
):
    got_bad = out_of_lease([bad_changed], ["internal/a/**"])
    assert len(got_bad) == 1, f"expected out-of-lease rejection for {bad_changed!r}, got {got_bad!r}"
`
		if out, err := exec.Command("python3", "-B", "-c", pyLeaseChecks, absPhase).CombinedOutput(); err != nil {
			t.Fatalf("phase_loop lease canonicalization checks failed: %v\n%s", err, out)
		}

		// End-to-end slice validation catches overlapping interior ./ and // paths.
		for _, pair := range [][2]string{
			{"internal/a/foo.go", "internal/a/./foo.go"},
			{"internal/a/foo.go", "internal/a//foo.go"},
		} {
			errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
				"dry_run": true,
				"slices": []map[string]any{
					{"id": "s1", "goal": "g1", "files": []string{pair[0]}},
					{"id": "s2", "goal": "g2", "files": []string{pair[1]}},
				},
			})
			if !strings.Contains(errOut, "overlapping files lease") {
				t.Fatalf("expected overlap error for %v, got:\n%s", pair, errOut)
			}
		}
	})

	t.Run("native builder and audit exceptions redact secrets, bound length, and label distinctly from invalid payloads", func(t *testing.T) {
		skSecret := "sk" + "-liveSecretToken1234567890abcd"
		ghSecret := "gh" + "p_abcdefghijklmnopqrstuvwxyz12345"
		apiAssign := "api_" + "key=topsecret999"
		longTail := strings.Repeat("Z", 700)
		slices := []map[string]any{
			{"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a"},
		}

		// 1. Builder raised exception: redacted, single-line, bounded, labeled call failed.
		bExc := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 4", "slices": slices, "max_rounds": 1,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"__raise__": "builder auth failed " + skSecret + "\n" + apiAssign + "\n" + longTail},
			},
		})
		sOut := bExc.Output["slices"].([]any)[0].(map[string]any)
		bReason, _ := sOut["escalation_reason"].(string)
		if !strings.HasPrefix(bReason, "native builder call failed: ") || strings.Contains(bReason, skSecret) || strings.Contains(bReason, "topsecret999") || !strings.Contains(bReason, "[REDACTED]") || len(bReason) > 560 || strings.ContainsAny(bReason, "\n\r\x00") {
			t.Fatalf("unexpected builder exception escalation_reason: %q", bReason)
		}

		// 2. Builder non-object payload: labeled result invalid (distinct from call failed).
		bInv := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 4", "slices": slices, "max_rounds": 1,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"__raw__": "not-a-dict"},
			},
		})
		invReason, _ := bInv.Output["slices"].([]any)[0].(map[string]any)["escalation_reason"].(string)
		if !strings.HasPrefix(invReason, "native builder result invalid:") {
			t.Fatalf("expected distinct invalid-payload label, got: %q", invReason)
		}

		// 3. Audit raised exception: redacted, bounded, labeled call failed.
		aExc := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 4", "slices": slices, "max_rounds": 1, "run_reviewer": true,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"reviewer":        map[string]any{"__raise__": "token leak " + ghSecret + "\n" + longTail},
			},
		})
		pkts := aExc.Output["slices"].([]any)[0].(map[string]any)["defect_packets"].([]any)
		f0 := pkts[0].(map[string]any)["findings"].([]any)[0].(string)
		if !strings.Contains(f0, "native reviewer call failed: ") || strings.Contains(f0, ghSecret) || !strings.Contains(f0, "[REDACTED]") || len(f0) > 560 || strings.ContainsAny(f0, "\n\r\x00") {
			t.Fatalf("unexpected audit exception finding: %q", f0)
		}
	})

	t.Run("Round 2 fixes: fyr land preserves $HOME/.gitconfig, files_changed type guard, _exec_fyr_json redaction, and glob range handling", func(t *testing.T) {
		slices := []map[string]any{
			{"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a"},
		}

		// 1. Reviewer MEDIUM #3: fyr land preserves $HOME/.gitconfig user.name/email while gate isolates gitconfig.
		if gitBin, err := exec.LookPath("git"); err == nil {
			workDir, homeDir, binDir := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(homeDir, ".gitconfig"), []byte("[user]\n\tname = Land User\n\temail = land@example.com\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(gitBin, "-C", workDir, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v\n%s", err, out)
			}
			gitCfgLog := filepath.Join(t.TempDir(), "git-cfg.jsonl")
			pyBin, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 not installed")
			}
			fakeFyrGit := `"` + pyBin + `" -B -c 'import json, os, subprocess, sys
log_path, git_bin, subcmd = sys.argv[1], sys.argv[2], sys.argv[3]
p_name = subprocess.run([git_bin, "config", "--get", "--", "user.name"], capture_output=True, text=True, check=False)
p_email = subprocess.run([git_bin, "config", "--get", "--", "user.email"], capture_output=True, text=True, check=False)
with open(log_path, "a", encoding="utf-8") as fh:
    fh.write(json.dumps({
        "subcmd": subcmd,
        "user_name": p_name.stdout.strip(),
        "user_email": p_email.stdout.strip(),
        "git_config_global": os.environ.get("GIT_CONFIG_GLOBAL", ""),
        "git_config_nosystem": os.environ.get("GIT_CONFIG_NOSYSTEM", ""),
        "git_dir": os.environ.get("GIT_DIR", ""),
    }) + "\n")
if subcmd == "gate":
    print("{\"ok\":true,\"findings\":[]}")
elif subcmd == "land":
    print("{\"ok\":true,\"branch\":\"work/slice-a\",\"landCommit\":\"deadbeef\"}")
elif subcmd == "verify":
    print("{\"ok\":true}")
elif subcmd == "metrics":
    print("{\"id\":\"ok\"}")
' "` + gitCfgLog + `" "` + gitBin + `" "$@"`
			writeFakeBin(t, binDir, "fyr", fakeFyrGit)
			landCfgRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
				"phase_name": "Wave LandCfg", "slices": slices, "exec_cli": true,
			}, workflowExecOpts{
				workDir: workDir, homeDir: homeDir, pathPrefix: binDir,
				extraEnv: map[string]string{"GIT_DIR": "/evil/gitdir"},
				rawMocks: map[string]any{
					"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
			})
			if landCfgRes.Output["status"] != "PASS" {
				t.Fatalf("expected PASS with real $HOME/.gitconfig, got %+v", landCfgRes.Output)
			}
			rawLog, err := os.ReadFile(gitCfgLog)
			if err != nil {
				t.Fatalf("read gitCfgLog: %v", err)
			}
			type cfgRow struct {
				Subcmd            string `json:"subcmd"`
				UserName          string `json:"user_name"`
				UserEmail         string `json:"user_email"`
				GitConfigGlobal   string `json:"git_config_global"`
				GitConfigNoSystem string `json:"git_config_nosystem"`
				GitDir            string `json:"git_dir"`
			}
			byCmd := map[string]cfgRow{}
			for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
				var row cfgRow
				if err := json.Unmarshal([]byte(ln), &row); err != nil {
					t.Fatalf("decode gitCfgLog: %v", err)
				}
				byCmd[row.Subcmd] = row
			}
			gateRow, okG := byCmd["gate"]
			landRow, okL := byCmd["land"]
			if !okG || !okL {
				t.Fatalf("missing gate/land entries in gitCfgLog: %+v", byCmd)
			}
			if gateRow.UserName != "" || gateRow.GitConfigGlobal != os.DevNull || gateRow.GitConfigNoSystem != "1" || gateRow.GitDir != "" {
				t.Errorf("gate must isolate gitconfig and strip GIT_DIR, got %+v", gateRow)
			}
			if landRow.UserName != "Land User" || landRow.UserEmail != "land@example.com" || landRow.GitConfigGlobal != "" || landRow.GitConfigNoSystem != "" || landRow.GitDir != "" {
				t.Errorf("land must read $HOME/.gitconfig and strip GIT_DIR, got %+v", landRow)
			}
		}

		// 2. Reviewer MEDIUM #4: non-list / non-string-element files_changed escalates cleanly instead of TypeError / char iteration.
		for _, tc := range []struct {
			name string
			val  any
		}{
			{"int_1", 1},
			{"bool_true", true},
			{"bool_false", false},
			{"string_path", "internal/alpha/a.go"},
			{"object_map", map[string]any{"a": "internal/alpha/a.go"}},
			{"list_with_int", []any{123}},
			{"list_with_nil", []any{"internal/alpha/a.go", nil}},
			{"list_with_bool", []any{"internal/alpha/a.go", true}},
		} {
			t.Run("bad_files_changed/"+tc.name, func(t *testing.T) {
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"phase_name": "Wave BadFC", "slices": slices, "max_rounds": 1,
				}, workflowExecOpts{
					rawMocks: map[string]any{
						"builder:slice-a": map[string]any{
							"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
							"files_changed": tc.val, "verify_ok": true,
						},
					},
				})
				if res.Output["status"] != "ESCALATE" {
					t.Fatalf("%s: expected ESCALATE, got %+v", tc.name, res.Output)
				}
				reason := fmt.Sprint(res.Output["slices"].([]any)[0].(map[string]any)["escalation_reason"])
				if reason != "native builder result invalid: files_changed must be a list" {
					t.Fatalf("%s: escalation_reason = %q, want %q", tc.name, reason, "native builder result invalid: files_changed must be a list")
				}
			})
		}
		// Must-allow: omitted (nil) and empty list files_changed pass cleanly.
		for _, tc := range []struct {
			name string
			val  any
		}{
			{"omitted_nil", nil},
			{"empty_list", []string{}},
			{"valid_list", []string{"internal/alpha/a.go"}},
		} {
			t.Run("ok_files_changed/"+tc.name, func(t *testing.T) {
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"phase_name": "Wave OkFC", "slices": slices, "max_rounds": 1,
				}, workflowExecOpts{
					rawMocks: map[string]any{
						"builder:slice-a": map[string]any{
							"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
							"files_changed": tc.val, "verify_ok": true,
						},
					},
				})
				if res.Output["status"] != "PASS" {
					t.Fatalf("%s: expected PASS, got %+v", tc.name, res.Output)
				}
			})
		}

		// 3. Security MEDIUM #2: _exec_fyr_json redacts raw CLI stderr/stdout tails (including multiline & NUL secrets).
		t.Run("exec_fyr_json_redacts_stderr_secrets", func(t *testing.T) {
			binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
			secTok := "sk" + "-liveGateSecretToken1234567890ab"
			pwVal := "gateNulPass99"
			mlVal := "gateMultilineKey88"
			pyBin, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 not installed")
			}
			fakeLeakyFyr := `"` + pyBin + `" -B -c 'import sys
if sys.argv[1] == "gate":
    sys.stderr.buffer.write(("boom " + "` + secTok + `" + " pass" + "word=\x00` + pwVal + `\napi_` + `key:\n` + mlVal + `\n").encode("utf-8"))
    sys.exit(1)
print("{\"id\":\"ok\"}")
' "$@"`
			writeFakeBin(t, binDir, "fyr", fakeLeakyFyr)
			res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
				"phase_name": "Wave RedactGate", "slices": slices, "max_rounds": 2, "exec_cli": true,
			}, workflowExecOpts{
				workDir: workDir, homeDir: homeDir, pathPrefix: binDir,
				rawMocks: map[string]any{
					"builder:slice-a": []map[string]any{
						{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
						{"status": "DONE", "branch": "work/slice-a", "commit": "222bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					},
				},
			})
			rawOut, _ := json.Marshal(res.Output)
			allText := string(rawOut) + "\n" + strings.Join(res.Prompts, "\n")
			for _, leak := range []string{secTok, pwVal, mlVal} {
				if strings.Contains(allText, leak) {
					t.Fatalf("_exec_fyr_json leaked secret %q into output/prompts:\n%s", leak, allText)
				}
			}
			if !strings.Contains(string(rawOut), "[REDACTED]") {
				t.Fatalf("expected [REDACTED] marker in phase_loop output: %s", string(rawOut))
			}
		})

		// 4. Security LOW #4: _glob_to_regex catches re.error -> ValueError; re.IGNORECASE avoids breaking [Z-a] range.
		const pyGlobUnit = `
import ast, re, sys
tree = ast.parse(open(sys.argv[1], encoding="utf-8").read(), sys.argv[1])
defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
ns = {"__file__": sys.argv[1]}
exec(compile(ast.Module(body=defs, type_ignores=[]), sys.argv[1], "exec"), ns)

norm = ns["_norm_lease_path"]
out_of_lease = ns["_out_of_lease_paths"]
glob_re = ns["_glob_to_regex"]

# Must-allow: valid mixed-case ASCII range [Z-a] does not crash or false-match trail.jsonl.
assert norm(".agents/[Z-a]rail.jsonl") == ".agents/[Z-a]rail.jsonl"
assert norm("internal/[Z-a].go") == "internal/[Z-a].go"

# Must-deny: case-insensitive match via re.IGNORECASE catches [T-a]rail.jsonl, .AGENTS/[t]rail.jsonl, and */**.
for bad_trail in (".agents/[T-a]rail.jsonl", ".AGENTS/[t]rail.jsonl", "*/**"):
    try:
        got = norm(bad_trail)
        raise AssertionError(f"expected trail refusal for {bad_trail!r}, got {got!r}")
    except ValueError as exc:
        assert "trail.jsonl" in str(exc), (bad_trail, str(exc))

# Must-deny: reversed range raises clean ValueError (not re.error).
for bad_glob in ("internal/[z-a].go", ".agents/[z-a]rail.jsonl", "internal/[z-a]/**"):
    for fn in (glob_re, norm):
        try:
            fn(bad_glob)
            raise AssertionError(f"expected ValueError for {bad_glob!r}")
        except re.error as exc:
            raise AssertionError(f"leaked raw re.error for {bad_glob!r}: {exc}")
        except ValueError:
            pass

# _out_of_lease_paths raises ValueError on non-list / non-string entries.
for bad_fc in (1, True, "internal/a.go", [123], ["internal/a.go", None]):
    try:
        out_of_lease(bad_fc, ["internal/**"])
        raise AssertionError(f"expected ValueError for {bad_fc!r}")
    except ValueError:
        pass
`
		if out, err := exec.Command("python3", "-B", "-c", pyGlobUnit, absPhase).CombinedOutput(); err != nil {
			t.Fatalf("phase_loop glob/files_changed unit check failed: %v\n%s", err, out)
		}
		// End-to-end dry_run: [Z-a] succeeds cleanly, [z-a] fails with ValueError (not re.PatternError).
		okZa := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true,
			"slices":  []map[string]any{{"id": "s1", "goal": "g1", "files": []string{".agents/[Z-a]rail.jsonl"}}},
		})
		if okZa.Output["status"] != "DRY_RUN" {
			t.Fatalf("expected DRY_RUN for valid [Z-a] range, got %+v", okZa.Output)
		}
		badZaErr := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true,
			"slices":  []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/[z-a].go"}}},
		})
		if !strings.Contains(badZaErr, "ValueError: invalid lease glob pattern") {
			t.Fatalf("expected clean ValueError for reversed range [z-a], got:\n%s", badZaErr)
		}
	})
}

func TestWorkflowPhaseLoopV11TierJudgeVerifyAndMechanicalRefusal(t *testing.T) {
	t.Parallel()
	twoSlices := func() []map[string]any {
		return []map[string]any{
			{"id": "s1", "goal": "Edit alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/s1", "judge_criterion": "none"},
			{"id": "s2", "goal": "Edit beta", "files": []string{"internal/beta/*.go"}, "branch": "work/s2", "judge_criterion": "NONE"},
		}
	}

	t.Run("builder uses native inherit, omits --judge for none, and defaults to non-race verify", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		logFile := filepath.Join(workDir, "fyr.log")
		writeFakeBin(t, binDir, "fyr", `echo "$*" >> "`+logFile+`"
case "$1" in
  models) printf '{"allowed":true,"model":"%s"}\n' "$4" ;;
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"abc123"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 2 ;;
esac`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-v11", "phase_name": "Wave 5", "date": "2026-12-05",
			"slices": twoSlices(), "exec_cli": true, "cross_family": true, "judge_model": "claude-opus-5-5-high",
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		if len(res.Calls) != 2 || res.Calls[0].Model != "inherit" || res.Calls[1].Model != "inherit" {
			t.Fatalf("expected builder models [inherit, inherit], got %+v", res.Calls)
		}
		for _, c := range res.Calls {
			if strings.Contains(c.Prompt, "go test -race") {
				t.Errorf("default inner-loop builder prompt must not require -race:\n%s", c.Prompt)
			}
			if !strings.Contains(c.Prompt, "scoped gofmt, go vet, and go test") {
				t.Errorf("default inner-loop builder prompt missing fast verify hint:\n%s", c.Prompt)
			}
		}
		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read fyr.log: %v", err)
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
			if strings.HasPrefix(ln, "gate ") && strings.Contains(ln, "--judge") {
				t.Errorf("judge_criterion='none' must omit --judge from fyr gate:\n%s", ln)
			}
		}
	})

	t.Run("rejects removed model_tier values including pro flash and inherit", func(t *testing.T) {
		for _, badTier := range []any{"pro", "flash", "flash_lite", "inherit", "INHERIT", "opus", "xhigh", "gemini-4-carbon-high", true} {
			errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
				"dry_run": true,
				"slices": []map[string]any{
					{"id": "s1", "goal": "g1", "files": []string{"internal/a/*.go"}, "model_tier": badTier},
					{"id": "s2", "goal": "g2", "files": []string{"internal/b/*.go"}},
				},
			})
			if !strings.Contains(errOut, "model_tier") {
				t.Fatalf("bad model_tier %v: expected model_tier ValueError, got:\n%s", badTier, errOut)
			}
		}
	})

	t.Run("refuses single-slice mechanical wraps and allows multi-slice or explicit allow_single_slice", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{
				"slice mechanical=true",
				map[string]any{
					"dry_run": true,
					"slices":  []map[string]any{{"id": "s1", "goal": "rename var", "files": []string{"internal/a/*.go"}, "mechanical": true}},
				},
			},
			{
				"args mechanical=true",
				map[string]any{
					"dry_run": true, "mechanical": true,
					"slices": []map[string]any{{"id": "s1", "goal": "rename var", "files": []string{"internal/a/*.go"}}},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", tc.args)
				if !strings.Contains(strings.ToLower(errOut), "single-slice mechanical") || !strings.Contains(strings.ToLower(errOut), "inline") {
					t.Fatalf("%s: expected single-slice mechanical inline refusal, got:\n%s", tc.name, errOut)
				}
			})
		}

		// Multi-slice wave with mechanical slices passes; single mechanical slice with allow_single_slice passes.
		multi := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true,
			"slices": []map[string]any{
				{"id": "s1", "goal": "mech 1", "files": []string{"internal/a/*.go"}, "mechanical": true},
				{"id": "s2", "goal": "mech 2", "files": []string{"internal/b/*.go"}, "mechanical": true},
			},
		})
		if multi.Output["status"] != "DRY_RUN" {
			t.Fatalf("multi-slice mechanical wave rejected: %+v", multi.Output)
		}
		allowedSingle := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true, "allow_single_slice": true,
			"slices": []map[string]any{{"id": "s1", "goal": "mech opt-in", "files": []string{"internal/a/*.go"}, "mechanical": true}},
		})
		if allowedSingle.Output["status"] != "DRY_RUN" {
			t.Fatalf("allow_single_slice mechanical rejected: %+v", allowedSingle.Output)
		}
	})
}

func TestWorkflowPhaseLoopHardeningF14F15F16(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	fakeTok := strings.Join([]string{"gh", "p_", "phaseLoopHardeningSample123456"}, "")
	fakeGoc := strings.Join([]string{"GOC", "SPX-", "phaseLoopSampleSecret123456"}, "")

	assertFenced := func(t *testing.T, prompt, label, mustContain string) {
		t.Helper()
		fenceRe := regexp.MustCompile(`=====[0-9a-f]{16}=====`)
		tok := fenceRe.FindString(prompt)
		if tok == "" {
			t.Fatalf("prompt missing random-nonce fence token for %s:\n%s", label, prompt)
		}
		blockRe := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(tok) + ` BEGIN UNTRUSTED DATA \(` + regexp.QuoteMeta(label) + `\) ` + regexp.QuoteMeta(tok) + `\n(.*?)\n` + regexp.QuoteMeta(tok) + ` END UNTRUSTED DATA ` + regexp.QuoteMeta(tok))
		m := blockRe.FindStringSubmatch(prompt)
		if len(m) < 2 {
			t.Fatalf("prompt missing fenced block (%s) with nonce %s:\n%s", label, tok, prompt)
		}
		if mustContain != "" && !strings.Contains(m[1], mustContain) {
			t.Fatalf("fenced block (%s) missing %q, got:\n%s", label, mustContain, m[1])
		}
	}

	t.Run("F-14 round1 standing and turn prompts fence and redact untrusted fields while preserving line-1 Files lease", func(t *testing.T) {
		res := runWorkflowScriptWithMocks(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":      "PLAN-14 " + fakeTok + "\nINJECT_PLAN",
			"phase_name":   "wave1 " + fakeGoc + "\nINJECT_PHASE",
			"cross_family": false,
			"land":         false,
			"slices": []map[string]any{
				{
					"id":         "s14",
					"goal":       "implement feature " + fakeTok + "\nINJECT_GOAL",
					"files":      []string{"internal/a/*.go", "internal/b/*.go"},
					"verify_cmd": "go test ./internal/a/... # " + fakeGoc + "\nINJECT_VERIFY",
					"branch":     "work/s14",
				},
			},
		}, map[string]map[string]any{
			"gate": {"ok": true, "findings": []any{}},
		})
		if len(res.Calls) != 1 || res.Calls[0].TypeName != "builder" {
			t.Fatalf("expected 1 builder call, got %+v", res.Calls)
		}
		standing := res.Calls[0].StandingPrompt
		turn1 := res.Calls[0].Prompt
		wantPrefix := "Files: internal/a/*.go, internal/b/*.go\n"
		if !strings.HasPrefix(standing, wantPrefix) {
			t.Fatalf("standing prompt must keep verbatim Files: header on line 1:\n%s", standing)
		}
		if !strings.HasPrefix(turn1, wantPrefix) {
			t.Fatalf("round-1 turn prompt must keep verbatim Files: header on line 1:\n%s", turn1)
		}
		assertFenced(t, standing, "plan_id", "INJECT_PLAN")
		assertFenced(t, standing, "phase_name", "INJECT_PHASE")
		assertFenced(t, standing, "verify_cmd", "INJECT_VERIFY")
		assertFenced(t, turn1, "goal", "INJECT_GOAL")
		assertFenced(t, turn1, "verify_cmd", "INJECT_VERIFY")
		for label, body := range map[string]string{"standing": standing, "round1": turn1} {
			if strings.Contains(body, fakeTok) || strings.Contains(body, fakeGoc) {
				t.Fatalf("%s prompt leaked raw cred:\n%s", label, body)
			}
			if !strings.Contains(body, "[REDACTED]") {
				t.Fatalf("%s prompt missing [REDACTED] marker:\n%s", label, body)
			}
		}
	})

	t.Run("F-15 phase_loop scrubs builder and audit artifacts in finally blocks including error paths", func(t *testing.T) {
		workDir := t.TempDir()
		agentsDir := filepath.Join(workDir, ".agents", "scratch", "agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		builderExpected := filepath.Join(agentsDir, "builder-s15.md")
		builderReturned := filepath.Join(agentsDir, "builder-s15-custom.md")
		auditExpected := filepath.Join(agentsDir, "reviewer-2026-12-18-s15-r1.md")
		auditReturned := filepath.Join(agentsDir, "reviewer-s15-extra.md")
		for _, p := range []string{builderExpected, builderReturned, auditExpected, auditReturned} {
			if err := os.WriteFile(p, []byte("report leak "+fakeTok+" and "+fakeGoc+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":      "PLAN-15",
			"phase_name":   "wave1",
			"date":         "2026-12-18",
			"run_reviewer": true,
			"cross_family": false,
			"land":         false,
			"slices": []map[string]any{
				{"id": "s15", "goal": "g15", "files": []string{"internal/a/*.go"}, "branch": "work/s15"},
			},
		}, workflowExecOpts{
			workDir: workDir,
			homeDir: t.TempDir(),
			mocks: map[string]map[string]any{
				"gate":     {"ok": true, "findings": []any{}},
				"builder":  {"status": "DONE", "verify_ok": true, "artifact_path": ".agents/scratch/agents/builder-s15-custom.md"},
				"reviewer": {"role": "reviewer", "verdict": "APPROVE", "blocking": false, "artifact_path": ".agents/scratch/agents/reviewer-s15-extra.md"},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("expected PASS, got %+v", res.Output)
		}
		for _, p := range []string{builderExpected, builderReturned, auditExpected, auditReturned} {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			body := string(data)
			if strings.Contains(body, fakeTok) || strings.Contains(body, fakeGoc) || !strings.Contains(body, "[REDACTED]") {
				t.Fatalf("artifact %s was not scrubbed:\n%s", p, body)
			}
		}

		// Also verify finally-block scrubbing runs when builder or auditor raises an exception.
		errDir := t.TempDir()
		errAgents := filepath.Join(errDir, ".agents", "scratch", "agents")
		if err := os.MkdirAll(errAgents, 0o755); err != nil {
			t.Fatal(err)
		}
		errBuilderArt := filepath.Join(errAgents, "builder-s15e.md")
		errAuditArt := filepath.Join(errAgents, "security-2026-12-18-s15a-r1.md")
		if err := os.WriteFile(errBuilderArt, []byte("boom "+fakeTok+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(errAuditArt, []byte("boom "+fakeGoc+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id":      "PLAN-15E",
			"date":         "2026-12-18",
			"run_security": true,
			"cross_family": false,
			"land":         false,
			"max_rounds":   1,
			"slices": []map[string]any{
				{"id": "s15e", "goal": "g1", "files": []string{"internal/a/*.go"}, "branch": "work/s15e"},
				{"id": "s15a", "goal": "g2", "files": []string{"internal/b/*.go"}, "branch": "work/s15a"},
			},
		}, workflowExecOpts{
			workDir: errDir,
			homeDir: t.TempDir(),
			mocks: map[string]map[string]any{
				"gate":         {"ok": true, "findings": []any{}},
				"builder:s15e": {"__raise__": "builder crash"},
				"builder:s15a": {"status": "DONE", "verify_ok": true},
				"security":     {"__raise__": "security crash"},
			},
		})
		for _, p := range []string{errBuilderArt, errAuditArt} {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			body := string(data)
			if strings.Contains(body, fakeTok) || strings.Contains(body, fakeGoc) || !strings.Contains(body, "[REDACTED]") {
				t.Fatalf("exception-path artifact %s was not scrubbed:\n%s", p, body)
			}
		}
	})

	t.Run("F-16 dir_fd intent file refuses symlinked .agents and .agents/scratch, redacts secrets, and unlinks via dir_fd", func(t *testing.T) {
		absPhase, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		base := t.TempDir()
		const pyF16 = `
import ast, asyncio, os, stat, sys
sys.dont_write_bytecode = True
phase_path, base, sample_tok = sys.argv[1:4]
src = open(phase_path, encoding="utf-8").read()
tree = ast.parse(src, phase_path)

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

fns = {n.name: n for n in tree.body if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef))}
assert "_write_intent_file" not in fns, "test-only _write_intent_file wrapper must be removed"
for name in ("_write_intent_file_fd", "_run_fyr_check_intent"):
    assert name in fns, f"missing {name}"
    for node in ast.walk(fns[name]):
        if isinstance(node, ast.Call):
            ch = _attr_chain(node.func)
            assert ch not in ("os.makedirs", "os.path.islink", "os.remove"), f"{name} used unsafe path op {ch}"

# Verify O_EXCL and dir_fd unlink are present across intent helpers.
intent_nodes = [n for name, n in fns.items() if "intent" in name or "scratch_dir_fd" in name]
seen_excl, seen_dir_fd_unlink = False, False
for fn in intent_nodes:
    for node in ast.walk(fn):
        if isinstance(node, ast.Attribute) and node.attr == "O_EXCL":
            seen_excl = True
        if isinstance(node, ast.Call) and _attr_chain(node.func) == "os.unlink":
            if any(kw.arg == "dir_fd" for kw in node.keywords):
                seen_dir_fd_unlink = True
assert seen_excl, "intent file creation must use O_EXCL"
assert seen_dir_fd_unlink, "intent cleanup must unlink via dir_fd"

defs = [
    n for n in tree.body
    if isinstance(n, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef))
    or (isinstance(n, ast.Assign) and all(isinstance(t, ast.Name) and (t.id.startswith("_") or t.id.isupper()) for t in n.targets))
]
ns = {}
exec(compile(ast.Module(body=defs, type_ignores=[]), phase_path, "exec"), ns)

def _in_dir(path, fn):
    orig = os.getcwd()
    try:
        os.chdir(path)
        return fn()
    finally:
        os.chdir(orig)

# 1. Symlinked .agents and symlinked .agents/scratch must be refused without writing into outside victim dir.
for kind in ("agents_root", "scratch"):
    ws = os.path.join(base, f"ws-{kind}")
    victim = os.path.join(base, f"victim-{kind}")
    os.makedirs(ws, exist_ok=True)
    os.makedirs(victim, exist_ok=True)
    if kind == "agents_root":
        os.symlink(victim, os.path.join(ws, ".agents"))
    else:
        os.makedirs(os.path.join(ws, ".agents"), exist_ok=True)
        os.symlink(victim, os.path.join(ws, ".agents", "scratch"))
    sfd, _, p, _, err = _in_dir(ws, lambda: ns["_write_intent_file_fd"]("s16", 1, "payload " + sample_tok))
    assert sfd is None and p == "" and err, f"{kind}: expected refusal, got p={p!r}, err={err!r}"
    assert os.listdir(victim) == [], f"{kind}: wrote inside outside victim dir: {os.listdir(victim)}"

# 1b. Leaf symlink at predicted intent file (both existing target and dangling) must hit FileExistsError -> os.lstat -> S_ISLNK and refuse.
hex_attr = "token_" + "hex"
orig_hex = getattr(ns["secrets"], hex_attr)
setattr(ns["secrets"], hex_attr, lambda n=4: "cafebabe")
try:
    for leaf_kind, create_target in (("leaf_existing", True), ("leaf_dangling", False)):
        ws_leaf = os.path.join(base, f"ws-{leaf_kind}")
        os.makedirs(os.path.join(ws_leaf, ".agents", "scratch"), exist_ok=True)
        victim_file = os.path.join(base, f"victim-{leaf_kind}.txt")
        if create_target:
            with open(victim_file, "w", encoding="utf-8") as fh:
                fh.write("SENTINEL_UNTOUCHED")
        leaf_link = os.path.join(ws_leaf, ".agents", "scratch", f"intent-s16-r1-{os.getpid()}-cafebabe.txt")
        os.symlink(victim_file, leaf_link)
        sfd, _, p, _, err = _in_dir(ws_leaf, lambda: ns["_write_intent_file_fd"]("s16", 1, "payload " + sample_tok))
        assert sfd is None and p == "" and "refusing symlink intent file" in err, f"{leaf_kind}: expected leaf symlink refusal, got p={p!r}, err={err!r}"
        assert os.path.islink(leaf_link), f"{leaf_kind}: leaf symlink should remain untouched"
        if create_target:
            assert open(victim_file, encoding="utf-8").read() == "SENTINEL_UNTOUCHED", f"{leaf_kind}: overwrote victim file"
        else:
            assert not os.path.exists(victim_file), f"{leaf_kind}: created dangling symlink target"
finally:
    setattr(ns["secrets"], hex_attr, orig_hex)

# 2. Written intent file uses PID+random hex, redacts secrets, and enforces 0600 mode.
import re
ws_ok = os.path.join(base, "ws-ok")
os.makedirs(ws_ok, exist_ok=True)
sfd_ok, fname_ok, p, dev_ino_ok, err = _in_dir(ws_ok, lambda: ns["_write_intent_file_fd"]("s16", 1, "Goal: check " + sample_tok))
assert err == "" and sfd_ok is not None and dev_ino_ok is not None
assert re.match(rf"^\.agents/scratch/intent-s16-r1-{os.getpid()}-[0-9a-f]{{8}}\.txt\Z", p), f"unexpected path: {p!r}"
ns["_close_fd_quiet"](sfd_ok)
body = open(os.path.join(ws_ok, p), encoding="utf-8").read()
assert sample_tok not in body and "[REDACTED]" in body, f"intent file leaked cred: {body!r}"
assert stat.S_IMODE(os.stat(os.path.join(ws_ok, p)).st_mode) == 0o600

# 3. _run_fyr_check_intent with > 2048 bytes writes redacted intent file, passes --intent-file, unlinks via dir_fd on matching inode, and closes scratch_fd cleanly.
ws_run = os.path.join(base, "ws-run")
os.makedirs(ws_run, exist_ok=True)
seen_file_body, seen_rels = [], []
async def _fake_exec_fyr_json(cli_args, cfg, isolate_git_config=True):
    idx = cli_args.index("--intent-file")
    rel = cli_args[idx + 1]
    seen_rels.append(rel)
    seen_file_body.append(open(rel, encoding="utf-8").read())
    return {"ok": True, "verdict": "ALIGNED", "summary": "aligned"}, 0, ""

ns["_exec_fyr_json"] = _fake_exec_fyr_json
long_goal = ("A" * 2100) + " " + sample_tok
s = {"id": "s16run", "goal": long_goal, "intent_criterion": long_goal, "judge_criterion": "", "files": ["a/**"], "base_ref": "HEAD"}
cfg = {"exec_cli": True, "mocks": {}, "cross_family": True, "check_intent": True, "judge_model": "", "fyr_home": ""}
res = _in_dir(ws_run, lambda: asyncio.run(ns["_run_fyr_check_intent"](s, "work/s16run", 1, cfg)))
assert res.get("ok") is True and res.get("verdict") == "ALIGNED", res
assert len(seen_file_body) == 1 and sample_tok not in seen_file_body[0] and "[REDACTED]" in seen_file_body[0]
assert re.match(rf"^\.agents/scratch/intent-s16run-r1-{os.getpid()}-[0-9a-f]{{8}}\.txt\Z", seen_rels[0]), seen_rels[0]
assert not os.path.exists(os.path.join(ws_run, seen_rels[0])), "intent file not unlinked in finally"

# 4. Inode-mismatch guard: if the intent file is swapped with a different regular file before finally, unlink MUST NOT remove the swapped file.
ws_swap = os.path.join(base, "ws-swap")
os.makedirs(ws_swap, exist_ok=True)
swapped_rel = []
async def _swap_exec_fyr_json(cli_args, cfg, isolate_git_config=True):
    idx = cli_args.index("--intent-file")
    rel = cli_args[idx + 1]
    swapped_rel.append(rel)
    swap_tmp = rel + ".swap"
    with open(swap_tmp, "w", encoding="utf-8") as fh:
        fh.write("SWAPPED_DIFFERENT_INODE\n")
    os.replace(swap_tmp, rel)
    return {"ok": True, "verdict": "ALIGNED", "summary": "aligned"}, 0, ""

ns["_exec_fyr_json"] = _swap_exec_fyr_json
res_swap = _in_dir(ws_swap, lambda: asyncio.run(ns["_run_fyr_check_intent"](s, "work/s16run", 1, cfg)))
assert res_swap.get("ok") is True
assert os.path.exists(os.path.join(ws_swap, swapped_rel[0])), "finally unlinked a replaced file with different inode!"
assert open(os.path.join(ws_swap, swapped_rel[0]), encoding="utf-8").read() == "SWAPPED_DIFFERENT_INODE\n"
`
		if out, err := exec.Command(pyBin, "-B", "-c", pyF16, absPhase, base, fakeTok).CombinedOutput(); err != nil {
			t.Fatalf("F-16 intent file hardening test failed: %v\n%s", err, out)
		}
	})
}

func readRecordedPhaseRow(t *testing.T, recPath string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatalf("read recorded phase_loop row %s: %v", recPath, err)
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatalf("decode recorded phase_loop row: %v\n%s", err, raw)
	}
	return row
}

type phaseHaltCase struct {
	name         string
	args         map[string]any
	rawMocks     map[string]any
	fyrCase      string
	wantStatus   string
	wantHaltCode string
	wantWorker   string
	wantJudge    string
}

func runPhaseHaltCase(t *testing.T, tc phaseHaltCase) (workflowRunResult, map[string]any) {
	t.Helper()
	binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
	recPath := filepath.Join(workDir, "phase-run.json")
	fyrBody := `case "$1" in
  metrics) cat > "` + recPath + `"; printf '{"id":"ok"}\n' ;;
` + tc.fyrCase + `
  *) echo "unexpected fyr $*" >&2; exit 2 ;;
esac`
	writeFakeBin(t, binDir, "fyr", fyrBody)
	args := map[string]any{
		"plan_id": "PLAN-2a", "phase_name": "Wave 2A", "date": "2026-12-25",
		"exec_cli": true,
		"slices": []map[string]any{{
			"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"},
			"branch": "work/slice-a", "judge_criterion": "alpha invariants",
		}},
	}
	for k, v := range tc.args {
		args[k] = v
	}
	res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", args, workflowExecOpts{
		workDir: workDir, pathPrefix: binDir, homeDir: homeDir, rawMocks: tc.rawMocks,
	})
	if res.Output["status"] != tc.wantStatus {
		t.Fatalf("%s: status=%v, want %s (out=%+v)", tc.name, res.Output["status"], tc.wantStatus, res.Output)
	}
	row := readRecordedPhaseRow(t, recPath)
	gotHalt, hasHalt := row["halt_code"]
	if tc.wantHaltCode == "" {
		if hasHalt && fmt.Sprint(gotHalt) != "" {
			t.Fatalf("%s: expected omitted/empty halt_code on PASS, got %v", tc.name, gotHalt)
		}
		if outHalt, ok := res.Output["halt_code"]; ok && fmt.Sprint(outHalt) != "" {
			t.Fatalf("%s: expected omitted/empty JSON halt_code on PASS, got %v", tc.name, outHalt)
		}
	} else if gotHalt != tc.wantHaltCode || res.Output["halt_code"] != tc.wantHaltCode {
		t.Fatalf("%s: halt_code row=%v json=%v, want %q", tc.name, gotHalt, res.Output["halt_code"], tc.wantHaltCode)
	}
	if tc.wantWorker != "" && row["worker_model"] != tc.wantWorker {
		t.Fatalf("%s: worker_model=%v, want %q (row=%+v)", tc.name, row["worker_model"], tc.wantWorker, row)
	}
	if tc.wantJudge != "" && row["judge_model"] != tc.wantJudge {
		t.Fatalf("%s: judge_model=%v, want %q (row=%+v)", tc.name, row["judge_model"], tc.wantJudge, row)
	}
	return res, row
}

func TestWorkflowPhaseLoopHaltCodeModelsAndStalledDiff(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	t.Run("unit classify_phase_halt_code and extract_gate_models invariants", func(t *testing.T) {
		absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
		if err != nil {
			t.Fatal(err)
		}
		const pyUnit = `
import importlib.util, inspect, re, sys
spec = importlib.util.spec_from_file_location("wf", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

params = list(inspect.signature(wf.classify_phase_halt_code).parameters)
assert params == ["reason"], f"expected single reason parameter, got {params!r}"
assert not hasattr(wf, "_HALT_CODE_RE"), "_HALT_CODE_RE must be removed from wf"
assert not hasattr(wf._mod_routing, "_HALT_CODE_RE"), "_HALT_CODE_RE must be removed from fyr_wf_routing"
try:
    wf.classify_phase_halt_code("custom escalation", "JUDGE_PANEL_ESCALATE")
    raise AssertionError("classify_phase_halt_code must reject removed fallback second arg")
except TypeError:
    pass

shape_re = re.compile(r"^[A-Za-z0-9_.:-]{1,64}\Z")
cases = [
    ("judge_model 'x' blocked by policy (disabled_model): denied", "POLICY_BLOCKED"),
    ("out-of-lease edit detected: PRD.md", "LEASE_VIOLATION"),
    ("out-of-lease edit detected by fyr gate: [lease] PRD.md", "LEASE_VIOLATION"),
    ("builder blocked: waiting on operator", "BUILDER_BLOCKED"),
    ("builder blocked", "BUILDER_BLOCKED"),
    ("builder exceeded call cap (150 > 120)", "CALL_CAP"),
    ("stalled diff: round 2 produced unchanged commit 111aaaa", "STALLED_DIFF"),
    ("repeating error_hash deadbeef12345678 (stuck loop)", "STUCK_LOOP"),
    ("failed after 2 round(s): [judge] blocked by policy in untrusted tail", "MAX_ROUNDS"),
    ("panel exhausted 2/2 tries without 2/3 consensus", "JUDGE_PANEL_ESCALATE"),
    ("custom gate escalation without keyword", "ESCALATE"),
    ("fyr land failed: verify go-test failed", "LAND_FAIL"),
    ("final fyr verify failed: go vet failed", "VERIFY_FAIL"),
    ("native builder call failed: runtime boom", "BUILDER_ERROR"),
    ("native builder result invalid: non-object result", "BUILDER_ERROR"),
    ("invalid branch ref from builder: '../bad'", "INVALID_BRANCH"),
    ("exec_cli disabled without mocks (missing CONVERSATION_ID)", "EXEC_CLI_DISABLED"),
    ("unrecognized failure with " + "sk" + "-liveSecretToken1234567890abcd\nnewline", "ESCALATE"),
]
for reason, want in cases:
    got = wf.classify_phase_halt_code(reason)
    assert got == want, (reason, got, want)
    assert shape_re.fullmatch(got), f"bad shape code: {got!r}"
assert wf.classify_phase_halt_code("") == ""

assert wf.extract_gate_models({"judgeModel": "gemini-4-hydrogen-high"}) == ("gemini-4-hydrogen-high", "")
assert wf.extract_gate_models({"judgeModel": "panel:2/3", "workerModel": "gemini-4-neon-high"}) == ("panel:2/3", "gemini-4-neon-high")
assert wf.extract_gate_models({"judgePanel": {"consensus": "3/3"}}) == ("panel:3/3", "")
assert wf.extract_gate_models({"model": "claude-opus-5-5-high"}) == ("claude-opus-5-5-high", "")
for bad in ("pro", "flash", "inherit", "panel:9/9", "bad\nmodel", "bad model"):
    assert wf.extract_gate_models({"judgeModel": bad, "workerModel": bad}) == ("", ""), bad
# Per-slice judge_panel consensus override must win over workflow default when gate did not run.
wm_ov, jm_ov = wf.resolve_phase_runtime_models(
    {"worker_model": "gemini-4-neon-high", "judge_panel": False, "panel_consensus": "2/3"},
    [{"id": "s1", "judge_criterion": "ok", "judge_panel": True, "panel_consensus": "3/3"}],
)
assert (wm_ov, jm_ov) == ("gemini-4-neon-high", "panel:3/3"), (wm_ov, jm_ov)
`
		if out, err := exec.Command(pyBin, "-B", "-c", pyUnit, absLib).CombinedOutput(); err != nil {
			t.Fatalf("routing halt_code/model unit check failed: %v\n%s", err, out)
		}
	})

	cases := []phaseHaltCase{
		{
			name: "PASS omits halt_code and resolves runtime models from caller_model and gate judgeModel",
			args: map[string]any{"cross_family": true, "caller_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"PASS"}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;`,
			wantStatus: "PASS", wantHaltCode: "", wantWorker: "gemini-4-neon-high", wantJudge: "gemini-4-hydrogen-high",
		},
		{
			name: "JUDGE_PANEL_ESCALATE populates halt_code and panel judge_model",
			args: map[string]any{"cross_family": true, "judge_panel": true, "caller_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase:    `  gate) printf '{"ok":false,"findings":[{"check":"judge-panel","detail":"panel split 1-1-1"}],"judgeModel":"panel:2/3","judgeVerdict":"ESCALATE"}\n'; exit 1 ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "JUDGE_PANEL_ESCALATE", wantWorker: "gemini-4-neon-high", wantJudge: "panel:2/3",
		},
		{
			name: "BUILDER_BLOCKED falls back to policy pick for worker_model and judge_model",
			args: map[string]any{"cross_family": true},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "BLOCKED", "branch": "work/slice-a", "commit": "", "files_changed": []string{}, "verify_ok": false, "summary": "needs PRD approval"},
			},
			fyrCase: `  models)
    case "$*" in
      *"--pick builder"*) printf '{"model":"gemini-4-neon-high","reason":"builder pick"}\n' ;;
      *"--pick judge"*) printf '{"model":"gemini-4-hydrogen-high","reason":"judge pick"}\n' ;;
      *) exit 2 ;;
    esac ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "BUILDER_BLOCKED", wantWorker: "gemini-4-neon-high", wantJudge: "gemini-4-hydrogen-high",
		},
		{
			name: "CALL_CAP populates halt_code",
			args: map[string]any{"cross_family": false, "worker_model": "gemini-4-neon-high", "builder_call_cap": 20},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true, "tool_calls": 25},
			},
			wantStatus: "ESCALATE", wantHaltCode: "CALL_CAP", wantWorker: "gemini-4-neon-high",
		},
		{
			name: "LEASE_VIOLATION populates halt_code",
			args: map[string]any{"cross_family": false, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"PRD.md"}, "verify_ok": true},
			},
			wantStatus: "ESCALATE", wantHaltCode: "LEASE_VIOLATION", wantWorker: "gemini-4-neon-high",
		},
		{
			name: "LAND_FAIL populates halt_code",
			args: map[string]any{"cross_family": false, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":false,"detail":"merge conflict"}\n'; exit 1 ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "LAND_FAIL", wantWorker: "gemini-4-neon-high",
		},
		{
			name: "VERIFY_FAIL populates halt_code",
			args: map[string]any{"cross_family": false, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":false,"detail":"race failure"}\n'; exit 1 ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "VERIFY_FAIL", wantWorker: "gemini-4-neon-high",
		},
		{
			name: "BUILDER_ERROR populates halt_code on builder exception",
			args: map[string]any{"cross_family": false, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"__raise__": "builder exploded"},
			},
			wantStatus: "ESCALATE", wantHaltCode: "BUILDER_ERROR", wantWorker: "gemini-4-neon-high",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runPhaseHaltCase(t, tc)
		})
	}

	t.Run("STALLED_DIFF escalates immediately on unchanged round-2 commit SHA without running round-2 gate", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "stalled-run.json")
		gateLog := filepath.Join(workDir, "gate.log")
		writeFakeBin(t, binDir, "fyr", `case "$1" in
  gate)
    echo "gate" >> "`+gateLog+`"
    printf '{"ok":false,"findings":[{"check":"judge","detail":"missing test"}],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"FAIL"}\n'
    exit 1
    ;;
  metrics) cat > "`+recPath+`"; printf '{"id":"ok"}\n' ;;
  *) echo "unexpected fyr $*" >&2; exit 2 ;;
esac`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-stalled", "phase_name": "Wave 2A", "exec_cli": true, "cross_family": true,
			"caller_model": "gemini-4-neon-high", "max_rounds": 2,
			"slices": []map[string]any{{
				"id": "slice-a", "goal": "Fix alpha", "files": []string{"internal/alpha/*.go"},
				"branch": "work/slice-a", "judge_criterion": "alpha invariants",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "AAA1111", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "aaa1111", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
			},
		})
		if res.Output["status"] != "ESCALATE" || res.Output["halt_code"] != "STALLED_DIFF" {
			t.Fatalf("expected ESCALATE/STALLED_DIFF, got status=%v halt_code=%v (out=%+v)", res.Output["status"], res.Output["halt_code"], res.Output)
		}
		rawGates, err := os.ReadFile(gateLog)
		if err != nil {
			t.Fatalf("read gate log: %v", err)
		}
		if got := len(strings.Split(strings.TrimSpace(string(rawGates)), "\n")); got != 1 {
			t.Fatalf("STALLED_DIFF must skip round-2 gate, got %d gate calls", got)
		}
		row := readRecordedPhaseRow(t, recPath)
		if row["halt_code"] != "STALLED_DIFF" || row["worker_model"] != "gemini-4-neon-high" || row["judge_model"] != "gemini-4-hydrogen-high" {
			t.Fatalf("unexpected STALLED_DIFF row: %+v", row)
		}
	})

	t.Run("STALLED_DIFF ignores empty commits and preserves lease guard precedence on round 2", func(t *testing.T) {
		slice := []map[string]any{{
			"id": "slice-a", "goal": "Fix alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a",
		}}
		emptyRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 2A", "slices": slice, "max_rounds": 2,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
				"gate:slice-a": []any{
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "numstat", "detail": "round 1 defect"}}},
					map[string]any{"ok": true, "findings": []any{}},
				},
			},
		})
		if emptyRes.Output["status"] != "PASS" {
			t.Fatalf("empty commits across rounds must not trip STALLED_DIFF, got %+v", emptyRes.Output)
		}
		leaseRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 2A", "slices": slice, "max_rounds": 2,
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "aaa1111", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "aaa1111", "files_changed": []string{"PRD.md"}, "verify_ok": true},
				},
				"gate:slice-a": []any{
					map[string]any{"ok": false, "findings": []any{map[string]any{"check": "numstat", "detail": "round 1 defect"}}},
				},
			},
		})
		if leaseRes.Output["halt_code"] != "LEASE_VIOLATION" {
			t.Fatalf("out-of-lease edit on round 2 must keep LEASE_VIOLATION precedence over STALLED_DIFF, got %+v", leaseRes.Output)
		}
	})

	t.Run("POLICY_BLOCKED emits halt_code and env fallback resolves FYR_CALLER_MODEL and intent model", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "intent-run.json")
		writeFakeBin(t, binDir, "fyr", `case "$1" in
  models) printf '{"allowed":false,"rule":"disabled_model","reason":"blocked"}\n'; exit 1 ;;
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  check-intent) printf '{"ok":true,"verdict":"ALIGNED","model":"claude-opus-5-5-high","summary":"aligned"}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) cat > "`+recPath+`"; printf '{"id":"ok"}\n' ;;
  *) exit 2 ;;
esac`)
		polRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-pol", "phase_name": "Wave 2A", "exec_cli": true, "cross_family": true,
			"judge_model": "gemini-3.1-pro-low",
			"slices":      []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/a/*.go"}, "branch": "work/s1"}},
		}, workflowExecOpts{workDir: workDir, pathPrefix: binDir, homeDir: homeDir})
		if polRes.Output["status"] != "ESCALATE" || polRes.Output["halt_code"] != "POLICY_BLOCKED" {
			t.Fatalf("expected ESCALATE/POLICY_BLOCKED, got %+v", polRes.Output)
		}
		intentRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-env", "phase_name": "Wave 2A", "exec_cli": true, "cross_family": true, "check_intent": true,
			"slices": []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/a/*.go"}, "branch": "work/s1"}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			extraEnv: map[string]string{"FYR_CALLER_MODEL": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if intentRes.Output["status"] != "PASS" {
			t.Fatalf("expected PASS, got %+v", intentRes.Output)
		}
		row := readRecordedPhaseRow(t, recPath)
		if row["worker_model"] != "gemini-4-neon-high" || row["judge_model"] != "claude-opus-5-5-high" {
			t.Fatalf("unexpected env/intent resolved models: %+v", row)
		}
	})
}

func TestWorkflowPhaseLoopReviewFixRegressions(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	t.Run("unit halt single-arg classification and panel suppression", func(t *testing.T) {
		absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
		if err != nil {
			t.Fatal(err)
		}
		const pyReg = `
import importlib.util, inspect, sys
spec = importlib.util.spec_from_file_location("wf", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

# classify_phase_halt_code takes a single reason arg (unused fallback and dead _HALT_CODE_RE removed).
assert list(inspect.signature(wf.classify_phase_halt_code).parameters) == ["reason"]
assert not hasattr(wf, "_HALT_CODE_RE") and not hasattr(wf._mod_routing, "_HALT_CODE_RE")
try:
    wf.classify_phase_halt_code("seat 1: disagreement", "JUDGE_PANEL_ESCALATE")
    raise AssertionError("expected TypeError when passing removed fallback arg")
except TypeError:
    pass

# Trusted prefixes must still take precedence over untrusted keyword matches in reason tails.
assert wf.classify_phase_halt_code("out-of-lease edit detected by fyr gate: [lease] PRD.md") == "LEASE_VIOLATION"
assert wf.classify_phase_halt_code("fyr land failed: blocked by policy") == "LAND_FAIL"
assert wf.classify_phase_halt_code("judge panel escalated: blocked by policy and outside lease") == "JUDGE_PANEL_ESCALATE"

# resolve_phase_runtime_models must not emit panel:<consensus> when all slices disable judge_panel or check_intent/intent_criterion suppresses it.
_, jm_disabled = wf.resolve_phase_runtime_models(
    {"worker_model": "gemini-4-neon-high", "judge_panel": True, "panel_consensus": "2/3"},
    [{"id": "s1", "judge_criterion": "ok", "judge_panel": False}],
)
assert jm_disabled == "", f"expected empty judge_model when all slices disable panel, got {jm_disabled!r}"

_, jm_intent = wf.resolve_phase_runtime_models(
    {"worker_model": "gemini-4-neon-high", "judge_panel": True, "check_intent": True},
    [{"id": "s1", "judge_criterion": "ok", "judge_panel": True}],
)
assert jm_intent == "", f"expected empty judge_model when check_intent suppresses panel, got {jm_intent!r}"

_, jm_slice_intent = wf.resolve_phase_runtime_models(
    {"worker_model": "gemini-4-neon-high", "judge_panel": True},
    [{"id": "s1", "judge_criterion": "ok", "intent_criterion": "align", "judge_panel": True}],
)
assert jm_slice_intent == "", f"expected empty judge_model when slice intent_criterion suppresses panel, got {jm_slice_intent!r}"

_, jm_inherited = wf.resolve_phase_runtime_models(
    {"worker_model": "gemini-4-neon-high", "judge_panel": True, "panel_consensus": "3/3"},
    [{"id": "s1", "judge_criterion": "ok"}],
)
assert jm_inherited == "panel:3/3", f"expected inherited panel:3/3, got {jm_inherited!r}"
`
		if out, err := exec.Command(pyBin, "-B", "-c", pyReg, absLib).CombinedOutput(); err != nil {
			t.Fatalf("review-fix unit regression failed: %v\n%s", err, out)
		}
	})

	t.Run("per-slice worker_model and gate workerModel override caller_model and env fallback", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "slice-wm.json")
		gateArgsPath := filepath.Join(workDir, "gate-args.log")
		writeFakeBin(t, binDir, "fyr", `case "$1" in
  gate)
    printf '%s\n' "$*" >> "`+gateArgsPath+`"
    printf '{"ok":true,"findings":[],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"PASS"}\n'
    ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) cat > "`+recPath+`"; printf '{"id":"ok"}\n' ;;
  *) echo "unexpected fyr $*" >&2; exit 2 ;;
esac`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-wm", "phase_name": "Wave 2A", "exec_cli": true, "cross_family": true,
			"caller_model": "gemini-4-neon-high",
			"slices": []map[string]any{{
				"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"},
				"branch": "work/slice-a", "judge_criterion": "alpha invariants",
				"worker_model": "claude-opus-5-5-high",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			extraEnv: map[string]string{"FYR_WORKER_MODEL": "gemini-4-argon-high", "FYR_CALLER_MODEL": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
		})
		row := readRecordedPhaseRow(t, recPath)
		if res.Output["worker_model"] != "claude-opus-5-5-high" || row["worker_model"] != "claude-opus-5-5-high" {
			t.Fatalf("per-slice worker_model must override caller_model/env: out=%v row=%v", res.Output["worker_model"], row["worker_model"])
		}
		gateLog, err := os.ReadFile(gateArgsPath)
		if err != nil || !strings.Contains(string(gateLog), "--worker-model claude-opus-5-5-high") {
			t.Fatalf("expected gate CLI to receive per-slice --worker-model, got %q (err=%v)", string(gateLog), err)
		}
	})

	t.Run("gate observed workerModel overrides caller_model while CLI keeps fallback", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "obs-wm.json")
		gateArgsPath := filepath.Join(workDir, "gate-args-obs.log")
		writeFakeBin(t, binDir, "fyr", `case "$1" in
  gate)
    printf '%s\n' "$*" >> "`+gateArgsPath+`"
    printf '{"ok":true,"findings":[],"workerModel":"claude-opus-5-5-high","judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"PASS"}\n'
    ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) cat > "`+recPath+`"; printf '{"id":"ok"}\n' ;;
  *) echo "unexpected fyr $*" >&2; exit 2 ;;
esac`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-obs", "phase_name": "Wave 2A", "exec_cli": true, "cross_family": true,
			"caller_model": "gemini-4-neon-high",
			"slices": []map[string]any{{
				"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"},
				"branch": "work/slice-a", "judge_criterion": "alpha invariants",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
		})
		row := readRecordedPhaseRow(t, recPath)
		if res.Output["worker_model"] != "claude-opus-5-5-high" || row["worker_model"] != "claude-opus-5-5-high" {
			t.Fatalf("gate-observed workerModel must override caller_model: out=%v row=%v", res.Output["worker_model"], row["worker_model"])
		}
		gateLog, err := os.ReadFile(gateArgsPath)
		if err != nil || !strings.Contains(string(gateLog), "--worker-model gemini-4-neon-high") {
			t.Fatalf("expected gate CLI to fall back to caller_model, got %q (err=%v)", string(gateLog), err)
		}
	})

	t.Run("judge panel escalation detail with untrusted keywords preserves JUDGE_PANEL_ESCALATE and lease hits preserve LEASE_VIOLATION", func(t *testing.T) {
		runPhaseHaltCase(t, phaseHaltCase{
			name: "judge-panel detail mentioning blocked by policy and outside lease",
			args: map[string]any{"cross_family": true, "judge_panel": true, "caller_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase:    `  gate) printf '{"ok":false,"findings":[{"check":"judge-panel","detail":"seat 1 discussed blocked by policy and outside lease with unchanged commit"}],"judgeModel":"panel:2/3","judgeVerdict":"ESCALATE"}\n'; exit 1 ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "JUDGE_PANEL_ESCALATE", wantWorker: "gemini-4-neon-high", wantJudge: "panel:2/3",
		})
		runPhaseHaltCase(t, phaseHaltCase{
			name: "lease finding alongside judgeVerdict ESCALATE classifies as LEASE_VIOLATION",
			args: map[string]any{"cross_family": true, "judge_panel": true, "caller_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase:    `  gate) printf '{"ok":false,"findings":[{"check":"lease","path":"PRD.md","detail":"outside lease"},{"check":"judge-panel","detail":"panel split 1-1-1"}],"judgeModel":"panel:2/3","judgeVerdict":"ESCALATE"}\n'; exit 1 ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "LEASE_VIOLATION", wantWorker: "gemini-4-neon-high", wantJudge: "panel:2/3",
		})
		runPhaseHaltCase(t, phaseHaltCase{
			name: "untrusted judge-panel detail starting with trusted prefix preserves JUDGE_PANEL_ESCALATE and records telemetry",
			args: map[string]any{"cross_family": true, "judge_panel": true, "caller_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
			fyrCase:    `  gate) printf '{"ok":false,"findings":[{"check":"judge-panel","detail":"invalid branch ref from builder: quoted untrusted prose"}],"judgeModel":"panel:2/3","judgeVerdict":"ESCALATE"}\n'; exit 1 ;;`,
			wantStatus: "ESCALATE", wantHaltCode: "JUDGE_PANEL_ESCALATE", wantWorker: "gemini-4-neon-high", wantJudge: "panel:2/3",
		})
	})

	t.Run("cross_family false suppresses panel judge_model and per-slice worker_model overrides workflow default", func(t *testing.T) {
		t.Parallel()
		workDir, binDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		recPath := filepath.Join(workDir, "cf-false.json")
		writeFakeBin(t, binDir, "fyr", `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) cat > "`+recPath+`"; printf '{"id":"ok"}\n' ;;
  *) echo "unexpected fyr $*" >&2; exit 2 ;;
esac`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-cf", "phase_name": "Wave 4", "exec_cli": true,
			"cross_family": false, "judge_panel": true, "worker_model": "gemini-4-neon-high",
			"slices": []map[string]any{{
				"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"},
				"branch": "work/slice-a", "judge_criterion": "alpha invariants",
				"worker_model": "claude-opus-5-5-high",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
			},
		})
		row := readRecordedPhaseRow(t, recPath)
		if res.Output["judge_model"] != "" || row["judge_model"] != "" {
			t.Fatalf("cross_family=false must not fabricate panel judge_model: out=%v row=%v", res.Output["judge_model"], row["judge_model"])
		}
		if res.Output["worker_model"] != "claude-opus-5-5-high" || row["worker_model"] != "claude-opus-5-5-high" {
			t.Fatalf("per-slice worker_model must override workflow default: out=%v row=%v", res.Output["worker_model"], row["worker_model"])
		}
	})
}

func assertImmediateRound1CircuitBreak(t *testing.T, name string, res workflowRunResult, wantHalt, wantReasonSub string) {
	t.Helper()
	if res.Output["status"] != "ESCALATE" {
		t.Fatalf("%s: status=%v, want ESCALATE (%+v)", name, res.Output["status"], res.Output)
	}
	if res.Output["halt_code"] != wantHalt {
		t.Fatalf("%s: halt_code=%v, want %q (%+v)", name, res.Output["halt_code"], wantHalt, res.Output)
	}
	if len(res.Calls) != 1 || res.Calls[0].TypeName != "builder" || res.Calls[0].Turn != 1 {
		t.Fatalf("%s: expected 1 round-1 builder call and 0 round-2/audit calls, got %+v", name, res.Calls)
	}
	if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
		t.Fatalf("%s: expected 0 landed slices, got %+v", name, landed)
	}
	slicesOut, _ := res.Output["slices"].([]any)
	if len(slicesOut) != 1 {
		t.Fatalf("%s: slices len=%d, want 1", name, len(slicesOut))
	}
	s0, _ := slicesOut[0].(map[string]any)
	if s0["status"] != "ESCALATE" || int(s0["rounds"].(float64)) != 1 {
		t.Fatalf("%s: slice[0]=%+v, want status=ESCALATE rounds=1", name, s0)
	}
	if pkts, _ := s0["defect_packets"].([]any); len(pkts) != 0 {
		t.Fatalf("%s: expected 0 defect_packets on round-1 circuit break, got %+v", name, pkts)
	}
	reason, _ := s0["escalation_reason"].(string)
	if wantReasonSub != "" && !strings.Contains(reason, wantReasonSub) {
		t.Fatalf("%s: escalation_reason=%q, want substring %q", name, reason, wantReasonSub)
	}
}

func TestPhaseLoopCircuitBreaksOnJudgeInfraOrDiffCap(t *testing.T) {
	t.Parallel()
	builderDone := map[string]any{
		"builder:slice-a": map[string]any{
			"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
			"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
		},
	}

	cliCases := []struct {
		name          string
		gateCase      string
		judgePanel    bool
		wantHaltCode  string
		wantReasonSub string
	}{
		{
			name:          "judgeVerdict ERROR with judge-infra finding halts on round 1 with JUDGE_INFRA_ERROR",
			gateCase:      `  gate) printf '{"ok":false,"findings":[{"check":"judge-infra","detail":"judge parse error: invalid JSON"}],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"ERROR"}\n'; exit 1 ;;`,
			wantHaltCode:  "JUDGE_INFRA_ERROR",
			wantReasonSub: "judge parse error: invalid JSON",
		},
		{
			name:          "judgeVerdict ERROR with empty findings uses judgeReason and JUDGE_INFRA_ERROR",
			gateCase:      `  gate) printf '{"ok":false,"findings":[],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"ERROR","judgeReason":"agy exited 1"}\n'; exit 1 ;;`,
			wantHaltCode:  "JUDGE_INFRA_ERROR",
			wantReasonSub: "agy exited 1",
		},
		{
			name:          "judge-infra finding mentioning outside lease still halts as JUDGE_INFRA_ERROR",
			gateCase:      `  gate) printf '{"ok":false,"findings":[{"check":"judge-infra","detail":"untrusted stderr quoted outside lease"}],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"ERROR"}\n'; exit 1 ;;`,
			wantHaltCode:  "JUDGE_INFRA_ERROR",
			wantReasonSub: "untrusted stderr quoted outside lease",
		},
		{
			name:          "CLI refusal judge diff exceeds 96 KiB halts with JUDGE_DIFF_CAP",
			gateCase:      `  gate) echo "fyr gate: refused: judge diff exceeds 96 KiB (120000 bytes); split slice or review manually" >&2; exit 2 ;;`,
			wantHaltCode:  "JUDGE_DIFF_CAP",
			wantReasonSub: "judge diff exceeds 96 KiB",
		},
		{
			name:          "CLI refusal judge prompt exceeds halts with JUDGE_DIFF_CAP",
			gateCase:      `  gate) echo "fyr gate: refused: judge prompt exceeds 122880 bytes (130000)" >&2; exit 2 ;;`,
			wantHaltCode:  "JUDGE_DIFF_CAP",
			wantReasonSub: "judge prompt exceeds",
		},
		{
			name:          "judge-infra diff-cap finding prefers JUDGE_DIFF_CAP over JUDGE_INFRA_ERROR",
			gateCase:      `  gate) printf '{"ok":false,"findings":[{"check":"judge-infra","detail":"judge diff exceeds 96 KiB (104857 bytes)"}],"judgeVerdict":"ERROR"}\n'; exit 1 ;;`,
			wantHaltCode:  "JUDGE_DIFF_CAP",
			wantReasonSub: "judge diff exceeds 96 KiB",
		},
		{
			name:          "CLI refusal judge model unavailable halts with JUDGE_INFRA_ERROR",
			gateCase:      `  gate) echo "fyr gate: refused: judge model unavailable: no cross-family candidate" >&2; exit 2 ;;`,
			wantHaltCode:  "JUDGE_INFRA_ERROR",
			wantReasonSub: "judge model unavailable",
		},
		{
			name:          "CLI refusal no antigravity oauth token halts with JUDGE_INFRA_ERROR",
			gateCase:      `  gate) echo "fyr gate: refused: judge exec: no Antigravity OAuth token found" >&2; exit 2 ;;`,
			wantHaltCode:  "JUDGE_INFRA_ERROR",
			wantReasonSub: "no Antigravity OAuth token",
		},
		{
			name:          "judgeVerdict ESCALATE keeps JUDGE_PANEL_ESCALATE",
			gateCase:      `  gate) printf '{"ok":false,"findings":[{"check":"judge-panel","detail":"panel split 1-1-1"}],"judgeModel":"panel:2/3","judgeVerdict":"ESCALATE"}\n'; exit 1 ;;`,
			judgePanel:    true,
			wantHaltCode:  "JUDGE_PANEL_ESCALATE",
			wantReasonSub: "panel split 1-1-1",
		},
		{
			name:          "lease finding alongside judgeVerdict ERROR preserves LEASE_VIOLATION precedence",
			gateCase:      `  gate) printf '{"ok":false,"findings":[{"check":"lease","path":"PRD.md","detail":"outside lease"},{"check":"judge-infra","detail":"judge parse error"}],"judgeVerdict":"ERROR"}\n'; exit 1 ;;`,
			wantHaltCode:  "LEASE_VIOLATION",
			wantReasonSub: "out-of-lease edit detected by fyr gate",
		},
	}

	for _, tc := range cliCases {
		t.Run(tc.name, func(t *testing.T) {
			res, row := runPhaseHaltCase(t, phaseHaltCase{
				name: tc.name,
				args: map[string]any{
					"cross_family": true, "judge_panel": tc.judgePanel, "max_rounds": 2,
					"run_reviewer": true, "caller_model": "gemini-4-neon-high",
				},
				rawMocks:     builderDone,
				fyrCase:      tc.gateCase,
				wantStatus:   "ESCALATE",
				wantHaltCode: tc.wantHaltCode,
			})
			assertImmediateRound1CircuitBreak(t, tc.name, res, tc.wantHaltCode, tc.wantReasonSub)
			if row["halt_code"] != tc.wantHaltCode {
				t.Fatalf("%s: recorded halt_code=%v, want %q", tc.name, row["halt_code"], tc.wantHaltCode)
			}
		})
	}

	t.Run("mocked gate CLI refusal shape halts on round 1 with JUDGE_DIFF_CAP", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 2D", "max_rounds": 2, "run_reviewer": true,
			"slices": []map[string]any{{
				"id": "slice-a", "goal": "Fix alpha", "files": []string{"internal/alpha/*.go"},
				"branch": "work/slice-a", "judge_criterion": "alpha invariants",
			}},
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": builderDone["builder:slice-a"],
				"gate:slice-a": map[string]any{
					"ok": false,
					"findings": []any{map[string]any{
						"check":  "gate",
						"detail": "judge diff exceeds 96 KiB (120000 bytes); split slice or review manually",
					}},
				},
			},
		})
		assertImmediateRound1CircuitBreak(t, "mocked diff-cap", res, "JUDGE_DIFF_CAP", "judge diff exceeds 96 KiB")
	})

	t.Run("semantic judgeVerdict FAIL with check judge still runs round 2 even if detail quotes infra phrases", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		countFile := filepath.Join(workDir, "gate.count")
		writeFakeBin(t, binDir, "fyr", `case "$1" in
  gate)
    n=0
    [ -f "`+countFile+`" ] && n=$(cat "`+countFile+`")
    n=$((n + 1))
    echo "$n" > "`+countFile+`"
    if [ "$n" -eq 1 ]; then
      printf '{"ok":false,"findings":[{"check":"judge","detail":"missing test covering judge diff exceeds 96 KiB and judge model unavailable"}],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"FAIL"}\n'
      exit 1
    fi
    printf '{"ok":true,"findings":[],"judgeModel":"gemini-4-hydrogen-high","judgeVerdict":"PASS"}\n'
    ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) exit 0 ;;
  *) echo "unexpected fyr $*" >&2; exit 2 ;;
esac`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-2d-fail", "phase_name": "Wave 2D", "exec_cli": true,
			"cross_family": true, "caller_model": "gemini-4-neon-high", "max_rounds": 2,
			"slices": []map[string]any{{
				"id": "slice-a", "goal": "Fix alpha", "files": []string{"internal/alpha/*.go"},
				"branch": "work/slice-a", "judge_criterion": "alpha invariants",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "222bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("semantic judge FAIL must run round 2 and pass, got %+v", res.Output)
		}
		if len(res.Calls) != 2 || res.Calls[0].Turn != 1 || res.Calls[1].Turn != 2 {
			t.Fatalf("expected 2 builder turns on semantic FAIL -> PASS, got %+v", res.Calls)
		}
		s0 := res.Output["slices"].([]any)[0].(map[string]any)
		if int(s0["rounds"].(float64)) != 2 {
			t.Fatalf("rounds=%v, want 2", s0["rounds"])
		}
		if pkts, _ := s0["defect_packets"].([]any); len(pkts) != 1 {
			t.Fatalf("defect_packets len=%d, want 1 (%+v)", len(pkts), pkts)
		}
	})

	t.Run("unit _extract_gate_escalate_reason tuple precedence and edge cases", func(t *testing.T) {
		pyBin, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 not installed")
		}
		absLoop, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		const pyUnit = `
import ast, sys
p = sys.argv[1]
tree = compile(open(p, encoding="utf-8").read(), p, "exec", ast.PyCF_ALLOW_TOP_LEVEL_AWAIT | ast.PyCF_ONLY_AST)
kept = [n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "_extract_gate_escalate_reason"]
ns = {}
exec(compile(ast.fix_missing_locations(ast.Module(body=kept, type_ignores=[])), p, "exec"), ns)
fn = ns["_extract_gate_escalate_reason"]
assert fn(None) == ("", "")
assert fn("bad") == ("", "")
assert fn({"judgeVerdict": "ESCALATE", "findings": []}) == ("judge panel escalated after disagreement cap", "JUDGE_PANEL_ESCALATE")
assert fn({"judgeVerdict": "ESCALATE", "judgePanel": {"summary": "split"}}) == ("split", "JUDGE_PANEL_ESCALATE")
assert fn({"judgeVerdict": "ERROR", "findings": [{"check": "judge-infra", "detail": "parse err"}, {"check": "gate", "detail": "judge diff exceeds 96 KiB (100000)"}]}) == ("judge diff exceeds 96 KiB (100000)", "JUDGE_DIFF_CAP")
assert fn({"findings": [{"check": "judge-infra", "detail": ""}]}) == ("judge infrastructure error", "JUDGE_INFRA_ERROR")
assert fn({"judgeVerdict": "ERROR", "findings": []}) == ("judge infrastructure error", "JUDGE_INFRA_ERROR")
assert fn({"findings": [{"check": "gate", "detail": "judge unavailable: agy binary not found"}]}) == ("judge unavailable: agy binary not found", "JUDGE_INFRA_ERROR")
assert fn({"findings": [{"check": "gate", "detail": "judge panel unavailable: agy missing"}]}) == ("judge panel unavailable: agy missing", "JUDGE_INFRA_ERROR")
assert fn({"findings": [{"check": "gate", "detail": "judge panel models unavailable: need 3 seats"}]}) == ("judge panel models unavailable: need 3 seats", "JUDGE_INFRA_ERROR")
assert fn({"findings": [{"check": "gate", "detail": "judge panel resolver returned 1 seat, want 3"}]}) == ("judge panel resolver returned 1 seat, want 3", "JUDGE_INFRA_ERROR")
assert fn({"findings": [{"check": "gate", "detail": "judge panel seat 2 resolved empty model"}]}) == ("judge panel seat 2 resolved empty model", "JUDGE_INFRA_ERROR")
assert fn({"judgeVerdict": "FAIL", "findings": [{"check": "judge", "detail": "judge diff exceeds 96 KiB and no antigravity oauth token"}]}) == ("", "")
`
		if out, err := exec.Command(pyBin, "-B", "-c", pyUnit, absLoop).CombinedOutput(); err != nil {
			t.Fatalf("_extract_gate_escalate_reason unit check failed: %v\n%s", err, out)
		}
	})
}

func TestPhaseLoopReadyBranches(t *testing.T) {
	t.Parallel()
	t.Run("partial escalation with land_partial=false keeps landed empty and populates ready_branches", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-ready", "phase_name": "Wave 4", "land_partial": false,
			"slices": []map[string]any{
				{"id": "slice-a", "goal": "Alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a"},
				{"id": "slice-b", "goal": "Beta", "files": []string{"internal/beta/*.go"}, "branch": "work/slice-b"},
				{"id": "slice-c", "goal": "Gamma", "files": []string{"internal/gamma/**"}, "branch": "work/slice-c"},
			},
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:slice-b": map[string]any{"status": "BLOCKED", "branch": "work/slice-b", "commit": "", "files_changed": []string{}, "verify_ok": false, "summary": "blocked on ADR"},
				"builder:slice-c": map[string]any{"status": "DONE", "branch": "work/slice-c", "commit": "333cccc", "files_changed": []string{"internal/gamma/g.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status = %v, want ESCALATE (%+v)", res.Output["status"], res.Output)
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
			t.Fatalf("landed = %+v, want empty when land_partial=false", landed)
		}
		rbs, ok := res.Output["ready_branches"].([]any)
		if !ok || len(rbs) != 2 {
			t.Fatalf("ready_branches = %+v, want 2 gate-passing slices", res.Output["ready_branches"])
		}
		rb0, _ := rbs[0].(map[string]any)
		rb1, _ := rbs[1].(map[string]any)
		if rb0["slice_id"] != "slice-a" || rb0["branch"] != "work/slice-a" || rb0["commit"] != "111aaaa" {
			t.Fatalf("ready_branches[0] = %+v", rb0)
		}
		if f0, _ := rb0["files"].([]any); len(f0) != 1 || f0[0] != "internal/alpha/*.go" {
			t.Fatalf("ready_branches[0].files = %+v", rb0["files"])
		}
		if rb1["slice_id"] != "slice-c" || rb1["branch"] != "work/slice-c" || rb1["commit"] != "333cccc" {
			t.Fatalf("ready_branches[1] = %+v", rb1)
		}
		if f1, _ := rb1["files"].([]any); len(f1) != 1 || f1[0] != "internal/gamma/**" {
			t.Fatalf("ready_branches[1].files = %+v", rb1["files"])
		}
	})

	t.Run("dry_run envelope includes empty ready_branches", func(t *testing.T) {
		res := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true,
			"slices":  []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/a/**"}}},
		})
		rbs, ok := res.Output["ready_branches"].([]any)
		if !ok || len(rbs) != 0 {
			t.Fatalf("dry_run ready_branches = %#v, want []", res.Output["ready_branches"])
		}
	})
}

func TestWorkflowScriptsPhaseLoopZeroUncodedEscalateHaltCodes(t *testing.T) {
	t.Parallel()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	t.Run("unit halt_code fallback, _slice_res, _phase_run_row, and AST ESCALATE invariants", func(t *testing.T) {
		absLoop, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
		if err != nil {
			t.Fatal(err)
		}
		const pyUnit = `
import ast, importlib.util, os, sys, time
from datetime import datetime, timezone

loop_path, lib_path = sys.argv[1], sys.argv[2]
src = open(loop_path, encoding="utf-8").read()
# Standard ast.parse(mode="exec") must succeed without py_compile.
tree = ast.parse(src, filename=loop_path, mode="exec")

# Static AST guard: every dict literal with "status": "ESCALATE" must include "halt_code".
for node in ast.walk(tree):
    if isinstance(node, ast.Dict):
        kv = {}
        for k, v in zip(node.keys, node.values):
            if isinstance(k, ast.Constant) and isinstance(k.value, str):
                kv[k.value] = v
        st = kv.get("status")
        if isinstance(st, ast.Constant) and st.value == "ESCALATE":
            assert "halt_code" in kv, f"ESCALATE dict literal at line {node.lineno} missing halt_code"

spec = importlib.util.spec_from_file_location("wf", lib_path)
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

keep = {"_resolve_halt_code", "_resolve_phase_halt_code", "_slice_res", "_phase_run_row"}
assigns = [n for n in tree.body if isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id == "_DEFAULT_ESCALATE_HALT_CODE" for t in n.targets)]
defs = [n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name in keep]
assert len(defs) == len(keep), f"missing expected halt helpers: got {[d.name for d in defs]}"
ns = {"_wf": wf, "os": os, "time": time, "datetime": datetime, "timezone": timezone}
exec(compile(ast.fix_missing_locations(ast.Module(body=assigns + defs, type_ignores=[])), loop_path, "exec"), ns)

resolve_code = ns["_resolve_halt_code"]
resolve_phase = ns["_resolve_phase_halt_code"]
slice_res = ns["_slice_res"]
phase_row = ns["_phase_run_row"]

# _resolve_halt_code: explicit > classify_phase_halt_code > ESCALATE_UNCLASSIFIED
assert resolve_code("LAND_FAIL", "whatever") == "LAND_FAIL"
assert resolve_code("", "builder blocked: needs ADR") == "BUILDER_BLOCKED"
assert resolve_code("", "unknown custom failure") == "ESCALATE"
assert resolve_code("", "") == "ESCALATE_UNCLASSIFIED"
assert resolve_code("   ", "   ") == "ESCALATE_UNCLASSIFIED"

# _resolve_phase_halt_code: PASS omits; ESCALATE always returns non-empty deterministic code.
assert resolve_phase("PASS", [], {}) == ""
assert resolve_phase("DRY_RUN", [], {}) == ""
assert resolve_phase("ESCALATE", [], {}) == "ESCALATE_UNCLASSIFIED"
assert resolve_phase("ESCALATE", [{"slice_id": "s1", "reason": "", "rounds": 1}], {}) == "ESCALATE_UNCLASSIFIED"
assert resolve_phase("ESCALATE", [{"slice_id": "s1", "reason": "  ", "rounds": 1}], {"s1": "JUDGE_INFRA_ERROR"}) == "JUDGE_INFRA_ERROR"
assert resolve_phase("ESCALATE", [{"slice_id": "s1", "reason": "", "rounds": 1}, {"slice_id": "s2", "reason": "fyr land failed: boom", "rounds": 1}], {}) == "LAND_FAIL"
assert resolve_phase("ESCALATE", [], {"s1": "LAND_FAIL"}) == "LAND_FAIL"

# Even when classify_phase_halt_code returns empty string for an unknown reason, fallback must fire.
orig_classify = wf.classify_phase_halt_code
try:
    wf.classify_phase_halt_code = lambda reason: ""
    assert resolve_code("", "mystery failure") == "ESCALATE_UNCLASSIFIED"
    assert resolve_phase("ESCALATE", [{"slice_id": "s1", "reason": "mystery failure", "rounds": 1}], {}) == "ESCALATE_UNCLASSIFIED"
    sr_unknown = slice_res({"id": "s1"}, "ESCALATE", "work/s1", "abc", 1, [], "mystery failure")
    assert sr_unknown["halt_code"] == "ESCALATE_UNCLASSIFIED", sr_unknown
finally:
    wf.classify_phase_halt_code = orig_classify

# _slice_res populates halt_code on ESCALATE and omits it on PASS.
sr_esc = slice_res({"id": "s1"}, "ESCALATE", "work/s1", "abc", 1, [], "")
assert sr_esc["halt_code"] == "ESCALATE_UNCLASSIFIED", sr_esc
sr_ok = slice_res({"id": "s1"}, "PASS", "work/s1", "abc", 1, [], "")
assert "halt_code" not in sr_ok, sr_ok

# _phase_run_row never produces an uncoded ESCALATE row; PASS omits halt_code.
cfg = {"plan_id": "PLAN-x", "phase_name": "Wave 2B", "land": False, "worker_model": "m-w", "judge_model": "m-j"}
row_empty = phase_row(cfg, "ESCALATE", [], [], [], 1, time.monotonic(), halt_code="")
assert row_empty["halt_code"] == "ESCALATE_UNCLASSIFIED", row_empty
row_ws = phase_row(cfg, "ESCALATE", [], [], [], 1, time.monotonic(), halt_code="   ")
assert row_ws["halt_code"] == "ESCALATE_UNCLASSIFIED", row_ws
row_coded = phase_row(cfg, "ESCALATE", [], [], [], 1, time.monotonic(), halt_code="VERIFY_FAIL")
assert row_coded["halt_code"] == "VERIFY_FAIL", row_coded
row_ok = phase_row(cfg, "PASS", [], [], [{"slice_id": "s1"}], 1, time.monotonic(), halt_code="")
assert "halt_code" not in row_ok, row_ok
`
		if out, err := exec.Command(pyBin, "-B", "-c", pyUnit, absLoop, absLib).CombinedOutput(); err != nil {
			t.Fatalf("phase_loop halt_code invariant unit check failed: %v\n%s", err, out)
		}
	})

	builderDone := map[string]any{
		"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa",
		"files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true,
	}
	e2eCases := []phaseHaltCase{
		{
			name: "gate semantic fail hits max_rounds",
			args: map[string]any{"cross_family": false, "max_rounds": 1, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
			},
			fyrCase:      `  gate) printf '{"ok":false,"findings":[{"check":"numstat","detail":"diff too large"}]}\n'; exit 1 ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "MAX_ROUNDS",
		},
		{
			name: "audit reviewer REQUEST_CHANGES hits max_rounds",
			args: map[string]any{"cross_family": false, "max_rounds": 1, "run_reviewer": true, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
				"reviewer":        map[string]any{"role": "reviewer", "verdict": "REQUEST_CHANGES", "blocking": true, "findings": []string{"missing guard"}, "summary": "needs fix"},
			},
			fyrCase:      `  gate) printf '{"ok":true,"findings":[]}\n' ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "MAX_ROUNDS",
		},
		{
			name: "audit security repeating BLOCKED hits stuck loop",
			args: map[string]any{"cross_family": false, "max_rounds": 2, "run_security": true, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": []any{
					builderDone,
					map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "222bbbb", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				},
				"security": map[string]any{"role": "security", "verdict": "BLOCKED", "blocking": true, "findings": []string{"same sec finding"}, "summary": "blocked"},
			},
			fyrCase:      `  gate) printf '{"ok":true,"findings":[]}\n' ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "STUCK_LOOP",
		},
		{
			name: "audit verifier exception hits max_rounds",
			args: map[string]any{"cross_family": false, "max_rounds": 1, "run_verifier": true, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
				"verifier":        map[string]any{"__raise__": "verifier runtime crash"},
			},
			fyrCase:      `  gate) printf '{"ok":true,"findings":[]}\n' ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "MAX_ROUNDS",
		},
		{
			name: "builder verify_ok false hits max_rounds",
			args: map[string]any{"cross_family": false, "max_rounds": 1, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "work/slice-a", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": false, "summary": "unit tests failed"},
			},
			wantStatus:   "ESCALATE",
			wantHaltCode: "MAX_ROUNDS",
		},
		{
			name: "wave land fail emits LAND_FAIL in row and stdout",
			args: map[string]any{
				"cross_family": false, "wave_land": true, "worker_model": "gemini-4-neon-high",
				"slices": []map[string]any{
					{"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a"},
					{"id": "slice-b", "goal": "Add beta", "files": []string{"internal/beta/*.go"}, "branch": "work/slice-b"},
				},
			},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
				"builder:slice-b": map[string]any{"status": "DONE", "branch": "work/slice-b", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":false,"bisectedBranch":"work/slice-b","detail":"wave verify failed"}\n'; exit 1 ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "LAND_FAIL",
		},
		{
			name: "wave land final verify fail emits VERIFY_FAIL in row and stdout",
			args: map[string]any{
				"cross_family": false, "wave_land": true, "worker_model": "gemini-4-neon-high",
				"slices": []map[string]any{
					{"id": "slice-a", "goal": "Add alpha", "files": []string{"internal/alpha/*.go"}, "branch": "work/slice-a"},
					{"id": "slice-b", "goal": "Add beta", "files": []string{"internal/beta/*.go"}, "branch": "work/slice-b"},
				},
			},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
				"builder:slice-b": map[string]any{"status": "DONE", "branch": "work/slice-b", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"landCommit":"deadbeef","finalVerify":{"ok":false,"detail":"post-wave verify failed"}}\n' ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "VERIFY_FAIL",
		},
		{
			name: "sequential land fail emits LAND_FAIL in row and stdout",
			args: map[string]any{"cross_family": false, "wave_land": false, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":false,"detail":"rebase conflict"}\n'; exit 1 ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "LAND_FAIL",
		},
		{
			name: "sequential verify fail emits VERIFY_FAIL in row and stdout",
			args: map[string]any{"cross_family": false, "wave_land": false, "worker_model": "gemini-4-neon-high"},
			rawMocks: map[string]any{
				"builder:slice-a": builderDone,
			},
			fyrCase: `  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":false,"detail":"go test failed"}\n'; exit 1 ;;`,
			wantStatus:   "ESCALATE",
			wantHaltCode: "VERIFY_FAIL",
		},
	}

	for _, tc := range e2eCases {
		t.Run(tc.name, func(t *testing.T) {
			res, row := runPhaseHaltCase(t, tc)
			if row["status"] != "ESCALATE" || row["halt_code"] != tc.wantHaltCode {
				t.Fatalf("%s: recorded row status=%v halt_code=%v, want ESCALATE/%q", tc.name, row["status"], row["halt_code"], tc.wantHaltCode)
			}
			escs, _ := res.Output["escalations"].([]any)
			if len(escs) == 0 {
				t.Fatalf("%s: expected non-empty escalations on ESCALATE", tc.name)
			}
			for i, rawEsc := range escs {
				em, _ := rawEsc.(map[string]any)
				if hc, _ := em["halt_code"].(string); strings.TrimSpace(hc) == "" {
					t.Fatalf("%s: escalations[%d] missing non-empty halt_code: %+v", tc.name, i, em)
				}
			}
			for i, rawSlice := range res.Output["slices"].([]any) {
				sm, _ := rawSlice.(map[string]any)
				if sm["status"] == "ESCALATE" {
					if hc, _ := sm["halt_code"].(string); strings.TrimSpace(hc) == "" {
						t.Fatalf("%s: slices[%d] ESCALATE missing non-empty halt_code: %+v", tc.name, i, sm)
					}
				}
			}
		})
	}

	t.Run("preflight exec_cli disabled without mocks emits EXEC_CLI_DISABLED on stdout and escalations", func(t *testing.T) {
		res := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-2b", "phase_name": "Wave 2B",
			"slices": []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/a/*.go"}}},
		})
		if res.Output["status"] != "ESCALATE" || res.Output["halt_code"] != "EXEC_CLI_DISABLED" {
			t.Fatalf("expected ESCALATE/EXEC_CLI_DISABLED, got %+v", res.Output)
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || escs[0].(map[string]any)["halt_code"] != "EXEC_CLI_DISABLED" {
			t.Fatalf("expected escalations[0].halt_code=EXEC_CLI_DISABLED, got %+v", escs)
		}
	})

	t.Run("invalid branch ref emits INVALID_BRANCH on stdout, slice, and escalations without CLI calls", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-2b", "phase_name": "Wave 2B",
			"slices": []map[string]any{{"id": "slice-a", "goal": "g1", "files": []string{"internal/a/*.go"}, "branch": "work/slice-a"}},
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:slice-a": map[string]any{"status": "DONE", "branch": "../escape", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" || res.Output["halt_code"] != "INVALID_BRANCH" {
			t.Fatalf("expected ESCALATE/INVALID_BRANCH, got %+v", res.Output)
		}
		s0 := res.Output["slices"].([]any)[0].(map[string]any)
		e0 := res.Output["escalations"].([]any)[0].(map[string]any)
		if s0["halt_code"] != "INVALID_BRANCH" || e0["halt_code"] != "INVALID_BRANCH" {
			t.Fatalf("expected slice/escalation halt_code=INVALID_BRANCH, got slice=%+v esc=%+v", s0, e0)
		}
	})

	t.Run("phase_loop.py has zero secret-assignment needle matches", func(t *testing.T) {
		badShape := strings.Join([]string{`"verdict": overall_status, "pas`, `sed": ok_n,`}, "")
		if cls, hit := redact.FirstNeedle(badShape); !hit || cls != "secret assignment" {
			t.Fatalf("FirstNeedle(badShape) = (%q, %v), want (\"secret assignment\", true)", cls, hit)
		}
		badTestShape := strings.Join([]string{"row_", "pass", " = phase_row(cfg)"}, "")
		if cls, hit := redact.FirstNeedle(badTestShape); !hit || cls != "secret assignment" {
			t.Fatalf("FirstNeedle(badTestShape) = (%q, %v), want (\"secret assignment\", true)", cls, hit)
		}
		raw, err := os.ReadFile("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if cls, hit := redact.FirstNeedle(line); hit {
				t.Errorf("workflows/phase_loop.py:%d matched redact needle %q", i+1, cls)
			}
		}
		rawTest, err := os.ReadFile("workflows_phase_loop_test.go")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(rawTest), "\n")
		inFn := false
		for i, line := range lines {
			if strings.HasPrefix(line, "func TestWorkflowScriptsPhaseLoopZeroUncodedEscalateHaltCodes(") {
				inFn = true
			}
			if !inFn {
				continue
			}
			if cls, hit := redact.FirstNeedle(line); hit {
				t.Errorf("workflows_phase_loop_test.go:%d matched redact needle %q", i+1, cls)
			}
		}
	})
}
